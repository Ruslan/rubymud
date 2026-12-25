package luascript

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

type harness struct {
	e      *Engine
	clock  *ManualClock
	frames []string
	vars   map[string]string
}

func newHarness(t *testing.T, opts Options, srcs ...Source) (*harness, Output) {
	t.Helper()
	h := &harness{clock: NewManualClock(t0), vars: map[string]string{}}
	opts.Clock = h.clock
	opts.OnFrame = func(f []byte) { h.frames = append(h.frames, string(f)) }
	opts.GetVar = func(n string) (string, bool) { v, ok := h.vars[n]; return v, ok }
	h.e = New(opts)
	t.Cleanup(h.e.Close)
	return h, h.e.Load(srcs)
}

func live(name, code string) Source { return Source{Name: name, Code: code, Mode: ModeLive} }

func mustLoad(t *testing.T, out Output) {
	t.Helper()
	if errs := out.Texts(KindError); len(errs) > 0 {
		t.Fatalf("load errors: %v", errs)
	}
}

func TestTriggerSendsAndCaptures(t *testing.T) {
	h, out := newHarness(t, Options{}, live("a", `
createTrigger("^%1 hits %2.", function(v) send("assist " .. v:getParameter(2)) ; echo(v[1]) end)
createTrigger("/^HP (\\d+)$/", function(v) if tonumber(v[1]) < 50 then send("flee") end end)
`))
	mustLoad(t, out)
	o := h.e.OnLine("Grumbo hits Tilda.")
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "assist Tilda" || o.Texts(KindEcho)[0] != "Grumbo" {
		t.Fatalf("got %+v", o)
	}
	if c := h.e.OnLine("HP 30").Texts(KindCommand); len(c) != 1 || c[0] != "flee" {
		t.Fatalf("got %v", c)
	}
	if o := h.e.OnLine("HP 90"); !o.Empty() {
		t.Fatalf("got %+v", o)
	}
}

func TestAttributionScriptAndCause(t *testing.T) {
	h, out := newHarness(t, Options{},
		live("first", `createTrigger("ping", function() send("pong") end)`),
		live("second", `createTrigger("ping", function() echo("seen") end)`))
	mustLoad(t, out)
	if len(out.Texts(KindLoad)) != 2 || out.Actions[0].Script != "first" || out.Actions[0].Cause != "load" {
		t.Fatalf("load actions: %+v", out.Actions)
	}
	o := h.e.OnLine("ping")
	if len(o.Actions) != 2 {
		t.Fatalf("actions: %+v", o.Actions)
	}
	if a := o.Actions[0]; a.Script != "first" || a.Kind != KindCommand || a.Cause != "line" || !a.At.Equal(t0) {
		t.Fatalf("first action: %+v", a)
	}
	if a := o.Actions[1]; a.Script != "second" || a.Kind != KindEcho {
		t.Fatalf("second action: %+v", a)
	}
}

func TestWatchAndPanelFrames(t *testing.T) {
	h, out := newHarness(t, Options{}, live("a", `
local s = state{ hp = 100 }
createTrigger("^HP %1$", function(v) s.hp = tonumber(v[1]) end)
watch(function() return s.hp < 30 end, function(low) if low then send("quaff") end end)
panel("me", function() return grid{ columns = {"", "HP"}, rows = { { "me", bar(s.hp, 100) } } } end)
`))
	mustLoad(t, out)
	if len(h.frames) != 1 {
		t.Fatalf("initial frame missing: %v", h.frames)
	}
	h.clock.Set(t0.Add(time.Second))
	o := h.e.OnLine("HP 20")
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "quaff" {
		t.Fatalf("watch: %+v", o)
	}
	last := h.frames[len(h.frames)-1]
	if !strings.Contains(last, `"v":20`) || !strings.Contains(last, `"level":"bad"`) || !strings.Contains(last, `"block":"grid"`) || !strings.Contains(last, `"script":"a"`) {
		t.Fatalf("frame: %s", last)
	}
	if o := h.e.OnLine("HP 25"); len(o.Texts(KindCommand)) != 0 {
		t.Fatalf("watch must fire on change only: %+v", o)
	}
}

