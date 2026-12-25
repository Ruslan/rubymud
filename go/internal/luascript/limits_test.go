package luascript

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// within runs f and fails if it takes longer than d.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s took longer than %v", what, d)
	}
}

func oneLine(t *testing.T, opts Options, code string) Output {
	t.Helper()
	e := New(opts)
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", code)}))
	var out Output
	within(t, 2*time.Second, "the handler", func() { out = e.OnLine("go") })
	return out
}

func wantError(t *testing.T, out Output, sub string) {
	t.Helper()
	for _, a := range out.Actions {
		if (a.Kind == KindError || a.Kind == KindStopped) && strings.Contains(a.Text, sub) {
			return
		}
	}
	t.Fatalf("no error containing %q in %+v", sub, out.Actions)
}

// The reviewer's probe: a backtracking pattern used to run for minutes in Go,
// out of reach of the time limit.
func TestBacktrackingPatternObeysTheTimeLimit(t *testing.T) {
	for _, n := range []int{300, 3000} {
		out := oneLine(t, Options{}, `local s = string.rep("a", `+itoa(n)+`)
createTrigger("go", function() string.find(s, ".-.-.-.-b") end)`)
		wantError(t, out, "")
	}
	for _, fn := range []string{"match", "gsub", "gmatch"} {
		call := `string.` + fn + `(s, ".-.-.-.-b")`
		if fn == "gsub" {
			call = `string.gsub(s, ".-.-.-.-b", "x")`
		}
		if fn == "gmatch" {
			call = `for _ in string.gmatch(s, ".-.-.-.-b") do end`
		}
		out := oneLine(t, Options{}, `local s = string.rep("a", 400)
createTrigger("go", function() `+call+` end)`)
		wantError(t, out, "")
	}
}

func TestPatternFunctionsStillWork(t *testing.T) {
	out := oneLine(t, Options{}, `createTrigger("go", function()
  local a, b, c = string.find("hp 120/400", "(%d+)/(%d+)")
  echo(a .. " " .. b .. " " .. c)
  echo(table.concat({ string.match("key=val", "(%w+)=(%w+)") }, ","))
  local acc = {}
  for k, v in string.gmatch("a=1, b=2", "(%w+)=(%w+)") do acc[#acc + 1] = k .. v end
  echo(table.concat(acc, ";"))
  echo((string.gsub("hello world", "o", "0")))
  echo((string.gsub("hello", "(l)(l)", "%2%1!")))
  echo((string.gsub("$name is $age", "%$(%w+)", { name = "Tilda", age = 7 })))
  echo((string.gsub("abc", "%w", function(c) return c:upper() .. "." end)))
  echo(tostring(("x"):find("y")) .. " " .. ("abc"):rep(2) .. " " .. string.format("%5.2f|%s", 3.14159, "z"))
  echo(tostring(string.find("a.b", ".", 1, true)))
end)`)
	want := []string{"4 10 120", "key,val", "a1;b2", "hell0 w0rld", "hell!o", "Tilda is 7", "A.B.C.", "nil abcabc  3.14|z", "2"}
	got := out.Texts(KindEcho)
	if len(got) != len(want) {
		t.Fatalf("got %q errors %v", got, out.Texts(KindError))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("echo %d: got %q want %q", i, got[i], want[i])
		}
	}
}

func TestStringResultsAreCapped(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	wantError(t, oneLine(t, Options{}, `createTrigger("go", function() local s = string.rep("abcdefgh", 50000000) end)`), "string.rep")
	runtime.ReadMemStats(&after)
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 64<<20 {
		t.Fatalf("string.rep allocated %d MB before refusing", grown>>20)
	}
	wantError(t, oneLine(t, Options{}, `createTrigger("go", function() local s = string.rep("ab", 400000) ; s = s:rep(3) end)`), "string.rep")
	wantError(t, oneLine(t, Options{CallBudget: time.Second}, `createTrigger("go", function() local s = string.rep("a", 60000):gsub("a", string.rep("x", 20)) end)`), "string.gsub")
	wantError(t, oneLine(t, Options{}, `createTrigger("go", function() string.format("%99999999d", 1) end)`), "width or precision")
	wantError(t, oneLine(t, Options{}, `createTrigger("go", function()
  local t = {} for i = 1, 200 do t[i] = string.rep("x", 10000) end
  table.concat(t)
end)`), "table.concat")
}

