package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
)

type createMapSetResponse struct {
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	Editable            bool   `json:"editable"`
	ActiveSessionID     *int64 `json:"active_session_id"`
	ActivationErrorCode string `json:"activation_error_code"`
	ErrorCode           string `json:"error_code"`
	Error               string `json:"error"`
}

func TestRESTCreateEmptyMapSetActivatesAndAnchors(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	var rec noticeRecorder
	rec.attach(sess)

	resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/map-sets", s.apiToken,
		map[string]any{"name": " Unknown Shores ", "session_id": sess.SessionID()})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	var out createMapSetResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if out.ID <= 0 || out.Name != "Unknown Shores" || !out.Editable || out.ActiveSessionID == nil || *out.ActiveSessionID != sess.SessionID() {
		t.Fatalf("response = %+v", out)
	}
	set, err := s.store.GetMapSet(out.ID)
	if err != nil || !set.Editable || set.RoomCount != 0 {
		t.Fatalf("stored set = %+v, %v", set, err)
	}
	if got, ok, _ := s.store.GetActiveMapSetID(sess.SessionID()); !ok || got != out.ID {
		t.Fatalf("active set = %d ok=%v, want %d", got, ok, out.ID)
	}
	if indexOf(rec.snapshot(), "map_sets_changed") < 0 {
		t.Fatalf("notices = %v, want map_sets_changed", rec.snapshot())
	}
	// The live tracker has an (empty) index, so the player can anchor on the
	// first cell of a zone that does not exist yet and record from there.
	var hasIndex bool
	sess.WithMapTracker(func(tr *mapper.Tracker) { hasIndex = tr.Index() != nil })
	if !hasIndex {
		t.Fatal("empty active set must still give the tracker an index")
	}
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Shore", X: 0, Y: 0, L: 0}); !ok || exact {
		t.Fatalf("anchor on the empty set: ok=%v exact=%v, want ok and not exact (unmapped)", ok, exact)
	}
}

func TestRESTCreateEmptyMapSetWithoutSessionAndValidation(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/map-sets", s.apiToken, map[string]any{"name": "Plain"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", resp.StatusCode, body)
	}
	var out createMapSetResponse
	_ = json.Unmarshal([]byte(body), &out)
	if out.ActiveSessionID != nil || out.ActivationErrorCode != "" {
		t.Fatalf("no session_id must not activate: %+v", out)
	}
	if _, ok, _ := s.store.GetActiveMapSetID(sess.SessionID()); ok {
		t.Fatal("active set changed without a session_id")
	}

	for _, tc := range []struct {
		body any
		code string
	}{
		{map[string]any{"name": "   "}, "mapper.admin.invalid_map_set_name"},
		{map[string]any{"name": "a\x01b"}, "mapper.admin.invalid_map_set_name"},
		{map[string]any{"name": "x", "zone": "extra"}, "mapper.invalid_body"},
	} {
		resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/map-sets", s.apiToken, tc.body)
		var got createMapSetResponse
		_ = json.Unmarshal([]byte(body), &got)
		if resp.StatusCode != http.StatusBadRequest || got.ErrorCode != tc.code || got.Error == "" {
			t.Fatalf("%v: status=%d body=%s, want 400 %s", tc.body, resp.StatusCode, body, tc.code)
		}
	}
	if sets, _ := s.store.ListMapSets(); len(sets) != 1 {
		t.Fatalf("map sets = %d, want only the one valid create", len(sets))
	}

	// A bad session id keeps the created set and reports why it is not active.
	resp, body = doJSON(t, http.MethodPost, ts.URL+"/api/map-sets", s.apiToken, map[string]any{"name": "Orphan", "session_id": 987654})
	_ = json.Unmarshal([]byte(body), &out)
	if resp.StatusCode != http.StatusOK || out.ActivationErrorCode != "mapper.admin.session_not_found" {
		t.Fatalf("status=%d body=%s, want 200 with activation error", resp.StatusCode, body)
	}
}

func TestMCPMapSetCreate(t *testing.T) {
	s, sess := setupMcpTestServer(t)

	res := callTool(t, s, "mud_map_set_create", `{"name":"  "}`)
	if res["isError"] != true {
		t.Fatalf("blank name must be a soft error: %v", res)
	}
	if sets, _ := s.store.ListMapSets(); len(sets) != 0 {
		t.Fatalf("a refused name created %d sets", len(sets))
	}

	res = callTool(t, s, "mud_map_set_create", `{"name":"Draft"}`)
	if res["isError"] == true {
		t.Fatalf("create errored: %q", toolText(t, res))
	}
	if _, ok, _ := s.store.GetActiveMapSetID(sess.SessionID()); ok {
		t.Fatal("activate=false must leave the active set alone")
	}

	res = callTool(t, s, "mud_map_set_create", fmt.Sprintf(`{"session_id":%d,"name":"Live","activate":true}`, sess.SessionID()))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "active map set") {
		t.Fatalf("create+activate: %q", text)
	}
	active, ok, _ := s.store.GetActiveMapSetID(sess.SessionID())
	set, err := s.store.GetMapSet(active)
	if !ok || err != nil || set.Name != "Live" || !set.Editable {
		t.Fatalf("active set = %+v ok=%v err=%v", set, ok, err)
	}
	res = callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Shore","x":0,"y":0,"l":0}`, sess.SessionID()))
	if res["isError"] == true {
		t.Fatalf("anchor on the new empty set: %q", toolText(t, res))
	}
}
