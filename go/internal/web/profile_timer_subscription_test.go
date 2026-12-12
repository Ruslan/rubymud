package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

func postTimerSubscription(t *testing.T, s *Server, profileID int64, timer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/profiles/%d/timers/%s/subscriptions", profileID, timer), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", s.apiToken)
	rec := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(rec, req)
	return rec
}

// A subscription belongs to a timer the profile declares
// (profile_timer_subscriptions references profile_timers). The Settings UI only
// offers subscriptions inside a declared timer, so a POST for an undeclared one
// comes from a stale page (the timer was deleted elsewhere) or a direct API
// call: it is a missing parent, answered 404 with a message the UI's alert can
// show, never a 500 foreign-key error or an orphan row.
func TestProfileTimerSubscriptionRequiresADeclaredTimer(t *testing.T) {
	s, _ := setupTestServer(t)
	profiles, err := s.store.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v %v", profiles, err)
	}
	pid := profiles[0].ID

	rec := postTimerSubscription(t, s, pid, "ghost", `{"second":5,"command":"look"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("undeclared timer: status %d (%s), want 404", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"ghost"`) || !strings.Contains(rec.Body.String(), "not declared") {
		t.Fatalf("undeclared timer: message %q should name the timer and say it is not declared", rec.Body.String())
	}
	subs, err := s.store.GetProfileTimerSubscriptions(pid, "ghost")
	if err != nil || len(subs) != 0 {
		t.Fatalf("undeclared timer left rows: %+v %v", subs, err)
	}

	if err := s.store.SaveProfileTimer(storage.ProfileTimer{ProfileID: pid, Name: "herb", CycleMS: 30000, RepeatMode: "repeating"}); err != nil {
		t.Fatalf("SaveProfileTimer: %v", err)
	}
	rec = postTimerSubscription(t, s, pid, "herb", `{"second":5,"command":"look"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("declared timer: status %d (%s), want 200", rec.Code, rec.Body.String())
	}
	subs, err = s.store.GetProfileTimerSubscriptions(pid, "herb")
	if err != nil || len(subs) != 1 || subs[0].Command != "look" {
		t.Fatalf("declared timer subscriptions: %+v %v", subs, err)
	}
}