func TestDoublingLoopHitsTheMemoryLimit(t *testing.T) {
	// a generous time budget, so the memory watchdog is what stops it
	out := oneLine(t, Options{CallBudget: 1500 * time.Millisecond, MemLimit: 64 << 20}, `createTrigger("go", function()
  local s = "0123456789abcdef"
  while true do s = s .. s end
end)`)
	wantOneOf(t, out, "memory limit", "string length overflow")
}

func TestPcallCannotSwallowTheTimeLimit(t *testing.T) {
	for _, code := range []string{
		`createTrigger("go", function() while true do pcall(function() while true do end end) end end)`,
		`createTrigger("go", function() for i = 1, 1000 do pcall(function() while true do end end) end end)`,
		`createTrigger("go", function() local t = {} for i = 1, 300000 do t[i] = i end table.sort(t, function(a, b) return a > b end) end)`,
	} {
		wantError(t, oneLine(t, Options{}, code), "time limit")
	}
}

func TestRetainedMemoryIsBounded(t *testing.T) {
	old := retainCheckEvery
	retainCheckEvery = 0
	defer func() { retainCheckEvery = old }()
	e := New(Options{CallBudget: time.Second})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("hoard", `
local keep = {}
createTrigger("go", function() for i = 1, 250000 do keep[#keep + 1] = i end end)`)}))
	stopped := false
	for i := 0; i < 10 && !stopped; i++ {
		stopped = len(e.OnLine("go").Texts(KindStopped)) > 0
	}
	if !stopped || e.Status()[0].State != StateStopped || !strings.Contains(e.Status()[0].Error, "keeps more than") {
		t.Fatalf("not stopped: %+v", e.Status()[0])
	}
}

func TestTimerStormStopsTheScript(t *testing.T) {
	h, out := newHarness(t, Options{}, live("storm", `
local function again() after(0, again) end
createTrigger("go", function() after(0, again) end)`), live("calm", `createTrigger("go", function() send("fine") end)`))
	mustLoad(t, out)
	h.e.OnLine("go")
	var o Output
	within(t, 10*time.Second, "the storm", func() { o = h.e.AdvanceTo(t0) })
	wantError(t, o, "timer storm")
	if st := h.e.Status(); st[0].State != StateStopped || st[1].State != StateLoaded {
		t.Fatalf("status: %+v", st)
	}
}

// A call stuck in Go code that ignores the context: the engine abandons the
// script after budget + HardGrace, releases its lock, and everything else
// keeps working; Close never waits for the stuck goroutine.
func TestHungCallIsAbandoned(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	opts := Options{CallBudget: 20 * time.Millisecond, HardGrace: 200 * time.Millisecond,
		testGlobals: map[string]lua.LGFunction{"stall": func(L *lua.LState) int { <-release; return 0 }}}
	e := New(opts)
	mustLoad(t, e.Load([]Source{
		// "ok" first: the hung call uses up the line's time
		live("ok", `createTrigger("go", function() send("fine") end) createAlias("hi", function() send("hello") end)`),
		live("stuck", `createTrigger("go", function() stall() ; send("after stall") end)`),
	}))
	var o Output
	within(t, 1500*time.Millisecond, "the line with a hung handler", func() { o = e.OnLine("go") }) // hard timer 220 ms
	wantError(t, o, "hung")
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "fine" {
		t.Fatalf("other script: %+v", o.Actions)
	}
	within(t, 300*time.Millisecond, "the next line", func() { o = e.OnLine("go") })
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "fine" {
		t.Fatalf("next line: %+v", o.Actions)
	}
	within(t, 300*time.Millisecond, "an alias", func() { o, _ = e.RunAlias("hi", nil, "hi") })
	within(t, 300*time.Millisecond, "Status", func() { e.Status() })
	within(t, 300*time.Millisecond, "Close", e.Close)
	// the stuck call ends later: its send() must not reach anything
	once.Do(func() { close(release) })
	time.Sleep(50 * time.Millisecond)
}

