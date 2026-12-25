package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"rubymud/go/internal/luascript"
	"rubymud/go/internal/storage"
)

const (
	mcpLuaTestMaxLines     = 20000
	mcpLuaTestDefaultTrace = 300
	mcpLuaTestDefaultTime  = 20 * time.Second
	mcpLuaTestMaxTime      = 120 * time.Second
	mcpLuaTestMaxVars      = 16 << 10
)

// errLuaTestInput: the recorded input cannot be read; the note says why.
var errLuaTestInput = errors.New("lua test input")

var mcpLuaTestBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

type mcpLuaTestArgs struct {
	SessionID int64             `json:"session_id"`
	ProfileID int64             `json:"profile_id"`
	Name      *string           `json:"name"`
	Source    *string           `json:"source"`
	Lines     []json.RawMessage `json:"lines"`
	Log       *struct {
		SessionID int64  `json:"session_id"`
		From      string `json:"from"`
		To        string `json:"to"`
	} `json:"log"`
	Output *struct {
		SessionID int64 `json:"session_id"`
		FromID    int64 `json:"from_id"`
		ToID      int64 `json:"to_id"`
	} `json:"output"`
	Vars            map[string]string `json:"vars"`
	LineInterval    *float64          `json:"line_interval"`
	RunUntil        json.RawMessage   `json:"run_until"`
	StopAfterErrors int               `json:"stop_after_errors"`
	MaxTrace        int               `json:"max_trace"`
	TimeLimit       float64           `json:"time_limit"`
}

// mcpLuaTest runs a script over invented or recorded lines in an isolated
// engine (luascript.Simulate): nothing reaches a MUD or a session.
func (s *Server) mcpLuaTest(ctx context.Context, raw json.RawMessage) (string, bool, error) {
	var args mcpLuaTestArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", false, err
		}
	}
	src, msg := s.mcpLuaTestSource(args)
	if msg != "" {
		return msg, true, nil
	}
	if err := luascript.Compile(src.Name, src.Code); err != nil {
		return "Syntax error: " + err.Error(), true, nil
	}
	sources := 0
	if args.Lines != nil {
		sources++
	}
	if args.Log != nil {
		sources++
	}
	if args.Output != nil {
		sources++
	}
	if sources != 1 {
		return "Give exactly one input: lines, log or output.", true, nil
	}
	interval := 0.1
	if args.LineInterval != nil && *args.LineInterval >= 0 {
		interval = *args.LineInterval
	}
	var inputs []luascript.SimInput
	var notes []string
	loc := time.UTC
	switch {
	case args.Lines != nil:
		if len(args.Lines) > mcpLuaTestMaxLines {
			return fmt.Sprintf("At most %d lines.", mcpLuaTestMaxLines), true, nil
		}
		var err error
		inputs, err = parseLuaTestLines(args.Lines, interval)
		if err != nil {
			return err.Error(), true, nil
		}
	case args.Log != nil:
		sid, err := s.mcpResolveSessionID(firstNonZero(args.Log.SessionID, args.SessionID))
		if err != nil {
			return err.Error(), true, nil
		}
		loc = s.resolveRequestLocation(sid, "")
		from, err1 := parseLuaTestTime(args.Log.From, loc)
		to, err2 := parseLuaTestTime(args.Log.To, loc)
		if err1 != nil || err2 != nil {
			return "log.from and log.to must be ISO-8601 times (e.g. 2026-03-01T12:00:00Z).", true, nil
		}
		inputs, notes, err = s.mcpLuaTestRecorded(sid, storage.SQLiteTime{Time: from}, storage.SQLiteTime{Time: to}, 0, 0)
		if errors.Is(err, errLuaTestInput) {
			return strings.Join(notes, "; "), true, nil
		} else if err != nil {
			return "", false, err
		}
	case args.Output != nil:
		sid, err := s.mcpResolveSessionID(firstNonZero(args.Output.SessionID, args.SessionID))
		if err != nil {
			return err.Error(), true, nil
		}
		if args.Output.FromID <= 0 || args.Output.ToID < args.Output.FromID {
			return "output needs 1 <= from_id <= to_id.", true, nil
		}
		loc = s.resolveRequestLocation(sid, "")
		inputs, notes, err = s.mcpLuaTestRecorded(sid, storage.SQLiteTime{}, storage.SQLiteTime{}, args.Output.FromID, args.Output.ToID)
		if errors.Is(err, errLuaTestInput) {
			return strings.Join(notes, "; "), true, nil
		} else if err != nil {
			return "", false, err
		}
	}
	limit := mcpLuaTestDefaultTime
	if args.TimeLimit > 0 {
		limit = time.Duration(args.TimeLimit * float64(time.Second))
		if limit > mcpLuaTestMaxTime {
			limit = mcpLuaTestMaxTime
		}
	}
	opts := luascript.SimOptions{Vars: args.Vars, StopAfterErrors: args.StopAfterErrors, MaxTrace: args.MaxTrace,
		Ctx: ctx, Deadline: time.Now().Add(limit)}
	if opts.MaxTrace <= 0 {
		opts.MaxTrace = mcpLuaTestDefaultTrace
	}
	if opts.MaxTrace > 2000 {
		opts.MaxTrace = 2000
	}
	start := mcpLuaTestBase
	if len(inputs) > 0 {
		start = inputs[0].At
	}
	if len(args.RunUntil) > 0 {
		t, err := parseLuaTestAt(args.RunUntil, start, loc)
		if err != nil {
			return "run_until: " + err.Error(), true, nil
		}
		opts.RunUntil = t
	}
	res := luascript.Simulate(src, inputs, opts)
	return formatLuaTest(src.Name, res, notes, loc), false, nil
}

