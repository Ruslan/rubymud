package desktop

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"

	"rubymud/go/internal/mapref"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/web"
)

// Presets are what the desktop app can set up in a fresh database: data in
// presets/<name>.json, applied once by ApplyFirstRunPreset. v0.3.0 applies
// "rmud" silently on the first launch; a later first-run wizard can offer a
// choice between presets. The server build (mudhost) never applies them.
//
// Presets are public: generic settings only, never characters, passwords,
// initial commands or personal triggers.

//go:embed presets/*.json
var presetFiles embed.FS

const (
	// DefaultPreset is the preset the desktop app applies on first launch.
	DefaultPreset = "rmud"
	// FirstRunMarkerSetting records, in app_settings, that first-run setup
	// ran: the applied preset's name, or storage.FirstRunSkipped when the
	// database was not fresh. Once set, no preset is ever applied again.
	FirstRunMarkerSetting = "desktop.first_run_preset"
	// FirstRunHintSetting holds the preset's key hint as {"en": ..., "ru": ...};
	// the web UI shows it to new users (web.FirstRunHintSetting).
	FirstRunHintSetting = web.FirstRunHintSetting
	// FirstRunKeyMapSetting is the path of a picture of the hinted keys.
	FirstRunKeyMapSetting = web.FirstRunKeyMapSetting
)

// Preset is the JSON shape of presets/<name>.json.
type Preset struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Settings     map[string]string `json:"settings"`
	FirstRunHint map[string]string `json:"first_run_hint"`
	// KeyMap is a UI asset path (ui/public) picturing the hinted keys.
	KeyMap   string `json:"key_map"`
	Profiles []struct {
		Name    string `json:"name"`
		Hotkeys []struct {
			Shortcut string `json:"shortcut"`
			Command  string `json:"command"`
		} `json:"hotkeys"`
	} `json:"profiles"`
	Sessions []struct {
		Name         string `json:"name"`
		Host         string `json:"host"`
		Port         int    `json:"port"`
		MCCP         bool   `json:"mccp"`
		MapperFormat string `json:"mapper_format"`
		// InitialCommands are sent after connecting, one per line. Only server
		// protocol answers belong here (RMUD's encoding choice), never a
		// character name or password: presets are public.
		InitialCommands string   `json:"initial_commands"`
		Profiles        []string `json:"profiles"`
	} `json:"sessions"`
}

// LoadPreset reads and checks an embedded preset.
func LoadPreset(name string) (Preset, error) {
	raw, err := presetFiles.ReadFile("presets/" + name + ".json")
	if err != nil {
		return Preset{}, fmt.Errorf("preset %q: %w", name, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var p Preset
	if err := decoder.Decode(&p); err != nil {
		return Preset{}, fmt.Errorf("preset %q: %w", name, err)
	}
	if p.Name != name {
		return Preset{}, fmt.Errorf("preset %q: file names itself %q", name, p.Name)
	}
	for _, s := range p.Sessions {
		if s.MapperFormat != "" {
			if _, _, _, ok := mapref.ParseFormatRef(s.MapperFormat); !ok {
				return Preset{}, fmt.Errorf("preset %q, session %q: invalid mapper_format %q", name, s.Name, s.MapperFormat)
			}
		}
	}
	return p, nil
}

// setup converts the preset into the rows storage creates.
func (p Preset) setup() (storage.FirstRunSetup, error) {
	setup := storage.FirstRunSetup{Settings: map[string]string{}}
	for k, v := range p.Settings {
		setup.Settings[k] = v
	}
	if len(p.FirstRunHint) > 0 {
		hint, err := json.Marshal(p.FirstRunHint)
		if err != nil {
			return setup, err
		}
		setup.Settings[FirstRunHintSetting] = string(hint)
	}
	if p.KeyMap != "" {
		setup.Settings[FirstRunKeyMapSetting] = p.KeyMap
	}
	for _, prof := range p.Profiles {
		out := storage.FirstRunProfile{Name: prof.Name}
		for _, h := range prof.Hotkeys {
			out.Hotkeys = append(out.Hotkeys, storage.FirstRunHotkey{Shortcut: h.Shortcut, Command: h.Command})
		}
		setup.Profiles = append(setup.Profiles, out)
	}
	for _, s := range p.Sessions {
		setup.Sessions = append(setup.Sessions, storage.FirstRunSession{
			Name: s.Name, Host: s.Host, Port: s.Port, MCCP: s.MCCP,
			InitialCommands: s.InitialCommands,
			MapperFormat:    s.MapperFormat, Profiles: s.Profiles,
		})
	}
	return setup, nil
}

// ApplyFirstRunPreset applies the named preset if this database has never
// been through first-run setup and is fresh (no sessions, no profiles). It
// reports whether the preset was applied; see storage.Store.ApplyFirstRun.
func ApplyFirstRunPreset(store *storage.Store, name string) (bool, error) {
	p, err := LoadPreset(name)
	if err != nil {
		return false, err
	}
	setup, err := p.setup()
	if err != nil {
		return false, err
	}
	applied, err := store.ApplyFirstRun(FirstRunMarkerSetting, p.Name, setup)
	if err != nil {
		return false, fmt.Errorf("first-run preset %q: %w", name, err)
	}
	return applied, nil
}
