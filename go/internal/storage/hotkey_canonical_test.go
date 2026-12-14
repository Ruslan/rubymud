package storage

import "testing"

// A JMC/Tortilla config writes `#hot` and `#variable` and names keys NUM8,
// ADD, PGUP...; the import stores the names the browser matches against.
func TestParseProfileScriptJMCHotkeysAndVariables(t *testing.T) {
	script := "#hot {NUM8} {север}\n" +
		"#hotkey {shift+ctrl+ADD} {взять все}\n" +
		"#hot {pgdn} {вниз}\n" +
		"#hotkey {ctrl+q} {quit}\n" +
		"#variable {цель} {крыса}\n" +
		"#var {оружие} {меч}\n"
	ps, err := ParseProfileScript(script)
	if err != nil {
		t.Fatalf("ParseProfileScript: %v", err)
	}
	want := []struct{ shortcut, command string }{
		{"num_8", "север"}, {"ctrl+shift+num_+", "взять все"}, {"pagedown", "вниз"}, {"ctrl+q", "quit"},
	}
	if len(ps.Hotkeys) != len(want) {
		t.Fatalf("hotkeys = %+v, want %d", ps.Hotkeys, len(want))
	}
	for i, w := range want {
		if ps.Hotkeys[i].Shortcut != w.shortcut || ps.Hotkeys[i].Command != w.command || ps.Hotkeys[i].Position != i+1 {
			t.Errorf("hotkey %d = %+v, want %s -> %s at %d", i, ps.Hotkeys[i], w.shortcut, w.command, i+1)
		}
	}
	vars := ps.DeclaredVariables
	if len(vars) != 2 || vars[0].Name != "цель" || vars[0].DefaultValue != "крыса" || vars[1].Name != "оружие" || vars[1].DefaultValue != "меч" {
		t.Fatalf("variables = %+v", vars)
	}
}

func TestImportProfileScriptStoresCanonicalShortcut(t *testing.T) {
	s := newProfileTestStore(t)
	ps, err := ParseProfileScript("#nop Profile: Jmc\n#hot {NUM7} {сз}\n")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.ImportProfileScript(ps)
	if err != nil {
		t.Fatal(err)
	}
	hotkeys, _ := s.ListHotkeys(p.ID)
	if len(hotkeys) != 1 || hotkeys[0].Shortcut != "num_7" {
		t.Fatalf("hotkeys = %+v", hotkeys)
	}
}

// The REST create/update and the #hotkey command go through these.
func TestCreateAndUpdateHotkeyStoreCanonicalShortcut(t *testing.T) {
	s := newProfileTestStore(t)
	p, err := s.CreateProfile("Keys", "")
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.CreateHotkey(p.ID, "Shift+Ctrl+NUM1", "юз", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if h.Shortcut != "ctrl+shift+num_1" {
		t.Errorf("created shortcut = %q", h.Shortcut)
	}
	h.Shortcut = "MIN"
	if err := s.UpdateHotkey(h); err != nil {
		t.Fatal(err)
	}
	hotkeys, _ := s.ListHotkeys(p.ID)
	if len(hotkeys) != 1 || hotkeys[0].Shortcut != "num_-" {
		t.Fatalf("hotkeys after update = %+v", hotkeys)
	}
}