func itoa(n int) string { return strings.TrimSpace(strings.Repeat(" ", 0) + lua.LNumber(n).String()) }

// A dry script's setVar must not be visible to live scripts (reviewer probe).
func TestDryVarDoesNotLeakIntoLive(t *testing.T) {
	h, out := newHarness(t, Options{},
		Source{Name: "a_dry", Mode: ModeDry, Code: `createTrigger("^%1 enters", function(v) setVar("target", v[1]) ; echo("dry sees " .. getVar("target")) end)`},
		live("b_live", `createTrigger("enters", function() local t = getVar("target"); if t then send("kill " .. t) end end)`))
	mustLoad(t, out)
	o := h.e.OnLine("Gnollish wanderer enters")
	if c := o.Texts(KindCommand); len(c) != 0 {
		t.Fatalf("a live script acted on a dry value: %v", c)
	}
	if e := o.Texts(KindEcho); len(e) != 1 || e[0] != "dry sees Gnollish wanderer" {
		t.Fatalf("the dry script should see its own value: %v", e)
	}
	if o := h.e.OnLine("Someone enters"); len(o.Texts(KindCommand)) != 0 {
		t.Fatalf("dry value survived the batch: %+v", o)
	}
}

func TestDryAliasFallsThrough(t *testing.T) {
	h, out := newHarness(t, Options{},
		Source{Name: "d", Mode: ModeDry, Code: `createAlias("look", function() send("peek") end)`},
		Source{Name: "d2", Mode: ModeDry, Code: `createAlias("hide", function() send("crouch") end)`},
		live("l", `createAlias("hide", function() send("hide fast") end)`))
	mustLoad(t, out)
	o, handled := h.e.RunAlias("look", nil, "look")
	if handled || len(o.Texts(KindDryCommand)) != 1 {
		t.Fatalf("dry alias: handled=%v %+v", handled, o)
	}
	if h.e.HasAlias("look") {
		t.Fatal("a dry alias counts as defined")
	}
	o, handled = h.e.RunAlias("hide", nil, "hide")
	if !handled || len(o.Texts(KindDryCommand)) != 1 || len(o.Texts(KindCommand)) != 1 {
		t.Fatalf("dry then live: handled=%v %+v", handled, o)
	}
}

// print() whose argument's __tostring calls the API again: it runs on the
// worker under the call's budget, with no lock held (it used to deadlock
// the engine for good).
func TestPrintWithReentrantToString(t *testing.T) {
	code := `local o = setmetatable({}, {__tostring = function() print("inner") return "x" end})
createTrigger("go", function() print(o) end)`
	out := oneLine(t, Options{CallBudget: 20 * time.Millisecond, HardGrace: 200 * time.Millisecond}, code)
	if e := out.Texts(KindEcho); len(e) != 2 || e[0] != "inner" || e[1] != "x" {
		t.Fatalf("echoes %q, errors %q", e, out.Texts(KindError))
	}
	// a __tostring that never returns: the time limit ends it
	out = oneLine(t, Options{}, `local o = setmetatable({}, {__tostring = function() while true do end end})
createTrigger("go", function() print(o) end)`)
	wantError(t, out, "time limit")
	var res SimResult
	within(t, 3*time.Second, "Simulate", func() {
		res = Simulate(Source{Name: "p", Code: code}, []SimInput{{Text: "go", At: t0}}, SimOptions{Deadline: time.Now().Add(time.Second)})
	})
	if res.Processed != 1 {
		t.Fatalf("simulate: %+v", res)
	}
}

