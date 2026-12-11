package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"rubymud/go/internal/updatecheck"
)

// fakeReleases answers the GitHub latest-release endpoint for these tests.
type fakeReleases struct {
	*httptest.Server
	latest   atomic.Value // string
	requests atomic.Int32
}

func newFakeReleases(t *testing.T, latest string) *fakeReleases {
	t.Helper()
	f := &fakeReleases{}
	f.latest.Store(latest)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		tag := f.latest.Load().(string)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"tag_name":%q,"html_url":"https://github.com/Ruslan/rubymud/releases/tag/%s","draft":false,"prerelease":false}`, tag, tag)
	}))
	t.Cleanup(f.Close)
	return f
}

func installUpdateChecker(s *Server, feed *fakeReleases, defaultOn bool) *updatecheck.Checker {
	checker := updatecheck.New(updatecheck.Config{
		Store: s.store, CurrentVersion: "v0.3.0", DefaultEnabled: defaultOn, BaseURL: feed.URL,
		Logf: func(string, ...any) {},
	})
	s.SetUpdateChecker(checker)
	return checker
}

func updateRequest(t *testing.T, ts *httptest.Server, token, method, path, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := newAuthenticatedRequest(method, ts.URL+path, reader, token)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func appSettingsCheckUpdates(t *testing.T, ts *httptest.Server, token string) bool {
	t.Helper()
	code, body := updateRequest(t, ts, token, http.MethodGet, "/api/app/settings", "")
	if code != http.StatusOK {
		t.Fatalf("GET app settings = %d %s", code, body)
	}
	var payload appSettingsJSON
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	return payload.CheckUpdates
}

// "Check for updates" defaults on in the desktop app and off for mudhost.
func TestCheckUpdatesDefaultsPerMode(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server.httpServer.Handler)
	defer ts.Close()
	if appSettingsCheckUpdates(t, ts, server.apiToken) {
		t.Fatal("mudhost must default to not checking for updates")
	}

	desktop, _ := newDesktopTestServer(t)
	dts := httptest.NewServer(desktop.httpServer.Handler)
	defer dts.Close()
	if !appSettingsCheckUpdates(t, dts, desktop.apiToken) {
		t.Fatal("the desktop app must default to checking for updates")
	}
	if code, body := updateRequest(t, dts, desktop.apiToken, http.MethodPut, "/api/app/settings", `{"check_updates":false}`); code != http.StatusOK || !strings.Contains(body, `"check_updates":false`) {
		t.Fatalf("PUT check_updates=false = %d %s", code, body)
	}
	if appSettingsCheckUpdates(t, dts, desktop.apiToken) {
		t.Fatal("a saved false must override the desktop default")
	}
}

func TestUpdateCheckEndpointsBootDataAndLiveNotice(t *testing.T) {
	s, _ := setupTestServer(t)
	feed := newFakeReleases(t, "v0.3.1")
	installUpdateChecker(s, feed, false)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline := createOfflineSession(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, offline.ID, "disconnected")
	page := func() string {
		code, body := updateRequest(t, ts, s.apiToken, http.MethodGet, "/", "")
		if code != http.StatusOK {
			t.Fatalf("GET / = %d", code)
		}
		return body
	}

	// Off: Check now is refused and nothing is requested.
	if code, _ := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/check", ""); code != http.StatusConflict {
		t.Fatalf("check while off = %d, want 409", code)
	}
	if feed.requests.Load() != 0 || strings.Contains(page(), "APP_UPDATE") {
		t.Fatal("a turned-off check must make no request and show nothing")
	}

	// Turning it on and asking "if due" checks once; the open tab hears of it.
	if code, body := updateRequest(t, ts, s.apiToken, http.MethodPut, "/api/app/settings", `{"check_updates":true}`); code != http.StatusOK {
		t.Fatalf("enable = %d %s", code, body)
	}
	if msg := nextOfType(t, conn, "update_notice"); msg.Update != nil {
		t.Fatalf("enabling before any check announced %+v", msg.Update)
	}
	code, body := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/check", `{"only_if_due":true}`)
	if code != http.StatusOK || !strings.Contains(body, `"latest_version":"v0.3.1"`) || !strings.Contains(body, `"update_available":true`) {
		t.Fatalf("check = %d %s", code, body)
	}
	msg := nextOfType(t, conn, "update_notice")
	if msg.Update == nil || msg.Update.Version != "v0.3.1" || msg.Update.URL != "https://github.com/Ruslan/rubymud/releases/tag/v0.3.1" {
		t.Fatalf("update_notice = %+v", msg.Update)
	}
	if got := page(); !strings.Contains(got, `window.APP_UPDATE={"version":"v0.3.1","url":"https://github.com/Ruslan/rubymud/releases/tag/v0.3.1"}`) {
		t.Fatalf("boot data lacks the notice: %.600s", got)
	}
	updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/check", `{"only_if_due":true}`)
	if got := feed.requests.Load(); got != 1 {
		t.Fatalf("a second due-only check within a day asked again: %d requests", got)
	}

	// × hides that version, for every tab and the next page load.
	if code, _ := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/dismiss", `{"version":"not a tag"}`); code != http.StatusBadRequest {
		t.Fatalf("dismiss junk = %d, want 400", code)
	}
	if code, body := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/dismiss", `{"version":"v0.3.1"}`); code != http.StatusOK || !strings.Contains(body, `"dismissed":true`) {
		t.Fatalf("dismiss = %d %s", code, body)
	}
	if msg := nextOfType(t, conn, "update_notice"); msg.Update != nil {
		t.Fatalf("after dismiss update_notice = %+v, want none", msg.Update)
	}
	if strings.Contains(page(), "APP_UPDATE") {
		t.Fatal("a dismissed version is still in the boot data")
	}

	// Check now finds a newer one and the open tab shows it again.
	feed.latest.Store("v0.3.2")
	if code, body := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/check", ""); code != http.StatusOK || !strings.Contains(body, `"latest_version":"v0.3.2"`) {
		t.Fatalf("check now = %d %s", code, body)
	}
	if msg := nextOfType(t, conn, "update_notice"); msg.Update == nil || msg.Update.Version != "v0.3.2" {
		t.Fatalf("update_notice = %+v, want v0.3.2", msg.Update)
	}

	// Turning it off hides the notice everywhere.
	updateRequest(t, ts, s.apiToken, http.MethodPut, "/api/app/settings", `{"check_updates":false}`)
	if msg := nextOfType(t, conn, "update_notice"); msg.Update != nil {
		t.Fatalf("after opt-out update_notice = %+v, want none", msg.Update)
	}
	if strings.Contains(page(), "APP_UPDATE") {
		t.Fatal("opt-out must drop the notice from the boot data")
	}
	code, body = updateRequest(t, ts, s.apiToken, http.MethodGet, "/api/app/update", "")
	if code != http.StatusOK || !strings.Contains(body, `"enabled":false`) || !strings.Contains(body, `"current_version":"v0.3.0"`) {
		t.Fatalf("status = %d %s", code, body)
	}
	if got := feed.requests.Load(); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
}

// A tab attached to a live session gets the notice through the session, once.
func TestConnectedTabGetsUpdateNoticeOnce(t *testing.T) {
	s, live := setupTestServer(t)
	feed := newFakeReleases(t, "v0.4.0")
	installUpdateChecker(s, feed, true)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	conn := dialSessionWS(t, ts, s.apiToken, live.SessionID(), "connected")
	if code, body := updateRequest(t, ts, s.apiToken, http.MethodPost, "/api/app/update/check", ""); code != http.StatusOK {
		t.Fatalf("check = %d %s", code, body)
	}
	if msg := nextOfType(t, conn, "update_notice"); msg.Update == nil || msg.Update.Version != "v0.4.0" {
		t.Fatalf("update_notice = %+v", msg.Update)
	}
	expectNoneOfType(t, conn, "update_notice")
}
