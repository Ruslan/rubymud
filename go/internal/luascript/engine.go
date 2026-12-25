// Package luascript is the PROTOTYPE of Lua scripting (branch proto/lua, see
// docs/dev/planned/lua-reactive.md and API.md). An Engine runs a session's
// scripts, each in its own sandboxed gopher-lua state, so a broken or stopped
// script never takes the others down. Scripts react to MUD lines, typed
// aliases and timers, send commands, print local lines, hide lines and
// describe panels; the host re-renders panels after handlers (at most every
// FrameInterval) and ships one combined frame only when it changed.
//
// Locking: every call into Lua holds Engine.mu. The engine never calls into
// the host's VM while it holds mu: send() and setVar() are returned in Output
// and applied by the host afterwards. A host may therefore call RunAlias while
// holding its own VM lock (lock order VM -> engine) without a deadlock.
package luascript

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
)

// Mode says how a script runs.
type Mode string

const (
	ModeOff  Mode = "off"  // not loaded
	ModeDry  Mode = "dry"  // runs on the live stream; send()/setVar() are only recorded
	ModeLive Mode = "live" // runs and acts
)

// ParseMode accepts off, dry and live.
func ParseMode(s string) (Mode, bool) {
	switch Mode(s) {
	case ModeOff, ModeDry, ModeLive:
		return Mode(s), true
	}
	return "", false
}

// Kind is the kind of one Action.
type Kind string

const (
	KindCommand    Kind = "command"     // a live send()
	KindDryCommand Kind = "dry_command" // a send()/setVar() of a dry script, not executed
	KindEcho       Kind = "echo"        // echo()/print()
	KindGag        Kind = "gag"         // gag(): the line is hidden (dry: only recorded)
	KindVar        Kind = "var"         // a live setVar()
	KindError      Kind = "error"       // a runtime/load error, time limit or rate limit
	KindLoad       Kind = "load"        // the script loaded
	KindStopped    Kind = "stopped"     // the script was stopped by the host
)

// Script states reported by Status.
const (
	StateOff     = "off"
	StateLoaded  = "loaded"
	StateError   = "error"   // failed to load
	StateStopped = "stopped" // stopped after repeated time-limit hits
)

// Source is one script to load.
type Source struct {
	Name      string
	Code      string
	Mode      Mode
	ProfileID int64
	// Label names the script in actions and status when the name alone is
	// ambiguous (the same name in two profiles); "" means Name.
	Label string
}

func (s Source) label() string {
	if s.Label != "" {
		return s.Label
	}
	return s.Name
}

// Action is one thing a script did, attributed to the script and its cause.
type Action struct {
	At time.Time
	// Script is the script's label (its name, or name@profile when two
	// profiles have a script of that name); Name and ProfileID identify it.
	Script    string
	Name      string
	ProfileID int64
	Kind      Kind
	Text      string
	// Cause is what ran the script: "line", "alias <name>", "timer <id>",
	// "load", "watch", "render".
	Cause string
	// Silent asks the host not to print it (a repeated error).
	Silent bool
}

// VarSet is a live setVar() for the host to apply.
type VarSet struct {
	Script, Name, Value string
}

// Output is what one engine call asks of the host.
type Output struct {
	Actions []Action
	// Gag: a live script called gag() for the current line.
	Gag  bool
	Vars []VarSet
}

func (o Output) Empty() bool { return len(o.Actions) == 0 && !o.Gag && len(o.Vars) == 0 }

// Texts returns the texts of the actions of one kind, in order.
func (o Output) Texts(kind Kind) []string {
	var out []string
	for _, a := range o.Actions {
		if a.Kind == kind {
			out = append(out, a.Text)
		}
	}
	return out
}

func (o *Output) merge(other Output) {
	o.Actions = append(o.Actions, other.Actions...)
	o.Gag = o.Gag || other.Gag
	o.Vars = append(o.Vars, other.Vars...)
}