func TestFrameThrottleUsesClock(t *testing.T) {
	h, out := newHarness(t, Options{}, live("a", `
local s = state{ n = 0 }
createTrigger("tick", function() s.n = s.n + 1 end)
panel("n", function() return lines{ tostring(s.n) } end)
`))
	mustLoad(t, out)
	h.e.OnLine("tick") // same instant as the load render: throttled
	if len(h.frames) != 1 {
		t.Fatalf("render not throttled: %v", h.frames)
	}
	h.e.AdvanceTo(t0.Add(150 * time.Millisecond)) // pending render is due
	if len(h.frames) != 2 || !strings.Contains(h.frames[1], `"1"`) {
		t.Fatalf("pending render: %v", h.frames)
	}
}

func TestCombinedFrameKeepsScriptOrder(t *testing.T) {
	h, out := newHarness(t, Options{},
		live("b", `panel("B", function() return lines{"b"} end)`),
		live("a", `panel("A", function() return lines{"a"} end)`))
	mustLoad(t, out)
	f := h.frames[len(h.frames)-1]
	if strings.Index(f, `"name":"B"`) > strings.Index(f, `"name":"A"`) {
		t.Fatalf("order: %s", f)
	}
}

func TestEmptyFrameWithoutPanels(t *testing.T) {
	h, _ := newHarness(t, Options{}, live("a", `createTrigger("x", function() end)`))
	if len(h.frames) != 1 || h.frames[0] != `{"panels":[]}` {
		t.Fatalf("frames: %v", h.frames)
	}
}

func TestLoadErrorIsReportedNotFatal(t *testing.T) {
	h, out := newHarness(t, Options{},
		live("bad", "this is not lua"),
		live("boom", "local x = nil; x.y = 1"),
		live("good", `createTrigger("x", function() send("y") end)`))
	errs := out.Texts(KindError)
	if len(errs) != 2 || !strings.Contains(errs[0], "bad") || !strings.Contains(errs[1], "boom:1") {
		t.Fatalf("errors: %v", errs)
	}
	if o := h.e.OnLine("x"); len(o.Texts(KindCommand)) != 1 {
		t.Fatalf("good should still run: %+v", o)
	}
	st := h.e.Status()
	if st[0].State != StateError || st[1].State != StateError || st[2].State != StateLoaded {
		t.Fatalf("status: %+v", st)
	}
}

