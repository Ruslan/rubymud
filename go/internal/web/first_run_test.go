package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/firstrun"
	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// newFreshServer serves a database as migrations leave it: no sessions, no
// profiles, no first-run marker. desktop selects desktop mode; wizard enables
// the first-run wizard, as the desktop app does.
func newFreshServer(t *testing.T, desktop, wizard bool) *Server {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", uuid.New().String())), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewTestStore(db)
	s, err := NewWithWebListenerConfig(WebListenerConfig{
		CurrentAddr:       "127.0.0.1:9000",
		ConfiguredAddr:    DefaultWebListenAddr,
		ExternallyManaged: true,
		DesktopMode:       desktop,
	}, session.NewManager(store), store, t.TempDir(), BasicAuth{}, MCPConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if wizard {
		s.EnableFirstRunWizard()
	}
	return s
}

func bootPage(s *Server, path string) string {
	w := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Body.String()
}

func firstRunPost(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	return webAuthAdminRequest(t, s, http.MethodPost, "/api/first-run", body, "", "")
}

func expectNothingWritten(t *testing.T, s *Server) {
	t.Helper()
	sessions, _ := s.store.ListSessions()
	profiles, _ := s.store.ListProfiles()
	marker, _ := s.store.GetSetting(firstrun.MarkerSetting)
	lang, _ := s.store.GetSetting("language")
	if len(sessions) != 0 || len(profiles) != 0 || marker != "" || lang != "auto" {
		t.Fatalf("written: sessions=%d profiles=%d marker=%q language=%q", len(sessions), len(profiles), marker, lang)
	}
}

const wizardFlag = "window.APP_FIRST_RUN_WIZARD=true"

// The page offers the wizard only with the wizard enabled, on a fresh
// database with no marker.
func TestFirstRunWizardBootData(t *testing.T) {
	if page := bootPage(newFreshServer(t, true, true), "/"); !strings.Contains(page, wizardFlag) {
		t.Fatalf("fresh desktop page lacks the wizard: %.400s", page)
	}
	if page := bootPage(newFreshServer(t, true, false), "/"); strings.Contains(page, "APP_FIRST_RUN_WIZARD") {
		t.Fatal("wizard offered without being enabled")
	}
	if page := bootPage(newFreshServer(t, false, false), "/"); strings.Contains(page, "APP_FIRST_RUN_WIZARD") {
		t.Fatal("mudhost page offers the wizard")
	}

	marked := newFreshServer(t, true, true)
	if err := marked.store.SetSetting(firstrun.MarkerSetting, "rmud"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bootPage(marked, "/"), "APP_FIRST_RUN_WIZARD") {
		t.Fatal("wizard offered with a marker")
	}

	used := newFreshServer(t, true, true)
	if _, err := used.store.CreateSession("Test Location", "test.invalid", 4000); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bootPage(used, "/"), "APP_FIRST_RUN_WIZARD") {
		t.Fatal("wizard offered on a database in use")
	}
}

func TestFirstRunAppliesEachChoice(t *testing.T) {
	t.Run("rmud", func(t *testing.T) {
		s := newFreshServer(t, true, true)
		if w := firstRunPost(t, s, `{"preset":"rmud","language":"ru"}`); w.Code != http.StatusNoContent {
			t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
		}
		sessions, _ := s.store.ListSessions()
		if len(sessions) != 1 || sessions[0].Name != "RMUD" || sessions[0].MudHost != "rmud.org" {
			t.Fatalf("sessions = %+v", sessions)
		}
		page := bootPage(s, "/")
		if strings.Contains(page, "APP_FIRST_RUN_WIZARD") || !strings.Contains(page, "window.APP_FIRST_RUN_HINT=") || !strings.Contains(page, `<html lang="ru">`) {
			t.Fatalf("page after RMUD: %.400s", page)
		}
		if s.mapperLanguage() != appi18n.Russian {
			t.Fatal("mapper language not switched to ru")
		}
	})
	t.Run("custom", func(t *testing.T) {
		s := newFreshServer(t, true, true)
		w := firstRunPost(t, s, `{"preset":"custom","language":"en","server":{"name":"Test Location","host":"test.invalid","port":4000,"initial_commands":"look","mccp":false,"mapper_format":""}}`)
		if w.Code != http.StatusNoContent {
			t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
		}
		sessions, _ := s.store.ListSessions()
		if len(sessions) != 1 || sessions[0].Name != "Test Location" || sessions[0].MudHost != "test.invalid" ||
			sessions[0].MudPort != 4000 || sessions[0].InitialCommands != "look" || sessions[0].MCCPEnabled != 0 {
			t.Fatalf("sessions = %+v", sessions)
		}
		page := bootPage(s, "/")
		if strings.Contains(page, "APP_FIRST_RUN_WIZARD") || strings.Contains(page, "APP_FIRST_RUN_HINT") {
			t.Fatalf("page after custom: %.400s", page)
		}
		if marker, _ := s.store.GetSetting(firstrun.MarkerSetting); marker != "custom" {
			t.Fatalf("marker = %q", marker)
		}
	})
	t.Run("empty", func(t *testing.T) {
		s := newFreshServer(t, true, true)
		if w := firstRunPost(t, s, `{"preset":"empty","language":"ru"}`); w.Code != http.StatusNoContent {
			t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
		}
		sessions, _ := s.store.ListSessions()
		marker, _ := s.store.GetSetting(firstrun.MarkerSetting)
		if len(sessions) != 0 || marker != "empty" || strings.Contains(bootPage(s, "/"), "APP_FIRST_RUN_WIZARD") {
			t.Fatalf("sessions=%+v marker=%q", sessions, marker)
		}
	})
}

