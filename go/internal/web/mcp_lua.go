package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"rubymud/go/internal/luascript"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// MCP tools for Lua scripts (prototype, branch proto/lua). Scripts live in
// lua_scripts per profile; every write reloads the live sessions that use the
// profile and reports how the script loaded there.

func mcpLuaToolSchemas(sessionIDProp map[string]any) []any {
	profileProp := map[string]any{"type": "integer", "minimum": 1, "description": "Profile ID. Optional — defaults to the session's primary (highest-priority) profile."}
	nameProp := map[string]any{"type": "string", "minLength": 1, "maxLength": storage.LuaScriptMaxName, "description": "Script name, unique per profile (e.g. 'autoheal')."}
	modeProp := map[string]any{"type": "string", "enum": []string{"off", "dry", "live"}, "description": "off: not loaded. dry: runs on the live stream but its send()/setVar() are only recorded (dry_command), never executed. live: acts."}
	obj := func(props map[string]any, required ...string) map[string]any {
		m := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	return []any{
		map[string]any{
			"name":        "mud_lua_help",
			"description": "Return the Lua script API reference (markdown): every function, trigger pattern syntax, panels, gag, timers, aliases, variables, limits, modes and a worked example. Read it before writing a script.",
			"inputSchema": obj(map[string]any{}),
		},
		map[string]any{
			"name":        "mud_lua_list",
			"description": "List Lua scripts of the session's active profiles (or of one profile) with mode, size and updated_at, and how each runs in the live session: loaded / load error / stopped, the panels it draws and its aliases.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "profile_id": profileProp}),
		},
		map[string]any{
			"name":        "mud_lua_get",
			"description": "Return the source of one Lua script.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "profile_id": profileProp, "name": nameProp}, "name"),
		},
		map[string]any{
			"name":        "mud_lua_put",
			"description": "Create or replace a Lua script. The source is compiled first: on a syntax error nothing is saved and the error (with line number) is returned. A new script defaults to mode dry; a replaced one keeps its mode unless mode is given. On success the live sessions using the profile reload their scripts and the load result (runtime errors at load included) is reported. Test first with mud_lua_test.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "profile_id": profileProp, "name": nameProp, "source": map[string]any{"type": "string", "maxLength": storage.LuaScriptMaxSource, "description": "Lua 5.1 source."}, "mode": modeProp}, "name", "source"),
		},
		map[string]any{
			"name":        "mud_lua_set_mode",
			"description": "Switch a Lua script off, dry or live, then reload the live sessions using its profile.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "profile_id": profileProp, "name": nameProp, "mode": modeProp}, "name", "mode"),
		},
		map[string]any{
			"name":        "mud_lua_delete",
			"description": "Delete a Lua script, then reload the live sessions using its profile.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "profile_id": profileProp, "name": nameProp}, "name"),
		},
		map[string]any{
			"name":        "mud_lua_reload",
			"description": "Reload all Lua scripts of a live session from the database (timers and in-memory state are reset) and report each script's load result.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp}),
		},
		map[string]any{
			"name":        "mud_lua_status",
			"description": "Lua activity of a live session since a cursor: every command, dry_command, echo, gag, var, error, load and stopped entry with its script, cause and the MUD line that caused it (ring of the last 300); per-script state (loaded/error/stopped, mode, counters) and the current panels frame (JSON). Pass the returned cursor as since next time.",
			"inputSchema": obj(map[string]any{"session_id": sessionIDProp, "since": map[string]any{"type": "integer", "minimum": 0, "description": "Activity cursor from the previous call (0: all retained entries)."}}),
		},
		map[string]any{
			"name":        "mud_lua_test",
			"description": "Run a Lua script in a fresh isolated engine with no MUD or session connection: send() is only captured. Input is one of lines (strings or {text, at, input}), log {session_id, from, to} (stored MUD output by date, archives included) or output {session_id, from_id, to_id} (log entry ids). Time is virtual: os.time/os.clock/os.date/now() and after() timers follow each line's timestamp, and due timers fire between lines. Returns the trace of lines that produced something, totals, the final panels frame and any errors.",
			"inputSchema": obj(map[string]any{
				"session_id": sessionIDProp,
				"profile_id": profileProp,
				"name":       map[string]any{"type": "string", "description": "Saved script to test (or give source)."},
				"source":     map[string]any{"type": "string", "maxLength": storage.LuaScriptMaxSource, "description": "Inline Lua source to test instead of a saved script."},
				"lines": map[string]any{"type": "array", "maxItems": mcpLuaTestMaxLines, "description": "MUD lines: a string, or {text, at, input}. at is an ISO-8601 time or seconds from the first line; lines without at come line_interval seconds after the previous one. input=true makes it a line the player types (runs a script alias).",
					"items": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}, "at": map[string]any{"type": []string{"string", "number"}}, "input": map[string]any{"type": "boolean"}}, "required": []string{"text"}}}}},
				"log": map[string]any{"type": "object", "additionalProperties": false, "description": "Stored MUD output (not the client's commands or echoes) between from and to (ISO-8601, inclusive).",
					"properties": map[string]any{"session_id": map[string]any{"type": "integer"}, "from": map[string]any{"type": "string"}, "to": map[string]any{"type": "string"}}, "required": []string{"from", "to"}},
				"output": map[string]any{"type": "object", "additionalProperties": false, "description": "Stored MUD output with log entry ids from_id..to_id (inclusive).",
					"properties": map[string]any{"session_id": map[string]any{"type": "integer"}, "from_id": map[string]any{"type": "integer", "minimum": 1}, "to_id": map[string]any{"type": "integer", "minimum": 1}}, "required": []string{"from_id", "to_id"}},
				"vars":              map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Initial variables for getVar()."},
				"line_interval":     map[string]any{"type": "number", "minimum": 0, "description": "Seconds between lines without at (default 0.1)."},
				"run_until":         map[string]any{"type": []string{"string", "number"}, "description": "Keep firing timers after the last line up to this time (ISO-8601 or seconds from the first line)."},
				"stop_after_errors": map[string]any{"type": "integer", "minimum": 1, "description": "End the run after this many script errors."},
				"time_limit":        map[string]any{"type": "number", "minimum": 1, "maximum": 120, "description": "Wall-clock seconds the whole run may take (default 20, max 120); the result says how far it got."},
				"max_trace":         map[string]any{"type": "integer", "minimum": 1, "maximum": 2000, "description": "Trace entries to return (default 300)."},
			}),
		},
	}
}

