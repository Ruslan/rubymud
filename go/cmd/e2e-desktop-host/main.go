//go:build e2e

// Command e2e-desktop-host runs the desktop app's in-process server
// (desktop.Start: loopback only, desktop mode, first-run setup) without Wails,
// so the live E2E can drive the desktop UI in headless Chromium. It is built
// only with the e2e tag and changes no security setting: it serves exactly
// what the app serves, minus the native window. New windows and the system
// browser are not opened; those requests are logged to stderr instead.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"rubymud/go/internal/desktop"
	appi18n "rubymud/go/internal/i18n"
)

type logOpener struct{}

func (logOpener) OpenWindow(name, title, url string) error {
	log.Printf("e2e desktop: open window name=%q title=%q url=%s", name, title, url)
	return nil
}

func (logOpener) OpenBrowser(url string) error {
	log.Printf("e2e desktop: open browser url=%s", url)
	return nil
}

func main() {
	dataDir := flag.String("data-dir", "", "desktop data directory (a fresh temporary one)")
	flag.Parse()
	if *dataDir == "" {
		fatal(fmt.Errorf("--data-dir is required"))
	}
	log.SetOutput(os.Stderr)
	// As the app does (cmd/rubymud-desktop): auto follows the environment.
	log.Printf("system language: %s", appi18n.InitSystemLocale())
	server, err := desktop.Start(*dataDir, logOpener{})
	if err != nil {
		fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"ready": true, "url": server.URL}); err != nil {
		fatal(err)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case <-stop:
	case <-server.Done():
		fatal(fmt.Errorf("desktop server stopped: %v", server.Err()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