// Options configure an Engine. Zero values take the defaults below.
type Options struct {
	Clock Clock
	// RealTimers schedules deferred frame renders and after() timers with
	// real timers (a live session). Without it timers fire only in AdvanceTo
	// and a throttled render waits for the next call or FlushRender.
	RealTimers bool
	// OnFrame receives every changed combined panels frame (JSON). Called with
	// the engine lock held: it must not call back into the engine.
	OnFrame func(frame []byte)
	// OnAsync receives the output of real timers and deferred renders, after
	// the engine lock is released.
	OnAsync func(out Output)
	// GetVar reads a host variable for getVar(). Must not take a lock the
	// host holds while calling RunAlias... except lock-free reads.
	GetVar func(name string) (string, bool)

	CallBudget    time.Duration // per handler/timer/watch/render call (50 ms)
	LoadBudget    time.Duration // per script load (500 ms)
	MaxTimeouts   int           // consecutive time-limit hits that stop a script (3)
	CommandRate   float64       // send() per second per script (10)
	CommandBurst  int           // (20)
	EchoRate      float64       // echo() per second per script (20)
	EchoBurst     int           // (50)
	FrameInterval time.Duration // minimum time between renders (100 ms)
	MaxTimers     int           // pending after() timers per script (256)
	// HardGrace: a call still running budget + HardGrace after it started
	// is abandoned with its script (750 ms).
	HardGrace time.Duration
	// MemLimit: heap bytes one call may allocate before it is cancelled
	// (256 MB).
	MemLimit uint64
	// RetainLimit: estimated bytes a script may keep between calls (64 MB).
	RetainLimit uint64
	// Batch budgets (see "Limits" in API.md). A batch is one line (its
	// triggers, watchers and the render it causes), one typed input (its
	// alias calls), one timer tick, one render pass or one script's load.
	// BatchBudget is one script's time in a batch (100 ms, at least twice
	// CallBudget); LineBudget all scripts' time in a line, typed input or
	// render (200 ms, at least twice BatchBudget); TickBudget all scripts'
	// time in a timer tick (100 ms, at least BatchBudget).
	BatchBudget time.Duration
	LineBudget  time.Duration
	TickBudget  time.Duration
	// Interrupt, when it returns true, stops a burst of timer firings
	// (mud_lua_test's overall deadline).
	Interrupt func() bool

	// testGlobals are extra Go functions for tests (a call that ignores
	// the context, to exercise the hard watchdog).
	testGlobals map[string]lua.LGFunction
}

// SetTestGlobals adds Go functions to every script's globals. Tests only (a
// call that ignores the context exercises the hard watchdog).
func (o *Options) SetTestGlobals(m map[string]lua.LGFunction) { o.testGlobals = m }

const (
	DefaultCallBudget = 50 * time.Millisecond
	DefaultLoadBudget = 500 * time.Millisecond
)

func (o *Options) defaults() {
	if o.Clock == nil {
		o.Clock = RealClock
	}
	if o.CallBudget <= 0 {
		o.CallBudget = DefaultCallBudget
	}
	if o.LoadBudget <= 0 {
		o.LoadBudget = DefaultLoadBudget
	}
	if o.MaxTimeouts <= 0 {
		o.MaxTimeouts = 3
	}
	if o.CommandRate == 0 {
		o.CommandRate = 10
	}
	if o.CommandBurst <= 0 {
		o.CommandBurst = 20
	}
	if o.EchoRate == 0 {
		o.EchoRate = 20
	}
	if o.EchoBurst <= 0 {
		o.EchoBurst = 50
	}
	if o.FrameInterval <= 0 {
		o.FrameInterval = 100 * time.Millisecond
	}
	if o.MaxTimers <= 0 {
		o.MaxTimers = 256
	}
	if o.BatchBudget <= 0 {
		o.BatchBudget = max(100*time.Millisecond, 2*o.CallBudget)
	}
	if o.LineBudget <= 0 {
		o.LineBudget = max(200*time.Millisecond, 2*o.BatchBudget)
	}
	if o.TickBudget <= 0 {
		o.TickBudget = max(100*time.Millisecond, o.BatchBudget)
	}
	if o.HardGrace <= 0 {
		o.HardGrace = 750 * time.Millisecond
	}
	if o.MemLimit == 0 {
		o.MemLimit = 256 << 20
	}
	if o.RetainLimit == 0 {
		o.RetainLimit = 64 << 20
	}
}

// Stats count what a script did since it loaded.
type Stats struct {
	Commands    int `json:"commands"`
	DryCommands int `json:"dry_commands"`
	Echoes      int `json:"echoes"`
	Gags        int `json:"gags"`
	Errors      int `json:"errors"`
	Timeouts    int `json:"timeouts"`
	TimersFired int `json:"timers_fired"`
}

// ScriptStatus is one script's state for status reports.
type ScriptStatus struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	ProfileID int64    `json:"profile_id"`
	Mode      Mode     `json:"mode"`
	State     string   `json:"state"`
	Error     string   `json:"error,omitempty"`
	Triggers  int      `json:"triggers"`
	Aliases   []string `json:"aliases,omitempty"`
	Panels    []string `json:"panels,omitempty"`
	Timers    int      `json:"timers"`
	Stats
}

type trigger struct {
	re *regexp.Regexp
	fn *lua.LFunction
}

type alias struct {
	name string
	fn   *lua.LFunction
}

type watcher struct {
	sel, fn *lua.LFunction
	last    string
	primed  bool
}

type panelDef struct {
	name   string
	render *lua.LFunction
}

type luaTimer struct {
	id  string
	ret lua.LValue
	due time.Time
	seq uint64
	fn  *lua.LFunction
}

