// Package hostapp wires one mudhost process: runtime directories, the SQLite
// store, the session manager and the web server. cmd/mudhost and the desktop
// app (cmd/rubymud-desktop) both start the host through it, so the two builds
// run the same server and differ only in where their options come from.
//
// Errors carry the same prefixes cmd/mudhost has always logged before exiting,
// so `log.Fatal(err)` there prints exactly what `log.Fatalf("prefix: %v")` did.
package hostapp

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"rubymud/go/internal/buildinfo"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/updatecheck"
	"rubymud/go/internal/web"
)

// Options are the inputs of one host: cmd/mudhost fills them from flags and
// environment, the desktop app from its per-user data directory.
type Options struct {
	// ConfigDir receives exported profile .tt files; PrepareDirs defaults it.
	ConfigDir string
	// ListenAddr overrides the database-owned Web Access listener when
	// ListenSet is true (an explicit --listen); otherwise it is ignored and the
	// saved listener, or the loopback first-run default, is used.
	ListenAddr string
	ListenSet  bool
	// MUDAddr, when set, ensures a default session for host:port and connects it.
	MUDAddr   string
	BasicAuth web.BasicAuth
	MCP       web.MCPConfig
	// DesktopMode is the desktop app's local-only server: a saved Web Access
	// gate is off for this process (nothing is written) and Settings cannot
	// change Web Access or the listener. See web.WebListenerConfig.
	DesktopMode bool
	// DesktopOpener opens new windows and the system browser for the desktop
	// app's UI (POST /api/desktop/open); used only with DesktopMode.
	DesktopOpener web.DesktopOpener
	// FirstRunWizard offers the first-run wizard on a fresh database
	// (web.Server.EnableFirstRunWizard). The desktop app sets it; mudhost
	// could opt in here later.
	FirstRunWizard bool
	// UpdateCheckBaseURL replaces the GitHub API for the new-version check.
	// Tests only (updatecheck.TestFeedURL); empty means GitHub.
	UpdateCheckBaseURL string
}

// RuntimeDataDir resolves the database path before runtime directories are
// created. SQLite file: DSNs need their physical target parsed first; memory
// DSNs intentionally fall back to the current directory for config exports
// rather than creating a literal directory named "file:".
func RuntimeDataDir(db string) (string, error) {
	_, physicalPath, err := storage.ResolveSQLitePath(db)
	if err != nil {
		return "", err
	}
	if physicalPath == "" {
		return ".", nil
	}
	return filepath.Dir(physicalPath), nil
}

// PrepareDirs creates the database directory and the profile export
// directory, returning the export directory (config/ next to the database
// unless configDir names one).
func PrepareDirs(dbPath, configDir string) (string, error) {
	// Resolve a SQLite URI before taking its directory; filepath.Dir("file:...")
	// would create the wrong path.
	dataDir, err := RuntimeDataDir(dbPath)
	if err != nil {
		return "", fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create data directory %s: %w", dataDir, err)
	}
	if configDir == "" {
		configDir = filepath.Join(dataDir, "config")
	}
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create config directory %s: %w", configDir, err)
	}
	return configDir, nil
}

// OpenStore opens (and migrates) the SQLite store.
func OpenStore(dbPath string) (*storage.Store, error) {
	store, err := storage.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open storage: %w", err)
	}
	return store, nil
}

// Host is a wired, not yet serving mudhost: the web server over a session
// manager over an open store.
type Host struct {
	Store    *storage.Store
	Manager  *session.Manager
	Server   *web.Server
	Listener web.WebListenerConfig
	// Updates checks GitHub for a newer release while the host serves; it is
	// on by default in the desktop app and off for mudhost.
	Updates *updatecheck.Checker

	updatesCtx  context.Context
	stopUpdates context.CancelFunc
	updatesOnce sync.Once     // starts Updates.Run with the first Serve, or never after Shutdown
	updatesDone chan struct{} // closed when Updates.Run returns; nil if never started
}

