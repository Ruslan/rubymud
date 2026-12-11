package desktop

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"rubymud/go/internal/hostapp"
	"rubymud/go/internal/storage"
)

func openTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := hostapp.OpenStore(filepath.Join(t.TempDir(), DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

var wantRMUDHotkeys = []string{
	"shift+pageup=север", "shift+pagedown=юг", "shift+home=запад", "shift+end=восток",
	"ctrl+o=вверх", "ctrl+l=вниз", "ctrl+i=смотреть", "ctrl+p=оглянуться",
}

func setting(t *testing.T, store *storage.Store, key string) string {
	t.Helper()
	v, err := store.GetSetting(key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A fresh database (no sessions, no profiles) gets exactly the rmud preset.
func TestRMUDPresetOnFreshDatabase(t *testing.T) {
	store := openTestStore(t)
	applied, err := ApplyFirstRunPreset(store, "rmud")
	if err != nil || !applied {
		t.Fatalf("ApplyFirstRunPreset = %v, %v; want applied", applied, err)
	}

	sessions, _ := store.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.Name != "RMUD" || s.MudHost != "rmud.org" || s.MudPort != 4000 || s.MCCPEnabled != 1 ||
		s.Status != "disconnected" || s.InitialCommands != "u" {
		t.Fatalf("session = %+v", s)
	}
	if ref, _ := store.GetSessionMapperFormat(s.ID); ref != "builtin:rmud" {
		t.Fatalf("mapper_format = %q", ref)
	}
	profiles, _ := store.ListProfiles()
	if len(profiles) != 1 || profiles[0].Name != "RMUD" {
		t.Fatalf("profiles = %+v", profiles)
	}
	linked, _ := store.GetOrderedProfileIDs(s.ID)
	if len(linked) != 1 || linked[0] != profiles[0].ID {
		t.Fatalf("session profiles = %v, want [%d]", linked, profiles[0].ID)
	}
	hotkeys, _ := store.ListHotkeys(profiles[0].ID)
	var got []string
	for _, h := range hotkeys {
		got = append(got, h.Shortcut+"="+h.Command)
	}
	if strings.Join(got, ",") != strings.Join(wantRMUDHotkeys, ",") {
		t.Fatalf("hotkeys = %v\nwant %v", got, wantRMUDHotkeys)
	}
	if lang := setting(t, store, "language"); lang != "ru" {
		t.Fatalf("language = %q", lang)
	}
	var hint map[string]string
	if err := json.Unmarshal([]byte(setting(t, store, FirstRunHintSetting)), &hint); err != nil ||
		!strings.Contains(hint["ru"], "⌃I") || !strings.Contains(hint["en"], "⌃I") {
		t.Fatalf("hint = %v (%v)", hint, err)
	}
	if keyMap := setting(t, store, FirstRunKeyMapSetting); keyMap != "/rmud-keys-mac.svg" {
		t.Fatalf("key map = %q", keyMap)
	}
	if marker := setting(t, store, FirstRunMarkerSetting); marker != "rmud" {
		t.Fatalf("marker = %q", marker)
	}
}

// A database the user already set up (here: one own session) is left alone,
// and is never bootstrapped later even if it is emptied.
func TestFirstRunPresetLeavesExistingDatabaseUntouched(t *testing.T) {
	store := openTestStore(t)
	own, err := store.CreateSession("my mud", "mud.example", 7000)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := ApplyFirstRunPreset(store, "rmud")
	if err != nil || applied {
		t.Fatalf("ApplyFirstRunPreset on a used DB = %v, %v", applied, err)
	}
	sessions, _ := store.ListSessions()
	if len(sessions) != 1 || sessions[0].Name != "my mud" {
		t.Fatalf("sessions = %+v", sessions)
	}
	if lang := setting(t, store, "language"); lang != "en" {
		t.Fatalf("language changed to %q", lang)
	}
	if _, err := store.GetProfileByName("RMUD"); err == nil {
		t.Fatal("RMUD profile created on a used DB")
	}

	if err := store.DeleteSession(own.ID); err != nil {
		t.Fatal(err)
	}
	profiles, _ := store.ListProfiles()
	for _, p := range profiles {
		if err := store.DeleteProfile(p.ID); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := ApplyFirstRunPreset(store, "rmud"); err != nil || applied {
		t.Fatalf("emptied DB bootstrapped later: %v, %v", applied, err)
	}
}

// Once applied, the preset never comes back, even after the user deletes
// what it created.
func TestFirstRunPresetNeverReapplies(t *testing.T) {
	store := openTestStore(t)
	if applied, err := ApplyFirstRunPreset(store, "rmud"); err != nil || !applied {
		t.Fatalf("first apply = %v, %v", applied, err)
	}
	sessions, _ := store.ListSessions()
	if err := store.DeleteSession(sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	profiles, _ := store.ListProfiles()
	for _, p := range profiles {
		if err := store.DeleteProfile(p.ID); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := ApplyFirstRunPreset(store, "rmud"); err != nil || applied {
		t.Fatalf("second apply = %v, %v", applied, err)
	}
	if sessions, _ := store.ListSessions(); len(sessions) != 0 {
		t.Fatalf("preset re-created sessions: %+v", sessions)
	}
}

// The desktop app applies the preset on its first launch only; the page is
// then Russian and carries the key hint. It never connects by itself.
func TestStartAppliesRMUDPresetOnFirstLaunchOnly(t *testing.T) {
	dir := t.TempDir()
	for launch := 1; launch <= 2; launch++ {
		s, err := Start(dir, nil)
		if err != nil {
			t.Fatalf("launch %d: %v", launch, err)
		}
		resp, err := http.Get(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		page, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(page), `<html lang="ru">`) || !strings.Contains(string(page), "window.APP_FIRST_RUN_HINT=") {
			t.Fatalf("launch %d page lacks ru/hint: %.400s", launch, page)
		}
		shutdown(t, s)
	}
	store, err := hostapp.OpenStore(filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sessions, _ := store.ListSessions()
	if len(sessions) != 1 || sessions[0].Name != "RMUD" || sessions[0].LastConnectedAt != nil {
		t.Fatalf("sessions after two launches = %+v", sessions)
	}
}
