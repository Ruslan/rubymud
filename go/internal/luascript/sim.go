package luascript

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SimInput is one input of a test run: a MUD line, or (Input) a line the
// player types, which runs a script alias.
type SimInput struct {
	Text  string
	At    time.Time
	Input bool
}

// SimOptions tune Simulate.
type SimOptions struct {
	// Vars seeds getVar(); setVar() writes into the run's own copy.
	Vars map[string]string
	// RunUntil keeps firing timers after the last input up to this time
	// (zero: stop at the last input's time).
	RunUntil time.Time
	// StopAfterErrors ends the run once the script reported this many errors
	// (0: never).
	StopAfterErrors int
	// MaxTrace caps the trace entries kept (default 500).
	MaxTrace int
	// CallBudget overrides the per-call time limit (tests).
	CallBudget time.Duration
	// Deadline (wall clock) and Ctx end the run early; the result says how
	// far it got.
	Deadline time.Time
	Ctx      context.Context
}

// TraceEntry is one input (or timer, or the load) that produced something.
type TraceEntry struct {
	Index    int       `json:"index"` // input index; -1 for load and timers
	At       time.Time `json:"at"`
	Cause    string    `json:"cause"`
	Line     string    `json:"line,omitempty"`
	Commands []string  `json:"commands,omitempty"`
	Echoes   []string  `json:"echoes,omitempty"`
	Gagged   bool      `json:"gagged,omitempty"`
	Vars     []string  `json:"vars,omitempty"`
	Errors   []string  `json:"errors,omitempty"`
	Notes    []string  `json:"notes,omitempty"` // load, stopped, unknown alias
}

// SimTotals sum a run.
type SimTotals struct {
	Commands    int `json:"commands"`
	Echoes      int `json:"echoes"`
	Gags        int `json:"gags"`
	Vars        int `json:"vars"`
	Errors      int `json:"errors"`
	TimersFired int `json:"timers_fired"`
}

// SimResult is the outcome of Simulate.
type SimResult struct {
	Processed      int               `json:"processed"`
	Start          time.Time         `json:"start"`
	End            time.Time         `json:"end"`
	Trace          []TraceEntry      `json:"trace"`
	TraceTruncated int               `json:"trace_truncated,omitempty"`
	Totals         SimTotals         `json:"totals"`
	Frame          json.RawMessage   `json:"frame,omitempty"`
	Status         ScriptStatus      `json:"status"`
	StoppedEarly   string            `json:"stopped_early,omitempty"`
	Vars           map[string]string `json:"vars,omitempty"`
	Duration       time.Duration     `json:"duration"`
}

