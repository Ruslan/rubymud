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
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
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
}

// Action is one thing a script did, attributed to the script and its cause.
type Action struct {
	At     time.Time
	Script string
	Kind   Kind
	Text   string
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
}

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

type script struct {
	src      Source
	L        *lua.LState
	state    string
	err      string
	triggers []trigger
	aliases  []alias
	watchers []*watcher
	panels   []panelDef
	stores   map[string]*lua.LTable
	timers   map[string]*luaTimer
	autoID   int
	cmds     bucket
	echoes   bucket
	timeouts int // consecutive
	stats    Stats

	ran          bool // a handler ran in the current batch: watchers due
	panelsDirty  bool
	panelCache   []any
	lastErrEcho  time.Time
	paramMeta    *lua.LTable
	hadErrorEcho bool
}

// Engine runs the scripts of one session (or one mud_lua_test).
type Engine struct {
	mu      sync.Mutex
	opts    Options
	clock   Clock
	start   time.Time
	scripts []*script

	out         Output
	cause       string
	inLine      bool
	pendingVars map[string]string

	frame         []byte
	lastRender    time.Time
	renderPending bool
	renderTimer   *time.Timer
	tickTimer     *time.Timer
	timerSeq      uint64
	closed        bool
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
		e.loadScript(sc)
		e.afterBatch(false)
	}
	e.renderLocked()
	e.rescheduleLocked()
	return e.take()
}

