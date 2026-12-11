package desktop

import "testing"

// The UI opens its pages in named windows; the opener must not let a request
// take over the game window or spawn windows under names the UI never uses.
func TestCheckWindowName(t *testing.T) {
	if err := CheckWindowName("settings"); err != nil {
		t.Fatalf("settings: %v", err)
	}
	for _, name := range []string{MainWindowName, "", "_blank", "_self", "Settings", "settings ", "evil", "main2"} {
		if err := CheckWindowName(name); err == nil {
			t.Errorf("CheckWindowName(%q) = nil, want refusal", name)
		}
	}
}