// Simulate runs one script in a fresh engine with no MUD and no session: its
// send() is captured, time is a ManualClock set from the inputs' timestamps,
// and due after() timers fire between inputs in time order. The script's mode
// is ignored (it always runs as live, nothing leaves the run).
func Simulate(src Source, inputs []SimInput, opts SimOptions) SimResult {
	started := time.Now()
	if opts.MaxTrace <= 0 {
		opts.MaxTrace = 500
	}
	vars := map[string]string{}
	for k, v := range opts.Vars {
		vars[k] = v
	}
	var start time.Time
	if len(inputs) > 0 {
		start = inputs[0].At
	} else if !opts.RunUntil.IsZero() {
		start = opts.RunUntil
	} else {
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	clock := NewManualClock(start)
	var frame []byte
	interrupted := func() string {
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			return "the request was cancelled"
		}
		if !opts.Deadline.IsZero() && time.Now().After(opts.Deadline) {
			return "the run's time limit was reached"
		}
		return ""
	}
	e := New(Options{
		Clock:      clock,
		CallBudget: opts.CallBudget,
		Interrupt:  func() bool { return interrupted() != "" },
		OnFrame:    func(f []byte) { frame = append(frame[:0], f...) },
		GetVar:     func(name string) (string, bool) { v, ok := vars[name]; return v, ok },
	})
	defer e.Close()
	src.Mode = ModeLive

	res := SimResult{Start: start, Vars: vars}
	errorsSeen := 0
	addTrace := func(t TraceEntry) {
		if len(res.Trace) >= opts.MaxTrace {
			res.TraceTruncated++
			return
		}
		res.Trace = append(res.Trace, t)
	}
	// absorb turns one engine output into trace entries: actions grouped by
	// (cause, time); the line's own actions go to the input's entry.
	absorb := func(out Output, index int, line string, at time.Time, lineCause string) {
		for _, v := range out.Vars {
			vars[v.Name] = v.Value
		}
		var cur *TraceEntry
		curKey := ""
		flush := func() {
			if cur != nil {
				addTrace(*cur)
				cur = nil
			}
		}
		for _, a := range out.Actions {
			isLine := lineCause != "" && strings.HasPrefix(a.Cause, lineCause)
			key := "input"
			if !isLine {
				key = a.Cause + "@" + a.At.Format(time.RFC3339Nano)
			}
			if cur == nil || key != curKey {
				flush()
				curKey = key
				cur = &TraceEntry{Index: -1, At: a.At, Cause: a.Cause}
				if isLine {
					cur.Index, cur.Line, cur.At, cur.Cause = index, line, at, lineCause
				}
			}
			switch a.Kind {
			case KindCommand, KindDryCommand:
				cur.Commands = append(cur.Commands, a.Text)
				res.Totals.Commands++
			case KindEcho:
				cur.Echoes = append(cur.Echoes, a.Text)
				res.Totals.Echoes++
			case KindGag:
				cur.Gagged = true
				res.Totals.Gags++
			case KindVar:
				cur.Vars = append(cur.Vars, a.Text)
				res.Totals.Vars++
			case KindError:
				cur.Errors = append(cur.Errors, a.Text)
				res.Totals.Errors++
				errorsSeen++
			case KindLoad, KindStopped:
				cur.Notes = append(cur.Notes, string(a.Kind)+": "+a.Text)
			}
		}
		flush()
	}

	absorb(e.Load([]Source{src}), -1, "", start, "")
	stop := func() bool {
		if why := interrupted(); why != "" {
			res.StoppedEarly = fmt.Sprintf("%s after %d of %d inputs (virtual time +%.3fs)", why, res.Processed, len(inputs), clock.Now().Sub(start).Seconds())
			return true
		}
		if opts.StopAfterErrors > 0 && errorsSeen >= opts.StopAfterErrors {
			res.StoppedEarly = "stop_after_errors reached"
			return true
		}
		if st := e.Status(); len(st) == 1 && st[0].State != StateLoaded {
			res.StoppedEarly = "script " + st[0].State
			return true
		}
		return false
	}
	end := start
	if !stop() {
		for i, in := range inputs {
			at := in.At
			if at.Before(end) {
				at = end // inputs never move time backwards
			}
			absorb(e.AdvanceTo(at), -1, "", at, "")
			end = at
			if stop() {
				break
			}
			res.Processed++
			if in.Input {
				name, args := splitInput(in.Text)
				out, ok := e.RunAlias(name, args, in.Text)
				if !ok {
					addTrace(TraceEntry{Index: i, At: at, Cause: "input", Line: in.Text, Notes: []string{"no script alias " + name + " (in a session it would go to the VM/MUD)"}})
				}
				absorb(out, i, in.Text, at, "alias")
			} else {
				absorb(e.OnLine(in.Text), i, in.Text, at, "line")
			}
			if stop() {
				break
			}
		}
		if res.StoppedEarly == "" && opts.RunUntil.After(end) {
			absorb(e.AdvanceTo(opts.RunUntil), -1, "", opts.RunUntil, "")
			end = opts.RunUntil
			stop()
		}
	}
	absorb(e.FlushRender(), -1, "", end, "")
	res.End = end
	if st := e.Status(); len(st) == 1 {
		res.Status = st[0]
		res.Totals.TimersFired = st[0].TimersFired
	}
	if frame != nil {
		res.Frame = json.RawMessage(frame)
	}
	res.Duration = time.Since(started)
	return res
}

// splitInput splits a typed line into the alias name and its words.
func splitInput(line string) (string, []string) {
	f := strings.Fields(line)
	if len(f) == 0 {
		return "", nil
	}
	return f[0], f[1:]
}
