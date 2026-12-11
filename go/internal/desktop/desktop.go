// Package desktop is the GUI-free half of the RubyMUD desktop app
// (cmd/rubymud-desktop): where its data lives, which loopback port it serves
// on, and starting/stopping the in-process mudhost. It has no Wails dependency
// so it is built and tested with the rest of the server module.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"rubymud/go/internal/hostapp"
	"rubymud/go/internal/storage"
)

const (
	// AppName names the per-user data directory and the window.
	AppName = "RubyMUD"
	// DBFileName is the SQLite database inside the data directory.
	DBFileName = "mudhost.db"
	// PortFileName stores the loopback port the webview origin is bound to.
	PortFileName = "desktop-port"
	// LogFileName receives the server log of the current run; the previous
	// run's log is kept next to it as PrevLogFileName.
	LogFileName     = "rubymud.log"
	PrevLogFileName = "rubymud.prev.log"

	loopbackHost = "127.0.0.1"
)

// DataDir is the per-user application data directory: %AppData%\RubyMUD on
// Windows, ~/Library/Application Support/RubyMUD on macOS and
// $XDG_CONFIG_HOME/RubyMUD (default ~/.config/RubyMUD) on Linux.
func DataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(base, AppName), nil
}

// ListenLoopback binds 127.0.0.1 on the port saved in dataDir so the webview
// keeps the same origin, and with it the same localStorage (font size,
// layout, command history), across launches. Without a saved port, or when the
// saved one is taken, it binds a free port and saves that instead.
func ListenLoopback(dataDir string) (net.Listener, error) {
	portFile := filepath.Join(dataDir, PortFileName)
	saved, ok := readPort(portFile)
	if ok {
		ln, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, strconv.Itoa(saved)))
		if err == nil {
			return ln, nil
		}
		log.Printf("saved desktop port %d is unavailable (%v); choosing a new one, the window starts with fresh local settings", saved, err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := writePort(portFile, port); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

func readPort(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

// writePort replaces the port file atomically so a crash never leaves a
// half-written port behind.
func writePort(path string, port int) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil {
		return fmt.Errorf("save desktop port: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("save desktop port: %w", err)
	}
	return nil
}

// OpenLog starts this run's log file in dataDir, keeping the previous run's
// log as PrevLogFileName. A desktop app started from Finder has no terminal,
// so this file is where server messages can be read.
func OpenLog(dataDir string) (*os.File, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory %s: %w", dataDir, err)
	}
	current := filepath.Join(dataDir, LogFileName)
	if err := os.Rename(current, filepath.Join(dataDir, PrevLogFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("rotate log: %w", err)
	}
	return os.OpenFile(current, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
}

// Server is the in-process mudhost of the desktop app.
type Server struct {
	// URL is the loopback address the window opens.
	URL     string
	DataDir string

	host     *hostapp.Host
	served   chan struct{} // closed when Serve returns
	serveErr error         // Serve's result, readable once served is closed
}

// Start creates dataDir if needed, opens its database and serves mudhost on
// loopback. Network access is never opened: the listener is always
// 127.0.0.1, whatever Web Access listener the database has saved.
func Start(dataDir string) (*Server, error) {
	dbPath := filepath.Join(dataDir, DBFileName)
	configDir, err := hostapp.PrepareDirs(dbPath, "")
	if err != nil {
		return nil, err
	}
	store, err := hostapp.OpenStore(dbPath)
	if err != nil {
		return nil, err
	}
	if err := disableWebAccess(store); err != nil {
		_ = store.Close()
		return nil, err
	}
	ln, err := ListenLoopback(dataDir)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	addr := ln.Addr().String()
	host, err := hostapp.New(store, hostapp.Options{
		ConfigDir:  configDir,
		ListenAddr: addr,
		ListenSet:  true,
	})
	if err != nil {
		_ = ln.Close()
		_ = store.Close()
		return nil, err
	}
	s := &Server{
		URL:     "http://" + addr + "/",
		DataDir: dataDir,
		host:    host,
		served:  make(chan struct{}),
	}
	go func() {
		s.serveErr = host.Serve(ln)
		close(s.served)
	}()
	log.Printf("RubyMUD desktop serving %s using db %s", s.URL, dbPath)
	return s, nil
}

// disableWebAccess turns off a Web Access (Basic Auth) gate saved in the
// desktop database. The desktop window cannot answer a Basic Auth challenge,
// so a gate enabled from Settings would lock the window out; switching it off
// at launch means a restart always recovers. The desktop app only listens on
// loopback, where the gate is not needed; network use is the mudhost build.
func disableWebAccess(store *storage.Store) error {
	settings, err := store.GetWebAuthSettings()
	if err != nil {
		return fmt.Errorf("load Web Access settings: %w", err)
	}
	if !settings.Enabled {
		return nil
	}
	settings.Enabled = false
	if _, err := store.SaveWebAuthSettings(settings); err != nil {
		return fmt.Errorf("disable Web Access: %w", err)
	}
	log.Printf("Web Access was enabled in this database; disabled it, the desktop app is loopback-only")
	return nil
}

// Done is closed when the server stops serving; Err then tells why.
func (s *Server) Done() <-chan struct{} { return s.served }

// Err is http.ErrServerClosed after Shutdown, or the error the server failed
// with on its own. It is valid only after Done is closed.
func (s *Server) Err() error { return s.serveErr }

// Shutdown stops the HTTP server, closes every game session and the
// database. ctx bounds the wait for in-flight HTTP requests.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.host.Shutdown(ctx)
	<-s.served
	if err == nil && s.serveErr != nil && !errors.Is(s.serveErr, http.ErrServerClosed) {
		err = s.serveErr
	}
	return err
}
