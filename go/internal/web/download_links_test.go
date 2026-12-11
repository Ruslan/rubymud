package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// openDownloadInBrowser asks the desktop server to hand a download to the
// system browser, the way SettingsApp does, and returns the URL the browser
// was given.
func openDownloadInBrowser(t *testing.T, s *Server, opener *fakeDesktopOpener, target string) *url.URL {
	t.Helper()
	opener.calls = nil
	body := `{"url":` + jsonString(target) + `,"target":"browser"}`
	w := webAuthAdminRequest(t, s, http.MethodPost, "/api/desktop/open", body, "", "")
	if w.Code != http.StatusNoContent || len(opener.calls) != 1 {
		t.Fatalf("desktop open %s: status = %d, calls = %+v, body=%s", target, w.Code, opener.calls, w.Body.String())
	}
	u, err := url.Parse(opener.calls[0].url)
	if err != nil {
		t.Fatalf("browser URL %q: %v", opener.calls[0].url, err)
	}
	return u
}

func jsonString(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

// getWithoutToken is what the system browser does with the URL: a plain GET
// with no X-Session-Token header.
func getWithoutToken(s *Server, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	w := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(w, req)
	return w
}

func TestDesktopDownloadInBrowserCarriesOneTimeLinkNotAPIToken(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	download := "/api/sessions/1/logs/download?from=2026-01-01T00%3A00%3A00Z&token=" + s.apiToken + "&tz=UTC"
	u := openDownloadInBrowser(t, s, opener, download)

	if strings.Contains(u.String(), s.apiToken) || u.Query().Has("token") {
		t.Fatalf("browser URL carries the API token: %s", u)
	}
	if u.Host != "127.0.0.1:9000" || u.Path != "/api/sessions/1/logs/download" {
		t.Fatalf("browser URL = %s, want the same download on this server", u)
	}
	if u.Query().Get("dl") == "" || u.Query().Get("from") != "2026-01-01T00:00:00Z" || u.Query().Get("tz") != "UTC" {
		t.Fatalf("browser URL query = %v, want from, tz and a one-time dl", u.Query())
	}

	first := getWithoutToken(s, http.MethodGet, u.RequestURI())
	if first.Code != http.StatusOK || !strings.Contains(first.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("first use: status = %d, disposition = %q, body=%s", first.Code, first.Header().Get("Content-Disposition"), first.Body.String())
	}
	if again := getWithoutToken(s, http.MethodGet, u.RequestURI()); again.Code != http.StatusUnauthorized {
		t.Fatalf("second use: status = %d, want 401", again.Code)
	}
}

func TestDesktopDownloadLinkIsBoundToItsRequest(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	download := "/api/sessions/1/logs/download?from=2026-01-01T00%3A00%3A00Z&tz=UTC"

	for name, mutate := range map[string]func(u *url.URL) string{
		"other query": func(u *url.URL) string {
			q := u.Query()
			q.Set("tz", "Europe/Moscow")
			return u.Path + "?" + q.Encode()
		},
		"other path": func(u *url.URL) string {
			return "/api/app/settings?dl=" + u.Query().Get("dl")
		},
		"added parameter": func(u *url.URL) string {
			return u.RequestURI() + "&to=2026-02-01T00%3A00%3A00Z"
		},
	} {
		u := openDownloadInBrowser(t, s, opener, download)
		if w := getWithoutToken(s, http.MethodGet, mutate(u)); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, w.Code)
		}
	}

	u := openDownloadInBrowser(t, s, opener, download)
	if w := getWithoutToken(s, http.MethodPost, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Errorf("POST with a download link: status = %d, want 401", w.Code)
	}
}

func TestDesktopDownloadLinkExpires(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	s.downloadLinks.now = func() time.Time { return now }
	u := openDownloadInBrowser(t, s, opener, "/api/sessions/1/logs/download?tz=UTC")
	now = now.Add(61 * time.Second)
	if w := getWithoutToken(s, http.MethodGet, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired link: status = %d, want 401", w.Code)
	}
}

// An app page sent to the browser never carries the token in its URL either.
func TestDesktopOpenInBrowserStripsTokenFromAppPages(t *testing.T) {
	s, opener := newDesktopTestServer(t)
	u := openDownloadInBrowser(t, s, opener, "/settings?token="+s.apiToken+"#logs")
	if strings.Contains(u.String(), s.apiToken) || u.Query().Has("dl") || u.Path != "/settings" || u.Fragment != "logs" {
		t.Fatalf("browser URL = %s", u)
	}
}