// A table sharing subtables ({t, t} nested) expands exponentially when
// converted: watch and panel conversions are bounded and run on the worker.
func TestSharedSubtablesAreBounded(t *testing.T) {
	for _, depth := range []string{"22", "40"} {
		e := New(Options{})
		var out Output
		within(t, 2*time.Second, "load with a huge watch value", func() {
			out = e.Load([]Source{live("p", `
local t = {1}
for i = 1, `+depth+` do t = {t, t} end
watch(function() return t end, function() end)
panel("x", function() return t end)
createTrigger("go", function() end)`)})
		})
		// too large, or (slow machines, -race) the time limit first
		wantOneOf(t, out, "watch: the value is too large", "time limit exceeded (50ms) in load watch")
		wantOneOf(t, out, `panel "x": the value is too large`, "time limit exceeded (50ms) in render")
		within(t, 2*time.Second, "a line", func() { out = e.OnLine("go") })
		wantOneOf(t, out, "the value is too large", "time limit")
		e.Close()
	}
	// a self-containing table becomes null, an ordinary shared one is kept
	out := oneLine(t, Options{}, `local c = text("hp")
local t = {c, c} t.self = t
panel("x", function() return lines{ c, c } end)
watch(function() return t end, function() end)
createTrigger("go", function() end)`)
	if errs := out.Texts(KindError); len(errs) != 0 {
		t.Fatalf("errors: %q", errs)
	}
}

func TestGsubReplacementIsCappedBeforeWriting(t *testing.T) {
	for _, code := range []string{
		`local s = "(" .. string.rep("a", 1000000) .. ")"
local r = string.rep("%0", 300)
createTrigger("go", function() local x = s:gsub("%b()", r) end)`,
		`local s = string.rep("a", 150000)
local r = string.rep("%1", 200)
createTrigger("go", function() local x = s:gsub("(a+)", r) end)`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out := oneLine(t, Options{CallBudget: 2 * time.Second}, code)
		runtime.ReadMemStats(&after)
		wantError(t, out, "string.gsub: result longer than")
		if grown := after.TotalAlloc - before.TotalAlloc; grown > 64<<20 {
			t.Fatalf("gsub allocated %d MB", grown>>20)
		}
	}
}

// Ranges that used to spin or grow the Lua stack for seconds fail at once.
func TestHugeRangesFailFast(t *testing.T) {
	for code, want := range map[string]string{
		`unpack({}, 1, 2^31)`: "too many results to unpack",
		`local s = string.rep("a", 1000000) local x = {s:byte(1, -1)}`:              "string slice too long",
		`table.concat({}, "", 1, 2^50)`:                                             "invalid value (at index 1)",
		`local t = {} for i = 1, 100 do t[i] = "" end table.concat(t, "", 1, 2^50)`: "invalid value (at index 101)",
	} {
		e := New(Options{CallBudget: 20 * time.Millisecond, HardGrace: 5 * time.Second})
		mustLoad(t, e.Load([]Source{live("p", `createTrigger("go", function() `+code+` end)`)}))
		var out Output
		within(t, 500*time.Millisecond, code, func() { out = e.OnLine("go") })
		wantError(t, out, want)
		e.Close()
	}
	out := oneLine(t, Options{}, `createTrigger("go", function()
  echo(table.concat({ unpack({ 1, 2, 3 }) }, ","))
  echo(table.concat({ ("abc"):byte(1, -1) }, ","))
  echo(table.concat({ "a", 2, "c" }, "-", 2, 3))
  echo(select("#", unpack({}, 1, 0)))
end)`)
	if got := strings.Join(out.Texts(KindEcho), " "); got != "1,2,3 97,98,99 2-c 0" {
		t.Fatalf("got %q errors %q", got, out.Texts(KindError))
	}
}

