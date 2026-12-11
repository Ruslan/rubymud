package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

type importActivationResponse struct {
	ID                  int64          `json:"id"`
	ActiveSessionID     *int64         `json:"active_session_id"`
	ActivationError     string         `json:"activation_error"`
	ActivationErrorCode string         `json:"activation_error_code"`
	ActivationErrorArgs map[string]any `json:"activation_error_args"`
}

// postMapImport uploads a synthetic one-zone archive. sessionField==nil sends
// no session_id field at all; otherwise its value is sent verbatim.
func postMapImport(t *testing.T, baseURL, token string, sessionField *string) importActivationResponse {
	t.Helper()
	zipData := buildTestZip(t, map[string][]byte{
		"Test Glade.mm2": append(buildMinimalTPF0Room(t, 1, "Glade Gate"), buildMinimalTPF0Room(t, 2, "Glade Well")...),
	})
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("archive", "glade.zip")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	fw.Write(zipData)
	if sessionField != nil {
		if err := mw.WriteField("session_id", *sessionField); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
	}
	mw.Close()
	req, err := newAuthenticatedRequest(http.MethodPost, baseURL+"/api/map-sets/import", &body, token)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST import: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import status = %d, want 200 (a failed activation must not fail the import)", resp.StatusCode)
	}
	var out importActivationResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.ID <= 0 {
		t.Fatalf("import response %+v, want a new map set id", out)
	}
	return out
}

type noticeRecorder struct {
	mu    sync.Mutex
	types []string
}

func (r *noticeRecorder) attach(sess *session.Session) {
	sess.AttachClient("import activation observer", func(msg session.ServerMsg) error {
		r.mu.Lock()
		r.types = append(r.types, msg.Type)
		r.mu.Unlock()
		return nil
	})
}

func (r *noticeRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.types...)
}

func indexOf(values []string, want string) int {
	for i, v := range values {
		if v == want {
			return i
		}
	}
	return -1
}

func lastIndexOf(values []string, want string) int {
	for i := len(values) - 1; i >= 0; i-- {
		if values[i] == want {
			return i
		}
	}
	return -1
}

func TestRESTImportActivatesSetForRequestedLiveSession(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	var rec noticeRecorder
	rec.attach(sess)

	field := itoa(sess.SessionID())
	out := postMapImport(t, ts.URL, s.apiToken, &field)

	if out.ActiveSessionID == nil || *out.ActiveSessionID != sess.SessionID() || out.ActivationError != "" {
		t.Fatalf("response = %+v, want active_session_id=%d and no activation error", out, sess.SessionID())
	}
	got, ok, err := s.store.GetActiveMapSetID(sess.SessionID())
	if err != nil || !ok || got != out.ID {
		t.Fatalf("active map set = %d ok=%v err=%v, want imported %d", got, ok, err, out.ID)
	}
	// The live tracker was reloaded onto the imported set (same path as the
	// Settings → Sessions switch).
	sess.WithMapTracker(func(tracker *mapper.Tracker) {
		if tracker.Index() == nil {
			t.Fatal("live tracker has no index after import activation")
		}
	})
	notices := rec.snapshot()
	pos := indexOf(notices, "room_position")
	changed := lastIndexOf(notices, "map_sets_changed")
	if pos < 0 {
		t.Fatalf("notices = %v, want the active-set switch's room_position broadcast", notices)
	}
	// Open tabs re-read the active set on map_sets_changed, so it must come
	// after the activation committed.
	if changed < pos {
		t.Fatalf("notices = %v, want map_sets_changed after the activation's room_position", notices)
	}
}

func TestRESTImportWithoutSessionLeavesActiveSetUnchanged(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	before, err := s.store.CreateMapSet(storage.MapSetInput{
		Name:  "already active",
		Rooms: []storage.Room{{Zone: "Test Field", Hint: "Field Post", EDirs: "[]", Doors: "[]"}},
	})
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	if err := s.store.SetActiveMapSetID(sess.SessionID(), before); err != nil {
		t.Fatalf("SetActiveMapSetID: %v", err)
	}

	for _, field := range []*string{nil, ptrTo("")} {
		out := postMapImport(t, ts.URL, s.apiToken, field)
		if out.ActiveSessionID != nil || out.ActivationError != "" {
			t.Fatalf("response = %+v, want no activation without a session", out)
		}
		got, ok, err := s.store.GetActiveMapSetID(sess.SessionID())
		if err != nil || !ok || got != before {
			t.Fatalf("active map set = %d ok=%v err=%v, want unchanged %d", got, ok, err, before)
		}
	}
}

func TestRESTImportKeepsSetWhenActivationFails(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	cases := []struct {
		field string
		code  string
	}{
		{"not-a-number", "mapper.invalid_session_id"},
		{"0", "mapper.invalid_session_id"},
		{"-4", "mapper.invalid_session_id"},
		{"987654", "mapper.admin.session_not_found"},
	}
	for i, tc := range cases {
		out := postMapImport(t, ts.URL, s.apiToken, &tc.field)
		if out.ActiveSessionID != nil {
			t.Fatalf("%q: response = %+v, want no active_session_id", tc.field, out)
		}
		if out.ActivationErrorCode != tc.code || out.ActivationError == "" {
			t.Fatalf("%q: activation error = %q (%q), want code %q", tc.field, out.ActivationError, out.ActivationErrorCode, tc.code)
		}
		sets, err := s.store.ListMapSets()
		if err != nil || len(sets) != i+1 {
			t.Fatalf("%q: map sets = %d err=%v, want the import kept (%d)", tc.field, len(sets), err, i+1)
		}
		if _, ok, err := s.store.GetActiveMapSetID(sess.SessionID()); err != nil || ok {
			t.Fatalf("%q: active map set ok=%v err=%v, want still none", tc.field, ok, err)
		}
	}
}

func TestRESTImportActivatesSetForOfflineSession(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline, err := s.store.CreateSession("offline", "127.0.0.1", 1)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, live := s.manager.GetSession(offline.ID); live {
		t.Fatal("fixture session unexpectedly live")
	}

	field := itoa(offline.ID)
	out := postMapImport(t, ts.URL, s.apiToken, &field)
	if out.ActiveSessionID == nil || *out.ActiveSessionID != offline.ID {
		t.Fatalf("response = %+v, want active_session_id=%d", out, offline.ID)
	}
	got, ok, err := s.store.GetActiveMapSetID(offline.ID)
	if err != nil || !ok || got != out.ID {
		t.Fatalf("active map set = %d ok=%v err=%v, want imported %d", got, ok, err, out.ID)
	}
}

func ptrTo[T any](v T) *T { return &v }
