package hostapp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rubymud/go/internal/buildinfo"
)

func TestRuntimeDataDirUsesResolvedSQLitePath(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		db   string
		want string
	}{
		{name: "disk file URI", db: "file:" + filepath.Join(dir, "mudhost.db") + "?cache=shared", want: dir},
		{name: "memory URI fallback", db: "file:volatile?mode=memory&cache=shared", want: "."},
		{name: "encoded memory URI fallback", db: "file:%3Amemory%3A?cache=shared", want: "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RuntimeDataDir(tc.db)
			if err != nil {
				t.Fatalf("RuntimeDataDir(%q): %v", tc.db, err)
			}
			if got != tc.want {
				t.Fatalf("RuntimeDataDir = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrepareDirsCreatesDataAndDefaultConfigDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "data")
	configDir, err := PrepareDirs(filepath.Join(root, "mudhost.db"), "")
	if err != nil {
		t.Fatalf("PrepareDirs: %v", err)
	}
	if want := filepath.Join(root, "config"); configDir != want {
		t.Fatalf("config dir = %q, want %q", configDir, want)
	}
	for _, dir := range []string{root, configDir} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("%s not created: %v", dir, err)
		}
	}

	explicit := filepath.Join(t.TempDir(), "exports")
	got, err := PrepareDirs(filepath.Join(root, "mudhost.db"), explicit)
	if err != nil || got != explicit {
		t.Fatalf("PrepareDirs explicit = %q, %v; want %q", got, err, explicit)
	}
	if _, err := os.Stat(explicit); err != nil {
		t.Fatalf("explicit config dir not created: %v", err)
	}
}

// fakeMUD accepts one telnet connection and reports when the host closes it.
func fakeMUD(t *testing.T) (addr string, closed <-chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake MUD: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	done := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("Welcome to the test location.\r\n"))
		_, _ = io.Copy(io.Discard, conn) // returns once the host closes its side
		close(done)
	}()
	return ln.Addr().String(), done
}

// The desktop lifecycle: bind loopback first, build the host for exactly that
// address, serve, then Shutdown must stop HTTP, close the live game session
// (TCP closed, session marked disconnected) and close the store.
func TestHostServesBoundListenerAndShutdownClosesSessions(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mudhost.db")
	configDir, err := PrepareDirs(dbPath, "")
	if err != nil {
		t.Fatalf("PrepareDirs: %v", err)
	}
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	mudAddr, mudClosed := fakeMUD(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, err := New(store, Options{
		ConfigDir:  configDir,
		ListenAddr: ln.Addr().String(),
		ListenSet:  true,
		MUDAddr:    mudAddr,
	})
	if err != nil {
		_ = ln.Close()
		t.Fatalf("New: %v", err)
	}
	if host.Listener.CurrentAddr != ln.Addr().String() {
		t.Fatalf("listener current addr = %q, want %q", host.Listener.CurrentAddr, ln.Addr())
	}
	records, err := store.ListSessions()
	if err != nil || len(records) != 1 {
		t.Fatalf("sessions = %v, %v; want one default session", records, err)
	}
	sessionID := records[0].ID
	if _, ok := host.Manager.GetSession(sessionID); !ok {
		t.Fatalf("initial MUD session %d not connected", sessionID)
	}

	served := make(chan error, 1)
	go func() { served <- host.Serve(ln) }()

	resp, err := http.Get("http://" + ln.Addr().String() + "/favicon.ico")
	if err != nil {
		t.Fatalf("GET favicon: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("favicon status = %d, want 204", resp.StatusCode)
	}

	// Read the record before the store closes; Shutdown must leave it disconnected.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := host.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("Serve returned %v, want http.ErrServerClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after Shutdown")
	}
	// Serve started the update check loop; Shutdown stopped it before closing the store.
	if host.updatesDone == nil {
		t.Fatal("Serve did not start the update check loop")
	}
	select {
	case <-host.updatesDone:
	default:
		t.Fatal("update check loop still running after Shutdown")
	}
	select {
	case <-mudClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("game session TCP connection still open after Shutdown")
	}
	if _, ok := host.Manager.GetSession(sessionID); ok {
		t.Fatal("manager still holds the session after Shutdown")
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/favicon.ico"); err == nil {
		t.Fatal("server still answering after Shutdown")
	}

	reopened, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	record, err := reopened.GetSession(sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if record.Status != "disconnected" || record.LastDisconnectedAt == nil {
		t.Fatalf("session after Shutdown: status=%q last_disconnected_at=%v; want disconnected with a timestamp", record.Status, record.LastDisconnectedAt)
	}
}

func TestNewRejectsInvalidMUDAddress(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mudhost.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()
	_, err = New(store, Options{ConfigDir: dir, MUDAddr: "no-port"})
	if err == nil || err.Error()[:len("invalid mud address: ")] != "invalid mud address: " {
		t.Fatalf("New error = %v, want the mudhost 'invalid mud address:' prefix", err)
	}
}

// Presets are a desktop first-run feature: the server build starts a fresh
// database empty, following the system language, with no first-run marker.
func TestNewDoesNotApplyPresets(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := New(store, Options{ConfigDir: t.TempDir()}); err != nil {
		t.Fatalf("New: %v", err)
	}
	sessions, _ := store.ListSessions()
	profiles, _ := store.ListProfiles()
	lang, _ := store.GetSetting("language")
	marker, _ := store.GetSetting("desktop.first_run_preset")
	if len(sessions) != 0 || len(profiles) != 0 || lang != "auto" || marker != "" {
		t.Fatalf("server build changed a fresh DB: sessions=%d profiles=%d language=%q marker=%q", len(sessions), len(profiles), lang, marker)
	}
}

// The new-version check is on by default in the desktop app and off for
// mudhost, and a test feed address replaces GitHub.
func TestNewWiresUpdateCheckPerMode(t *testing.T) {
	previous := buildinfo.Version
	buildinfo.Version = "v0.3.0" // a test binary is "dev", which never checks
	defer func() { buildinfo.Version = previous }()
	var requests atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tag_name":"v99.0.0","html_url":"https://github.com/Ruslan/rubymud/releases/tag/v99.0.0"}`)
	}))
	defer feed.Close()

	for _, desktop := range []bool{false, true} {
		store, err := OpenStore(filepath.Join(t.TempDir(), "mudhost.db"))
		if err != nil {
			t.Fatal(err)
		}
		host, err := New(store, Options{ConfigDir: t.TempDir(), DesktopMode: desktop, UpdateCheckBaseURL: feed.URL})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if got := host.Updates.Enabled(); got != desktop {
			t.Fatalf("desktop=%t: update check enabled = %t", desktop, got)
		}
		err = host.Updates.Check(context.Background(), false)
		if desktop && err != nil {
			t.Fatalf("desktop check against the test feed: %v", err)
		}
		if !desktop && err == nil {
			t.Fatal("mudhost checked although its default is off")
		}
		if desktop && host.Updates.Notice() == nil {
			t.Fatal("desktop: no notice for v99.0.0")
		}
		if err := host.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("feed requests = %d, want 1 (desktop only)", got)
	}
}
