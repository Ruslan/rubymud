package luascript

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSimulateVirtualTimeAndTimers(t *testing.T) {
	src := Source{Name: "kicker", Code: `
local f = state{ on = false, polled = -100 }
createTrigger("^You attack %1$", function(v)
  f.on, f.target = true, v[1]
  send("kick " .. f.target)
  after(3.9, function() if f.on then send("kick " .. f.target) end end, "kick")
end)
createTrigger("^%1 is dead!$", function() f.on = false ; cancel("kick") end)
createTrigger("^Group status", function()
  if now() - f.polled < 3 then gag() end
  f.polled = now()
end)
createAlias("tg", function(a) setVar("target", a[1]) ; echo("target " .. getVar("target")) end)
panel("Fight", function() return lines{ f.on and "fighting" or "idle" } end)
`}
	in := []SimInput{
		{Text: "You attack the clay sentinel", At: t0},
		{Text: "Group status: ok", At: t0.Add(1 * time.Second)},
		{Text: "Group status: ok", At: t0.Add(2 * time.Second)},         // within 3 s of the last poll: gagged
		{Text: "Group status: ok", At: t0.Add(5500 * time.Millisecond)}, // after the kick timer (3.9 s)
		{Text: "tg mossling", At: t0.Add(6 * time.Second), Input: true},
		{Text: "You attack the reed mossling", At: t0.Add(7 * time.Second)},
		{Text: "The reed mossling is dead!", At: t0.Add(8 * time.Second)},
	}
	res := Simulate(src, in, SimOptions{RunUntil: t0.Add(20 * time.Second)})
	if res.Processed != len(in) || res.StoppedEarly != "" {
		t.Fatalf("processed %d stopped %q", res.Processed, res.StoppedEarly)
	}
	var timerAt []float64
	for _, e := range res.Trace {
		if strings.HasPrefix(e.Cause, "timer") {
			timerAt = append(timerAt, e.At.Sub(t0).Seconds())
			if len(e.Commands) != 1 || e.Commands[0] != "kick the clay sentinel" {
				t.Fatalf("timer entry: %+v", e)
			}
		}
	}
	// the second fight's kick timer was cancelled by the death at 8 s
	if len(timerAt) != 1 || timerAt[0] != 3.9 {
		t.Fatalf("timers at %v (trace %+v)", timerAt, res.Trace)
	}
	gagged := 0
	for _, e := range res.Trace {
		if e.Gagged {
			gagged++
			if e.Index != 2 {
				t.Fatalf("wrong line gagged: %+v", e)
			}
		}
	}
	if gagged != 1 {
		t.Fatalf("gags: %d", gagged)
	}
	if res.Vars["target"] != "mossling" || res.Totals.Vars != 1 {
		t.Fatalf("vars: %v", res.Vars)
	}
	if !strings.Contains(string(res.Frame), "idle") {
		t.Fatalf("frame: %s", res.Frame)
	}
	if res.Totals.Commands != 3 || res.Totals.TimersFired != 1 {
		t.Fatalf("totals: %+v", res.Totals)
	}
	if !res.End.Equal(t0.Add(20 * time.Second)) {
		t.Fatalf("end: %v", res.End)
	}
}

func TestSimulateStopsAfterErrors(t *testing.T) {
	src := Source{Name: "bad", Code: `createTrigger("x", function() error("nope") end)`}
	in := []SimInput{{Text: "x", At: t0}, {Text: "x", At: t0}, {Text: "x", At: t0}, {Text: "x", At: t0}}
	res := Simulate(src, in, SimOptions{StopAfterErrors: 2})
	if res.Processed != 2 || res.Totals.Errors != 2 || res.StoppedEarly == "" {
		t.Fatalf("got %+v", res)
	}
	if res.Trace[0].Cause != "load" || !strings.Contains(res.Trace[1].Errors[0], "nope") {
		t.Fatalf("trace: %+v", res.Trace)
	}
}

func TestSimulateLoadError(t *testing.T) {
	res := Simulate(Source{Name: "x", Code: "local a = nil; a.b = 1"}, []SimInput{{Text: "l", At: t0}}, SimOptions{})
	if res.Processed != 0 || res.Status.State != StateError || len(res.Trace) != 1 || len(res.Trace[0].Errors) != 1 {
		t.Fatalf("got %+v", res)
	}
}

func TestSimulateDeadlineAndCancel(t *testing.T) {
	src := Source{Name: "slow", Code: `createTrigger("x", function() local n = 0 for i = 1, 2000000 do n = n + i end end)`}
	in := make([]SimInput, 200)
	for i := range in {
		in[i] = SimInput{Text: "x", At: t0.Add(time.Duration(i) * time.Second)}
	}
	started := time.Now()
	res := Simulate(src, in, SimOptions{Deadline: time.Now().Add(150 * time.Millisecond), CallBudget: time.Second})
	if time.Since(started) > 2*time.Second || res.Processed >= len(in) || !strings.Contains(res.StoppedEarly, "time limit was reached after") {
		t.Fatalf("deadline: processed %d, %q, took %v", res.Processed, res.StoppedEarly, time.Since(started))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = Simulate(src, in, SimOptions{Ctx: ctx})
	if res.Processed != 0 || !strings.Contains(res.StoppedEarly, "cancelled") {
		t.Fatalf("cancel: %+v", res.StoppedEarly)
	}
}

func TestSimulateReportsATimerStorm(t *testing.T) {
	src := Source{Name: "storm", Code: `local function again() after(0, again) end
createTrigger("go", function() after(0, again) end)`}
	res := Simulate(src, []SimInput{{Text: "go", At: t0}, {Text: "later", At: t0.Add(time.Second)}}, SimOptions{})
	found := false
	for _, e := range res.Trace {
		for _, n := range e.Notes {
			if strings.Contains(n, "timer storm") {
				found = true
			}
		}
	}
	if !found || res.Status.State != StateStopped {
		t.Fatalf("storm not reported: %+v", res)
	}
}
