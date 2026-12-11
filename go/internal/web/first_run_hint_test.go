package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A first-run hint saved by a desktop preset reaches the page in the app
// language (English fallback); without one the boot data has none.
func TestBootDataCarriesLocalizedFirstRunHint(t *testing.T) {
	s, _ := setupTestServer(t)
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
	if err := s.store.SetSetting(FirstRunHintSetting, `{"en":"Walk"}`); err != nil {
		t.Fatal(err)
	}
	if got := page(); !strings.Contains(got, `window.APP_FIRST_RUN_HINT="Walk"`) {
		t.Fatalf("no English fallback: %.400s", got)
	}
}