func (s *Server) mcpLuaCall(ctx context.Context, name string, raw json.RawMessage) (string, bool, error) {
	var args struct {
		SessionID int64   `json:"session_id"`
		ProfileID int64   `json:"profile_id"`
		Name      *string `json:"name"`
		Source    *string `json:"source"`
		Mode      *string `json:"mode"`
		Since     int64   `json:"since"`
	}
	if name != "mud_lua_test" && len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", false, err
		}
	}
	switch name {
	case "mud_lua_help":
		return luascript.APIReference, false, nil
	case "mud_lua_test":
		return s.mcpLuaTest(ctx, raw)
	case "mud_lua_reload":
		sid, err := s.mcpResolveSessionID(args.SessionID)
		if err != nil {
			return err.Error(), true, nil
		}
		sess, ok := s.manager.GetSession(sid)
		if !ok {
			return fmt.Sprintf("Session %d is not connected: scripts run only in a connected session.", sid), true, nil
		}
		rep := sess.ReloadLua()
		return formatLuaReport(rep, 0, ""), rep.Error != "", nil
	case "mud_lua_status":
		sid, err := s.mcpResolveSessionID(args.SessionID)
		if err != nil {
			return err.Error(), true, nil
		}
		sess, ok := s.manager.GetSession(sid)
		if !ok {
			return fmt.Sprintf("Session %d is not connected: scripts run only in a connected session.", sid), true, nil
		}
		rep, entries, next := sess.LuaStatus(args.Since)
		return formatLuaStatus(rep, entries, next, args.Since, s.resolveRequestLocation(sid, "")), false, nil
	case "mud_lua_list":
		return s.mcpLuaList(args.SessionID, args.ProfileID)
	}

	// Per-script tools: name (+ profile).
	if args.Name == nil || *args.Name == "" {
		return "name is required.", true, nil
	}
	scriptName := *args.Name
	pid, err := s.mcpLuaProfile(args.SessionID, args.ProfileID)
	if err != nil {
		return err.Error(), true, nil
	}
	switch name {
	case "mud_lua_get":
		sc, err := s.store.GetLuaScript(pid, scriptName)
		if errors.Is(err, storage.ErrLuaScriptNotFound) {
			return fmt.Sprintf("No script %q in profile %d.", scriptName, pid), true, nil
		} else if err != nil {
			return "", false, err
		}
		return fmt.Sprintf("-- script %q profile=%d mode=%s updated_at=%s\n%s", sc.Name, sc.ProfileID, sc.Mode, sc.UpdatedAt.Format(time.RFC3339), sc.Source), false, nil
	case "mud_lua_put":
		if args.Source == nil {
			return "source is required.", true, nil
		}
		mode := ""
		if args.Mode != nil {
			mode = *args.Mode
			if !storage.ValidLuaScriptMode(mode) {
				return "mode must be off, dry or live.", true, nil
			}
		}
		if err := storage.ValidateLuaScriptName(scriptName); err != nil {
			return err.Error(), true, nil
		}
		if err := luascript.Compile(scriptName, *args.Source); err != nil {
			return "Not saved: syntax error: " + err.Error(), true, nil
		}
		sc, created, err := s.store.PutLuaScript(pid, scriptName, *args.Source, mode)
		if err != nil {
			return err.Error(), true, nil
		}
		verb := "Replaced"
		if created {
			verb = "Created"
		}
		head := fmt.Sprintf("%s script %q in profile %d (mode %s, %d bytes).", verb, sc.Name, pid, sc.Mode, len(sc.Source))
		body, loadErr := s.mcpLuaReloadProfile(pid, scriptName)
		return head + "\n" + body, loadErr, nil
	case "mud_lua_set_mode":
		if args.Mode == nil || !storage.ValidLuaScriptMode(*args.Mode) {
			return "mode must be off, dry or live.", true, nil
		}
		if err := s.store.SetLuaScriptMode(pid, scriptName, *args.Mode); errors.Is(err, storage.ErrLuaScriptNotFound) {
			return fmt.Sprintf("No script %q in profile %d.", scriptName, pid), true, nil
		} else if err != nil {
			return "", false, err
		}
		body, loadErr := s.mcpLuaReloadProfile(pid, scriptName)
		return fmt.Sprintf("Script %q in profile %d is now %s.\n%s", scriptName, pid, *args.Mode, body), loadErr, nil
	case "mud_lua_delete":
		if err := s.store.DeleteLuaScript(pid, scriptName); errors.Is(err, storage.ErrLuaScriptNotFound) {
			return fmt.Sprintf("No script %q in profile %d.", scriptName, pid), true, nil
		} else if err != nil {
			return "", false, err
		}
		body, _ := s.mcpLuaReloadProfile(pid, "")
		return fmt.Sprintf("Deleted script %q from profile %d.\n%s", scriptName, pid, body), false, nil
	}
	return "", false, fmt.Errorf("Tool not found: %s", name)
}

