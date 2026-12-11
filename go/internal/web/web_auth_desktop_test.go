package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

// The desktop app's window (WKWebView) cannot answer a Basic Auth challenge,
// and the app is local-only by design. In desktop mode a saved gate is off for
// this process only, and Settings cannot turn Web Access on or change the
// listener; the saved settings are never rewritten.
func TestWebAuthDesktopModeIsOffForProcessAndReadOnly(t *testing.T) {
	base, _ := setupTestServer(t)
	seeded := storage.WebAuthSettings{
		Enabled:      true,
		Username:     "operator",
		PasswordHash: testWebAuthHash(t, "correct horse battery staple"),
		ListenAddr:   "0.0.0.0:8080",
	}
	saved, err := base.store.SaveWebAuthSettings(seeded)
	if err != nil {
		t.Fatalf("seed web auth: %v", err)
	}

	s, err := NewWithWebListenerConfig(WebListenerConfig{
		CurrentAddr:       "127.0.0.1:9000",
		ConfiguredAddr:    "0.0.0.0:8080",
		ExternallyManaged: true,
		DesktopMode:       true,
	}, base.manager, base.store, t.TempDir(), BasicAuth{}, MCPConfig{})
	if err != nil {
		t.Fatalf("NewWithWebListenerConfig: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	open := httptest.NewRecorder()
	s.httpServer.Handler.ServeHTTP(open, httptest.NewRequest(http.MethodGet, "/", nil))
	if open.Code != http.StatusOK {
		t.Fatalf("GET / in desktop mode = %d, want 200 (gate off for this process)", open.Code)
	}

	statusResp := webAuthAdminRequest(t, s, http.MethodGet, "/api/web-auth/settings", "", "", "")
	var status webAuthSettingsJSON
	if err := json.Unmarshal(statusResp.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v (%s)", err, statusResp.Body.String())
	}
	if !status.DesktopMode || status.EffectiveEnabled || !strings.Contains(status.DesktopModeReason, "mudhost") {
		t.Fatalf("desktop status = %+v", status)
	}

	for _, body := range []string{
		`{"enabled":true}`,
		`{"enabled":true,"username":"other","password":"another long password"}`,
		`{"enabled":true,"listen_addr":"0.0.0.0:9090"}`,
		`{"enabled":false,"listen_addr":"127.0.0.1:8080"}`,
		`{"enabled":false}`,
	} {
		w := webAuthAdminRequest(t, s, http.MethodPatch, "/api/web-auth/settings", body, "", "")
		if w.Code != http.StatusConflict {
			t.Fatalf("PATCH %s in desktop mode = %d, want 409; body=%s", body, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "desktop app is local-only") {
			t.Fatalf("PATCH %s refusal = %q, want the desktop explanation", body, w.Body.String())
		}
	}

	if err := s.store.SetSetting("language", "ru"); err != nil {
		t.Fatal(err)
	}
	ru := webAuthAdminRequest(t, s, http.MethodPatch, "/api/web-auth/settings", `{"enabled":true}`, "", "")
	if ru.Code != http.StatusConflict || !strings.Contains(ru.Body.String(), "mudhost") || strings.Contains(ru.Body.String(), "local-only") {
		t.Fatalf("Russian refusal = %d %q", ru.Code, ru.Body.String())
	}

	after, err := s.store.GetWebAuthSettings()
	if err != nil {
		t.Fatal(err)
	}
	if after.Enabled != saved.Enabled || after.Username != saved.Username || after.PasswordHash != saved.PasswordHash ||
		after.ListenAddr != saved.ListenAddr || after.Revision != saved.Revision {
		t.Fatalf("desktop mode changed saved settings:\n got %+v\nwant %+v", after, saved)
	}
}
