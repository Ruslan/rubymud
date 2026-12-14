package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"rubymud/go/internal/firstrun"
	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/session"
)

// useSystemLocale stands in for the startup detection (InitSystemLocale) for
// one test. Call it before building the server: the server snapshots the
// effective locale when it starts, as it does after the real detection.
func useSystemLocale(t *testing.T, locale appi18n.Locale) {
	t.Helper()
	previous := appi18n.SystemLocale()
	appi18n.SetSystemLocale(locale)
	t.Cleanup(func() { appi18n.SetSystemLocale(previous) })
}

type languageEvents struct {
	mu     sync.Mutex
	events []string
}

func (e *languageEvents) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}

func watchLanguageEvents(sess *session.Session) *languageEvents {
	events := &languageEvents{}
	sess.AttachClient("language-events", func(msg session.ServerMsg) error {
		if msg.Type == "app_language_changed" {
			events.mu.Lock()
			events.events = append(events.events, msg.AppLanguage)
			events.mu.Unlock()
		}
		return nil
	})
	return events
}

func appSettingsRequest(t *testing.T, s *Server, method, body string) (int, appSettingsJSON) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/app/settings", reader)
	req.Header.Set("X-Session-Token", s.apiToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, req)
	var payload appSettingsJSON
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode %s: %v (%s)", method, err, w.Body.String())
		}
	}
	return w.Code, payload
}

func bootHTML(t *testing.T, s *Server, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Body.String()
}

// An unset language is auto: GET says so, and the page, the mapper copy and
// the settings payload all use the system locale.
func TestUnsetLanguageIsAutoAndResolvesToTheSystem(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s, _ := setupTestServer(t)
	// A database that never had the setting (none seeded it).
	if err := s.store.DB().Exec(`DELETE FROM app_settings WHERE "key" = 'language'`).Error; err != nil {
		t.Fatalf("delete language: %v", err)
	}
	code, got := appSettingsRequest(t, s, http.MethodGet, "")
	if code != http.StatusOK || got.Language != "auto" || got.LanguageEffective != "ru" || got.LanguageSystem != "ru" {
		t.Fatalf("GET = %d %+v, want auto resolving to ru", code, got)
	}
	if err := s.store.SetSetting(appi18n.LanguageSettingKey, ""); err != nil {
		t.Fatal(err)
	}
	if _, got = appSettingsRequest(t, s, http.MethodGet, ""); got.Language != "auto" || got.LanguageEffective != "ru" {
		t.Fatalf("empty value: GET = %+v, want auto/ru", got)
	}
	for _, path := range []string{"/", "/settings"} {
		html := bootHTML(t, s, path)
		if !strings.Contains(html, `window.APP_LANGUAGE="ru"`) || !strings.Contains(html, `<html lang="ru">`) {
			t.Fatalf("GET %s boot is not the system's ru", path)
		}
	}
}

// A new database stores auto; the server starts in the system language.
func TestNewDatabaseFollowsTheSystemLanguage(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s, _ := setupTestServer(t)
	if stored, _ := s.store.GetSetting(appi18n.LanguageSettingKey); stored != "auto" {
		t.Fatalf("stored = %q, want auto", stored)
	}
	if s.mapperLanguage() != appi18n.Russian {
		t.Fatalf("mapper snapshot = %q, want ru", s.mapperLanguage())
	}
}

// An explicit choice is kept whatever the system says.
func TestExplicitLanguageIgnoresTheSystem(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s, _ := setupTestServer(t)
	if err := s.store.SetSetting(appi18n.LanguageSettingKey, "en"); err != nil {
		t.Fatal(err)
	}
	if _, got := appSettingsRequest(t, s, http.MethodGet, ""); got.Language != "en" || got.LanguageEffective != "en" || got.LanguageSystem != "ru" {
		t.Fatalf("GET = %+v, want en/en with system ru", got)
	}
	if html := bootHTML(t, s, "/"); !strings.Contains(html, `window.APP_LANGUAGE="en"`) {
		t.Fatal("explicit en did not win over the system's ru")
	}
}

// PUT auto stores auto and broadcasts only when the effective locale moves.
func TestPutAutoBroadcastsOnlyAnEffectiveChange(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s, sess := setupTestServer(t)
	events := watchLanguageEvents(sess)

	// auto (ru) → en: a change.
	code, got := appSettingsRequest(t, s, http.MethodPut, `{"language":"en"}`)
	if code != http.StatusOK || got.Language != "en" || got.LanguageEffective != "en" {
		t.Fatalf("PUT en = %d %+v", code, got)
	}
	// en → auto, which is ru here: a change back.
	code, got = appSettingsRequest(t, s, http.MethodPut, `{"language":"auto"}`)
	if code != http.StatusOK || got.Language != "auto" || got.LanguageEffective != "ru" || got.LanguageSystem != "ru" {
		t.Fatalf("PUT auto = %d %+v", code, got)
	}
	if stored, _ := s.store.GetSetting(appi18n.LanguageSettingKey); stored != "auto" {
		t.Fatalf("stored = %q, want auto", stored)
	}
	if s.mapperLanguage() != appi18n.Russian {
		t.Fatalf("mapper snapshot = %q, want ru", s.mapperLanguage())
	}
	// auto (ru) → ru and ru → auto: the stored value changes, the effective
	// locale does not, so nothing is broadcast.
	for _, body := range []string{`{"language":"ru"}`, `{"language":"auto"}`} {
		if code, _ := appSettingsRequest(t, s, http.MethodPut, body); code != http.StatusOK {
			t.Fatalf("PUT %s = %d", body, code)
		}
	}
	if got := events.list(); len(got) != 2 || got[0] != "en" || got[1] != "ru" {
		t.Fatalf("broadcasts = %v, want [en ru]", got)
	}

	// Invalid values are still refused and change nothing.
	for _, body := range []string{`{"language":"de"}`, `{"language":""}`, `{"language":"system"}`} {
		if code, _ := appSettingsRequest(t, s, http.MethodPut, body); code != http.StatusBadRequest {
			t.Fatalf("PUT %s = %d, want 400", body, code)
		}
	}
	if stored, _ := s.store.GetSetting(appi18n.LanguageSettingKey); stored != "auto" {
		t.Fatalf("stored after refused PUTs = %q, want auto", stored)
	}
}