func TestCompileReportsLine(t *testing.T) {
	err := Compile("demo", "local a = 1\nlocal b = = 2\n")
	if err == nil || !strings.Contains(err.Error(), "demo") || !strings.Contains(err.Error(), "line:2") {
		t.Fatalf("err = %v", err)
	}
	if err := Compile("ok", "send('x')"); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxHasNoDangerousLibraries(t *testing.T) {
	h, out := newHarness(t, Options{}, live("probe", `
local absent = { "io", "debug", "require", "module", "package", "dofile", "loadfile", "load",
  "loadstring", "getfenv", "setfenv", "collectgarbage", "coroutine", "newproxy", "_printregs" }
for _, name in ipairs(absent) do
  if _G[name] ~= nil then echo("present: " .. name) end
end
for _, name in ipairs({ "execute", "remove", "rename", "exit", "getenv", "tmpname", "setlocale" }) do
  if os[name] ~= nil then echo("present: os." .. name) end
end
for _, f in ipairs({ os.time, os.clock, os.date, string.format, table.insert, math.floor, pcall, pairs }) do
  if type(f) ~= "function" then echo("missing a safe function") end
end
echo("done")
`))
	mustLoad(t, out)
	if e := out.Texts(KindEcho); len(e) != 1 || e[0] != "done" {
		t.Fatalf("sandbox: %v", e)
	}
	_ = h
}

func TestTimeLimitAbortsAndStopsAfterRepeats(t *testing.T) {
	h, out := newHarness(t, Options{CallBudget: 20 * time.Millisecond},
		live("loop", `createTrigger("spin", function() while true do end end)`),
		live("other", `createTrigger("spin", function() send("still here") end)`))
	mustLoad(t, out)
	for i := 1; i <= 3; i++ {
		started := time.Now()
		o := h.e.OnLine("spin")
		if time.Since(started) > 2*time.Second {
			t.Fatal("the loop was not aborted")
		}
		if errs := o.Texts(KindError); len(errs) != 1 || !strings.Contains(errs[0], "time limit") {
			t.Fatalf("pass %d errors: %+v", i, o.Actions)
		}
		if c := o.Texts(KindCommand); len(c) != 1 {
			t.Fatalf("other script must keep running: %+v", o.Actions)
		}
		if i == 3 && len(o.Texts(KindStopped)) != 1 {
			t.Fatalf("not stopped after 3: %+v", o.Actions)
		}
	}
	st := h.e.Status()
	if st[0].State != StateStopped || st[0].Timeouts != 3 || st[1].State != StateLoaded {
		t.Fatalf("status: %+v", st)
	}
	if o := h.e.OnLine("spin"); len(o.Texts(KindError)) != 0 {
		t.Fatalf("stopped script ran: %+v", o)
	}
}

func TestLoadTimeLimit(t *testing.T) {
	h, out := newHarness(t, Options{LoadBudget: 30 * time.Millisecond}, live("hang", `while true do end`))
	if errs := out.Texts(KindError); len(errs) != 1 || !strings.Contains(errs[0], "time limit") {
		t.Fatalf("errors: %v", out.Actions)
	}
	if st := h.e.Status(); st[0].State != StateError {
		t.Fatalf("status: %+v", st)
	}
}

func TestDeepRecursionIsAnError(t *testing.T) {
	_, out := newHarness(t, Options{}, live("rec", `local function f() return f() + 1 end f()`))
	if len(out.Texts(KindError)) != 1 {
		t.Fatalf("errors: %+v", out.Actions)
	}
}

func TestCommandRateLimit(t *testing.T) {
	h, out := newHarness(t, Options{}, live("spam", `createTrigger("go", function() for i = 1, 25 do send("c" .. i) end end)`))
	mustLoad(t, out)
	o := h.e.OnLine("go")
	if c, e := o.Texts(KindCommand), o.Texts(KindError); len(c) != 20 || len(e) != 5 || !strings.Contains(e[0], "rate limit") {
		t.Fatalf("commands %d errors %d", len(c), len(e))
	}
	h.clock.Set(t0.Add(time.Second)) // 10 tokens back
	if c := h.e.OnLine("go").Texts(KindCommand); len(c) != 10 {
		t.Fatalf("after 1s: %d", len(c))
	}
}

func TestGag(t *testing.T) {
	h, out := newHarness(t, Options{},
		live("g", `createTrigger("^Status:", function() gag() end)`),
		Source{Name: "d", Mode: ModeDry, Code: `createTrigger("^Noise", function() gag() end)`})
	mustLoad(t, out)
	if o := h.e.OnLine("Status: fine"); !o.Gag || len(o.Texts(KindGag)) != 1 || o.Actions[0].Script != "g" {
		t.Fatalf("live gag: %+v", o)
	}
	if o := h.e.OnLine("Noise here"); o.Gag || len(o.Texts(KindGag)) != 1 {
		t.Fatalf("dry gag must only be recorded: %+v", o)
	}
	if o := h.e.OnLine("other"); o.Gag {
		t.Fatal("unrelated line gagged")
	}
	_, out = newHarness(t, Options{}, live("x", `gag()`))
	if errs := out.Texts(KindError); len(errs) != 1 || !strings.Contains(errs[0], "trigger handler") {
		t.Fatalf("gag at load: %+v", out)
	}
}

func TestModes(t *testing.T) {
	h, out := newHarness(t, Options{},
		Source{Name: "off", Mode: ModeOff, Code: `createTrigger("x", function() send("off!") end)`},
		Source{Name: "dry", Mode: ModeDry, Code: `createTrigger("x", function() send("kick") ; setVar("t", "goblin") end)`})
	mustLoad(t, out)
	o := h.e.OnLine("x")
	if len(o.Texts(KindCommand)) != 0 || len(o.Vars) != 0 {
		t.Fatalf("dry acted: %+v", o)
	}
	if d := o.Texts(KindDryCommand); len(d) != 2 || d[0] != "kick" || d[1] != "setVar(t, goblin)" {
		t.Fatalf("dry: %v", d)
	}
	st := h.e.Status()
	if st[0].State != StateOff || st[1].State != StateLoaded || st[1].DryCommands != 2 {
		t.Fatalf("status: %+v", st)
	}
}

func TestClockDrivesOSTime(t *testing.T) {
	h, out := newHarness(t, Options{}, live("c", `
createTrigger("when", function()
  echo(os.time() .. " " .. string.format("%.3f", now()) .. " " .. os.date("!%H:%M:%S") .. " " .. string.format("%.1f", os.clock()))
end)`))
	mustLoad(t, out)
	h.clock.Set(t0.Add(90*time.Second + 250*time.Millisecond))
	got := h.e.OnLine("when").Texts(KindEcho)
	want := "1772366490 1772366490.250 12:01:30 90.2"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %v want %q", got, want)
	}
}

