package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
)

// POST /map-cell-dt, GET /map-sets/{id}/death-traps and POST /map-dt-allow:
// the map pane's death-trap mark and one-step permission, end to end through
// the HTTP layer, the live index, the move guard and MCP.

func postStatus(t *testing.T, ts *httptest.Server, token string, sid int64, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := newAuthenticatedRequest(http.MethodPost,
		fmt.Sprintf("%s/api/sessions/%d/%s", ts.URL, sid, path), strings.NewReader(body), token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func getDeathTraps(t *testing.T, ts *httptest.Server, token string, setID int64, zone string) []map[string]any {
	t.Helper()
	req, _ := newAuthenticatedRequest(http.MethodGet,
		fmt.Sprintf("%s/api/map-sets/%d/death-traps?zone=%s", ts.URL, setID, zone), nil, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET death-traps: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET death-traps status = %d", resp.StatusCode)
	}
	var out []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode death-traps: %v", err)
	}
	return out
}

func TestMapCellDTMarksAnUnknownNeighbourOnAFrozenSetAndTheGuardHoldsIt(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	conn := &mockConn{}
	setMcpUnexportedField(t, sess, "conn", conn)
	setID := seedAnnotationSet(t, s, sid) // imported, i.e. frozen
	sess.LoadActiveMapSet()
	callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":2,"l":0}`, sid))

	var mu sync.Mutex
	var changed []session.ServerMsg
	sess.AttachClient("dt observer", func(msg session.ServerMsg) error {
		if msg.Type == "annotations_changed" || msg.Type == "map_dt_allow" {
			mu.Lock()
			changed = append(changed, msg)
			mu.Unlock()
		}
		return nil
	})

	// The cell east of the last room has no room at all.
	status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":0,"y":3,"l":0,"dt":true}`)
	if status != http.StatusOK || out["ok"] != true || out["dt"] != true || out["room_exists"] != false {
		t.Fatalf("mark = %d %#v", status, out)
	}
	if got := int64(out["map_set_id"].(float64)); got != setID {
		t.Fatalf("marking forked the frozen set: wrote to %d, want %d", got, setID)
	}
	if active, _, _ := s.store.GetActiveMapSetID(sid); active != setID {
		t.Fatalf("active set moved to %d: an annotation must never fork", active)
	}
	if anno, ok, err := s.store.GetRoomAnnotation(setID, "Z", 0, 3, 0); err != nil || !ok || !anno.DT {
		t.Fatalf("stored annotation = %+v ok=%v err=%v", anno, ok, err)
	}
	mu.Lock()
	gotChange := len(changed) == 1 && changed[0].MapSetID == setID && changed[0].RoomY == 3
	mu.Unlock()
	if !gotChange {
		t.Fatalf("annotations_changed broadcasts = %+v", changed)
	}
	if got := getDeathTraps(t, ts, s.apiToken, setID, "Z"); len(got) != 1 || got[0]["y"] != float64(3) || got[0]["dt"] != true {
		t.Fatalf("death-traps = %v", got)
	}

	// Typed and MCP steps into it are refused; the position stays where it was.
	if err := sess.SendCommand("e", "input"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	res := callTool(t, s, "mud_send_command", fmt.Sprintf(`{"session_id":%d,"command":"e","sync":0}`, sid))
	if res["isError"] == true {
		t.Fatalf("mud_send_command errored: %q", toolText(t, res))
	}
	if text := toolText(t, res); !strings.Contains(text, "Command 'e' NOT sent: 1 command(s) refused or dropped by the death-trap guard") {
		t.Fatalf("mud_send_command must not report a refused step as sent: %q", text)
	}
	if got := conn.buf.String(); got != "" {
		t.Fatalf("a step into the marked cell reached the MUD: %q", got)
	}
	if text := toolText(t, callTool(t, s, "mud_path", fmt.Sprintf(`{"session_id":%d,"to":{"zone":"Z","x":0,"y":3,"l":0}}`, sid))); !strings.Contains(text, "DEATH TRAP") {
		t.Fatalf("mud_path into the marked empty cell = %q, want the death-trap refusal", text)
	}

	// Map path and map walk refuse it as a death trap, not as "no route".
	path := postJSON(t, ts, s.apiToken, sid, "map-path", `{"to":{"zone":"Z","x":0,"y":3,"l":0}}`)
	if path["reachable"] != false || path["dt"] != true || path["reason_code"] != "mapper.target_death_trap" {
		t.Fatalf("map-path into the marked cell = %#v", path)
	}
	walk := postJSON(t, ts, s.apiToken, sid, "map-walk", `{"to":{"zone":"Z","x":0,"y":3,"l":0}}`)
	if walk["active"] == true || walk["reason_code"] != "mapper.target_death_trap" {
		t.Fatalf("map-walk into the marked cell = %#v", walk)
	}
	if got := conn.buf.String(); got != "" {
		t.Fatalf("a route into the marked cell reached the MUD: %q", got)
	}

	// Unmark from the same endpoint: the step goes.
	status, out = postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":0,"y":3,"l":0,"dt":false}`)
	if status != http.StatusOK || out["dt"] != false {
		t.Fatalf("unmark = %d %#v", status, out)
	}
	if got := getDeathTraps(t, ts, s.apiToken, setID, "Z"); len(got) != 0 {
		t.Fatalf("death-traps after unmark = %v", got)
	}
	if err := sess.SendCommand("e", "input"); err != nil {
		t.Fatalf("SendCommand: %v", err)
	}
	if got := conn.buf.String(); got != "e\n" {
		t.Fatalf("after unmarking the step must reach the MUD: %q", got)
	}
}

func TestMCPAnnotateMarksAnEmptyCoordinateForTheGuard(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	conn := &mockConn{}
	setMcpUnexportedField(t, sess, "conn", conn)
	seedAnnotationSet(t, s, sid)
	sess.LoadActiveMapSet()
	callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":2,"l":0}`, sid))
	res := callTool(t, s, "mud_room_annotate", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":3,"l":0,"dt":true}`, sid))
	if res["isError"] == true {
		t.Fatalf("annotate errored: %q", toolText(t, res))
	}
	callTool(t, s, "mud_send_command", fmt.Sprintf(`{"session_id":%d,"command":"e","sync":0}`, sid))
	if got := conn.buf.String(); got != "" {
		t.Fatalf("an MCP dt mark on an empty cell did not stop the step: %q", got)
	}
}

func TestMapCellDTRejectsABodyWithoutDT(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	seedAnnotationSet(t, s, sess.SessionID())
	status, _ := postStatus(t, ts, s.apiToken, sess.SessionID(), "map-cell-dt", `{"zone":"Z","x":0,"y":3,"l":0}`)
	if status != http.StatusBadRequest {
		t.Fatalf("missing dt status = %d, want 400", status)
	}
}

// A reloaded or newly opened tab learns the armed state on restore.
func TestRestoreStateReplaysTheDeathTrapPermission(t *testing.T) {
	s, sess := setupTestServer(t)
	sess.SetDeathTrapStepAllowed(true)
	got := restoredMessages(t, s, sess)
	at := messageIndex(got, "map_dt_allow")
	if at < 0 || got[at].MapDTAllow == nil || !*got[at].MapDTAllow {
		t.Fatalf("restore did not replay the armed permission: %+v", got)
	}
}

func TestMapDTAllowArmsTheSessionAndTellsEveryTab(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	var mu sync.Mutex
	var states []bool
	for _, name := range []string{"tab one", "tab two"} {
		sess.AttachClient(name, func(msg session.ServerMsg) error {
			if msg.Type == "map_dt_allow" && msg.MapDTAllow != nil {
				mu.Lock()
				states = append(states, *msg.MapDTAllow)
				mu.Unlock()
			}
			return nil
		})
	}
	status, out := postStatus(t, ts, s.apiToken, sess.SessionID(), "map-dt-allow", `{"armed":true}`)
	if status != http.StatusOK || out["armed"] != true || !sess.DeathTrapStepAllowed() {
		t.Fatalf("arm = %d %#v", status, out)
	}
	if seq, _ := out["seq"].(float64); seq <= 0 || out["left_ms"].(float64) <= 0 || out["epoch"].(float64) <= 0 {
		t.Fatalf("the answer must carry the sequence and the time left: %#v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(states) != 2 || !states[0] || !states[1] {
		t.Fatalf("both tabs must hear the armed state: %v", states)
	}
}

// The trap-only diagnosis reaches the player in their language, from both route
// actions: «Вставить путь» (map-path) and «Начать маршрут» (the walk's reason).
func TestTrapOnlyRouteReasonIsLocalized(t *testing.T) {
	const reason = "the only known route to the target goes through a death trap"
	path := pathResultJSONLocale(mapper.PathResult{TrapOnly: true, Reason: reason}, appi18n.Russian)
	if path["reachable"] != false || path["trap_only"] != true ||
		path["reason_code"] != string(appi18n.MapperRouteOnlyThroughDeathTrap) ||
		path["reason"] != "маршрута нет: единственный известный путь проходит через смертельную ловушку" {
		t.Fatalf("map-path trap-only = %#v", path)
	}
	if _, leaked := path["reason_detail"]; leaked {
		t.Fatalf("the authored copy replaces the raw reason: %#v", path)
	}
	walk := localizeMapWalkState(appi18n.English, session.MapWalkState{Reason: reason})
	if walk.ReasonCode != string(appi18n.MapperRouteOnlyThroughDeathTrap) || walk.Reason != "no route: the only known way goes through a death trap" {
		t.Fatalf("walk trap-only = %+v", walk)
	}
}

func TestMCPPathSaysWhenTheOnlyWayIsADeathTrap(t *testing.T) {
	text, isErr := formatPath("cell {Z 3,0,0}", mapper.PathResult{TrapOnly: true, Reason: "the only known route to the target goes through a death trap"})
	if !isErr || !strings.Contains(text, "the only known way goes through a DEATH TRAP") {
		t.Fatalf("mud_path trap-only = %q", text)
	}
}

func TestMCPSendVerbSaysWhatIsHeld(t *testing.T) {
	cases := []struct {
		report session.MCPSendReport
		want   string
	}{
		{session.MCPSendReport{Sent: []string{"s"}}, "sent"},
		{session.MCPSendReport{Sent: []string{"s"}, Held: 2}, "partly sent: 2 command(s) HELD by the death-trap guard until the earlier steps are confirmed"},
		{session.MCPSendReport{Refused: 1, Held: 1}, "NOT sent: 1 command(s) refused or dropped by the death-trap guard; 1 command(s) HELD by the death-trap guard until the earlier steps are confirmed"},
	}
	for _, tc := range cases {
		if got := mcpSendVerb(tc.report); got != tc.want {
			t.Errorf("mcpSendVerb(%+v) = %q, want %q", tc.report, got, tc.want)
		}
	}
}
