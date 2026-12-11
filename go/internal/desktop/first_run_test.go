package desktop

import (
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"rubymud/go/internal/firstrun"
	"rubymud/go/internal/hostapp"
	"rubymud/go/internal/storage"
)

var apiTokenPattern = regexp.MustCompile(`window\.API_TOKEN="([0-9a-f]+)"`)

// page fetches the main page and the API token in its boot data.
func page(t *testing.T, s *Server) (string, string) {
	t.Helper()
	resp, err := http.Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	m := apiTokenPattern.FindSubmatch(body)
	if m == nil {
		t.Fatalf("no API token in page: %.300s", body)
	}
	return string(body), string(m[1])
}

func postFirstRun(t *testing.T, s *Server, token, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.URL+"api/first-run", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func openStore(t *testing.T, dir string) *storage.Store {
	t.Helper()
	store, err := hostapp.OpenStore(filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// The first launch sets nothing up by itself: the page offers the wizard,
// the player's choice is applied once, and later launches go straight to the
// app. Nothing ever connects by itself.
func TestStartOffersFirstRunWizardOnce(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	html, token := page(t, s)
	if !strings.Contains(html, "window.APP_FIRST_RUN_WIZARD=true") || strings.Contains(html, "APP_FIRST_RUN_HINT") {
		t.Fatalf("first launch page: %.400s", html)
	}
	if code := postFirstRun(t, s, token, `{"preset":"rmud","language":"ru"}`); code != http.StatusNoContent {
		t.Fatalf("first-run status = %d", code)
	}
	html, _ = page(t, s)
	if strings.Contains(html, "APP_FIRST_RUN_WIZARD") || !strings.Contains(html, `<html lang="ru">`) || !strings.Contains(html, "window.APP_FIRST_RUN_HINT=") {
		t.Fatalf("page after setup: %.400s", html)
	}
	shutdown(t, s)

	s, err = Start(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	html, token = page(t, s)
	if strings.Contains(html, "APP_FIRST_RUN_WIZARD") {
		t.Fatal("wizard offered again on the second launch")
	}
	if code := postFirstRun(t, s, token, `{"preset":"empty","language":"en"}`); code != http.StatusConflict {
		t.Fatalf("second first-run status = %d, want 409", code)
	}
	shutdown(t, s)

	store := openStore(t, dir)
	defer store.Close()
	sessions, _ := store.ListSessions()
	if len(sessions) != 1 || sessions[0].Name != "RMUD" || sessions[0].LastConnectedAt != nil {
		t.Fatalf("sessions after two launches = %+v", sessions)
	}
}

// A database from v0.3.0, where the RMUD preset was applied silently, opens
// exactly as before: no wizard, the key hint, nothing changed.
func TestStartLeavesV030DatabaseUntouched(t *testing.T) {
	dir := t.TempDir()
	store := openStore(t, dir)
	if err := firstrun.Apply(store, firstrun.Choice{Preset: "rmud", Language: "ru"}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	s, err := Start(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	html, token := page(t, s)
	if strings.Contains(html, "APP_FIRST_RUN_WIZARD") || !strings.Contains(html, "window.APP_FIRST_RUN_HINT=") {
		t.Fatalf("v0.3.0 page: %.400s", html)
	}
	if code := postFirstRun(t, s, token, `{"preset":"empty","language":"en"}`); code != http.StatusConflict {
		t.Fatalf("first-run status = %d, want 409", code)
	}
	shutdown(t, s)

	store = openStore(t, dir)
	defer store.Close()
	if marker, _ := store.GetSetting(firstrun.MarkerSetting); marker != "rmud" {
		t.Fatalf("marker = %q", marker)
	}
	if lang, _ := store.GetSetting("language"); lang != "ru" {
		t.Fatalf("language = %q", lang)
	}
}

// A database already in use without a marker (set up under mudhost) is
// marked done on launch and never offered the wizard.
func TestStartSkipsWizardOnUsedDatabase(t *testing.T) {
	dir := t.TempDir()
	store := openStore(t, dir)
	if _, err := store.CreateSession("Test Location", "test.invalid", 4000); err != nil {
		t.Fatal(err)
	}
	store.Close()

	s, err := Start(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if html, _ := page(t, s); strings.Contains(html, "APP_FIRST_RUN_WIZARD") {
		t.Fatal("wizard offered on a database in use")
	}
	shutdown(t, s)

	store = openStore(t, dir)
	defer store.Close()
	if marker, _ := store.GetSetting(firstrun.MarkerSetting); marker != storage.FirstRunSkipped {
		t.Fatalf("marker = %q, want skipped", marker)
	}
	if sessions, _ := store.ListSessions(); len(sessions) != 1 || sessions[0].Name != "Test Location" {
		t.Fatalf("sessions = %+v", sessions)
	}
}
