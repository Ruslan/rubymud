package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/luascript"
	"rubymud/go/internal/session"
)

func luaArgs(t *testing.T, v map[string]any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPLuaHelpDocumentsTheAPI(t *testing.T) {
	s, _ := setupMcpTestServer(t)
	text := toolText(t, callTool(t, s, "mud_lua_help", `{}`))
	for _, want := range []string{"createTrigger", "send(", "gag()", "panel(", "dry", "time limit"} {
		if !strings.Contains(text, want) {
			t.Errorf("mud_lua_help lacks %q", want)
		}
	}
}

func TestMCPLuaPutRejectsSyntaxErrorAndSavesNothing(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "broken", "source": "local a = 1\nif a then\n"}))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "broken") || !strings.Contains(toolText(t, res), "line") {
		t.Fatalf("syntax error not reported: %v", toolText(t, res))
	}
	res = callTool(t, s, "mud_lua_get", luaArgs(t, map[string]any{"session_id": sid, "name": "broken"}))
	if res["isError"] != true {
		t.Fatalf("a script with a syntax error was saved: %v", toolText(t, res))
	}
}

func TestMCPLuaCRUDReloadsTheSession(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	src := `createTrigger("^%1 waves", function(v) send("wave " .. v[1]) end)
panel("Greeter", function() return lines{ "ready" } end)`
	res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter", "source": src}))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "Created script \"greeter\"") || !strings.Contains(text, "mode dry") ||
		!strings.Contains(text, "state=loaded") || !strings.Contains(text, "panels=Greeter") {
		t.Fatalf("put: %s", text)
	}
	if got := toolText(t, callTool(t, s, "mud_lua_get", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter"}))); !strings.Contains(got, src) || !strings.Contains(got, "mode=dry") {
		t.Fatalf("get: %s", got)
	}
	list := toolText(t, callTool(t, s, "mud_lua_list", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if !strings.Contains(list, "greeter mode=dry") || !strings.Contains(list, "state=loaded") {
		t.Fatalf("list: %s", list)
	}
	res = callTool(t, s, "mud_lua_set_mode", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter", "mode": "live"}))
	if res["isError"] == true || !strings.Contains(toolText(t, res), "mode=live state=loaded") {
		t.Fatalf("set_mode: %s", toolText(t, res))
	}
	status := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if !strings.Contains(status, `"name":"Greeter"`) || !strings.Contains(status, "greeter [profile") || !strings.Contains(status, "load") {
		t.Fatalf("status: %s", status)
	}
	res = callTool(t, s, "mud_lua_delete", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter"}))
	if res["isError"] == true || !strings.Contains(toolText(t, res), "(no scripts)") {
		t.Fatalf("delete: %s", toolText(t, res))
	}
	if res := callTool(t, s, "mud_lua_delete", luaArgs(t, map[string]any{"session_id": sid, "name": "greeter"})); res["isError"] != true {
		t.Fatal("deleting a missing script succeeded")
	}
}

func TestMCPLuaPutReportsLoadTimeError(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sess.SessionID(), "name": "oops", "source": "local t = nil\nprint(t.field)", "mode": "live"}))
	text := toolText(t, res)
	if res["isError"] != true || !strings.Contains(text, "state=error") || !strings.Contains(text, "oops:2") {
		t.Fatalf("load error: %s", text)
	}
}

func TestMCPLuaStatusCursor(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "a", "source": "echo('hello')", "mode": "live"}))
	first := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if !strings.Contains(first, `echo "hello"`) {
		t.Fatalf("status: %s", first)
	}
	var cursor int64
	fmt.Sscanf(first[strings.Index(first, "cursor=")+len("cursor="):], "%d", &cursor)
	again := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d,"since":%d}`, sid, cursor)))
	if strings.Contains(again, `"hello"`) || !strings.Contains(again, "activity (0 of 0 since") {
		t.Fatalf("since cursor: %s", again)
	}
}

func TestMCPLuaTestLinesWithVirtualTime(t *testing.T) {
	s, _ := setupMcpTestServer(t)
	src := `createTrigger("^You attack %1$", function(v)
  send("kick " .. v[1])
  after(3.9, function() send("kick again") end, "kick")
end)
panel("P", function() return lines{ "x" } end)`
	res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{
		"source": src,
		"lines": []any{
			map[string]any{"text": "You attack a test dummy", "at": "2026-03-01T12:00:00Z"},
			map[string]any{"text": "Nothing happens.", "at": 2},
			"Still nothing.",
		},
		"run_until": 10,
	}))
	text := toolText(t, res)
	if res["isError"] == true {
		t.Fatal(text)
	}
	for _, want := range []string{"3 input line(s) processed", "> kick a test dummy", "[timer kick] +3.900s 12:00:03.900", "> kick again",
		"totals: commands=2", `final panels frame: {"panels":[{"blocks"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Nothing happens") {
		t.Fatalf("a line that did nothing is in the trace:\n%s", text)
	}
}

func TestMCPLuaTestRecordedOutputFeedsOnlyMUDLines(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	first, _ := s.store.AppendLogEntryWithOverlays(sid, "main", "A test bell rings.", "A test bell rings.", nil)
	s.store.AppendLogEntry(sid, "main", "A test bell rings. (echo)", "A test bell rings. (echo)")
	last, _ := s.store.AppendLogEntryWithOverlays(sid, "main", "A test bell rings.", "A test bell rings.", nil)
	src := `createTrigger("bell rings", function(v) send("listen") end)`
	res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"session_id": sid, "source": src, "output": map[string]any{"from_id": first, "to_id": last}}))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "2 input line(s) processed") || !strings.Contains(text, "commands=2") {
		t.Fatalf("output range:\n%s", text)
	}
	res = callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"session_id": sid, "source": src,
		"log": map[string]any{"from": "2000-01-01T00:00:00Z", "to": "2100-01-01T00:00:00Z"}}))
	if text := toolText(t, res); !strings.Contains(text, "2 input line(s) processed") {
		t.Fatalf("log range:\n%s", text)
	}
}