// %b and back-references scan the subject inside one matcher step; they
// count steps too, so a 1 MB scan stops near the time limit.
func TestBalanceAndBackrefScansStopInTime(t *testing.T) {
	for _, code := range []string{
		`local s = string.rep("(", 1000000) createTrigger("go", function() s:find("%b()") end)`,
		`local s = string.rep("a", 400000) createTrigger("go", function() s:find("(a+)%1b") end)`,
	} {
		e := New(Options{CallBudget: 50 * time.Millisecond, HardGrace: 10 * time.Second})
		mustLoad(t, e.Load([]Source{live("p", code)}))
		var out Output
		within(t, 500*time.Millisecond, code, func() { out = e.OnLine("go") })
		wantError(t, out, "")
		e.Close()
	}
}

func TestLiveTimerStormStops(t *testing.T) {
	e := New(Options{RealTimers: true})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("storm", `
local function again() after(0, again) end
createTrigger("go", function() after(0, again) end)`),
		live("tick", `local n = 0 local function tick() n = n + 1 after(0.01, tick) end after(0.01, tick)`)}))
	e.OnLine("go")
	deadline := time.Now().Add(3 * time.Second)
	for e.Status()[0].State == StateLoaded && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	st := e.Status()
	if st[0].State != StateStopped || !strings.Contains(st[0].Error, "timer storm") {
		t.Fatalf("storm: %+v", st[0])
	}
	if st[1].State != StateLoaded {
		t.Fatalf("a 100/s timer was stopped: %+v", st[1])
	}
}

