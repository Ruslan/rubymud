// Package desktop is the GUI-free half of the RubyMUD desktop app
// (cmd/rubymud-desktop): where its data lives, which loopback port it serves
// on, and starting/stopping the in-process mudhost. It has no Wails dependency
// so it is built and tested with the rest of the server module.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"rubymud/go/internal/firstrun"
	"rubymud/go/internal/hostapp"
	"rubymud/go/internal/updatecheck"
	"rubymud/go/internal/web"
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
	// WebViewDirName is the Windows WebView2 user data folder (the window's
	// localStorage, cache and cookies), under AppName in the local
	// (non-roaming) per-user folder: see WebViewDataDir. macOS and Linux keep
	// their WebKit data in their own per-user locations.
	WebViewDirName = "WebView2"
	// LinuxProgramName is the GTK program name on Linux: the binary, the
	// .desktop file and the icon of the Linux package carry it too.
	LinuxProgramName = "rubymud"

	loopbackHost = "127.0.0.1"

	// The first port is chosen at random from this range, below the
	// ephemeral ranges of macOS (49152+) and Linux (32768+), so outgoing
	// connections are unlikely to hold it on a later launch.
	firstPortMin = 20000
	firstPortMax = 29999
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

// WebViewDataDir is the WebView2 user data folder: %LocalAppData%\RubyMUD\WebView2
// on Windows (os.UserCacheDir; the window's localStorage lives there too).
// Not the roaming %AppData% of DataDir: WebView2's caches are large and
// machine-specific, so they must not travel with a roaming profile.
func WebViewDataDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache directory: %w", err)
	}
	return filepath.Join(base, AppName, WebViewDirName), nil
}

// savedPortRetryDelays are the waits between attempts to bind a busy saved
// port: the previous run may still be closing it, or another program may hold
// it for a moment. About 1.5s in all before falling back.
var savedPortRetryDelays = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}

// ListenLoopback binds 127.0.0.1 on the port saved in dataDir so the webview
// keeps the same origin, and with it the same localStorage (font size,
// layout, command history), across launches.
//
// Without a saved port it picks a free one in firstPortMin..firstPortMax and
// saves it. A saved port that stays busy after a few retries is never
// replaced: this run serves on a temporary port (with fresh window settings)
// and the next launch tries the saved one again.
func ListenLoopback(dataDir string) (net.Listener, error) {
	portFile := filepath.Join(dataDir, PortFileName)
	saved, ok := readPort(portFile)
	if ok {
		addr := net.JoinHostPort(loopbackHost, strconv.Itoa(saved))
		ln, err := net.Listen("tcp", addr)
		for _, delay := range savedPortRetryDelays {
			if err == nil {
				break
			}
			time.Sleep(delay)
			ln, err = net.Listen("tcp", addr)
		}
		if err == nil {
			return ln, nil
		}
		tmp, tmpErr := listenInRange()
		if tmpErr != nil {
			return nil, tmpErr
		}
		log.Printf("saved desktop port %d is busy (%v); serving on %s for this run only, the window starts with fresh local settings; %s still names %d for the next launch",
			saved, err, tmp.Addr(), PortFileName, saved)
		return tmp, nil
	}
	ln, err := listenInRange()
	if err != nil {
		return nil, err
	}
	if err := writePort(portFile, ln.Addr().(*net.TCPAddr).Port); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// listenInRange binds the first free port of firstPortMin..firstPortMax,
// starting at a random one, and falls back to any free port if the whole
// range is taken.
func listenInRange() (net.Listener, error) {
	span := firstPortMax - firstPortMin + 1
	start := rand.IntN(span)
	for i := 0; i < span; i++ {
		port := firstPortMin + (start+i)%span
		ln, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, strconv.Itoa(port)))
		if err == nil {
			return ln, nil
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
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
// so this file is where server messages can be read. Both files are private
// (0600): the log records sent commands, which can include typed passwords.
// On Windows the mode bits only drive the read-only attribute (left off);
// there the file is private because %AppData% is readable by its user only.
func OpenLog(dataDir string) (*os.File, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory %s: %w", dataDir, err)
	}
	current := filepath.Join(dataDir, LogFileName)
	prev := filepath.Join(dataDir, PrevLogFileName)
	if err := os.Rename(current, prev); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("rotate log: %w", err)
	} else if err == nil {
		// A log from a build that created it world-readable.
		_ = os.Chmod(prev, 0o600)
	}
	f, err := os.OpenFile(current, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("restrict log permissions: %w", err)
	}
	return f, nil
}

// LogOutput is where the desktop app's log goes: the log file first, then the
// console. io.MultiWriter stops at the first failing writer, and an app
// started from Finder may have no usable stderr, so the file must come first.
func LogOutput(file, console io.Writer) io.Writer {
	return io.MultiWriter(file, console)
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
// 127.0.0.1, whatever Web Access listener the database has saved, and a saved
// Web Access gate is ignored for this run without being rewritten.
//
// opener opens the native windows and system browser that the UI asks for
// (its WebView ignores window.open and target=_blank); nil disables that.
func Start(dataDir string, opener web.DesktopOpener) (*Server, error) {
	dbPath := filepath.Join(dataDir, DBFileName)
	configDir, err := hostapp.PrepareDirs(dbPath, "")
	if err != nil {
		return nil, err
	}
	store, err := hostapp.OpenStore(dbPath)
	if err != nil {
		return nil, err
	}
	// First launch on a fresh database: nothing is set up here; the window
	// shows the first-run wizard (FirstRunWizard below). A database already in
	// use (opened from mudhost, say) is marked done so it never gets the
	// wizard. mudhost does neither.
	if skipped, err := firstrun.SkipIfUsed(store); err != nil {
		_ = store.Close()
		return nil, err
	} else if skipped {
		log.Printf("first launch on a database in use: no first-run setup")
	}
	// Tests point the new-version check at a fake feed; loopback only.
	updateFeed, err := updatecheck.TestFeedURL(os.LookupEnv)
	if err != nil {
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
		// The window cannot answer a Basic Auth challenge: a saved Web Access
		// gate is off for this run only and Settings cannot turn it on. The
		// saved settings are not touched, so the same database still starts
		// under mudhost with its protection.
		DesktopMode:        true,
		DesktopOpener:      opener,
		FirstRunWizard:     true,
		UpdateCheckBaseURL: updateFeed,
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
