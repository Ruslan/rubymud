package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A first-run hint saved by a desktop preset reaches the desktop app's page
// in the app language (English fallback); without one the boot data has none.
func TestBootDataCarriesLocalizedFirstRunHint(t *testing.T) {
	s, _ := newDesktopTestServer(t)
	page := func() string {
		w := httptest.NewRecorder()
		s.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		return w.Body.String()
	}
	if strings.Contains(page(), "APP_FIRST_RUN_HINT") {
		t.Fatal("hint in boot data without a saved hint")
	}
	if err := s.store.SetSetting(FirstRunHintSetting, `{"en":"Walk: <arrows>","ru":"Ходьба: стрелки"}`); err != nil {
		t.Fatal(err)
	}
	if got := page(); !strings.Contains(got, "window.APP_FIRST_RUN_HINT=\"Walk: \\u003carrows\\u003e\"") {
		t.Fatalf("English hint missing or unescaped: %.400s", got)
	}
	if err := s.store.SetSetting("language", "ru"); err != nil {
		t.Fatal(err)
	}
	if got := page(); !strings.Contains(got, `window.APP_FIRST_RUN_HINT="Ходьба: стрелки"`) {
		t.Fatalf("Russian hint missing: %.400s", got)
	}
	if strings.Contains(page(), "APP_FIRST_RUN_KEY_MAP") {
		t.Fatal("key map in boot data without a saved key map")
	}
	for value, want := range map[string]string{
		"/rmud-keys-mac.svg":           `window.APP_FIRST_RUN_KEY_MAP="/rmud-keys-mac.svg"`,
		"https://example.com/keys.svg": "",
		"//example.com/keys.svg":       "",
		"javascript:alert(1)":          "",
		"/rmud-keys\tmac.svg":          "", // control characters
		"/rmud-keys\nmac.svg":          "",
		"/rmud-keys\x00.svg":           "",
		"/rmud-keys\x1b.svg":           "",
		"/rmud-keys\x7f.svg":           "",
	} {
		if err := s.store.SetSetting(FirstRunKeyMapSetting, value); err != nil {
			t.Fatal(err)
		}
		got := page()
		if want != "" && !strings.Contains(got, want) {
			t.Fatalf("key map %q missing: %.400s", value, got)
		}
		if want == "" && strings.Contains(got, "APP_FIRST_RUN_KEY_MAP") {
			t.Fatalf("unsafe key map %q reached the page", value)
		}
	}
	if err := s.store.SetSetting(FirstRunHintSetting, `{"en":"Walk"}`); err != nil {
		t.Fatal(err)
	}
	if got := page(); !strings.Contains(got, `window.APP_FIRST_RUN_HINT="Walk"`) {
		t.Fatalf("no English fallback: %.400s", got)
	}
}

// The hint names the desktop app's Mac keys. A database carried from the app
// to mudhost keeps the setting, but a browser page must not show it.
func TestBrowserBootDataHasNoFirstRunHint(t *testing.T) {
	s, _ := setupTestServer(t)
	if err := s.store.SetSetting(FirstRunHintSetting, `{"en":"Walk: fn+shift+arrows"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetSetting(FirstRunKeyMapSetting, "/rmud-keys-mac.svg"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/settings"} {
		w := httptest.NewRecorder()
		s.httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if body := w.Body.String(); strings.Contains(body, "APP_FIRST_RUN_HINT") || strings.Contains(body, "APP_FIRST_RUN_KEY_MAP") {
			t.Fatalf("%s: browser boot data carries the desktop first-run hint: %.400s", path, body)
		}
	}
}
