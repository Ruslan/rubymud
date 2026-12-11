// Package firstrun is the one-time setup of a fresh database: the presets
// (data in presets/<name>.json) and the player's own server, applied in one
// transaction by storage.Store.ApplyFirstRun.
//
// The desktop app offers them in a first-run wizard on the main page (the web
// server's POST /api/first-run, enabled by web.Server.EnableFirstRunWizard).
// The server build (mudhost) does not enable it, so it never sets anything up.
//
// Adding a preset is adding presets/<name>.json and a wizard entry
// (ui/src/firstRunWizard.ts). Presets are public: generic settings only, never
// characters, passwords or personal triggers.
package firstrun

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"rubymud/go/internal/mapref"
	"rubymud/go/internal/storage"
)

//go:embed presets/*.json
var presetFiles embed.FS

const (
	// MarkerSetting records, in app_settings, that first-run setup is done:
	// the chosen preset's name, Custom, or storage.FirstRunSkipped when the
	// database was already in use. Once set, setup is never offered again.
	// v0.3.0 wrote the same key ("rmud" or "skipped"), so databases from it
	// stay as they are.
	MarkerSetting = "desktop.first_run_preset"
	// HintSetting holds a preset's key hint as {"en": ..., "ru": ...}; the
	// desktop page shows it to new players (web.FirstRunHintSetting).
	HintSetting = "first_run_hint"
	// KeyMapSetting is the path of a picture of the hinted keys.
	KeyMapSetting = "first_run_key_map"
	// LanguageSetting is the instance's interface language.
	LanguageSetting = "language"
	// Custom is the wizard's own-server choice and the marker it leaves; no
	// preset may use the name.
	Custom = "custom"
)

var presetName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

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

// PresetNames lists the embedded presets, sorted.
func PresetNames() []string {
	entries, err := fs.Glob(presetFiles, "presets/*.json")
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, strings.TrimSuffix(path.Base(entry), ".json"))
	}
	sort.Strings(names)
	return names
}

// LoadPreset reads and checks an embedded preset.
func LoadPreset(name string) (Preset, error) {
	if !presetName.MatchString(name) || name == Custom || name == storage.FirstRunSkipped {
		return Preset{}, fmt.Errorf("preset %q: invalid name", name)
	}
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
		setup.Settings[HintSetting] = string(hint)
	}
	if p.KeyMap != "" {
		setup.Settings[KeyMapSetting] = p.KeyMap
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
