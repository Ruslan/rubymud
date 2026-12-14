// Command rubymud-desktop is the RubyMUD desktop app: it starts the same
// mudhost server in-process on loopback and opens a native window on it.
// Closing the window shuts the server down and closes game sessions properly.
//
// It is a separate Go module so that its Wails (cgo, WebKit) dependency never
// reaches the server module: `go test ./...` and the CGO_ENABLED=0 mudhost
// build in go/ do not see this directory. Build it with
// scripts/build_desktop_mac, scripts/build_desktop_linux or
// scripts/build_desktop_windows (`make desktop`, `make desktop-windows`).
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	// Per-session timezones must resolve without system tzdata, as in mudhost.
	_ "time/tzdata"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"rubymud/go/internal/buildinfo"
	"rubymud/go/internal/desktop"
	appi18n "rubymud/go/internal/i18n"
)

//go:embed build/appicon.png
var appIcon []byte

const (
	bundleID       = "com.rubymud.desktop"
	shutdownWindow = 5 * time.Second
	// mainWindowName keeps the game window apart from the names the UI
	// gives the windows it opens (e.g. "settings"); OpenWindow refuses it.
	mainWindowName = desktop.MainWindowName
)

var windowBackground = application.NewRGB(0x15, 0x19, 0x1e)

func main() {
	var window atomic.Pointer[application.WebviewWindow]
	dataDir, _ := desktop.DataDir() // startServer reports the error

	// application.New enforces the single instance: a second launch notifies
	// this one (which focuses its window) and exits inside New, before it can
	// touch the log, the port or the database.
	app := application.New(application.Options{
		Name:        desktop.AppName,
		Description: "Local-first MUD client",
		Icon:        appIcon,
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		// GTK names the window (X11 WM_CLASS, Wayland app_id) and WebKitGTK
		// its data folder (~/.local/share/rubymud) after the program name;
		// fixed so they match rubymud.desktop whatever the binary is called.
		Linux: application.LinuxOptions{ProgramName: desktop.LinuxProgramName},
		Windows: application.WindowsOptions{
			// WebView2 keeps the window's localStorage (font size, layout,
			// command history) and its caches here: %LocalAppData%\RubyMUD\WebView2
			// rather than Wails' default %AppData%\RubyMUD.exe, which would
			// roam with the profile.
			WebviewUserDataPath: webViewDataDir(dataDir),
		},
		// Wails reports its errors here instead of on stderr, which a
		// Finder- or Explorer-started app does not have. A fatal one exits
		// right after this returns, so it is also shown (on Windows).
		ErrorHandler: func(err error) {
			log.Printf("RubyMUD: %v", err)
			var fatal *application.FatalError
			if errors.As(err, &fatal) {
				showFatal(err.Error(), dataDir)
			}
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: bundleID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				log.Printf("RubyMUD was launched again; focusing the open window")
				if w := window.Load(); w != nil {
					w.Restore()
					w.Show()
					w.Focus()
				}
			},
		},
	})

	// Windows only: without a WebView2 Runtime say so and exit, before the
	// server starts.
	checkWebView()

	windowOptions := application.WebviewWindowOptions{
		Name:             mainWindowName,
		Title:            desktop.AppName,
		Width:            1280,
		Height:           820,
		MinWidth:         640,
		MinHeight:        420,
		BackgroundColour: windowBackground,
	}

	server, err := startServer(&opener{app: app, urls: map[string]string{}})
	if err != nil {
		log.Printf("RubyMUD failed to start: %v", err)
		windowOptions.HTML = startupErrorPage(err)
	} else {
		windowOptions.URL = server.URL
		app.OnShutdown(func() {
			ctx, cancel := context.WithTimeout(context.Background(), shutdownWindow)
			defer cancel()
			if err := server.Shutdown(ctx); err != nil {
				log.Printf("shutdown: %v", err)
			}
			log.Printf("RubyMUD stopped")
		})
		go func() {
			<-server.Done()
			if err := server.Err(); !errors.Is(err, http.ErrServerClosed) {
				log.Printf("server stopped unexpectedly: %v", err)
				app.Quit()
			}
		}()
	}

	mainWindow := app.Window.NewWithOptions(windowOptions)
	window.Store(mainWindow)
	// Closing the game window ends the app even when Settings is still open:
	// a Settings window alone has no way back to the game.
	mainWindow.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		app.Quit()
	})

	if err := app.Run(); err != nil {
		log.Printf("RubyMUD: %v", err)
		os.Exit(1)
	}
}

