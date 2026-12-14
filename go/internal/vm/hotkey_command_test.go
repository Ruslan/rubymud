package vm

import "testing"

// #hotkey and #hot with a JMC/Tortilla key name store, and echo, the name the
// browser matches key presses against.
func TestHotkeyCommandStoresCanonicalShortcut(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}

	cases := []struct{ input, shortcut, echo string }{
		{"#hot {NUM8} {север}", "num_8", "#hotkey {num_8} {север}"},
		{"#hotkey {shift+ctrl+F1} {score}", "ctrl+shift+f1", "#hotkey {ctrl+shift+f1} {score}"},
		{"#hot {Add} {взять все}", "num_+", "#hotkey {num_+} {взять все}"},
		{"#hotkey {ctrl+q} {quit}", "ctrl+q", "#hotkey {ctrl+q} {quit}"},
	}
	for _, c := range cases {
		res := v.ProcessInputDetailed(c.input)
		if len(res) != 1 || res[0].Text != c.echo {
			t.Errorf("%s: echo = %+v, want %q", c.input, res, c.echo)
		}
	}

	hotkeys, err := store.ListHotkeys(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hotkeys) != len(cases) {
		t.Fatalf("hotkeys = %+v", hotkeys)
	}
	for i, c := range cases {
		if hotkeys[i].Shortcut != c.shortcut {
			t.Errorf("%s: stored %q, want %q", c.input, hotkeys[i].Shortcut, c.shortcut)
		}
	}
}