// mcpLuaProfile picks the profile: the explicit one, or the session's primary.
func (s *Server) mcpLuaProfile(sessionID, profileID int64) (int64, error) {
	if profileID != 0 {
		if _, err := s.store.GetProfile(profileID); err != nil {
			return 0, fmt.Errorf("profile %d not found", profileID)
		}
		return profileID, nil
	}
	sid, err := s.mcpResolveSessionID(sessionID)
	if err != nil {
		return 0, err
	}
	pid, err := s.store.GetPrimaryProfileID(sid)
	if err != nil || pid == 0 {
		return 0, fmt.Errorf("session %d has no profile; pass profile_id", sid)
	}
	return pid, nil
}

// mcpLuaReloadProfile reloads every live session using the profile and
// describes how the script (or all, when script is "") loaded. loadErr is set
// when the script failed to load somewhere.
func (s *Server) mcpLuaReloadProfile(pid int64, script string) (string, bool) {
	ids, err := s.store.GetSessionIDsForProfile(pid)
	if err != nil {
		return "Reload failed: " + err.Error(), true
	}
	var b strings.Builder
	loadErr := false
	reloaded := 0
	for _, id := range ids {
		sess, ok := s.manager.GetSession(id)
		if !ok {
			continue
		}
		reloaded++
		rep := sess.ReloadLua()
		b.WriteString(formatLuaReport(rep, pid, script))
		for _, st := range rep.Scripts {
			if st.ProfileID == pid && (script == "" || st.Name == script) && (st.State == luascript.StateError || st.State == luascript.StateStopped) {
				loadErr = true
			}
		}
	}
	if reloaded == 0 {
		b.WriteString("No connected session uses this profile; the scripts load when one connects.\n")
	}
	return b.String(), loadErr
}

