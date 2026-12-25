package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
	if strings.Contains(again, `"hello"`) || !strings.Contains(again, "activity (0 since") {
		t.Fatalf("since cursor: %s", again)
	}
}