// New resolves the listener and MCP configuration, creates the session
// manager, connects the optional initial MUD session and builds the web
// server. opts.ConfigDir must already exist (see PrepareDirs). The caller
// keeps ownership of store until Shutdown.
func New(store *storage.Store, opts Options) (*Host, error) {
	persistedWebAuth, err := store.GetWebAuthSettings()
	if err != nil {
		return nil, fmt.Errorf("load Web Access settings: %w", err)
	}
	listenerConfig, err := web.ResolveWebListenerConfig(persistedWebAuth.ListenAddr, opts.ListenAddr, opts.ListenSet)
	if err != nil {
		return nil, fmt.Errorf("Web Access listener configuration: %w", err)
	}
	listenerConfig.DesktopMode = opts.DesktopMode
	if err := web.ValidateMCPConfig(listenerConfig.CurrentAddr, opts.MCP); err != nil {
		return nil, fmt.Errorf("MCP configuration: %w", err)
	}

	manager := session.NewManager(store)

	// If a MUD address is provided, ensure a default session exists and connect to it.
	if opts.MUDAddr != "" {
		host, port, err := SplitMudAddr(opts.MUDAddr)
		if err != nil {
			return nil, fmt.Errorf("invalid mud address: %w", err)
		}

		record, err := store.EnsureDefaultSession(host, port)
		if err != nil {
			return nil, fmt.Errorf("ensure default session: %w", err)
		}

		if _, err := manager.Connect(record.ID); err != nil {
			log.Printf("failed to connect to initial mud session: %v", err)
		}
	}

	server, err := web.NewWithWebListenerConfig(listenerConfig, manager, store, opts.ConfigDir, opts.BasicAuth, opts.MCP)
	if err != nil {
		return nil, fmt.Errorf("create web server: %w", err)
	}
	if opts.DesktopOpener != nil {
		server.SetDesktopOpener(opts.DesktopOpener)
	}
	if opts.FirstRunWizard {
		server.EnableFirstRunWizard()
	}
	updates := updatecheck.New(updatecheck.Config{
		Store:          store,
		CurrentVersion: buildinfo.Version,
		DefaultEnabled: opts.DesktopMode,
		BaseURL:        opts.UpdateCheckBaseURL,
	})
	server.SetUpdateChecker(updates)

	archiveCfg, startDelay, interval, err := logArchiveSettings(os.LookupEnv, listenerConfig.CurrentAddr)
	if err != nil {
		return nil, fmt.Errorf("log archive test hook: %w", err)
	}
	store.StartLogArchiver(archiveCfg, startDelay, interval)

	updatesCtx, stopUpdates := context.WithCancel(context.Background())
	return &Host{
		Store: store, Manager: manager, Server: server, Listener: listenerConfig,
		Updates: updates, updatesCtx: updatesCtx, stopUpdates: stopUpdates,
	}, nil
}

// ListenAndServe binds the resolved listener address and serves until the
// server is shut down.
func (h *Host) ListenAndServe() error {
	h.startUpdatesOnce()
	return h.Server.ListenAndServe()
}

// Serve serves on an already bound listener. The listener address must be
// the one New resolved (an explicit ListenAddr), so the exposure checks and
// the Settings status describe the socket that is really serving.
func (h *Host) Serve(listener net.Listener) error {
	h.startUpdatesOnce()
	return h.Server.Serve(listener)
}

// startUpdatesOnce starts the periodic update check with the first Serve; it
// waits StartupDelay and makes no request while the check is turned off.
func (h *Host) startUpdatesOnce() {
	h.updatesOnce.Do(func() {
		done := make(chan struct{})
		h.updatesDone = done
		go func() {
			defer close(done)
			h.Updates.Run(h.updatesCtx)
		}()
	})
}

// stopUpdatesAndWait ends the update check before the store closes: a check
// in flight is cancelled and its result is not written after Close.
func (h *Host) stopUpdatesAndWait(ctx context.Context) {
	h.stopUpdates()
	h.updatesOnce.Do(func() {}) // a Serve after Shutdown must not start it
	if h.updatesDone == nil {
		return
	}
	select {
	case <-h.updatesDone:
	case <-ctx.Done():
	}
}

// Shutdown stops accepting HTTP requests, waits for in-flight ones (bounded
// by ctx), closes every game session the way a user disconnect does (map
// recording stopped, session marked disconnected) and finally closes the
// store. It returns the first error; every step runs regardless.
func (h *Host) Shutdown(ctx context.Context) error {
	var first error
	h.stopUpdatesAndWait(ctx)
	if err := h.Server.Shutdown(ctx); err != nil {
		first = fmt.Errorf("shut down web server: %w", err)
	}
	h.Manager.CloseAll()
	if err := h.Store.Close(); err != nil && first == nil {
		first = fmt.Errorf("close storage: %w", err)
	}
	return first
}

// SplitMudAddr parses a host:port MUD address.
func SplitMudAddr(mudAddr string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(mudAddr)
	if err != nil {
		return "", 0, err
	}

	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, err
	}

	return host, port, nil
}
