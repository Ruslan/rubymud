package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
)

type openCall struct{ kind, name, title, url string }

type fakeDesktopOpener struct{ calls []openCall }

func (f *fakeDesktopOpener) OpenWindow(name, title, url string) error {
	f.calls = append(f.calls, openCall{"window", name, title, url})
	return nil
}

func (f *fakeDesktopOpener) OpenBrowser(url string) error {
	f.calls = append(f.calls, openCall{kind: "browser", url: url})
	return nil
}

func newDesktopTestServer(t *testing.T) (*Server, *fakeDesktopOpener) {
	t.Helper()
	base, _ := setupTestServer(t)
	s, err := NewWithWebListenerConfig(WebListenerConfig{
		CurrentAddr:       "127.0.0.1:9000",
		ConfiguredAddr:    DefaultWebListenAddr,
		ExternallyManaged: true,
		DesktopMode:       true,
	}, base.manager, base.store, t.TempDir(), BasicAuth{}, MCPConfig{})
	if err != nil {
		t.Fatalf("NewWithWebListenerConfig: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	opener := &fakeDesktopOpener{}
	s.SetDesktopOpener(opener)
	return s, opener
}

// The desktop window (a Wails WebView) ignores window.open and target=_blank.
// The UI asks the server instead: app pages open in a native window, other
// http(s) pages and downloads in the system browser, anything else is refused.
func TestDesktopOpenRoutesAppPagesExternalLinksAndDownloads(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	for _, tc := range []struct {
		body string
		want openCall
	}{
		{`{"url":"/settings","name":"settings","target":"window"}`,
			openCall{"window", "settings", "RubyMUD Settings", "http://127.0.0.1:9000/settings"}},
		{`{"url":"http://127.0.0.1:9000/settings#logs","name":"settings","target":"window"}`,
			openCall{"window", "settings", "RubyMUD Settings", "http://127.0.0.1:9000/settings#logs"}},
		{`{"url":"/","name":"","target":"window"}`,
			openCall{"window", "", "RubyMUD", "http://127.0.0.1:9000/"}},
		{`{"url":"https://example.com/wiki?q=1","target":"browser"}`,
			openCall{kind: "browser", url: "https://example.com/wiki?q=1"}},
		{`{"url":"http://example.org/","target":"browser"}`,
			openCall{kind: "browser", url: "http://example.org/"}},
	} {
		opener.calls = nil
		w := webAuthAdminRequest(t, s, http.MethodPost, "/api/desktop/open", tc.body, "", "")
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s: status = %d, body=%s", tc.body, w.Code, w.Body.String())
		}
		if len(opener.calls) != 1 || opener.calls[0] != tc.want {
			t.Fatalf("%s: opener calls = %+v, want %+v", tc.body, opener.calls, tc.want)
		}
	}
}

// The native Settings window carries the same title as the page's tab.
func TestDesktopOpenSettingsTitleFollowsLanguage(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	if err := s.store.SetSetting(appi18n.LanguageSettingKey, "ru"); err != nil {
		t.Fatal(err)
	}
	w := webAuthAdminRequest(t, s, http.MethodPost, "/api/desktop/open", `{"url":"/settings","name":"settings","target":"window"}`, "", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	want := openCall{"window", "settings", "Настройки RubyMUD", "http://127.0.0.1:9000/settings"}
	if len(opener.calls) != 1 || opener.calls[0] != want {
		t.Fatalf("opener calls = %+v, want %+v", opener.calls, want)
	}
}

func TestDesktopOpenRefusesJunk(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	for _, body := range []string{
		`{"url":"https://example.com/","target":"window"}`,   // external page in an app window
		`{"url":"http://127.0.0.2:9000/","target":"window"}`, // another origin
		`{"url":"//example.com/x","target":"window"}`,        // scheme-relative
		`{"url":"//example.com/x","target":"browser"}`,
		`{"url":"javascript:alert(1)","target":"browser"}`,
		`{"url":"file:///etc/passwd","target":"browser"}`,
		`{"url":"data:text/html,hi","target":"window"}`,
		`{"url":"mailto:a@example.com","target":"browser"}`,
		`{"url":"ftp://example.com/","target":"browser"}`,
		`{"url":"http://","target":"browser"}`,
		`{"url":"settings","target":"window"}`, // relative without a slash
		`{"url":"/\\example.com","target":"window"}`,
		`{"url":"","target":"browser"}`,
		`{"url":"/settings\tx","target":"window"}`, // control characters
		`{"url":"/settings\u001b[2J","target":"window"}`,
		`{"url":"https://example.com/\u0001","target":"browser"}`,
		`{"url":"https://example.com/\u007f","target":"browser"}`,
		`{"url":"/settings","target":"tab"}`,
		`{"url":"/settings","target":"window","extra":1}`,
		`not json`,
	} {
		w := webAuthAdminRequest(t, s, http.MethodPost, "/api/desktop/open", body, "", "")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body=%s", body, w.Code, w.Body.String())
		}
	}
	if len(opener.calls) != 0 {
		t.Fatalf("junk reached the opener: %+v", opener.calls)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/desktop/open", strings.NewReader(`{"url":"/settings","target":"window"}`))
	req.Header.Set("Content-Type", "application/json")
	noToken := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(noToken, req)
	if noToken.Code != http.StatusUnauthorized {
		t.Fatalf("without API token = %d, want 401", noToken.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/desktop/open", strings.NewReader(`{"url":"/settings","target":"window"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", s.apiToken)
	req.Header.Set("Origin", "http://evil.example")
	crossOrigin := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(crossOrigin, req)
	if crossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin = %d, want 403", crossOrigin.Code)
	}
	if len(opener.calls) != 0 {
		t.Fatalf("refused requests reached the opener: %+v", opener.calls)
	}
}

// The browser build has no opener: the endpoint does not exist and the boot
// data does not announce desktop mode, so the UI keeps window.open/_blank.
func TestDesktopOpenOnlyExistsInDesktopMode(t *testing.T) {
	s, _ := setupTestServer(t)
	w := webAuthAdminRequest(t, s, http.MethodPost, "/api/desktop/open", `{"url":"/settings","target":"window"}`, "", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("browser build /api/desktop/open = %d, want 404", w.Code)
	}
	page := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(page.Body.String(), "APP_DESKTOP") {
		t.Fatal("browser build boot data announces desktop mode")
	}

	desktop, _ := newDesktopTestServer(t)
	for _, path := range []string{"/", "/settings"} {
		page := httptest.NewRecorder()
		desktop.httpServer.Handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(page.Body.String(), "window.APP_DESKTOP=true") {
			t.Fatalf("desktop %s boot data lacks APP_DESKTOP: %.300s", path, page.Body.String())
		}
	}
}
