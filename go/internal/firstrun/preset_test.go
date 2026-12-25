package firstrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

func openTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "mudhost.db"))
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

func pending(t *testing.T, store *storage.Store) bool {
	t.Helper()
	p, err := Pending(store)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Every embedded preset loads; "custom" and "skipped" are not preset names.
func TestPresetNamesLoad(t *testing.T) {
	names := PresetNames()
	if strings.Join(names, ",") != "empty,rmud" {
		t.Fatalf("PresetNames = %v", names)
	}
	for _, name := range names {
		if _, err := LoadPreset(name); err != nil {
			t.Fatalf("LoadPreset(%q): %v", name, err)
		}
	}
	for _, bad := range []string{Custom, storage.FirstRunSkipped, "../rmud", "RMUD", ""} {
		if _, err := LoadPreset(bad); err == nil {
			t.Fatalf("LoadPreset(%q) succeeded", bad)
		}
	}
}

// The RMUD choice creates exactly what v0.3.0 created silently.
func TestApplyRMUDPreset(t *testing.T) {
	store := openTestStore(t)
	if !pending(t, store) {
		t.Fatal("fresh database is not pending")
	}
	if err := Apply(store, Choice{Preset: "rmud", Language: "ru"}); err != nil {
		t.Fatal(err)
	}

	sessions, _ := store.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.Name != "RMUD" || s.MudHost != "rmud.org" || s.MudPort != 4000 || s.MCCPEnabled != 1 ||
		s.Status != "disconnected" || s.InitialCommands != "u" || s.LastConnectedAt != nil {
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
	if lang := setting(t, store, LanguageSetting); lang != "ru" {
		t.Fatalf("language = %q", lang)
	}
	var hint map[string]string
	if err := json.Unmarshal([]byte(setting(t, store, HintSetting)), &hint); err != nil ||
		!strings.Contains(hint["ru"], "⌃I") || !strings.Contains(hint["en"], "⌃I") {
		t.Fatalf("hint = %v (%v)", hint, err)
	}
	if keyMap := setting(t, store, KeyMapSetting); keyMap != "/rmud-keys-mac.svg" {
		t.Fatalf("key map = %q", keyMap)
	}
	if marker := setting(t, store, MarkerSetting); marker != "rmud" {
		t.Fatalf("marker = %q", marker)
	}
	if pending(t, store) {
		t.Fatal("still pending after setup")
	}
}

// The language picked in the wizard wins over the preset's own.
func TestApplyPresetTakesTheWizardLanguage(t *testing.T) {
	store := openTestStore(t)
	if err := Apply(store, Choice{Preset: "rmud", Language: "en"}); err != nil {
		t.Fatal(err)
	}
	if lang := setting(t, store, LanguageSetting); lang != "en" {
		t.Fatalf("language = %q, want the wizard's en", lang)
	}
}

// The wizard sends auto when the player keeps the system language: it is
// stored as auto, over the preset's own language too.
func TestApplyKeepsAutoLanguage(t *testing.T) {
	store := openTestStore(t)
	if err := Apply(store, Choice{Preset: "rmud", Language: "auto"}); err != nil {
		t.Fatal(err)
	}
	if lang := setting(t, store, LanguageSetting); lang != "auto" {
		t.Fatalf("language = %q, want auto", lang)
	}
	other := openTestStore(t)
	var input *InputError
	if err := Apply(other, Choice{Preset: "empty", Language: ""}); !errors.As(err, &input) || input.Code != "invalid_language" {
		t.Fatalf("empty language: err = %v, want invalid_language", err)
	}
}

// "Empty profile" sets only the language and the marker.
func TestApplyEmptyPreset(t *testing.T) {
	store := openTestStore(t)
	if err := Apply(store, Choice{Preset: "empty", Language: "ru"}); err != nil {
		t.Fatal(err)
	}
	sessions, _ := store.ListSessions()
	profiles, _ := store.ListProfiles()
	if len(sessions) != 0 || len(profiles) != 0 {
		t.Fatalf("empty preset created sessions=%+v profiles=%+v", sessions, profiles)
	}
	if lang, marker, hint := setting(t, store, LanguageSetting), setting(t, store, MarkerSetting), setting(t, store, HintSetting); lang != "ru" || marker != "empty" || hint != "" {
		t.Fatalf("language=%q marker=%q hint=%q", lang, marker, hint)
	}
	// Still no sessions and no profiles, but never offered again.
	if pending(t, store) {
		t.Fatal("empty setup is offered again")
	}
}

// "Own server" creates one session with its own profile, as typed.
func TestApplyCustomServer(t *testing.T) {
	store := openTestStore(t)
	err := Apply(store, Choice{Preset: Custom, Language: "en", Server: &Server{
		Name: "  Test Location ", Host: " test.invalid ", Port: 4321,
		InitialCommands: "first\r\nsecond\r\n\r\n", MCCP: false, MapperFormat: "builtin:rmud",
	}})
	if err != nil {
		t.Fatal(err)
	}
	sessions, _ := store.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.Name != "Test Location" || s.MudHost != "test.invalid" || s.MudPort != 4321 || s.MCCPEnabled != 0 ||
		s.InitialCommands != "first\nsecond" || s.Status != "disconnected" {
		t.Fatalf("session = %+v", s)
	}
	if ref, _ := store.GetSessionMapperFormat(s.ID); ref != "builtin:rmud" {
		t.Fatalf("mapper_format = %q", ref)
	}
	profiles, _ := store.ListProfiles()
	linked, _ := store.GetOrderedProfileIDs(s.ID)
	if len(profiles) != 1 || profiles[0].Name != "Test Location" || len(linked) != 1 || linked[0] != profiles[0].ID {
		t.Fatalf("profiles = %+v linked = %v", profiles, linked)
	}
	if marker, hint, keyMap := setting(t, store, MarkerSetting), setting(t, store, HintSetting), setting(t, store, KeyMapSetting); marker != Custom || hint != "" || keyMap != "" {
		t.Fatalf("marker=%q hint=%q keyMap=%q", marker, hint, keyMap)
	}
}

// The default room format is stored as NULL, MCCP on stays on.
func TestApplyCustomServerDefaults(t *testing.T) {
	store := openTestStore(t)
	if err := Apply(store, Choice{Preset: Custom, Language: "ru", Server: &Server{Name: "Тест", Host: "127.0.0.1", Port: 23, MCCP: true}}); err != nil {
		t.Fatal(err)
	}
	sessions, _ := store.ListSessions()
	if len(sessions) != 1 || sessions[0].MCCPEnabled != 1 || sessions[0].InitialCommands != "" {
		t.Fatalf("sessions = %+v", sessions)
	}
	if ref, _ := store.GetSessionMapperFormat(sessions[0].ID); ref != "" {
		t.Fatalf("mapper_format = %q, want the default", ref)
	}
}

// With no format sent, a server in mapref's host table gets its format and any
// other host (RMUD's included) the default; a format sent explicitly wins.
func TestApplyCustomServerFormatByHost(t *testing.T) {
	for _, tc := range []struct{ host, format, want string }{
		{"alteraeon.com", "", "builtin:alter-aeon"},
		{"www.AlterAeon.com", "", "builtin:alter-aeon"},
		{"alteraeon.com", "builtin:diku-en", "builtin:diku-en"},
		{"rmud.org", "", ""},
		{"test.invalid", "", ""},
	} {
		store := openTestStore(t)
		if err := Apply(store, Choice{Preset: Custom, Language: "en", Server: &Server{
			Name: "Test Location", Host: tc.host, Port: 3000, MapperFormat: tc.format,
		}}); err != nil {
			t.Fatalf("%s: %v", tc.host, err)
		}
		sessions, _ := store.ListSessions()
		if len(sessions) != 1 {
			t.Fatalf("sessions = %+v", sessions)
		}
		if ref, _ := store.GetSessionMapperFormat(sessions[0].ID); ref != tc.want {
			t.Errorf("host %q format %q: mapper_format = %q, want %q", tc.host, tc.format, ref, tc.want)
		}
	}
}

// An IPv6 address is accepted bare or in brackets and stored in brackets, so
// the session's "host:port" dial address is valid; host names and IPv4 stay
// as typed.
func TestApplyCustomServerHosts(t *testing.T) {
	for _, tc := range []struct{ host, stored string }{
		{"test.invalid", "test.invalid"},
		{"127.0.0.1", "127.0.0.1"},
		{"::1", "[::1]"},
		{"[::1]", "[::1]"},
		{"2001:DB8::1", "[2001:db8::1]"},
		{"fe80::1%eth0", "[fe80::1%eth0]"},
		{"[fe80::1%eth0]", "[fe80::1%eth0]"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			store := openTestStore(t)
			if err := Apply(store, Choice{Preset: Custom, Language: "en", Server: &Server{Name: "Test Location", Host: tc.host, Port: 4000}}); err != nil {
				t.Fatal(err)
			}
			sessions, _ := store.ListSessions()
			if len(sessions) != 1 || sessions[0].MudHost != tc.stored {
				t.Fatalf("sessions = %+v, want host %q", sessions, tc.stored)
			}
			if _, _, err := net.SplitHostPort(fmt.Sprintf("%s:%d", sessions[0].MudHost, sessions[0].MudPort)); err != nil {
				t.Fatalf("dial address: %v", err)
			}
		})
	}
}

// A refused choice names the field and writes nothing.
func TestApplyRefusesInvalidChoices(t *testing.T) {
	valid := func() *Server { return &Server{Name: "Test Location", Host: "test.invalid", Port: 4000, MCCP: true} }
	with := func(edit func(*Server)) *Server { s := valid(); edit(s); return s }
	for _, tc := range []struct {
		name        string
		choice      Choice
		field, code string
	}{
		{"language", Choice{Preset: "empty", Language: "de"}, "language", "invalid_language"},
		{"no language", Choice{Preset: "empty"}, "language", "invalid_language"},
		{"unknown preset", Choice{Preset: "nope", Language: "en"}, "preset", "unknown_preset"},
		{"skipped is no preset", Choice{Preset: storage.FirstRunSkipped, Language: "en"}, "preset", "unknown_preset"},
		{"path preset", Choice{Preset: "../presets/rmud", Language: "en"}, "preset", "unknown_preset"},
		{"custom without server", Choice{Preset: Custom, Language: "en"}, "server", "server_required"},
		{"empty name", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Name = "   " })}, "name", "name_required"},
		{"name too long", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Name = strings.Repeat("ж", MaxNameRunes+1) })}, "name", "name_too_long"},
		{"name control", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Name = "a\tb" })}, "name", "name_invalid"},
		{"empty host", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = " " })}, "host", "host_required"},
		{"host with scheme", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "telnet://test.invalid" })}, "host", "host_invalid"},
		{"host with space", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "test invalid" })}, "host", "host_invalid"},
		{"host with port", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "mud.example.org:4000" })}, "host", "host_has_port"},
		{"IPv4 with port", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "127.0.0.1:4000" })}, "host", "host_has_port"},
		{"IPv6 with port", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "[::1]:4000" })}, "host", "host_has_port"},
		{"colon in a name", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "test.invalid:telnet" })}, "host", "host_invalid"},
		{"brackets around a name", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "[test.invalid]" })}, "host", "host_invalid"},
		{"brackets around IPv4", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "[127.0.0.1]" })}, "host", "host_invalid"},
		{"unclosed bracket", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = "[::1" })}, "host", "host_invalid"},
		{"host too long", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Host = strings.Repeat("a", MaxHostBytes+1) })}, "host", "host_invalid"},
		{"port zero", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Port = 0 })}, "port", "port_range"},
		{"port high", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.Port = 65536 })}, "port", "port_range"},
		{"commands too long", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.InitialCommands = strings.Repeat("x", MaxInitialCommandsLen+1) })}, "initial_commands", "commands_too_long"},
		{"unknown format", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.MapperFormat = "builtin:nope" })}, "mapper_format", "format_unknown"},
		{"db format", Choice{Preset: Custom, Language: "en", Server: with(func(s *Server) { s.MapperFormat = "db:1" })}, "mapper_format", "format_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openTestStore(t)
			err := Apply(store, tc.choice)
			var input *InputError
			if !errors.As(err, &input) || input.Field != tc.field || input.Code != tc.code {
				t.Fatalf("Apply = %v, want %s/%s", err, tc.field, tc.code)
			}
			sessions, _ := store.ListSessions()
			profiles, _ := store.ListProfiles()
			if len(sessions) != 0 || len(profiles) != 0 || setting(t, store, MarkerSetting) != "" || !pending(t, store) {
				t.Fatalf("refused choice wrote: sessions=%d profiles=%d marker=%q", len(sessions), len(profiles), setting(t, store, MarkerSetting))
			}
		})
	}
}

