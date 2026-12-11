package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The game page decides whether to coach a new player to the connect pill
// from the session list: last_connected_at is null until the session has
// connected once, and set from then on.
func TestListSessionsReportsLastConnectedAt(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	fresh, err := s.store.CreateSession("test location", "127.0.0.1", 4099)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	lastConnected := func() (json.RawMessage, bool) {
		t.Helper()
		req, err := newAuthenticatedRequest(http.MethodGet, ts.URL+"/api/sessions", nil, s.apiToken)
		if err != nil {
			t.Fatalf("newAuthenticatedRequest: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /api/sessions: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/sessions status = %d, want 200", resp.StatusCode)
		}
		var sessions []map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&sessions); err != nil {
			t.Fatalf("decode sessions: %v", err)
		}
		for _, sess := range sessions {
			var id int64
			if err := json.Unmarshal(sess["id"], &id); err != nil {
				t.Fatalf("decode id: %v", err)
			}
			if id == fresh.ID {
				raw, ok := sess["last_connected_at"]
				return raw, ok
			}
		}
		t.Fatalf("session %d missing from /api/sessions", fresh.ID)
		return nil, false
	}

	raw, ok := lastConnected()
	if !ok {
		t.Fatal("last_connected_at key missing for a never-connected session")
	}
	if string(raw) != "null" {
		t.Fatalf("never-connected last_connected_at = %s, want null", raw)
	}

	if err := s.store.MarkSessionConnected(fresh.ID); err != nil {
		t.Fatalf("MarkSessionConnected: %v", err)
	}
	if err := s.store.MarkSessionDisconnected(fresh.ID); err != nil {
		t.Fatalf("MarkSessionDisconnected: %v", err)
	}
	raw, ok = lastConnected()
	if !ok || string(raw) == "null" {
		t.Fatalf("last_connected_at after a connect = %s (present %v), want a timestamp", raw, ok)
	}
	var stamp string
	if err := json.Unmarshal(raw, &stamp); err != nil || stamp == "" {
		t.Fatalf("last_connected_at = %s, want a non-empty timestamp string (err %v)", raw, err)
	}
}