// script is one loaded script. See worker.go for who may touch what.
type script struct {
	src Source // immutable

	// Engine-owned (under e.mu only).
	state           string
	err             string
	timeouts        int // consecutive time-limit hits
	memHits         int // consecutive memory-limit hits
	reqs            chan *callReq
	abandoned       atomic.Bool // also read by the worker's API guard
	frozen          Stats       // stats when the last call started (all an abandoned script shows)
	lastRetainCheck time.Time
	ran             bool // a handler ran in the current batch: watchers due
	panelCache      []json.RawMessage
	fireWindow      time.Time // timer storm detection
	fireCount       int
	// its share of the current batch (budget.go)
	batchID   uint64
	batchLeft time.Duration
	batchUsed time.Duration
	batchHit  bool // had a time hit in this batch
	walkFails int  // kept-memory walks in a row that ran out of time
	// knownAliases: the alias names when the last call returned, so a
	// stopped or hung script still answers its aliases
	knownAliases []string
	// a render pass or watcher run cut short for lack of time resumes here
	renderFrom int
	watchFrom  int

	// Worker-owned: the engine's between calls, the worker's during one,
	// never the engine's again once the script is abandoned.
	L            *lua.LState
	cur          *callCtx // the call in progress (worker side)
	triggers     []trigger
	aliases      []alias
	watchers     []*watcher
	panels       []panelDef
	stores       map[string]*lua.LTable
	timers       map[string]*luaTimer
	autoID       int
	cmds         bucket
	echoes       bucket
	stats        Stats
	panelsDirty  bool
	lastErrEcho  time.Time
	hadErrorEcho bool
	paramMeta    *lua.LTable
	// dryVars: a dry script's own setVar values, visible only to itself and
	// only for the batch dryBatch.
	dryVars  map[string]string
	dryBatch uint64
	// aliasesChanged: createAlias added one since the engine last looked
	aliasesChanged bool
}

// live reports whether the engine may touch sc's worker-owned fields and
// run it.
func (sc *script) live() bool { return sc.state == StateLoaded }

// Engine runs the scripts of one session (or one mud_lua_test).
type Engine struct {
	mu      sync.Mutex
	opts    Options
	clock   Clock
	start   time.Time
	scripts []*script

	out         Output
	batch       uint64
	cause       string
	inLine      bool
	pendingVars map[string]string

	frame         []byte
	lastRender    time.Time
	renderPending bool
	renderTimer   *time.Timer
	tickTimer     *time.Timer
	timerSeq      atomic.Uint64 // also advanced by workers (after())
	bat           batch         // the current batch's budget (budget.go)
	batSeq        uint64
	tickNotBefore time.Time // a tick ran out of time: the next one not before this
	inputSeq      uint64    // BeginInput
	skipped       bool      // a call was skipped for lack of time since this was reset
	closed        bool
	dirty         bool // a script went away: its panels must leave the frame
}

// New makes an engine without scripts; Load adds them.
func New(opts Options) *Engine {
	opts.defaults()
	return &Engine{opts: opts, clock: opts.Clock, start: opts.Clock.Now()}
}

// Compile checks a script's syntax without running it. The error names the
// line ("name line:3(column:5) near ...").
func Compile(name, code string) error {
	chunk, err := parse.Parse(strings.NewReader(code), name)
	if err != nil {
		return withEOFLine(err, code)
	}
	_, err = lua.Compile(chunk, name)
	return err
}

// withEOFLine adds the last line number to an "at EOF" syntax error, which
// gopher-lua reports without one (usually a missing "end").
func withEOFLine(err error, code string) error {
	if err == nil || !strings.Contains(err.Error(), "at EOF") {
		return err
	}
	lines := strings.Count(strings.TrimRight(code, "\n"), "\n") + 1
	return fmt.Errorf("%s (line:%d, end of the script: a block is not closed, missing \"end\"?)", strings.TrimSpace(err.Error()), lines)
}

// Load runs the scripts in order. A script that fails to load is reported and
// skipped; the others still run. Mode off scripts are listed but not loaded.
// The first frame is rendered (and sent to OnFrame) at once.
func (e *Engine) Load(srcs []Source) Output {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}
	}
	for _, src := range srcs {
		if src.Mode == "" {
			src.Mode = ModeLive
		}
		sc := &script{src: src, stores: map[string]*lua.LTable{}, timers: map[string]*luaTimer{}}
		now := e.clock.Now()
		sc.cmds = newBucket(e.opts.CommandRate, e.opts.CommandBurst, now)
		sc.echoes = newBucket(e.opts.EchoRate, e.opts.EchoBurst, now)
		e.scripts = append(e.scripts, sc)
		if src.Mode == ModeOff {
			sc.state = StateOff
			continue
		}
		e.beginBatch("load")
		e.beginBudget("load", 0, e.opts.LoadBudget)
		e.loadScript(sc)
		e.afterBatch(false)
	}
	e.beginBudget("render", e.opts.LineBudget, e.opts.BatchBudget)
	e.renderLocked()
	e.rescheduleLocked()
	return e.take()
}