func TestTimersFireInOrderOnVirtualClock(t *testing.T) {
	h, out := newHarness(t, Options{}, live("t", `
createTrigger("start", function()
  after(3.9, function() send("kick " .. string.format("%.1f", os.clock())) end, "kick")
  after(1.5, function() send("first") end)
  local id = after(2, function() send("cancelled") end)
  cancel(id)
end)
createTrigger("again", function()
  after(1, function() send("kick replaced") end, "kick")
end)`))
	mustLoad(t, out)
	h.e.OnLine("start")
	o := h.e.AdvanceTo(t0.Add(2 * time.Second))
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "first" || o.Actions[0].Cause != "timer 1" || !o.Actions[0].At.Equal(t0.Add(1500*time.Millisecond)) {
		t.Fatalf("at 2s: %+v", o.Actions)
	}
	o = h.e.AdvanceTo(t0.Add(5 * time.Second))
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "kick 3.9" || o.Actions[0].Cause != "timer kick" {
		t.Fatalf("at 5s: %+v", o.Actions)
	}
	h.e.OnLine("start")                   // at 5 s: kick due 8.9 s
	h.clock.Set(t0.Add(6 * time.Second))  //
	h.e.OnLine("again")                   // replaces it: due 7 s
	o = h.e.AdvanceTo(t0.Add(10 * time.Second))
	if c := o.Texts(KindCommand); len(c) != 2 || c[0] != "first" || c[1] != "kick replaced" {
		t.Fatalf("replace: %v", c)
	}
}

func TestTimersStopWithScript(t *testing.T) {
	h, out := newHarness(t, Options{CallBudget: 20 * time.Millisecond, MaxTimeouts: 1}, live("t", `
after(1, function() send("late") end)
createTrigger("spin", function() while true do end end)`))
	mustLoad(t, out)
	h.e.OnLine("spin")
	if o := h.e.AdvanceTo(t0.Add(5 * time.Second)); len(o.Texts(KindCommand)) != 0 {
		t.Fatalf("timer of a stopped script fired: %+v", o)
	}
}

func TestRealTimersFireAsync(t *testing.T) {
	got := make(chan Output, 4)
	e := New(Options{RealTimers: true, OnAsync: func(o Output) { got <- o }})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("t", `after(0.05, function() send("tick") end)`)}))
	select {
	case o := <-got:
		if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "tick" {
			t.Fatalf("async: %+v", o)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timer did not fire")
	}
}

func TestAliasesAndVariables(t *testing.T) {
	h, out := newHarness(t, Options{},
		live("a", `
createAlias("mk", function(a)
  setVar("target", a[1])
  send("kick " .. getVar("target") .. " (" .. a.all .. ")")
end)
createAlias("who", function() echo(getVar("target") or "none") end)`),
		live("b", `createAlias("mk", function() send("shadowed") end)`))
	mustLoad(t, out)
	o, ok := h.e.RunAlias("mk", []string{"goblin", "now"}, "mk goblin now")
	if !ok {
		t.Fatal("alias not handled")
	}
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "kick goblin (goblin now)" {
		t.Fatalf("commands: %v", c)
	}
	if len(o.Vars) != 1 || o.Vars[0].Name != "target" || o.Vars[0].Value != "goblin" || o.Actions[0].Cause != "alias mk" {
		t.Fatalf("vars: %+v", o)
	}
	h.vars["target"] = "troll"
	if e, _ := h.e.RunAlias("who", nil, "who"); e.Texts(KindEcho)[0] != "troll" {
		t.Fatalf("getVar from host: %v", e.Texts(KindEcho))
	}
	if _, ok := h.e.RunAlias("nope", nil, "nope"); ok {
		t.Fatal("unknown alias handled")
	}
	if names := h.e.AliasNames(); len(names) != 3 {
		t.Fatalf("names: %v", names)
	}
}