func TestMCPLuaTestSavedScriptAndErrors(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "saved", "source": `createTrigger("ping", function() send("pong") end)`}))
	res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"session_id": sid, "name": "saved", "lines": []string{"ping"}}))
	if text := toolText(t, res); !strings.Contains(text, "> pong") || !strings.Contains(text, `Test of "saved"`) {
		t.Fatalf("saved: %s", text)
	}
	if res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"source": "if", "lines": []string{"x"}})); res["isError"] != true {
		t.Fatal("syntax error accepted")
	}
	if res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"source": "x=1"})); res["isError"] != true {
		t.Fatal("missing input accepted")
	}
	res = callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{"source": `createTrigger("x", function() error("bad thing") end)`,
		"lines": []string{"x", "x", "x"}, "stop_after_errors": 1}))
	if text := toolText(t, res); !strings.Contains(text, "ERROR: ") || !strings.Contains(text, "bad thing") || !strings.Contains(text, "stopped early") || !strings.Contains(text, "1 input line(s)") {
		t.Fatalf("errors: %s", text)
	}
}

func TestMCPLuaStatusIsCappedAndContinues(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	// 300 rate-limit errors with long texts, at load
	src := `for i = 1, 320 do send(string.rep("x", 3000)) end`
	callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "name": "loud", "source": src, "mode": "live"}))
	first := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if len(first) > mcpLuaMaxOutput+64 || !strings.Contains(first, "more entries not shown") || !strings.Contains(first, "bytes truncated") {
		t.Fatalf("status not capped (%d bytes): %.300s", len(first), first)
	}
	var cursor int64
	fmt.Sscanf(first[strings.Index(first, "cursor=")+len("cursor="):], "%d", &cursor)
	second := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d,"since":%d}`, sid, cursor)))
	if !strings.Contains(second, fmt.Sprintf("#%d ", cursor+1)) {
		t.Fatalf("the next call does not continue at %d: %.300s", cursor+1, second)
	}
}

func TestMCPLuaTestCapsAndTimeLimit(t *testing.T) {
	s, _ := setupMcpTestServer(t)
	res := callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{
		"source": `panel("Big", function() return lines{ string.rep("x", 200000) } end)
createTrigger("x", function() setVar("big", string.rep("y", 4000)) end)`,
		"lines": []string{"x"}}))
	text := toolText(t, res)
	if len(text) > mcpLuaMaxOutput+64 || !strings.Contains(text, "final panels frame (") || !strings.Contains(text, "first 65536 shown") {
		t.Fatalf("frame not capped (%d bytes): %.400s", len(text), text)
	}
	lines := make([]string, 4000)
	for i := range lines {
		lines[i] = "x"
	}
	started := time.Now()
	res = callTool(t, s, "mud_lua_test", luaArgs(t, map[string]any{
		"source": `createTrigger("x", function() local n = 0 for i = 1, 20000 do n = n + i end end)`,
		"lines":  lines, "time_limit": 1}))
	text = toolText(t, res)
	if time.Since(started) > 5*time.Second || !strings.Contains(text, "stopped early: the run's time limit was reached after") {
		t.Fatalf("time limit (took %v): %.400s", time.Since(started), text)
	}
}

// The same script name in two active profiles: reports and the activity log
// tell them apart.
func TestMCPLuaSameNameInTwoProfiles(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	primary, err := s.store.GetPrimaryProfileID(sid)
	if err != nil {
		t.Fatal(err)
	}
	base, err := s.store.CreateProfile("Shared", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.AddProfileToSession(sid, base.ID, -1); err != nil {
		t.Fatal(err)
	}
	callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "profile_id": base.ID, "name": "dup", "source": `echo("from shared")`, "mode": "live"}))
	res := callTool(t, s, "mud_lua_put", luaArgs(t, map[string]any{"session_id": sid, "profile_id": primary, "name": "dup", "source": `local x = nil; x.y = 1`, "mode": "live"}))
	text := toolText(t, res)
	if res["isError"] != true || strings.Count(text, "[profile") != 1 || !strings.Contains(text, fmt.Sprintf("@")) {
		t.Fatalf("put report should show only the primary's dup: %s", text)
	}
	status := toolText(t, callTool(t, s, "mud_lua_status", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if !strings.Contains(status, "dup@Shared") || !strings.Contains(status, `dup@Shared echo "from shared"`) {
		t.Fatalf("labels: %s", status)
	}
}

// A huge script error in the header (and an entry that does not fit) must
// not panic, and the cursor still moves past the first entry.
func TestFormatLuaStatusHugeHeader(t *testing.T) {
	rep := session.LuaReport{SessionID: 1, Scripts: []luascript.ScriptStatus{{Name: "x", Label: "x", State: luascript.StateError, Error: strings.Repeat("e", 300<<10)}}}
	entries := []session.LuaActivity{{Seq: 1, Time: time.Now(), Script: "x", Kind: "error", Text: "boom"}, {Seq: 2, Time: time.Now(), Script: "x", Kind: "error", Text: "bang"}}
	s := formatLuaStatus(rep, entries, 2, 0, time.UTC)
	if len(s) > mcpLuaMaxOutput+64 || !strings.Contains(s, "cursor=1") {
		t.Fatalf("len %d: %.300s", len(s), s)
	}
}