func (e *Engine) loadScript(sc *script) {
	sc.L = newSandbox(e, sc)
	fn, err := sc.L.Load(strings.NewReader(sc.src.Code), sc.src.Name)
	if err != nil {
		sc.stats.Errors++
		sc.state = StateError
		e.setErr(sc, errText(withEOFLine(err, sc.src.Code)))
		e.add(sc, KindError, sc.err, false)
		e.dropScriptLocked(sc)
		return
	}
	sc.state = StateLoaded
	sc.startWorker()
	sc.lastRetainCheck = time.Time{} // check right after the load
	if !e.call(sc, e.opts.LoadBudget, fn, nil, nil) {
		// call reported the error (or stopped the script)
		if sc.state == StateLoaded {
			sc.state = StateError
			e.dropScriptLocked(sc)
		}
		return
	}
	sc.ran = true
	sc.panelsDirty = true
	text := "loaded"
	if sc.src.Mode == ModeDry {
		text = "loaded (dry)"
	}
	e.add(sc, KindLoad, text, false)
}

// dropScriptLocked forgets a script's handlers and lets its state go: the
// worker closes it (an abandoned worker when its stuck call ends). It never
// waits for the worker.
func (e *Engine) dropScriptLocked(sc *script) {
	sc.panelCache = nil
	e.dirty = true
	if sc.abandoned.Load() {
		// The worker's fields are its own now. Closing reqs (only the
		// engine sends) also ends a worker whose call returned just as it
		// was abandoned and that went back to wait for the next request.
		if sc.reqs != nil {
			close(sc.reqs)
		}
		sc.reqs = nil
		return
	}
	sc.triggers, sc.aliases, sc.watchers, sc.panels = nil, nil, nil, nil
	sc.timers = map[string]*luaTimer{}
	switch {
	case sc.reqs != nil:
		close(sc.reqs)
	case sc.L != nil:
		sc.L.Close() // never started
	}
	sc.reqs = nil
	sc.L = nil
}

// touched marks that sc ran in this batch (watchers and panels are due).
func (sc *script) touched() {
	if sc.live() {
		sc.ran = true
		sc.panelsDirty = true
	}
}

// MaxErrorText caps a stored error (the status, an error action).
const MaxErrorText = 2048

func (e *Engine) setErr(sc *script, msg string) { sc.err = TruncateText(msg, MaxErrorText) }

func (e *Engine) stopLocked(sc *script, reason string) {
	if sc.state != StateLoaded {
		return
	}
	sc.state = StateStopped
	e.setErr(sc, reason)
	e.add(sc, KindStopped, sc.err, false)
	e.dropScriptLocked(sc)
}

// OnLine runs the triggers matching one plain MUD line.
func (e *Engine) OnLine(plain string) Output {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}
	}
	fired := false
	for _, sc := range e.scripts {
		if sc.state != StateLoaded || len(sc.triggers) == 0 {
			continue
		}
		for i := 0; sc.live() && i < len(sc.triggers); i++ {
			t := sc.triggers[i]
			m := t.re.FindStringSubmatch(plain)
			if m == nil {
				continue
			}
			if !fired {
				fired = true
				e.beginBatch("line")
				e.beginBudget("line", e.opts.LineBudget, e.opts.BatchBudget)
				e.inLine = true
			}
			meta := sc.paramMeta
			e.call(sc, e.opts.CallBudget, t.fn, func(L *lua.LState) []lua.LValue {
				args := L.NewTable()
				for j, g := range m {
					args.RawSetInt(j, lua.LString(g))
				}
				args.RawSetString("line", lua.LString(plain))
				L.SetMetatable(args, meta)
				return []lua.LValue{args}
			}, nil)
			sc.touched()
		}
	}
	if fired {
		e.afterBatch(false)
		e.rescheduleLocked()
	}
	return e.take()
}

// HasAlias reports whether a live script answers the alias: a loaded one
// defines it, or a stopped one did (it answers that it is stopped until the
// next reload). A dry script's alias never takes the typed statement.
func (e *Engine) HasAlias(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, sc := range e.scripts {
		if sc.src.Mode != ModeLive {
			continue
		}
		if sc.state == StateLoaded {
			for _, a := range sc.aliases {
				if a.name == name {
					return true
				}
			}
		} else if sc.knownAlias(name) {
			return true
		}
	}
	return false
}

// knownAlias reports whether sc defined the alias when its last call
// returned (engine-owned: also readable for a stopped or hung script).
func (sc *script) knownAlias(name string) bool {
	for _, n := range sc.knownAliases {
		if n == name {
			return true
		}
	}
	return false
}

// AliasNames lists the aliases of loaded scripts.
func (e *Engine) AliasNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var names []string
	for _, sc := range e.scripts {
		if sc.state != StateLoaded {
			continue
		}
		for _, a := range sc.aliases {
			names = append(names, a.name)
		}
	}
	return names
}

// maxInputSpan: an input batch older than this is not reused.
const maxInputSpan = 2 * time.Second

// BeginInput marks the start of one typed line: the script alias calls it
// causes (an alias that sends another comes back through the VM) share one
// batch budget, until the next BeginInput or another batch.
func (e *Engine) BeginInput() {
	e.mu.Lock()
	e.inputSeq++
	e.mu.Unlock()
}