func firstNonZero(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

func (s *Server) mcpLuaTestSource(args mcpLuaTestArgs) (luascript.Source, string) {
	if args.Source != nil {
		if len(*args.Source) > storage.LuaScriptMaxSource {
			return luascript.Source{}, fmt.Sprintf("source must be at most %d bytes", storage.LuaScriptMaxSource)
		}
		name := "test"
		if args.Name != nil && *args.Name != "" {
			name = *args.Name
		}
		return luascript.Source{Name: name, Code: *args.Source, Mode: luascript.ModeLive}, ""
	}
	if args.Name == nil || *args.Name == "" {
		return luascript.Source{}, "Give name (a saved script) or source."
	}
	pid, err := s.mcpLuaProfile(args.SessionID, args.ProfileID)
	if err != nil {
		return luascript.Source{}, err.Error()
	}
	sc, err := s.store.GetLuaScript(pid, *args.Name)
	if errors.Is(err, storage.ErrLuaScriptNotFound) {
		return luascript.Source{}, fmt.Sprintf("No script %q in profile %d.", *args.Name, pid)
	} else if err != nil {
		return luascript.Source{}, err.Error()
	}
	return luascript.Source{Name: sc.Name, Code: sc.Source, Mode: luascript.ModeLive, ProfileID: pid}, ""
}

func (s *Server) mcpLuaTestRecorded(sid int64, from, to storage.SQLiteTime, fromID, toID int64) ([]luascript.SimInput, []string, error) {
	var inputs []luascript.SimInput
	report, truncated, err := s.store.StreamMudLines(sid, from, to, fromID, toID, mcpLuaTestMaxLines, func(l storage.MudLine) error {
		inputs = append(inputs, luascript.SimInput{Text: l.Text, At: l.At})
		return nil
	})
	if errors.Is(err, storage.ErrLogIDsReused) {
		return nil, []string{err.Error()}, errLuaTestInput
	}
	if err != nil {
		return nil, nil, err
	}
	var notes []string
	if truncated {
		notes = append(notes, fmt.Sprintf("input cut at %d lines; narrow the range", mcpLuaTestMaxLines))
	}
	if report.Incomplete {
		notes = append(notes, "a log archive in the range could not be read; its lines are missing")
	}
	if len(inputs) == 0 {
		notes = append(notes, "no MUD output in the range")
	}
	return inputs, notes, nil
}

func parseLuaTestLines(raw []json.RawMessage, interval float64) ([]luascript.SimInput, error) {
	inputs := make([]luascript.SimInput, 0, len(raw))
	base := mcpLuaTestBase
	type obj struct {
		Text  *string         `json:"text"`
		At    json.RawMessage `json:"at"`
		Input bool            `json:"input"`
	}
	// The first line's absolute time, if it has one, is the base for offsets.
	if len(raw) > 0 {
		var o obj
		if json.Unmarshal(raw[0], &o) == nil && len(o.At) > 0 {
			var iso string
			if json.Unmarshal(o.At, &iso) == nil {
				t, err := parseLuaTestTime(iso, time.UTC)
				if err != nil {
					return nil, fmt.Errorf("lines[0].at: %v", err)
				}
				base = t
			}
		}
	}
	prev := base
	for i, r := range raw {
		var in luascript.SimInput
		var text string
		if err := json.Unmarshal(r, &text); err == nil {
			in.Text = text
			in.At = prev
			if i > 0 {
				in.At = prev.Add(time.Duration(interval * float64(time.Second)))
			}
		} else {
			var o obj
			if err := json.Unmarshal(r, &o); err != nil || o.Text == nil {
				return nil, fmt.Errorf("lines[%d] must be a string or {text, at, input}", i)
			}
			in.Text, in.Input = *o.Text, o.Input
			if len(o.At) > 0 {
				t, err := parseLuaTestAt(o.At, base, time.UTC)
				if err != nil {
					return nil, fmt.Errorf("lines[%d].at: %v", i, err)
				}
				in.At = t
			} else if i > 0 {
				in.At = prev.Add(time.Duration(interval * float64(time.Second)))
			} else {
				in.At = base
			}
		}
		if in.At.Before(prev) {
			return nil, fmt.Errorf("lines[%d].at goes back in time", i)
		}
		prev = in.At
		inputs = append(inputs, in)
	}
	return inputs, nil
}

// parseLuaTestAt reads an ISO time or a number of seconds after base.
func parseLuaTestAt(raw json.RawMessage, base time.Time, loc *time.Location) (time.Time, error) {
	var secs float64
	if err := json.Unmarshal(raw, &secs); err == nil {
		if secs < 0 {
			return time.Time{}, fmt.Errorf("seconds must be nonnegative")
		}
		return base.Add(time.Duration(secs * float64(time.Second))), nil
	}
	var iso string
	if err := json.Unmarshal(raw, &iso); err != nil {
		return time.Time{}, fmt.Errorf("must be an ISO-8601 time or seconds")
	}
	return parseLuaTestTime(iso, loc)
}

func parseLuaTestTime(s string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognised time %q", s)
}

func formatLuaTest(name string, res luascript.SimResult, notes []string, loc *time.Location) string {
	var b strings.Builder
	span := res.End.Sub(res.Start).Seconds()
	fmt.Fprintf(&b, "Test of %q: %d input line(s) processed, virtual time %s .. +%.3fs, run took %s.\n",
		name, res.Processed, res.Start.In(loc).Format(time.RFC3339Nano), span, res.Duration.Round(time.Microsecond))
	for _, n := range notes {
		b.WriteString("note: " + n + "\n")
	}
	if res.StoppedEarly != "" {
		b.WriteString("stopped early: " + res.StoppedEarly + "\n")
	}
	t := res.Totals
	fmt.Fprintf(&b, "totals: commands=%d echoes=%d gags=%d vars=%d errors=%d timers_fired=%d\n", t.Commands, t.Echoes, t.Gags, t.Vars, t.Errors, t.TimersFired)
	b.WriteString("script: " + formatScriptStatus(res.Status) + "\n")
	fmt.Fprintf(&b, "trace (%d entr%s that did something):\n", len(res.Trace), map[bool]string{true: "y", false: "ies"}[len(res.Trace) == 1])
	for _, e := range res.Trace {
		off := e.At.Sub(res.Start).Seconds()
		stamp := fmt.Sprintf("+%.3fs %s", off, e.At.In(loc).Format("15:04:05.000"))
		switch {
		case e.Index >= 0 && e.Cause == "alias":
			fmt.Fprintf(&b, "  #%d %s typed %q\n", e.Index, stamp, e.Line)
		case e.Index >= 0:
			fmt.Fprintf(&b, "  #%d %s line %q\n", e.Index, stamp, e.Line)
		default:
			fmt.Fprintf(&b, "  [%s] %s\n", e.Cause, stamp)
		}
		for _, c := range e.Commands {
			fmt.Fprintf(&b, "      > %s\n", c)
		}
		for _, x := range e.Echoes {
			fmt.Fprintf(&b, "      echo: %q\n", x)
		}
		if e.Gagged {
			b.WriteString("      gag (line hidden)\n")
		}
		for _, v := range e.Vars {
			fmt.Fprintf(&b, "      var: %s\n", v)
		}
		for _, x := range e.Errors {
			fmt.Fprintf(&b, "      ERROR: %s\n", x)
		}
		for _, x := range e.Notes {
			fmt.Fprintf(&b, "      %s\n", x)
		}
		if b.Len() > mcpLuaMaxOutput-mcpLuaMaxFrame-mcpLuaTestMaxVars-1024 {
			b.WriteString("  … trace cut: the result is too large; use max_trace or a smaller input\n")
			break
		}
	}
	if res.TraceTruncated > 0 {
		fmt.Fprintf(&b, "  … %d more trace entries not shown (max_trace)\n", res.TraceTruncated)
	}
	if len(res.Vars) > 0 {
		vars, _ := json.Marshal(res.Vars)
		b.WriteString("final vars: " + luascript.TruncateText(string(vars), mcpLuaTestMaxVars) + "\n")
	}
	b.WriteString(formatLuaFrame("final panels frame", res.Frame))
	return mcpCapText(b.String(), mcpLuaMaxOutput)
}
