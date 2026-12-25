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
	wantError(t, out, "memory limit")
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
createTrigger("go", function() for i = 1, 60000 do keep[#keep + 1] = i end end)`)}))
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
		live("stuck", `createTrigger("go", function() stall() ; send("after stall") end)`),
		live("ok", `createTrigger("go", function() send("fine") end) createAlias("hi", function() send("hello") end)`),
	}))
	var o Output
	within(t, time.Second, "the line with a hung handler", func() { o = e.OnLine("go") })
	wantError(t, o, "hung")
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "fine" {
		t.Fatalf("other script: %+v", o.Actions)
	}
	within(t, 100*time.Millisecond, "the next line", func() { o = e.OnLine("go") })
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "fine" {
		t.Fatalf("next line: %+v", o.Actions)
	}
	within(t, 100*time.Millisecond, "an alias", func() { o, _ = e.RunAlias("hi", nil, "hi") })
	within(t, 100*time.Millisecond, "Status", func() { e.Status() })
	within(t, 100*time.Millisecond, "Close", e.Close)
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