// RunAlias runs the script aliases called name, scripts in load order: dry
// scripts' aliases run (their sends are recorded) and the search goes on;
// the first live script's alias runs and takes the statement (handled). A
// live script that is stopped takes it too and answers that it is stopped;
// an alias that cannot run for lack of time takes it and says so. With
// handled false the caller treats the statement as if no script alias
// existed (out still holds what dry aliases did).
func (e *Engine) RunAlias(name string, args []string, line string) (out Output, handled bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}, false
	}
	ran := false
	start := func() {
		if ran {
			return
		}
		ran = true
		e.beginBatch("alias " + name)
		// the same typed line (BeginInput) shares the batch; a batch older
		// than any one line can take is not reused, so a caller that never
		// marks its input still gets a fresh budget now and then
		if e.bat.kind != "input" || e.bat.input != e.inputSeq || time.Since(e.bat.start) > maxInputSpan {
			e.beginBudget("input", e.opts.LineBudget, e.opts.BatchBudget)
			e.bat.input = e.inputSeq
		}
	}
	for _, sc := range e.scripts {
		if sc.state != StateLoaded {
			if sc.src.Mode == ModeLive && sc.state != StateOff && sc.knownAlias(name) {
				start()
				e.add(sc, KindError, fmt.Sprintf("is stopped: %s — #lua reload (the alias %s did not run)", TruncateText(sc.err, 300), name), false)
				handled = true
				break
			}
			continue
		}
		var fn *lua.LFunction
		for _, a := range sc.aliases {
			if a.name == name {
				fn = a.fn
				break
			}
		}
		if fn == nil {
			continue
		}
		start()
		meta := sc.paramMeta
		e.skipped = false
		e.call(sc, e.opts.CallBudget, fn, func(L *lua.LState) []lua.LValue {
			t := L.NewTable()
			for i, arg := range args {
				t.RawSetInt(i+1, lua.LString(arg))
			}
			t.RawSetString("all", lua.LString(strings.Join(args, " ")))
			t.RawSetString("line", lua.LString(line))
			t.RawSetString("name", lua.LString(name))
			L.SetMetatable(t, meta)
			return []lua.LValue{t}
		}, nil)
		if e.skipped {
			// never silent: the player typed it
			e.add(sc, KindError, fmt.Sprintf("busy: the alias %s did not run (out of time for this input)", name), false)
		}
		sc.touched()
		if sc.src.Mode == ModeLive {
			handled = true
			break
		}
	}
	if !ran {
		return Output{}, false
	}
	e.afterBatch(false)
	e.rescheduleLocked()
	return e.take(), handled
}

// AdvanceTo fires, in time order, every after() timer due at or before t. With
// a ManualClock the clock is moved to each timer's due time before it fires
// and to t at the end, so a timer's callback reads its own due time.
func (e *Engine) AdvanceTo(t time.Time) Output {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}
	}
	e.fireDueLocked(t)
	if mc, ok := e.clock.(*ManualClock); ok {
		mc.Set(t)
	}
	e.flushPendingRenderIfDue()
	e.rescheduleLocked()
	return e.take()
}

// NextTimer returns the earliest pending timer due time.
func (e *Engine) NextTimer() (time.Time, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, tm := e.earliestTimer(nil)
	if tm == nil {
		return time.Time{}, false
	}
	return tm.due, true
}

// maxTimerFiresPerSecond: a script whose timers fire more often (on the
// engine clock: real live, virtual in mud_lua_test) is stopped. A timer
// re-armed with after(0) would otherwise pin a core.
const maxTimerFiresPerSecond = 1000

// maxFiresPerAdvance ends one AdvanceTo whatever the scripts do.
const maxFiresPerAdvance = 10000