// With an English system, auto and en are the same locale: no broadcast.
func TestPutAutoOnAnEnglishSystemIsSilent(t *testing.T) {
	useSystemLocale(t, appi18n.English)
	s, sess := setupTestServer(t)
	events := watchLanguageEvents(sess)
	for _, body := range []string{`{"language":"en"}`, `{"language":"auto"}`} {
		if code, _ := appSettingsRequest(t, s, http.MethodPut, body); code != http.StatusOK {
			t.Fatalf("PUT %s = %d", body, code)
		}
	}
	if got := events.list(); len(got) != 0 {
		t.Fatalf("broadcasts = %v, want none", got)
	}
}

// The wizard page starts in the system language and may keep auto.
func TestFirstRunWizardKeepsAuto(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s := newFreshServer(t, true, true)
	html := bootHTML(t, s, "/")
	if !strings.Contains(html, wizardFlag) || !strings.Contains(html, `window.APP_SYSTEM_LANGUAGE="ru"`) {
		t.Fatalf("wizard boot lacks the system language")
	}
	if w := firstRunPost(t, s, `{"preset":"empty","language":"auto"}`); w.Code != http.StatusNoContent {
		t.Fatalf("POST auto = %d %s", w.Code, w.Body.String())
	}
	if stored, _ := s.store.GetSetting(firstrun.LanguageSetting); stored != "auto" {
		t.Fatalf("stored = %q, want auto", stored)
	}
	if s.mapperLanguage() != appi18n.Russian {
		t.Fatalf("mapper snapshot = %q, want ru", s.mapperLanguage())
	}
	if html := bootHTML(t, s, "/"); strings.Contains(html, "APP_SYSTEM_LANGUAGE") || !strings.Contains(html, `window.APP_LANGUAGE="ru"`) {
		t.Fatalf("after setup the page should be plain ru")
	}
}

// The wizard's auto replaces an explicit language that resolves differently:
// the cached locale follows and open tabs get one live event.
func TestFirstRunAutoOverExplicitLanguageBroadcastsTheSystemLocale(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s := newFreshServer(t, true, true)
	// The instance runs in explicit English (set the way Settings does).
	if code, got := appSettingsRequest(t, s, http.MethodPut, `{"language":"en"}`); code != http.StatusOK || got.LanguageEffective != "en" {
		t.Fatalf("PUT en = %d %+v", code, got)
	}
	if s.mapperLanguage() != appi18n.English {
		t.Fatalf("mapper snapshot before = %q, want en", s.mapperLanguage())
	}
	events := &languageEvents{}
	listener := s.manager.AddListener(0, func(msg session.ServerMsg) error {
		if msg.Type == "app_language_changed" {
			events.mu.Lock()
			events.events = append(events.events, msg.AppLanguage)
			events.mu.Unlock()
		}
		return nil
	})
	defer listener.Remove()

	if w := firstRunPost(t, s, `{"preset":"empty","language":"auto"}`); w.Code != http.StatusNoContent {
		t.Fatalf("POST auto = %d %s", w.Code, w.Body.String())
	}
	if s.mapperLanguage() != appi18n.Russian {
		t.Fatalf("mapper snapshot = %q, want the system's ru", s.mapperLanguage())
	}
	if got := events.list(); len(got) != 1 || got[0] != "ru" {
		t.Fatalf("broadcasts = %v, want [ru]", got)
	}
}

// Picking the other language in the wizard pins it.
func TestFirstRunWizardPinsAnotherLanguage(t *testing.T) {
	useSystemLocale(t, appi18n.Russian)
	s := newFreshServer(t, true, true)
	if w := firstRunPost(t, s, `{"preset":"empty","language":"en"}`); w.Code != http.StatusNoContent {
		t.Fatalf("POST en = %d %s", w.Code, w.Body.String())
	}
	if stored, _ := s.store.GetSetting(firstrun.LanguageSetting); stored != "en" {
		t.Fatalf("stored = %q, want en", stored)
	}
	if s.mapperLanguage() != appi18n.English {
		t.Fatalf("mapper snapshot = %q, want en", s.mapperLanguage())
	}
}