// Setup happens once: a second choice is refused and changes nothing, even
// after the player deletes what the first one created.
func TestApplyRefusesOnceDone(t *testing.T) {
	store := openTestStore(t)
	if err := Apply(store, Choice{Preset: "rmud", Language: "ru"}); err != nil {
		t.Fatal(err)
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
	if pending(t, store) {
		t.Fatal("emptied database is offered setup again")
	}
	err := Apply(store, Choice{Preset: Custom, Language: "en", Server: &Server{Name: "Test Location", Host: "test.invalid", Port: 4000}})
	if !errors.Is(err, ErrDone) {
		t.Fatalf("second Apply = %v, want ErrDone", err)
	}
	if sessions, _ := store.ListSessions(); len(sessions) != 0 {
		t.Fatalf("second Apply created sessions: %+v", sessions)
	}
	if marker, lang := setting(t, store, MarkerSetting), setting(t, store, LanguageSetting); marker != "rmud" || lang != "ru" {
		t.Fatalf("marker=%q language=%q changed", marker, lang)
	}
}

// A database from v0.3.0 (the RMUD preset applied silently, marker "rmud")
// or one the player set up without a preset (marker "skipped") is never
// offered setup and is left exactly as it is.
func TestV030DatabaseUntouched(t *testing.T) {
	for _, markerValue := range []string{"rmud", storage.FirstRunSkipped} {
		t.Run(markerValue, func(t *testing.T) {
			store := openTestStore(t)
			own, err := store.CreateSession("Test Location", "test.invalid", 7000)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetSettings(map[string]string{MarkerSetting: markerValue, LanguageSetting: "ru"}); err != nil {
				t.Fatal(err)
			}
			if pending(t, store) {
				t.Fatal("marked database is pending")
			}
			if skipped, err := SkipIfUsed(store); err != nil || skipped {
				t.Fatalf("SkipIfUsed = %v, %v", skipped, err)
			}
			if err := Apply(store, Choice{Preset: "empty", Language: "en"}); !errors.Is(err, ErrDone) {
				t.Fatalf("Apply = %v, want ErrDone", err)
			}
			sessions, _ := store.ListSessions()
			if len(sessions) != 1 || sessions[0].ID != own.ID || sessions[0].Name != "Test Location" {
				t.Fatalf("sessions = %+v", sessions)
			}
			if marker, lang := setting(t, store, MarkerSetting), setting(t, store, LanguageSetting); marker != markerValue || lang != "ru" {
				t.Fatalf("marker=%q language=%q", marker, lang)
			}
		})
	}
}

// A database in use without a marker (set up under mudhost, opened in the
// app) is marked skipped and never offered setup, not even after emptying.
func TestSkipIfUsed(t *testing.T) {
	store := openTestStore(t)
	if skipped, err := SkipIfUsed(store); err != nil || skipped {
		t.Fatalf("SkipIfUsed on a fresh DB = %v, %v", skipped, err)
	}
	if !pending(t, store) || setting(t, store, MarkerSetting) != "" {
		t.Fatal("SkipIfUsed touched a fresh database")
	}
	own, err := store.CreateSession("Test Location", "test.invalid", 7000)
	if err != nil {
		t.Fatal(err)
	}
	if pending(t, store) {
		t.Fatal("used database is pending")
	}
	if skipped, err := SkipIfUsed(store); err != nil || !skipped {
		t.Fatalf("SkipIfUsed on a used DB = %v, %v", skipped, err)
	}
	if marker := setting(t, store, MarkerSetting); marker != storage.FirstRunSkipped {
		t.Fatalf("marker = %q", marker)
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
	if pending(t, store) {
		t.Fatal("emptied database is offered setup")
	}
}

// Setup is one transaction: a failure part-way leaves no profile, no
// setting and no marker behind.
func TestApplyFirstRunIsAtomic(t *testing.T) {
	store := openTestStore(t)
	_, err := store.ApplyFirstRun(MarkerSetting, Custom, storage.FirstRunSetup{
		Settings: map[string]string{LanguageSetting: "ru"},
		Profiles: []storage.FirstRunProfile{{Name: "Test Location", Hotkeys: []storage.FirstRunHotkey{{Shortcut: "f1", Command: "look"}}}},
		Sessions: []storage.FirstRunSession{{Name: "Test Location", Host: "test.invalid", Port: 4000, Profiles: []string{"Missing"}}},
	})
	if err == nil {
		t.Fatal("setup naming an unknown profile succeeded")
	}
	sessions, _ := store.ListSessions()
	profiles, _ := store.ListProfiles()
	if len(sessions) != 0 || len(profiles) != 0 || setting(t, store, MarkerSetting) != "" || setting(t, store, LanguageSetting) != "auto" {
		t.Fatalf("partial setup left: sessions=%d profiles=%d marker=%q language=%q",
			len(sessions), len(profiles), setting(t, store, MarkerSetting), setting(t, store, LanguageSetting))
	}
	if !pending(t, store) {
		t.Fatal("failed setup is no longer pending")
	}
}