// startServer sends the log to the data directory (an app started from
// Finder or Explorer has no terminal) and starts the in-process mudhost.
func startServer(opener *opener) (*desktop.Server, error) {
	dataDir, err := desktop.DataDir()
	if err != nil {
		return nil, err
	}
	logFile, err := desktop.OpenLog(dataDir)
	if err != nil {
		return nil, err
	}
	log.SetOutput(desktop.LogOutput(logFile, os.Stderr))
	log.Printf("RubyMUD %s, data in %s", buildinfo.Version, dataDir)
	// "auto" (a new database's interface language) follows this computer's
	// language: detect it once, before anything is served.
	log.Printf("system language: %s", appi18n.InitSystemLocale())
	return desktop.Start(dataDir, opener)
}

// opener opens what a browser would open in a new tab. The WebView mishandles
// window.open and target=_blank (WebKit ignores them; WebView2 opens a bare
// popup window of its own, which Wails 3.1.0 offers no hook to stop), so the
// UI asks the server (POST /api/desktop/open), which validates the URL and
// calls this.
type opener struct {
	app  *application.App
	mu   sync.Mutex
	urls map[string]string // named window -> the URL it was opened on
}

// OpenWindow shows a RubyMUD page in a native window. Like window.open with a
// name, a window of that name that is already open is reused and focused
// (navigated only when asked for a different URL, so unsaved edits survive a
// second click). Only the names the UI uses are accepted
// (desktop.CheckWindowName): never the main window, never an unnamed one.
func (o *opener) OpenWindow(name, title, url string) error {
	if err := desktop.CheckWindowName(name); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if w, ok := o.app.Window.GetByName(name); ok {
		if o.urls[name] != url {
			w.SetURL(url)
			o.urls[name] = url
		}
		w.Restore()
		w.Show()
		w.Focus()
		return nil
	}
	o.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             name,
		Title:            title,
		URL:              url,
		Width:            1180,
		Height:           800,
		MinWidth:         640,
		MinHeight:        420,
		BackgroundColour: windowBackground,
	})
	o.urls[name] = url
	return nil
}

// OpenBrowser hands an http(s) URL (an external link or a log download on
// this loopback server) to the system browser.
func (o *opener) OpenBrowser(url string) error {
	return o.app.Browser.OpenURL(url)
}

// webViewDataDir is the WebView2 user data folder (Windows only):
// desktop.WebViewDataDir, or inside the data directory when there is no
// local app data folder; empty leaves the Wails default.
func webViewDataDir(dataDir string) string {
	if dir, err := desktop.WebViewDataDir(); err == nil {
		return dir
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, desktop.WebViewDirName)
}

func startupErrorPage(err error) string {
	dataDir, _ := desktop.DataDir()
	return fmt.Sprintf(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>RubyMUD</title></head>
<body style="background:#15191e;color:#c0caf5;font:15px -apple-system,system-ui,sans-serif;padding:32px">
<h2 style="color:#f7768e">RubyMUD could not start</h2>
<pre style="white-space:pre-wrap">%s</pre>
<p>Data folder: <code>%s</code><br>Log: <code>%s</code></p>
</body></html>`, html.EscapeString(err.Error()), html.EscapeString(dataDir), html.EscapeString(desktop.LogFileName))
}