// fireDueLocked fires due timers within a tick's budget. Live, one call is
// one tick: a script out of time keeps its timers for the next tick, and
// when the tick is out of time the rest wait for the next one, at least
// tickBackoffDelay later (an absolute time, so a stream of lines cannot
// keep pushing it back). With a ManualClock (mud_lua_test) every due
// instant is a tick, and deferred timers fire tickBackoffDelay later in
// recorded time, in order, as they would live.
func (e *Engine) fireDueLocked(upTo time.Time) {
	mc, manual := e.clock.(*ManualClock)
	if !manual {
		if e.clock.Now().Before(e.tickNotBefore) {
			return
		}
		e.beginBudget("tick", e.opts.TickBudget, e.opts.BatchBudget)
	}
	skip := map[*script]bool{}
	var tickAt time.Time // manual: the virtual time of the current tick
	newTick := func(at time.Time) {
		tickAt = at
		mc.Set(at)
		e.beginBudget("tick", e.opts.TickBudget, e.opts.BatchBudget)
		clear(skip)
	}
	for n := 0; ; n++ {
		sc, tm := e.earliestTimer(skip)
		if manual && len(skip) > 0 {
			// the skipped scripts' timers fire in the next tick, before
			// anything due later than that
			if next := tickAt.Add(tickBackoffDelay); (tm == nil || tm.due.After(next)) && !next.After(upTo) {
				newTick(next)
				continue
			}
		}
		if tm == nil || tm.due.After(upTo) {
			return
		}
		if e.opts.Interrupt != nil && n%64 == 0 && e.opts.Interrupt() {
			return
		}
		if manual {
			if at := tm.due; at.After(tickAt) {
				newTick(at)
			}
		}
		if n >= maxFiresPerAdvance {
			// The same instant keeps producing due timers: an after(0) that
			// re-arms itself. Stop the script whose timer is next.
			e.beginBatch("timer " + lua.LVAsString(tm.ret))
			e.stopLocked(sc, fmt.Sprintf("timer storm: more than %d timers fired at one instant (an after(0, f) that re-arms itself?)", maxFiresPerAdvance))
			n = 0
			continue
		}
		e.beginBatch("timer " + lua.LVAsString(tm.ret))
		if why := e.outOfTime(sc, e.opts.CallBudget); why != "" {
			e.skipLocked(sc, why)
			switch {
			case why == whyScript:
				skip[sc] = true
			case manual:
				next := tickAt.Add(tickBackoffDelay)
				if next.After(upTo) {
					return // they fire at the next AdvanceTo
				}
				newTick(next)
			default:
				e.tickNotBefore = e.clock.Now().Add(tickBackoffDelay)
				return
			}
			if !manual {
				e.tickNotBefore = e.clock.Now().Add(tickBackoffDelay)
			}
			continue
		}
		delete(sc.timers, tm.id)
		if manual {
			mc.Set(tm.due) // never backwards: a deferred timer fires at tickAt
		}
		if now := e.clock.Now(); now.Sub(sc.fireWindow) >= time.Second {
			sc.fireWindow, sc.fireCount = now, 0
		}
		sc.fireCount++
		if sc.fireCount > maxTimerFiresPerSecond {
			e.stopLocked(sc, fmt.Sprintf("timer storm: more than %d timer callbacks in one second (an after(0, f) that re-arms itself?)", maxTimerFiresPerSecond))
			e.afterBatch(false)
			continue
		}
		sc.stats.TimersFired++
		e.call(sc, e.opts.CallBudget, tm.fn, nil, nil)
		sc.touched()
		e.afterBatch(false)
	}
}

// earliestTimer is the next timer of a loaded script not in skip.
func (e *Engine) earliestTimer(skip map[*script]bool) (*script, *luaTimer) {
	var bestSc *script
	var best *luaTimer
	for _, sc := range e.scripts {
		if sc.state != StateLoaded || skip[sc] {
			continue
		}
		for _, tm := range sc.timers {
			if best == nil || tm.due.Before(best.due) || (tm.due.Equal(best.due) && tm.seq < best.seq) {
				best, bestSc = tm, sc
			}
		}
	}
	return bestSc, best
}

// tickBackoffDelay is how long due timers wait after a tick ran out of time,
// so lines and typed input get the engine in between.
const tickBackoffDelay = 20 * time.Millisecond

// rescheduleLocked arms the real timer for the earliest after() timer.
func (e *Engine) rescheduleLocked() {
	if !e.opts.RealTimers || e.closed {
		return
	}
	if e.tickTimer != nil {
		e.tickTimer.Stop()
		e.tickTimer = nil
	}
	_, tm := e.earliestTimer(nil)
	if tm == nil {
		return
	}
	d := tm.due.Sub(e.clock.Now())
	if d < 0 {
		d = 0
	}
	if wait := e.tickNotBefore.Sub(e.clock.Now()); d < wait {
		d = wait
	}
	e.tickTimer = time.AfterFunc(d, e.onTick)
}

func (e *Engine) onTick() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.tickTimer = nil
	e.fireDueLocked(e.clock.Now())
	e.rescheduleLocked()
	out := e.take()
	e.mu.Unlock()
	if e.opts.OnAsync != nil && !out.Empty() {
		e.opts.OnAsync(out)
	}
}

// FlushRender renders a throttled frame now (end of a test run).
func (e *Engine) FlushRender() Output {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}
	}
	if e.renderPending || e.anyPanelsDirty() {
		e.redrawLocked()
	}
	return e.take()
}

// Frame is the last panels frame, for a browser that attaches later.
func (e *Engine) Frame() []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.frame
}

// Status reports every script, loaded or not, in load order.
func (e *Engine) Status() []ScriptStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]ScriptStatus, 0, len(e.scripts))
	for _, sc := range e.scripts {
		st := ScriptStatus{Name: sc.src.Name, Label: sc.src.label(), ProfileID: sc.src.ProfileID, Mode: sc.src.Mode, State: sc.state, Error: sc.err}
		if sc.abandoned.Load() {
			st.Stats = sc.frozen
			out = append(out, st)
			continue
		}
		st.Triggers, st.Timers, st.Stats = len(sc.triggers), len(sc.timers), sc.stats
		for _, a := range sc.aliases {
			st.Aliases = append(st.Aliases, a.name)
		}
		for _, p := range sc.panels {
			st.Panels = append(st.Panels, p.name)
		}
		out = append(out, st)
	}
	return out
}

