// Command rubymud-desktop is the RubyMUD desktop app: it starts the same
// mudhost server in-process on loopback and opens a native window on it.
// Closing the window shuts the server down and closes game sessions properly.
//
// It is a separate Go module so that its Wails (cgo, WebKit) dependency never
// reaches the server module: `go test ./...` and the CGO_ENABLED=0 mudhost
// build in go/ do not see this directory. Build it with
// scripts/build_desktop_mac (macOS) or `make desktop`.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	// Per-session timezones must resolve without system tzdata, as in mudhost.
	_ "time/tzdata"

	"github.com/wailsapp/wails/v3/pkg/application"

	"rubymud/go/internal/buildinfo"
	"rubymud/go/internal/desktop"
)

//go:embed build/appicon.png
var appIcon []byte

const (
	bundleID       = "com.rubymud.desktop"
	shutdownWindow = 5 * time.Second
)

func main() {
	var window atomic.Pointer[application.WebviewWindow]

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

	windowOptions := application.WebviewWindowOptions{
		Title:            desktop.AppName,
		Width:            1280,
		Height:           820,
		MinWidth:         640,
		MinHeight:        420,
		BackgroundColour: application.NewRGB(0x15, 0x19, 0x1e),
	}

	server, err := startServer()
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

	window.Store(app.Window.NewWithOptions(windowOptions))

	if err := app.Run(); err != nil {
		log.Printf("RubyMUD: %v", err)
		os.Exit(1)
	}
}

// startServer sends the log to the data directory (an app started from
// Finder has no terminal) and starts the in-process mudhost.
func startServer() (*desktop.Server, error) {
	dataDir, err := desktop.DataDir()
	if err != nil {
		return nil, err
	}
	logFile, err := desktop.OpenLog(dataDir)
	if err != nil {
		return nil, err
	}
	log.SetOutput(io.MultiWriter(os.Stderr, logFile))
	log.Printf("RubyMUD %s, data in %s", buildinfo.Version, dataDir)
	return desktop.Start(dataDir)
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
