package luascript

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// busy(ms) spins on the real clock (now() is the engine clock).
const busyFn = `local function busy(ms) local t0 = now() while now() - t0 < ms / 1000 do end end
`

func timed(f func()) time.Duration {
	start := time.Now()
	f()
	return time.Since(start)
}

// Forty 40 ms triggers each pass the per-call limit; the script's share of
// the line bounds them, and a script that is always over is stopped.
func TestManyTriggersShareTheLineBudget(t *testing.T) {
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", busyFn+`for i = 1, 40 do createTrigger("go", function() busy(40) end) end`)}))
	for i := 0; i < 3; i++ {
		var out Output
		if d := timed(func() { out = e.OnLine("go") }); d > 300*time.Millisecond {
			t.Fatalf("line %d took %v", i, d)
		}
		wantError(t, out, "busy")
	}
	if st := e.Status()[0]; st.State != StateStopped {
		t.Fatalf("always over its share, still %s", st.State)
	}
}

// An occasional slow line is not "in a row".
func TestOccasionalSlowLinesDoNotStop(t *testing.T) {
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", busyFn+`
for i = 1, 4 do createTrigger("^slow$", function() busy(40) end) end
createTrigger("^fast$", function() end)`)}))
	for i := 0; i < 6; i++ {
		e.OnLine("slow")
		e.OnLine("fast")
	}
	if st := e.Status()[0]; st.State != StateLoaded {
		t.Fatalf("stopped: %+v", st)
	}
}

// Several scripts each within their share still cannot add up past the
// line's shared budget.
func TestScriptsTogetherAreBoundedPerLine(t *testing.T) {
	var srcs []Source
	for i := 0; i < 6; i++ {
		srcs = append(srcs, live("s"+itoa(i), busyFn+`createTrigger("go", function() busy(40) end) createTrigger("go", function() busy(40) end)`))
	}
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load(srcs))
	var out Output
	if d := timed(func() { out = e.OnLine("go") }); d > 300*time.Millisecond {
		t.Fatalf("line took %v", d)
	}
	wantError(t, out, "the remaining handlers did not run")
}

// The alias calls of one typed input (an alias sending another comes back
// through the VM) share one budget.
func TestAliasCallsShareTheInputBudget(t *testing.T) {
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", busyFn+`createAlias("slow", function() busy(40) end)`)}))
	d := timed(func() {
		for i := 0; i < 10; i++ {
			e.RunAlias("slow", nil, "slow")
		}
	})
	if d > 300*time.Millisecond {
		t.Fatalf("10 alias calls in one input took %v", d)
	}
}

// Panels: a render pass is bounded too; skipped panels keep their last frame
// and render later.
func TestRenderPassIsBounded(t *testing.T) {
	e := New(Options{FrameInterval: time.Millisecond})
	defer e.Close()
	e.Load([]Source{live("p", busyFn+`
n = 0
for i = 1, 40 do panel("p" .. i, function() busy(40) return text(n) end) end
createTrigger("go", function() n = n + 1 end)`)})
	time.Sleep(5 * time.Millisecond)
	if d := timed(func() { e.OnLine("go") }); d > 300*time.Millisecond {
		t.Fatalf("line + render took %v", d)
	}
}

// Timers due together: one tick is bounded, the rest wait for the next tick
// and still fire.
func TestTimerTicksAreBoundedAndDeferNotDrop(t *testing.T) {
	var fired atomic.Int64
	e := New(Options{RealTimers: true, OnAsync: func(o Output) { fired.Add(int64(len(o.Texts(KindEcho)))) }})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", busyFn+`
for i = 1, 5 do after(0.05, function() busy(40) echo("t") end) end
createTrigger("^ping$", function() end)`)}))
	time.Sleep(60 * time.Millisecond)
	if d := timed(func() { e.OnLine("ping") }); d > 300*time.Millisecond {
		t.Fatalf("a line during the timer burst waited %v", d)
	}
	deadline := time.Now().Add(2 * time.Second)
	for fired.Load() < 5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if fired.Load() != 5 {
		t.Fatalf("%d of 5 timers fired", fired.Load())
	}
	// 256 timers of 40 ms: lines keep getting the engine
	e2 := New(Options{RealTimers: true})
	defer e2.Close()
	mustLoad(t, e2.Load([]Source{live("p", busyFn+`
for i = 1, 256 do after(0.05, function() busy(40) end) end
createTrigger("^ping$", function() end)`)}))
	time.Sleep(60 * time.Millisecond)
	for i := 0; i < 5; i++ {
		if d := timed(func() { e2.OnLine("ping") }); d > 300*time.Millisecond {
			t.Fatalf("a line during 256 timers waited %v", d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHandlerCountsAreCapped(t *testing.T) {
	for code, want := range map[string]string{
		`for i = 1, 300 do createTrigger("x", function() end) end`:    "at most 256 triggers",
		`for i = 1, 300 do createAlias("a" .. i, function() end) end`: "at most 256 aliases",
		`for i = 1, 300 do watch(function() end, function() end) end`: "at most 256 watchers",
		`for i = 1, 100 do panel("p" .. i, function() end) end`:       "at most 64 panels",
	} {
		e := New(Options{})
		wantError(t, e.Load([]Source{live("p", code)}), want)
		e.Close()
	}
	// panel() with a name it already has replaces that panel
	e := New(Options{})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", `
local hp = 0
createTrigger("go", function() hp = hp + 1 panel("hp", function() return text(hp) end) end)`)}))
	for i := 0; i < 500; i++ {
		e.OnLine("go")
	}
	if st := e.Status()[0]; len(st.Panels) != 1 {
		t.Fatalf("panels: %v", st.Panels)
	}
}

func TestPanelSizesAreCapped(t *testing.T) {
	var srcs []Source
	for s := 0; s < 6; s++ {
		srcs = append(srcs, live("s"+itoa(s), `
local chunk = string.rep("x", 9000)
for p = 1, 3 do
  panel("p" .. p, function()
    local items = {}
    for i = 1, 9 do items[i] = text(chunk) end
    return lines(items)
  end)
end`))
	}
	e := New(Options{CallBudget: 200 * time.Millisecond})
	defer e.Close()
	out := e.Load(srcs)
	if f := e.Frame(); len(f) > MaxFrameBytes+1024 {
		t.Fatalf("frame is %d bytes", len(f))
	}
	wantError(t, out, "the frame would be larger than")
	// one script over its own share: the panel is replaced by a notice
	e2 := New(Options{CallBudget: 200 * time.Millisecond})
	defer e2.Close()
	out = e2.Load([]Source{live("big", `
local chunk = string.rep("y", 100000)
for p = 1, 4 do panel("p" .. p, function() return lines{ text(chunk) } end) end`)})
	wantError(t, out, "panels are larger than 256 KB")
	if f := string(e2.Frame()); !strings.Contains(f, "too large to show") || len(f) > MaxScriptPanelBytes+1024 {
		t.Fatalf("frame %d bytes", len(f))
	}
}

func TestConcatIsCapped(t *testing.T) {
	out := oneLine(t, Options{}, `createTrigger("go", function()
  local s = string.rep("x", 1000000)
  local x = s..s..s..s..s..s..s..s..s..s..s..s..s..s..s..s..s
end)`)
	wantError(t, out, "string length overflow")
	out = oneLine(t, Options{}, `createTrigger("go", function() local s = ("ab"):rep(10) .. 1 .. "c" echo(s) end)`)
	if e := out.Texts(KindEcho); len(e) != 1 || e[0] != "abababababababababab1c" {
		t.Fatalf("got %q %q", e, out.Texts(KindError))
	}
}

func TestFormatSizeIsCheckedFirst(t *testing.T) {
	for _, code := range []string{
		`local s = string.rep("x", 1000000) local t = {} for i = 1, 400 do t[i] = s end string.format(string.rep("%s", 400), unpack(t))`,
		`local s = string.rep("x", 600000) string.format("%[1]s%[1]s%[1]s", s)`,
		`string.format("%[1]999999d", 1)`,
	} {
		var out Output
		d := timed(func() { out = oneLine(t, Options{}, `createTrigger("go", function() `+code+` end)`) })
		wantOneOf(t, out, "string.format: result longer than", "width or precision too long")
		if d > time.Second {
			t.Fatalf("%v", d)
		}
	}
	out := oneLine(t, Options{}, `createTrigger("go", function() echo(string.format("%s-%5.1f-%d%%-%[1]s", "a", 2.25, 7)) end)`)
	if e := out.Texts(KindEcho); len(e) != 1 || !strings.HasPrefix(e[0], "a-  2.2-7%-a") && !strings.HasPrefix(e[0], "a-  2.3-7%-a") {
		t.Fatalf("got %q %q", e, out.Texts(KindError))
	}
	wantError(t, oneLine(t, Options{}, `createTrigger("go", function() os.date(string.rep("%c", 1000)) end)`), "os.date")
}

func TestSortChecksTheTimeLimit(t *testing.T) {
	e := New(Options{LoadBudget: 10 * time.Second})
	defer e.Close()
	mustLoad(t, e.Load([]Source{live("p", `
big = {}
for i = 1, 900000 do big[i] = (i * 7919) % 1000003 end
createTrigger("go", function() table.sort(big) end)`)}))
	var out Output
	if d := timed(func() { out = e.OnLine("go") }); d > 500*time.Millisecond {
		t.Fatalf("sort took %v", d)
	}
	wantError(t, out, "time limit")
	out = oneLine(t, Options{}, `createTrigger("go", function()
  local t = { 5, 3, 9, 1 } table.sort(t) echo(table.concat(t, ","))
  local s = { "b", "c", "a" } table.sort(s) echo(table.concat(s, ","))
  local d = { 1, 2, 3 } table.sort(d, function(a, b) return a > b end) echo(table.concat(d, ","))
  echo(tostring(pcall(table.sort, { 1, "x", 2 })))
end)`)
	if got := strings.Join(out.Texts(KindEcho), " "); got != "1,3,5,9 a,b,c 3,2,1 false" {
		t.Fatalf("got %q %q", got, out.Texts(KindError))
	}
}

func TestGmatchCaretIsLiteral(t *testing.T) {
	out := oneLine(t, Options{}, `createTrigger("go", function()
  local n = 0 for _ in ("aaa"):gmatch("^a") do n = n + 1 end
  local m = 0 for _ in ("^a^a"):gmatch("^a") do m = m + 1 end
  echo(n .. " " .. m)
end)`)
	if e := out.Texts(KindEcho); len(e) != 1 || e[0] != "0 2" {
		t.Fatalf("got %q %q", e, out.Texts(KindError))
	}
}