// Close stops the timers and closes every Lua state.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	if e.renderTimer != nil {
		e.renderTimer.Stop()
	}
	if e.tickTimer != nil {
		e.tickTimer.Stop()
	}
	for _, sc := range e.scripts {
		e.dropScriptLocked(sc) // never waits on a worker
	}
}

// --- batches, calls, actions ---

func (e *Engine) beginBatch(cause string) {
	e.batch++
	e.cause = cause
	e.pendingVars = nil
}

func (e *Engine) take() Output {
	o := e.out
	e.out = Output{}
	return o
}

// MaxActionText caps the text of one action (an echo, an error).
const MaxActionText = 16 << 10

func (e *Engine) add(sc *script, kind Kind, text string, silent bool) {
	e.addTo(&e.out, e.cause, sc, kind, text, silent)
}

// addTo appends an action to out: the engine's output, or (from the Lua API,
// on the worker) the call's own.
func (e *Engine) addTo(out *Output, cause string, sc *script, kind Kind, text string, silent bool) {
	out.Actions = append(out.Actions, Action{At: e.clock.Now(), Script: sc.src.label(), Name: sc.src.Name, ProfileID: sc.src.ProfileID,
		Kind: kind, Text: TruncateText(text, MaxActionText), Cause: cause, Silent: silent})
}

// TruncateText cuts s to at most max bytes (on a UTF-8 boundary) and says so.
func TruncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return fmt.Sprintf("%s… (%d bytes truncated)", s[:cut], len(s)-cut)
}

func (e *Engine) errorf(sc *script, format string, args ...any) {
	e.errorTo(&e.out, e.cause, sc, format, args...)
}

func (e *Engine) errorTo(out *Output, cause string, sc *script, format string, args ...any) {
	sc.stats.Errors++
	now := e.clock.Now()
	silent := sc.hadErrorEcho && now.Sub(sc.lastErrEcho) < 2*time.Second
	if !silent {
		sc.lastErrEcho = now
		sc.hadErrorEcho = true
	}
	e.addTo(out, cause, sc, KindError, TruncateText(fmt.Sprintf(format, args...), MaxErrorText), silent)
}

func errText(err error) string {
	var s string
	if ae, ok := err.(*lua.ApiError); ok && ae.Object != nil {
		s = ae.Object.String() // a string or number error value: no metamethods run
	} else {
		s = err.Error()
	}
	return TruncateText(strings.TrimSpace(s), MaxErrorText)
}

// afterBatch runs the watchers of the scripts that ran, then renders panels
// now (force or the frame interval passed) or schedules one render.
func (e *Engine) afterBatch(force bool) {
	retry := e.runWatchersLocked()
	e.inLine = false
	if e.anyPanelsDirty() {
		if since := e.clock.Now().Sub(e.lastRender); force || since >= e.opts.FrameInterval {
			e.renderLocked() // in the batch that caused it
		} else {
			e.scheduleRender(e.opts.FrameInterval - since)
		}
	}
	if retry {
		e.scheduleRender(e.opts.FrameInterval) // the skipped watchers run again with it
	}
}

// runWatchersLocked runs the watchers of the scripts that ran. A script
// whose watchers were skipped for lack of time stays marked (retry), so they
// run again with the next render and a change is not lost; a change whose
// handler was skipped is reported again then.
func (e *Engine) runWatchersLocked() (retry bool) {
	for _, sc := range e.scripts {
		if !sc.ran {
			continue
		}
		sc.ran = false
		if sc.state != StateLoaded {
			continue
		}
		cause := e.cause
		skipped := false
		ws := append([]*watcher(nil), sc.watchers...)
		from := sc.watchFrom
		if from > len(ws) {
			from = 0
		}
		sc.watchFrom = 0
		for i := from; i < len(ws) && !skipped; i++ {
			w := ws[i]
			if !sc.live() {
				break
			}
			e.cause = cause + " watch"
			var v lua.LValue = lua.LNil
			var key string
			e.skipped = false
			ok := e.call(sc, e.opts.CallBudget, w.sel, nil, func(L *lua.LState, res []lua.LValue) error {
				if len(res) > 0 {
					v = res[0]
				}
				var err error
				key, err = snapshot(L, v)
				if err != nil {
					return fmt.Errorf("watch: %v", err)
				}
				return nil
			})
			if e.skipped {
				sc.watchFrom, skipped = i, true
				break
			}
			if !ok {
				continue
			}
			if !w.primed {
				w.primed, w.last = true, key
				continue
			}
			if key != w.last {
				old := w.last
				w.last = key
				e.skipped = false
				e.call(sc, e.opts.CallBudget, w.fn, func(*lua.LState) []lua.LValue { return []lua.LValue{v, lua.LString(old)} }, nil)
				if e.skipped {
					w.last = old // not reported yet
					sc.watchFrom, skipped = i, true
				}
			}
		}
		e.cause = cause
		if skipped && sc.live() {
			sc.ran = true
			retry = true
		}
	}
	return retry
}

