package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// GET /api/map-sets/{id}/knowledge?zone=: the map pane's per-zone knowledge
// markers. Only cells with knowledge or a bookmark, with or without a room;
// a death-trap mark alone is not knowledge; note and battle log are flags.
func TestMapZoneKnowledgeListsAnnotatedCellsOfOneZone(t *testing.T) {
	s, _, sid, setID := knowledgeSetup(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	// A bare death-trap mark in the zone is not listed.
	if status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Город","x":1,"y":1,"l":0,"dt":true}`); status != http.StatusOK || out["ok"] != true {
		t.Fatalf("map-cell-dt = %d %#v", status, out)
	}
	if status, _, raw := knowledgeRequest(t, ts, s.apiToken, http.MethodPatch, sid, "map-cell-knowledge",
		`{"zone":"Город","x":5,"y":5,"l":0,"battle_log":"две крысы, лёгкие"}`); status != http.StatusOK {
		t.Fatalf("PATCH = %d %s", status, raw)
	}

	get := func(zone string) (int, []map[string]any) {
		t.Helper()
		req, _ := newAuthenticatedRequest(http.MethodGet,
			fmt.Sprintf("%s/api/map-sets/%d/knowledge?zone=%s", ts.URL, setID, url.QueryEscape(zone)), nil, s.apiToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET knowledge: %v", err)
		}
		defer resp.Body.Close()
		var out []map[string]any
		if resp.StatusCode == http.StatusOK {
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatalf("decode: %v", err)
			}
		}
		return resp.StatusCode, out
	}

	status, cells := get("Город")
	if status != http.StatusOK || len(cells) != 3 {
		t.Fatalf("Город = %d %#v", status, cells)
	}
	byCoord := map[string]map[string]any{}
	for _, c := range cells {
		byCoord[fmt.Sprintf("%v,%v,%v", c["x"], c["y"], c["l"])] = c
	}
	if c := byCoord["5,5,0"]; c == nil || c["battle_log"] != true || c["note"] != false || c["hazard"] != "" {
		t.Fatalf("battle-log cell = %#v", c)
	}
	if c := byCoord["6,5,0"]; c == nil || c["note"] != true || c["strategy"] != "спросить про скидку" || c["favorite"] != false {
		t.Fatalf("shop cell = %#v", c)
	}
	// A bookmark on a cell with no room is still listed.
	if c := byCoord["9,9,0"]; c == nil || c["favorite"] != true || c["label"] != "Браслетный склад" {
		t.Fatalf("bookmark cell = %#v", c)
	}
	if _, ok := byCoord["1,1,0"]; ok {
		t.Fatalf("a bare death-trap mark is listed: %#v", cells)
	}
	if _, cells := get("Тракт"); len(cells) != 1 || cells[0]["hazard"] != "тролль требует пошлину" {
		t.Fatalf("Тракт = %#v", cells)
	}
	if status, cells := get("Нигде"); status != http.StatusOK || len(cells) != 0 {
		t.Fatalf("empty zone = %d %#v", status, cells)
	}
	if status, _ := get(""); status != http.StatusBadRequest {
		t.Fatalf("missing zone = %d", status)
	}
}
