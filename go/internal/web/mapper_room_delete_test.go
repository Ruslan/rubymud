package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
)

// The map pane's delete takes an interior room with its passages: a dry run
// says how many go, the current room is refused, the delete is undoable.
func TestRESTDeleteInteriorRoomWithItsPassages(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	setID := seedTrackerSet(t, s, sid)
	sess.LoadActiveMapSet()
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 0}); !ok || !exact {
		t.Fatalf("anchor ok=%v exact=%v", ok, exact)
	}
	post := func(body string) (int, map[string]any, string) {
		t.Helper()
		req, _ := newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-room-delete", ts.URL, sid),
			strings.NewReader(body), s.apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out, string(raw)
	}
	if status, _, body := post(`{"zone":"Z","x":0,"y":0,"l":0,"dry_run":true}`); status != http.StatusConflict || !strings.Contains(body, "current room") {
		t.Fatalf("current room dry run status=%d body=%q", status, body)
	}
	status, out, body := post(`{"zone":"Z","x":1,"y":0,"l":0,"dry_run":true}`)
	if status != http.StatusOK || out["exists"] != true || out["passages"] != float64(2) {
		t.Fatalf("dry run status=%d body=%q", status, body)
	}
	if slimRoomAt(t, s, setID, "Z", 1, 0, 0) == nil {
		t.Fatal("a dry run deleted the room")
	}
	status, out, body = post(`{"zone":"Z","x":1,"y":0,"l":0}`)
	if status != http.StatusOK || out["deleted"] != true || out["passages"] != float64(2) {
		t.Fatalf("delete status=%d body=%q", status, body)
	}
	// The seeded set is frozen: the first write forked it.
	setID, ok, err := s.store.GetActiveMapSetID(sid)
	if err != nil || !ok {
		t.Fatalf("active set after delete=%d ok=%v err=%v", setID, ok, err)
	}
	if slimRoomAt(t, s, setID, "Z", 1, 0, 0) != nil {
		t.Fatal("the interior room survived")
	}
	if status, out, _ := post(`{"zone":"Z","x":1,"y":0,"l":0,"dry_run":true}`); status != http.StatusOK || out["exists"] != false {
		t.Fatalf("dry run on the deleted cell status=%d out=%v", status, out)
	}
	undo := postMapUndo(t, ts, s.apiToken, sid)
	if undo["applied"] != true || slimRoomAt(t, s, setID, "Z", 1, 0, 0) == nil {
		t.Fatalf("undo=%#v", undo)
	}
}

// mud_room_delete reports the passages it removed; leaf_only refuses an
// interior room instead.
func TestMCPRoomDeleteLeafOnlyAndPassageCount(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	seedTrackerSet(t, s, sid)
	sess.LoadActiveMapSet()
	res := callTool(t, s, "mud_room_delete", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":1,"y":0,"l":0,"leaf_only":true}`, sid))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "not a leaf") {
		t.Fatalf("leaf_only on an interior room = %q", toolText(t, res))
	}
	res = callTool(t, s, "mud_room_delete", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":1,"y":0,"l":0}`, sid))
	if res["isError"] == true || !strings.Contains(toolText(t, res), "with 2 passage(s)") {
		t.Fatalf("delete = %q", toolText(t, res))
	}
}