// One memory-limit hit (the watchdog sees the whole process) does not join
// time-limit hits toward stopping the script; three in a row do stop it.
func TestMemoryHitsCountSeparately(t *testing.T) {
	e := New(Options{MemLimit: 32 << 20, CallBudget: 300 * time.Millisecond})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", `
createTrigger("^mem$", function() local t = {} while true do t[#t + 1] = string.rep("x", 1000000) end end)
createTrigger("^slow$", function() while true do end end)`)}))
	for i, line := range []string{"mem", "slow", "slow"} {
		wantError(t, e.OnLine(line), map[bool]string{true: "memory limit", false: "time limit"}[i == 0])
	}
	if st := e.Status()[0]; st.State != StateLoaded {
		t.Fatalf("stopped by mixed hits: %+v", st)
	}
	e.OnLine("mem")
	e.OnLine("mem")
	e.OnLine("mem")
	if st := e.Status()[0]; st.State != StateStopped {
		t.Fatalf("three memory hits in a row: %+v", st)
	}
}

func TestErrorsAreTruncated(t *testing.T) {
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", `createTrigger("go", function() error(string.rep("x", 300000)) end)`)}))
	out := e.OnLine("go")
	if st := e.Status()[0]; len(st.Error) > MaxErrorText+64 || !strings.Contains(st.Error, "bytes truncated") {
		t.Fatalf("status error is %d bytes", len(st.Error))
	}
	if txt := out.Texts(KindError); len(txt) != 1 || len(txt[0]) > MaxErrorText+64 {
		t.Fatalf("error action: %d", len(txt))
	}
}

func TestMatcherSemantics(t *testing.T) {
	out := oneLine(t, Options{}, `
it = nil
createTrigger("^go$", function()
  local r = {}
  local function e(...) local t = {} for i = 1, select("#", ...) do t[i] = tostring((select(i, ...))) end r[#r + 1] = table.concat(t, ",") end
  e(("x(a(b)c)y"):find("%b()"))
  e((("THE (quick) fox"):gsub("%f[%a]%a+", "W")))
  e(("hello"):find("^h"), ("hello"):find("^e"), ("hello"):find("o$"))
  e(("hello"):match("()ll()"))
  e(("hello world from lua"):gsub("o", "0", 2))
  e(("abc"):gsub("%w", { a = false, b = "B" }))
  e(("abc"):gsub("%w", function(c) if c == "b" then return false end return c:upper() end))
  e(select("#", ("abc"):match("x")), ("abc"):match("x"))
  e(("aaa"):gsub("a*", "-"))
  e(pcall(string.gsub, "abc", "%w", { a = {} }))
  e(("THE (quick) fox"):find("%f[%a]%a+", 4))
  e(("THE (quick) fox"):match("^(%u+)%f[%A]"), ("THE (quick) fox"):match("%f[%a](%a+)%f[%z]$"))
  echo(table.concat(r, " | "))
  it = ("k1=v1, k2=v2"):gmatch("(%w+)=(%w+)")
end)
createTrigger("^next$", function() echo(table.concat({ it() }, "=")) end)`)
	want := "2,8 | W (W) W | 1,nil,5,5 | 3,5 | hell0 w0rld from lua,2 | aBc,3 | AbC,3 | 1,nil | --,2 | false,p:15: invalid replacement value (a table) | 6,10 | THE,fox"
	if got := out.Texts(KindEcho); len(got) != 1 || got[0] != want {
		t.Fatalf("got  %q\nwant %q\nerrors %q", got, want, out.Texts(KindError))
	}
}

func TestGmatchIteratorAcrossCalls(t *testing.T) {
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", `
local it = ("k1=v1, k2=v2"):gmatch("(%w+)=(%w+)")
createTrigger("^next$", function() echo(table.concat({ it() }, "=")) end)`)}))
	var got []string
	for i := 0; i < 3; i++ {
		got = append(got, e.OnLine("next").Texts(KindEcho)...)
	}
	if strings.Join(got, " ") != "k1=v1 k2=v2 " {
		t.Fatalf("got %q", got)
	}
}

func TestDeepMatchesStillWork(t *testing.T) {
	out := oneLine(t, Options{CallBudget: time.Second}, `local s = string.rep("a", 100000)
createTrigger("go", function() echo(#s:match("^(.*)$")) end)`)
	if e := out.Texts(KindEcho); len(e) != 1 || e[0] != "100000" {
		t.Fatalf("got %q errors %q", e, out.Texts(KindError))
	}
}

func TestOrdinaryLargeStateIsKept(t *testing.T) {
	old := retainCheckEvery
	retainCheckEvery = 0
	defer func() { retainCheckEvery = old }()
	e := New(Options{CallBudget: 5 * time.Second, LoadBudget: 10 * time.Second})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("big", `
local names = {}
for i = 1, 70000 do names["mob" .. i] = "a test creature number " .. i end
createTrigger("go", function() names.x = 1 end)`)}))
	e.OnLine("go")
	if st := e.Status()[0]; st.State != StateLoaded {
		t.Fatalf("a 70k-entry map was stopped: %+v", st)
	}
}

// A hung script that wakes up later keeps calling the API from its own
// goroutine while the engine goes on: nothing it does may reach the engine
// (run with -race).
func TestAbandonedScriptWakingUpIsHarmless(t *testing.T) {
	release := make(chan struct{})
	e := New(Options{CallBudget: 20 * time.Millisecond, HardGrace: 100 * time.Millisecond,
		testGlobals: map[string]lua.LGFunction{"stall": func(L *lua.LState) int { <-release; return 0 }}})
	defer e.Close()
	mustLoad(t, e.Load([]Source{
		live("stuck", `createTrigger("go", function()
  stall()
  for i = 1, 200 do pcall(send, "x") pcall(setVar, "a", "b") pcall(after, 1, function() end) pcall(echo, "y") end
end)`),
		live("ok", `createTrigger("go", function() setVar("hp", "1") send("fine") end)`),
	}))
	e.OnLine("go")
	close(release)
	for i := 0; i < 200; i++ {
		o := e.OnLine("go")
		for _, c := range o.Texts(KindCommand) {
			if c != "fine" {
				t.Fatalf("the abandoned script reached the engine: %q", c)
			}
		}
		e.Status()
	}
}

func wantOneOf(t *testing.T, out Output, subs ...string) {
	t.Helper()
	for _, a := range out.Actions {
		for _, sub := range subs {
			if (a.Kind == KindError || a.Kind == KindStopped) && strings.Contains(a.Text, sub) {
				return
			}
		}
	}
	t.Fatalf("no error containing any of %q in %+v", subs, out.Actions)
}