func (e *Engine) loadScript(sc *script) {
	sc.L = newSandbox(e, sc)
	fn, err := sc.L.Load(strings.NewReader(sc.src.Code), sc.src.Name)
	if err != nil {
		sc.stats.Errors++
		sc.state, sc.err = StateError, errText(withEOFLine(err, sc.src.Code))
		e.add(sc, KindError, sc.err, false)
		e.dropScriptLocked(sc)
		return
	}
	sc.state = StateLoaded
	if _, ok := e.call(sc, e.opts.LoadBudget, fn); !ok {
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

// dropScriptLocked forgets a script's handlers and closes its state.
func (e *Engine) dropScriptLocked(sc *script) {
	sc.triggers, sc.aliases, sc.watchers, sc.panels = nil, nil, nil, nil
	sc.timers = map[string]*luaTimer{}
	sc.panelCache = nil
	sc.panelsDirty = true
	if sc.L != nil {
		sc.L.Close()
		sc.L = nil
	}
}

func (e *Engine) stopLocked(sc *script, reason string) {
	if sc.state != StateLoaded {
		return
	}
	sc.state = StateStopped
	sc.err = reason
	e.add(sc, KindStopped, reason, false)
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
		for i := 0; i < len(sc.triggers) && sc.state == StateLoaded; i++ {
			t := sc.triggers[i]
			m := t.re.FindStringSubmatch(plain)
			if m == nil {
				continue
			}
			if !fired {
				fired = true
				e.beginBatch("line")
				e.inLine = true
			}
			args := sc.L.NewTable()
			for j, g := range m {
				args.RawSetInt(j, lua.LString(g))
			}
			args.RawSetString("line", lua.LString(plain))
			sc.L.SetMetatable(args, sc.paramMeta)
			e.call(sc, e.opts.CallBudget, t.fn, args)
			sc.ran = true
			sc.panelsDirty = true
		}
	}
	if fired {
		e.afterBatch(false)
		e.rescheduleLocked()
	}
	return e.take()
}

// HasAlias reports whether a loaded script defines the alias.
func (e *Engine) HasAlias(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _, ok := e.findAlias(name)
	return ok
}

func (e *Engine) findAlias(name string) (*script, alias, bool) {
	for _, sc := range e.scripts {
		if sc.state != StateLoaded {
			continue
		}
		for _, a := range sc.aliases {
			if a.name == name {
				return sc, a, true
			}
		}
	}
	return nil, alias{}, false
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

// RunAlias runs the first script alias called name (scripts in load order).
// handled is false when no loaded script defines it.
func (e *Engine) RunAlias(name string, args []string, line string) (Output, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Output{}, false
	}
	sc, a, ok := e.findAlias(name)
	if !ok {
		return Output{}, false
	}
	e.beginBatch("alias " + name)
	t := sc.L.NewTable()
	for i, arg := range args {
		t.RawSetInt(i+1, lua.LString(arg))
	}
	t.RawSetString("all", lua.LString(strings.Join(args, " ")))
	t.RawSetString("line", lua.LString(line))
	t.RawSetString("name", lua.LString(name))
	sc.L.SetMetatable(t, sc.paramMeta)
	e.call(sc, e.opts.CallBudget, a.fn, t)
	sc.ran = true
	sc.panelsDirty = true
	e.afterBatch(false)
	e.rescheduleLocked()
	return e.take(), true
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
	_, tm := e.earliestTimer()
	if tm == nil {
		return time.Time{}, false
	}
	return tm.due, true
}

// maxFiresPerAdvance stops a timer that re-arms itself with no delay from
// spinning forever inside one AdvanceTo.
const maxFiresPerAdvance = 10000

func (e *Engine) fireDueLocked(upTo time.Time) {
	for n := 0; n < maxFiresPerAdvance; n++ {
		sc, tm := e.earliestTimer()
		if tm == nil || tm.due.After(upTo) {
			return
		}
		delete(sc.timers, tm.id)
		if mc, ok := e.clock.(*ManualClock); ok {
			mc.Set(tm.due)
		}
		e.beginBatch("timer " + lua.LVAsString(tm.ret))
		sc.stats.TimersFired++
		e.call(sc, e.opts.CallBudget, tm.fn)
		sc.ran = true
		sc.panelsDirty = true
		e.afterBatch(false)
	}
}

func (e *Engine) earliestTimer() (*script, *luaTimer) {
	var bestSc *script
	var best *luaTimer
	for _, sc := range e.scripts {
		if sc.state != StateLoaded {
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

// rescheduleLocked arms the real timer for the earliest after() timer.
func (e *Engine) rescheduleLocked() {
	if !e.opts.RealTimers || e.closed {
		return
	}
	if e.tickTimer != nil {
		e.tickTimer.Stop()
		e.tickTimer = nil
	}
	_, tm := e.earliestTimer()
	if tm == nil {
		return
	}
	d := tm.due.Sub(e.clock.Now())
	if d < 0 {
		d = 0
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
		e.renderLocked()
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
		st := ScriptStatus{Name: sc.src.Name, ProfileID: sc.src.ProfileID, Mode: sc.src.Mode, State: sc.state, Error: sc.err,
			Triggers: len(sc.triggers), Timers: len(sc.timers), Stats: sc.stats}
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
		if sc.L != nil {
			sc.L.Close()
			sc.L = nil
		}
		sc.timers = map[string]*luaTimer{}
	}
}

// --- batches, calls, actions ---

func (e *Engine) beginBatch(cause string) {
	e.cause = cause
	e.pendingVars = nil
}

func (e *Engine) take() Output {
	o := e.out
	e.out = Output{}
	return o
}

func (e *Engine) add(sc *script, kind Kind, text string, silent bool) {
	e.out.Actions = append(e.out.Actions, Action{At: e.clock.Now(), Script: sc.src.Name, Kind: kind, Text: text, Cause: e.cause, Silent: silent})
}

func (e *Engine) errorf(sc *script, format string, args ...any) {
	sc.stats.Errors++
	now := e.clock.Now()
	silent := sc.hadErrorEcho && now.Sub(sc.lastErrEcho) < 2*time.Second
	if !silent {
		sc.lastErrEcho = now
		sc.hadErrorEcho = true
	}
	e.add(sc, KindError, fmt.Sprintf(format, args...), silent)
}

// call runs fn in sc's state under a time budget. A time-limit hit counts
// toward stopping the script; any success resets that count.
func (e *Engine) call(sc *script, budget time.Duration, fn *lua.LFunction, args ...lua.LValue) ([]lua.LValue, bool) {
	if sc.state != StateLoaded || sc.L == nil {
		return nil, false
	}
	L := sc.L
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	L.SetContext(ctx)
	top := L.GetTop()
	err := L.CallByParam(lua.P{Fn: fn, NRet: lua.MultRet, Protect: true}, args...)
	timedOut := ctx.Err() == context.DeadlineExceeded
	L.RemoveContext()
	cancel()
	if err != nil {
		L.SetTop(top)
		if timedOut {
			sc.stats.Timeouts++
			sc.timeouts++
			msg := fmt.Sprintf("time limit exceeded (%v) in %s", budget, e.cause)
			sc.err = msg
			e.errorf(sc, "%s", msg)
			if sc.timeouts >= e.opts.MaxTimeouts {
				e.stopLocked(sc, fmt.Sprintf("stopped after %d time-limit hits in a row", sc.timeouts))
			}
		} else {
			sc.err = errText(err)
			e.errorf(sc, "%s", sc.err)
		}
		return nil, false
	}
	sc.timeouts = 0
	n := L.GetTop() - top
	res := make([]lua.LValue, n)
	for i := 0; i < n; i++ {
		res[i] = L.Get(top + 1 + i)
	}
	L.SetTop(top)
	return res, true
}

func errText(err error) string {
	if ae, ok := err.(*lua.ApiError); ok && ae.Object != nil {
		return strings.TrimSpace(ae.Object.String())
	}
	return strings.TrimSpace(err.Error())
}

// afterBatch runs the watchers of the scripts that ran, then renders panels
// now (force or the frame interval passed) or schedules one render.
func (e *Engine) afterBatch(force bool) {
	for _, sc := range e.scripts {
		if !sc.ran {
			continue
		}
		sc.ran = false
		if sc.state != StateLoaded {
			continue
		}
		cause := e.cause
		for _, w := range append([]*watcher(nil), sc.watchers...) {
			if sc.state != StateLoaded {
				break
			}
			e.cause = cause + " watch"
			res, ok := e.call(sc, e.opts.CallBudget, w.sel)
			if !ok {
				continue
			}
			var v lua.LValue = lua.LNil
			if len(res) > 0 {
				v = res[0]
			}
			key := snapshot(v)
			if !w.primed {
				w.primed, w.last = true, key
				continue
			}
			if key != w.last {
				old := w.last
				w.last = key
				e.call(sc, e.opts.CallBudget, w.fn, v, lua.LString(old))
			}
		}
		e.cause = cause
	}
	e.inLine = false
	if !e.anyPanelsDirty() {
		return
	}
	since := e.clock.Now().Sub(e.lastRender)
	if force || since >= e.opts.FrameInterval {
		e.renderLocked()
		return
	}
	e.renderPending = true
	if e.opts.RealTimers && e.renderTimer == nil {
		e.renderTimer = time.AfterFunc(e.opts.FrameInterval-since, func() {
			e.mu.Lock()
			e.renderTimer = nil
			if !e.closed && e.renderPending {
				e.renderLocked()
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
		e.renderLocked()
	}
}

func (e *Engine) anyPanelsDirty() bool {
	for _, sc := range e.scripts {
		if sc.panelsDirty {
			return true
		}
	}
	return false
}

// renderLocked re-renders the panels of the scripts that changed and sends
// the combined frame if it differs from the last one.
func (e *Engine) renderLocked() {
	e.lastRender = e.clock.Now()
	e.renderPending = false
	cause := e.cause
	e.cause = "render"
	panels := []any{}
	for _, sc := range e.scripts {
		if sc.panelsDirty && sc.state == StateLoaded {
			cache := make([]any, 0, len(sc.panels))
			for i, p := range sc.panels {
				res, ok := e.call(sc, e.opts.CallBudget, p.render)
				if !ok {
					if i < len(sc.panelCache) {
						cache = append(cache, sc.panelCache[i]) // keep the last good one
					}
					continue
				}
				var blocks any = []any{}
				if len(res) > 0 {
					blocks = toBlocks(toGo(res[0]))
				}
				cache = append(cache, map[string]any{"name": p.name, "script": sc.src.Name, "blocks": blocks})
			}
			if sc.state == StateLoaded {
				sc.panelCache = cache
			}
		}
		sc.panelsDirty = false
		if sc.state == StateLoaded {
			panels = append(panels, sc.panelCache...)
		}
	}
	e.cause = cause
	frame, err := json.Marshal(map[string]any{"panels": panels})
	if err != nil || string(frame) == string(e.frame) {
		return
	}
	e.frame = frame
	if e.opts.OnFrame != nil {
		e.opts.OnFrame(frame)
	}
}