func formatScriptStatus(st luascript.ScriptStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s [profile %d] mode=%s state=%s", st.Label, st.ProfileID, st.Mode, st.State)
	if st.State != luascript.StateOff {
		fmt.Fprintf(&b, " triggers=%d timers=%d commands=%d dry=%d echoes=%d gags=%d errors=%d timeouts=%d",
			st.Triggers, st.Timers, st.Commands, st.DryCommands, st.Echoes, st.Gags, st.Errors, st.Timeouts)
	}
	if len(st.Panels) > 0 {
		fmt.Fprintf(&b, " panels=%s", strings.Join(st.Panels, ","))
	}
	if len(st.Aliases) > 0 {
		fmt.Fprintf(&b, " aliases=%s", strings.Join(st.Aliases, ","))
	}
	if st.Error != "" {
		label := "last_error"
		if st.State == luascript.StateError || st.State == luascript.StateStopped {
			label = "error"
		}
		fmt.Fprintf(&b, "\n    %s: %s", label, st.Error)
	}
	return b.String()
}

// formatLuaReport describes a reload: the scripts (only the script of
// profile pid called script, when given) and what their load reported.
func formatLuaReport(rep session.LuaReport, pid int64, script string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Session %d reloaded", rep.SessionID)
	if rep.Error != "" {
		fmt.Fprintf(&b, " with an error: %s\n", rep.Error)
		return b.String()
	}
	b.WriteString(":\n")
	if len(rep.Scripts) == 0 {
		b.WriteString("  (no scripts)\n")
	}
	mine := func(profileID int64, name string) bool {
		return script == "" || (profileID == pid && name == script)
	}
	for _, st := range rep.Scripts {
		if mine(st.ProfileID, st.Name) {
			b.WriteString("  " + formatScriptStatus(st) + "\n")
		}
	}
	for _, a := range rep.Load {
		if a.Kind == "load" || !mine(a.ProfileID, a.Name) {
			continue
		}
		fmt.Fprintf(&b, "  load %s %s: %s\n", a.Script, a.Kind, a.Text)
	}
	return mcpCapText(b.String(), mcpLuaMaxOutput)
}

const (
	// mcpLuaMaxOutput caps the text of one Lua tool result.
	mcpLuaMaxOutput = 200 << 10
	// mcpLuaMaxFrame caps a panels frame shown in a result.
	mcpLuaMaxFrame = 64 << 10
)

// mcpCapText cuts a result to max bytes and says so.
func mcpCapText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return luascript.TruncateText(s, max) + "\n(output truncated)\n"
}

func formatLuaFrame(label string, frame []byte) string {
	if len(frame) == 0 {
		return ""
	}
	if len(frame) > mcpLuaMaxFrame {
		return fmt.Sprintf("%s (%d bytes, first %d shown): %s\n", label, len(frame), mcpLuaMaxFrame, luascript.TruncateText(string(frame), mcpLuaMaxFrame))
	}
	return label + ": " + string(frame) + "\n"
}

