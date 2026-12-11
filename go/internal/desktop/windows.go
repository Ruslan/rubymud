package desktop

import "fmt"

// MainWindowName is the game window's name. No request may open or reuse it:
// it would navigate the game window away from the game.
const MainWindowName = "main"

// appWindowNames are the names the UI opens its pages under
// (ui/src/desktopOpen.ts openAppWindow callers).
var appWindowNames = map[string]bool{
	"settings": true,
}

// CheckWindowName refuses a window name the UI never uses: the main window's,
// an empty or "_..." name (a new window per request) and anything unknown.
func CheckWindowName(name string) error {
	if name == MainWindowName || !appWindowNames[name] {
		return fmt.Errorf("unknown window %q", name)
	}
	return nil
}
