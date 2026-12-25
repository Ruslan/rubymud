package vm

import (
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"rubymud/go/internal/storage"
)

const maxExpandDepth = 10

type Effect struct {
	Type         string
	Command      string
	Label        string
	LogEntryID   int64
	TargetBuffer string
	Captures     []string
}

type RoutingInfo struct {
	TargetBuffer string
	CopyBuffers  []string
	Echoes       []EchoAction
}

type EchoAction struct {
	TargetBuffer string
	Text         string
}

type ResultKind string

const (
	ResultCommand  ResultKind = "command"
	ResultEcho     ResultKind = "echo"
	ResultExec     ResultKind = "exec"
	ResultWebFetch ResultKind = "webfetch"
	// ResultMapAllowDT arms (Text "on") or disarms (Text "off") the session's
	// one-step permission to walk into a death trap (#dtallow). It is a local
	// control, never sent to the MUD; the session owns the flag.
	ResultMapAllowDT ResultKind = "map_dt_allow"
)

type Result struct {
	Text             string
	Args             []string
	Kind             ResultKind
	TargetBuffer     string
	IsInternal       bool
	Depth            int
	ShowOnInput      bool
	VariablesChanged bool
}

type TimerControl interface {
	TickOn(name string)
	TickOff(name string)
	TickReset(name string)
	TickSet(name string, seconds float64)
	TickSize(name string, seconds float64)
	TickIcon(name string, icon string)
	TickAdjust(name string, deltaSeconds float64)
	TickMode(name string, mode string)
	SubscribeTimer(name string, second int, command string)
	UnsubscribeTimer(name string, second int)
	UnsubscribeTimerExact(name string, second int, command string)
	ScheduleDelay(id string, seconds float64, command string) error
	CancelDelay(id string)
	GetTimerCycleSeconds(name string) int
}

type compiledTrigger struct {
	matcher CompiledMatcher
	rule    storage.TriggerRule
}

type compiledHighlight struct {
	matcher CompiledMatcher
	ansi    string
	style   TextStyle
	rule    storage.HighlightRule
}

type compiledSubstitute struct {
	matcher CompiledMatcher
	rule    storage.SubstituteRule
}

type VM struct {
	mu sync.Mutex
	// literalCommands are movement words sent as typed (SetLiteralCommands).
	literalCommands atomic.Pointer[map[string]bool]
	store           *storage.Store
	sessionID       int64
	aliases         []storage.AliasRule
	triggers        []storage.TriggerRule
	highlights      []storage.HighlightRule
	substitutes     []storage.SubstituteRule
	variables       map[string]string
	// varSnap is a copy of variables published after every change, so code that
	// must not take mu (the death-trap guard and routing, under the session's
	// map lock) reads the current values (Variable).
	varSnap atomic.Pointer[map[string]string]
	// protectedVar, during ProcessInputDetailedProtected, names the variables
	// this line may not change; refusedVars collects the ones it tried to.
	protectedVar        func(string) bool
	refusedVars         []string
	varPattern          *regexp.Regexp
	loc                 atomic.Pointer[time.Location]
	ttsFn               func(string)
	ttsCustom           bool
	timerCtrl           TimerControl
	rulesVersion        int64
	loadedRulesVersion  int64
	compiledTriggers    []compiledTrigger
	compiledHighlights  []compiledHighlight
	compiledSubstitutes []compiledSubstitute
	// luaAliases is the session's Lua alias hook (lua_hook.go), nil without.
	luaAliases LuaAliases
	// previewing: evalLine only expands (PreviewInput); nothing runs.
	previewing bool
}