// A refused request names the problem and writes nothing.
func TestFirstRunRefusesInvalidRequests(t *testing.T) {
	s := newFreshServer(t, true, true)
	for _, tc := range []struct {
		body         string
		code         int
		error, field string
	}{
		{`{"preset":"custom","language":"en","server":{"name":"Test Location","host":"","port":4000}}`, 400, "host_required", "host"},
		{`{"preset":"custom","language":"en","server":{"name":"Test Location","host":"test.invalid","port":0}}`, 400, "port_range", "port"},
		{`{"preset":"custom","language":"en","server":{"name":"Test Location","host":"test.invalid","port":70000}}`, 400, "port_range", "port"},
		{`{"preset":"custom","language":"en","server":{"name":"` + strings.Repeat("n", firstrun.MaxNameRunes+1) + `","host":"test.invalid","port":4000}}`, 400, "name_too_long", "name"},
		{`{"preset":"custom","language":"en","server":{"name":"Test Location","host":"test.invalid","port":4000,"mapper_format":"db:1"}}`, 400, "format_unknown", "mapper_format"},
		{`{"preset":"nope","language":"en"}`, 400, "unknown_preset", "preset"},
		{`{"preset":"empty","language":"fr"}`, 400, "invalid_language", "language"},
		{`{"preset":"empty","language":"en","extra":1}`, 400, "invalid_request", ""},
		{`{"preset":"empty","language":"en"} {}`, 400, "invalid_request", ""},
		{`not json`, 400, "invalid_request", ""},
	} {
		w := firstRunPost(t, s, tc.body)
		var got firstRunErrorJSON
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != tc.code || got.Error != tc.error || got.Field != tc.field {
			t.Fatalf("%s: %d %+v, want %d %s/%s", tc.body, w.Code, got, tc.code, tc.error, tc.field)
		}
	}
	expectNothingWritten(t, s)
	if !strings.Contains(bootPage(s, "/"), wizardFlag) {
		t.Fatal("refused requests ended the wizard")
	}
}

// Like the other mutating endpoints: token, JSON body and same origin.
func TestFirstRunRequiresTokenJSONAndSameOrigin(t *testing.T) {
	s := newFreshServer(t, true, true)
	body := `{"preset":"empty","language":"en"}`

	req := httptest.NewRequest(http.MethodPost, "/api/first-run", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/first-run", strings.NewReader(body))
	req.Header.Set("X-Session-Token", s.apiToken)
	req.Header.Set("Content-Type", "text/plain")
	w = httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/first-run", strings.NewReader(body))
	req.Header.Set("X-Session-Token", s.apiToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.test.invalid")
	w = httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", w.Code)
	}
	expectNothingWritten(t, s)
}

// Once a marker exists the endpoint refuses and changes nothing.
func TestFirstRunRefusesOnceDone(t *testing.T) {
	s := newFreshServer(t, true, true)
	if w := firstRunPost(t, s, `{"preset":"empty","language":"ru"}`); w.Code != http.StatusNoContent {
		t.Fatalf("first: %d", w.Code)
	}
	w := firstRunPost(t, s, `{"preset":"rmud","language":"en"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"first_run_done"`) {
		t.Fatalf("second: %d %s", w.Code, w.Body.String())
	}
	sessions, _ := s.store.ListSessions()
	lang, _ := s.store.GetSetting("language")
	if len(sessions) != 0 || lang != "ru" {
		t.Fatalf("second request changed the database: sessions=%d language=%q", len(sessions), lang)
	}

	// A v0.3.0 database: marker already there before the server started.
	old := newFreshServer(t, true, true)
	if err := old.store.SetSetting(firstrun.MarkerSetting, "rmud"); err != nil {
		t.Fatal(err)
	}
	if w := firstRunPost(t, old, `{"preset":"empty","language":"en"}`); w.Code != http.StatusConflict {
		t.Fatalf("v0.3.0 marker: %d", w.Code)
	}
}

// mudhost does not enable the wizard: the endpoint does not exist there,
// not even on a fresh database.
func TestFirstRunIsNotFoundInMudhostMode(t *testing.T) {
	for name, s := range map[string]*Server{
		"fresh mudhost":        newFreshServer(t, false, false),
		"desktop without hook": newFreshServer(t, true, false),
	} {
		if w := firstRunPost(t, s, `{"preset":"rmud","language":"ru"}`); w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", name, w.Code)
		}
		expectNothingWritten(t, s)
	}
}