// formatLuaStatus fits in mcpLuaMaxOutput: when the activity does not, the
// entries shown stop early and the cursor returned is the last one shown, so
// the next call continues from there.
func formatLuaStatus(rep session.LuaReport, entries []session.LuaActivity, next, since int64, loc *time.Location) string {
	var head strings.Builder
	head.WriteString("scripts:\n")
	if len(rep.Scripts) == 0 {
		head.WriteString("  (no scripts running)\n")
	}
	for _, st := range rep.Scripts {
		head.WriteString("  " + formatScriptStatus(st) + "\n")
	}
	frame := formatLuaFrame("panels frame", rep.Frame)
	budget := mcpLuaMaxOutput - head.Len() - len(frame) - 512
	var act strings.Builder
	shown := 0
	cursor := next
	for i, e := range entries {
		var line strings.Builder
		fmt.Fprintf(&line, "  #%d %s %s %s %q", e.Seq, e.Time.In(loc).Format("15:04:05.000"), e.Script, e.Kind, e.Text)
		if e.Cause != "" && e.Cause != "line" {
			fmt.Fprintf(&line, " cause=%s", e.Cause)
		}
		if e.Line != "" {
			fmt.Fprintf(&line, " <- line %q", e.Line)
		}
		line.WriteString("\n")
		// the first entry is always shown, so the cursor always moves on
		if shown > 0 && act.Len()+line.Len() > budget {
			cursor = entries[i-1].Seq
			fmt.Fprintf(&act, "  … %d more entries not shown (output limit); call again with since=%d\n", len(entries)-i, cursor)
			break
		}
		act.WriteString(line.String())
		shown++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Session %d Lua status. cursor=%d (pass since=%d next time)\n", rep.SessionID, cursor, cursor)
	b.WriteString(head.String())
	if since > 0 && len(entries) > 0 && entries[0].Seq > since+1 {
		fmt.Fprintf(&b, "(%d older entries fell out of the 300-entry ring)\n", entries[0].Seq-since-1)
	}
	fmt.Fprintf(&b, "activity (%d of %d since %d shown):\n", shown, len(entries), since)
	b.WriteString(act.String())
	b.WriteString(frame)
	return mcpCapText(b.String(), mcpLuaMaxOutput)
}

func (s *Server) mcpLuaList(sessionID, profileID int64) (string, bool, error) {
	var b strings.Builder
	var pids []int64
	var running []luascript.ScriptStatus
	if profileID != 0 {
		if _, err := s.store.GetProfile(profileID); err != nil {
			return fmt.Sprintf("profile %d not found", profileID), true, nil
		}
		pids = []int64{profileID}
	}
	sid, err := s.mcpResolveSessionID(sessionID)
	if err == nil {
		if profileID == 0 {
			if pids, err = s.store.GetOrderedProfileIDs(sid); err != nil {
				return "", false, err
			}
		}
		if sess, ok := s.manager.GetSession(sid); ok {
			rep, _, _ := sess.LuaStatus(0)
			running = rep.Scripts
			fmt.Fprintf(&b, "Session %d is connected; its running state is shown in [].\n", sid)
		} else {
			fmt.Fprintf(&b, "Session %d is not connected (scripts run only in a connected session).\n", sid)
		}
	} else if profileID == 0 {
		return err.Error(), true, nil
	}
	find := func(pid int64, name string) *luascript.ScriptStatus {
		for i := range running {
			if running[i].ProfileID == pid && running[i].Name == name {
				return &running[i]
			}
		}
		return nil
	}
	for _, pid := range pids {
		p, err := s.store.GetProfile(pid)
		if err != nil {
			continue
		}
		scripts, err := s.store.ListLuaScripts(pid)
		if err != nil {
			return "", false, err
		}
		fmt.Fprintf(&b, "profile %q (id=%d): %d script(s)\n", p.Name, pid, len(scripts))
		for _, sc := range scripts {
			fmt.Fprintf(&b, "  %s mode=%s size=%d updated_at=%s", sc.Name, sc.Mode, len(sc.Source), sc.UpdatedAt.Format(time.RFC3339))
			if st := find(pid, sc.Name); st != nil {
				fmt.Fprintf(&b, " [%s]", formatScriptStatus(*st))
			}
			b.WriteString("\n")
		}
	}
	for _, st := range running {
		if st.ProfileID == 0 {
			fmt.Fprintf(&b, "dev dir (MUDHOST_LUA_DIR): [%s]\n", formatScriptStatus(st))
		}
	}
	return b.String(), false, nil
}