// redrawLocked is a batch of its own: watchers still due, then the panels.
func (e *Engine) redrawLocked() {
	e.beginBatch("render")
	e.beginBudget("render", e.opts.LineBudget, e.opts.BatchBudget)
	retry := e.runWatchersLocked()
	e.renderLocked()
	if retry {
		e.scheduleRender(e.opts.FrameInterval)
	}
}

// scheduleRender renders in its own batch after d (live) or at the next
// flushPendingRenderIfDue (mud_lua_test).
func (e *Engine) scheduleRender(d time.Duration) {
	e.renderPending = true
	if e.opts.RealTimers && e.renderTimer == nil && !e.closed {
		e.renderTimer = time.AfterFunc(d, func() {
			e.mu.Lock()
			e.renderTimer = nil
			if !e.closed && e.renderPending {
				e.redrawLocked()
			}
			out := e.take()
			e.mu.Unlock()
			if e.opts.OnAsync != nil && !out.Empty() {
				e.opts.OnAsync(out)
			}
		})
	}
}

func (e *Engine) flushPendingRenderIfDue() {
	if e.renderPending && e.clock.Now().Sub(e.lastRender) >= e.opts.FrameInterval {
		e.redrawLocked()
	}
}

func (e *Engine) anyPanelsDirty() bool {
	if e.dirty {
		return true
	}
	for _, sc := range e.scripts {
		if sc.live() && sc.panelsDirty {
			return true
		}
	}
	return false
}

// Panel size caps: one script's panels and the whole frame (every browser
// gets every frame, up to 10 times a second).
const (
	MaxScriptPanelBytes = 256 << 10
	MaxFrameBytes       = 1 << 20
)

// renderLocked re-renders the panels of the scripts that changed and sends
// the combined frame if it differs from the last one. Panels skipped for
// lack of time keep their last frame and are rendered again later.
func (e *Engine) renderLocked() {
	e.lastRender = e.clock.Now()
	e.renderPending = false
	e.dirty = false
	cause := e.cause
	e.cause = "render"
	var panels []json.RawMessage
	total := 0
	retry := false
	for _, sc := range e.scripts {
		if !sc.live() {
			continue
		}
		if sc.panelsDirty {
			n := len(sc.panels)
			cache := make([]json.RawMessage, n)
			copy(cache, sc.panelCache) // the last good frames; a failed render keeps its own
			from := sc.renderFrom
			if from > n {
				from = 0
			}
			used := 0
			for _, raw := range cache[:from] {
				used += len(raw)
			}
			e.skipped = false
			for i := from; i < n; i++ {
				p := sc.panels[i]
				var raw json.RawMessage
				ok := e.call(sc, e.opts.CallBudget, p.render, nil, func(L *lua.LState, res []lua.LValue) error {
					var blocks any = []any{}
					if len(res) > 0 {
						g, err := toGo(L, res[0])
						if err != nil {
							return fmt.Errorf("panel %q: %v", p.name, err)
						}
						blocks = toBlocks(g)
					}
					var err error
					raw, err = json.Marshal(map[string]any{"name": p.name, "script": sc.src.Name, "blocks": blocks})
					return err
				})
				if e.skipped {
					sc.renderFrom = i // the rest render in the next pass
					break
				}
				if !ok {
					used += len(cache[i])
					continue
				}
				if used+len(raw) > MaxScriptPanelBytes {
					e.errorf(sc, "panel %q: the script's panels are larger than %d KB; it is not shown", p.name, MaxScriptPanelBytes>>10)
					raw = placeholderPanel(sc, p.name, fmt.Sprintf("too large to show (the script's panels may have %d KB)", MaxScriptPanelBytes>>10))
				}
				used += len(raw)
				cache[i] = raw
			}
			if sc.live() {
				sc.panelCache = cache
				if !e.skipped {
					sc.renderFrom = 0
				}
				// a render that calls panel() does not re-render itself;
				// a pass cut short for lack of time goes on later
				sc.panelsDirty = e.skipped
				retry = retry || e.skipped
			}
		}
		if !sc.live() {
			continue
		}
		for _, raw := range sc.panelCache {
			if raw == nil {
				continue // not rendered yet
			}
			if total+len(raw) > MaxFrameBytes {
				e.errorf(sc, "panels: the frame would be larger than %d KB; some panels are not shown", MaxFrameBytes>>10)
				break
			}
			total += len(raw)
			panels = append(panels, raw)
		}
	}
	e.cause = cause
	if retry {
		e.scheduleRender(e.opts.FrameInterval)
	}
	if panels == nil {
		panels = []json.RawMessage{}
	}
	frame, err := json.Marshal(map[string]any{"panels": panels})
	if err != nil || string(frame) == string(e.frame) {
		return
	}
	e.frame = frame
	if e.opts.OnFrame != nil {
		e.opts.OnFrame(frame)
	}
}

func placeholderPanel(sc *script, name, text string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"name": name, "script": sc.src.Name, "blocks": []any{
		map[string]any{"block": "lines", "items": []any{map[string]any{"t": "text", "v": text, "level": "bad"}}}}})
	return raw
}
