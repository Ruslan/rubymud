package desktop

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"rubymud/go/internal/hostapp"
)

func TestDataDirIsPerUserConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CONFIG_HOME applies to Linux; macOS/Windows use os.UserConfigDir's fixed locations")
	}
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	got, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir: %v", err)
	}
	if want := filepath.Join(base, "RubyMUD"); got != want {
		t.Fatalf("DataDir = %q, want %q", got, want)
	}
}

// WebView2's data (caches included) is machine-local: os.UserCacheDir, which
// is %LocalAppData% on Windows, not the roaming %AppData% of DataDir.
func TestWebViewDataDirIsPerUserCacheDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG_CACHE_HOME applies to Linux; Windows reads %LocalAppData%")
	}
	base := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", base)
	got, err := WebViewDataDir()
	if err != nil {
		t.Fatalf("WebViewDataDir: %v", err)
	}
	if want := filepath.Join(base, "RubyMUD", "WebView2"); got != want {
		t.Fatalf("WebViewDataDir = %q, want %q", got, want)
	}
}

func listenerPort(t *testing.T, ln net.Listener) int {
	t.Helper()
	addr := ln.Addr().(*net.TCPAddr)
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("listener bound to %s, want 127.0.0.1 only", addr)
	}
	return addr.Port
}

func savedPort(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, PortFileName))
	if err != nil {
		t.Fatalf("read port file: %v", err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("port file %q: %v", raw, err)
	}
	return port
}

func TestListenLoopbackSavesAndReusesPort(t *testing.T) {
	dir := t.TempDir()

	first, err := ListenLoopback(dir)
	if err != nil {
		t.Fatalf("first ListenLoopback: %v", err)
	}
	port := listenerPort(t, first)
	if got := savedPort(t, dir); got != port {
		t.Fatalf("saved port = %d, want bound port %d", got, port)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := ListenLoopback(dir)
	if err != nil {
		t.Fatalf("second ListenLoopback: %v", err)
	}
	defer second.Close()
	if got := listenerPort(t, second); got != port {
		t.Fatalf("relaunch bound port %d, want the saved %d (webview origin must stay stable)", got, port)
	}
}

func writeSavedPort(t *testing.T, dir string, port int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, PortFileName), []byte(strconv.Itoa(port)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A saved port that stays busy gets a temporary port for this run only: the
// saved port, and with it the window origin and its localStorage, is kept for
// the next launch.
func TestListenLoopbackKeepsSavedPortWhenItStaysBusy(t *testing.T) {
	dir := t.TempDir()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port
	writeSavedPort(t, dir, busyPort)

	ln, err := ListenLoopback(dir)
	if err != nil {
		t.Fatalf("ListenLoopback with busy saved port: %v", err)
	}
	defer ln.Close()
	if got := listenerPort(t, ln); got == busyPort {
		t.Fatalf("bound the busy port %d", busyPort)
	}
	if saved := savedPort(t, dir); saved != busyPort {
		t.Fatalf("saved port rewritten to %d, want the original %d kept", saved, busyPort)
	}
}

// A saved port that is busy only briefly (the previous run still closing,
// another program probing it) is waited for.
func TestListenLoopbackRetriesBrieflyBusySavedPort(t *testing.T) {
	dir := t.TempDir()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busyPort := busy.Addr().(*net.TCPAddr).Port
	writeSavedPort(t, dir, busyPort)
	go func() {
		time.Sleep(150 * time.Millisecond)
		busy.Close()
	}()

	ln, err := ListenLoopback(dir)
	if err != nil {
		t.Fatalf("ListenLoopback: %v", err)
	}
	defer ln.Close()
	if got := listenerPort(t, ln); got != busyPort {
		t.Fatalf("bound %d, want the saved %d once it was free", got, busyPort)
	}
}

// The first port comes from a fixed range below the OS ephemeral range, so it
// is unlikely to be taken by an outgoing connection on a later launch.
func TestListenLoopbackChoosesFirstPortInFixedRange(t *testing.T) {
	for i := 0; i < 5; i++ {
		dir := t.TempDir()
		ln, err := ListenLoopback(dir)
		if err != nil {
			t.Fatalf("ListenLoopback: %v", err)
		}
		port := listenerPort(t, ln)
		ln.Close()
		if port < firstPortMin || port > firstPortMax {
			t.Fatalf("first port %d outside %d-%d", port, firstPortMin, firstPortMax)
		}
		if saved := savedPort(t, dir); saved != port {
			t.Fatalf("saved %d, bound %d", saved, port)
		}
	}
}

func TestListenLoopbackIgnoresCorruptPortFile(t *testing.T) {
	for _, content := range []string{"", "not-a-port", "0", "70000", "-1"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, PortFileName), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		ln, err := ListenLoopback(dir)
		if err != nil {
			t.Fatalf("ListenLoopback with port file %q: %v", content, err)
		}
		if saved := savedPort(t, dir); saved != listenerPort(t, ln) {
			t.Fatalf("port file %q: saved %d, bound %d", content, saved, listenerPort(t, ln))
		}
		ln.Close()
	}
}

func TestOpenLogKeepsPreviousRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "RubyMUD")
	for _, line := range []string{"first run\n", "second run\n"} {
		f, err := OpenLog(dir)
		if err != nil {
			t.Fatalf("OpenLog: %v", err)
		}
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if got, _ := os.ReadFile(filepath.Join(dir, LogFileName)); string(got) != "second run\n" {
		t.Fatalf("current log = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, PrevLogFileName)); string(got) != "first run\n" {
		t.Fatalf("previous log = %q", got)
	}
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func shutdown(t *testing.T, s *Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("Done not closed after Shutdown")
	}
	if !errors.Is(s.Err(), http.ErrServerClosed) {
		t.Fatalf("Err = %v, want http.ErrServerClosed", s.Err())
	}
}

// First launch creates the data directory, database, config dir and port
// file; a relaunch serves the same origin from the same database.
func TestStartCreatesDataDirAndRelaunchKeepsOrigin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "RubyMUD")

	first, err := Start(dir, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for _, name := range []string{DBFileName, "config", PortFileName} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s not created on first run: %v", name, err)
		}
	}
	if want := "http://127.0.0.1:" + strconv.Itoa(savedPort(t, dir)) + "/"; first.URL != want {
		t.Fatalf("URL = %q, want %q", first.URL, want)
	}
	if code := get(t, first.URL+"favicon.ico"); code != http.StatusNoContent {
		t.Fatalf("favicon status = %d", code)
	}
	shutdown(t, first)
	if _, err := http.Get(first.URL + "favicon.ico"); err == nil {
		t.Fatal("server still answering after Shutdown")
	}

	second, err := Start(dir, nil)
	if err != nil {
		t.Fatalf("relaunch Start: %v", err)
	}
	defer shutdown(t, second)
	if second.URL != first.URL {
		t.Fatalf("relaunch URL = %q, want %q", second.URL, first.URL)
	}
}

// A Web Access gate saved in the database (for example by the mudhost build
// pointed at the same file) would make the webview answer 401 forever. The
// desktop run must switch it off for this process only: the saved settings,
// including a network listener that requires the gate, stay exactly as they
// were, so the database still starts under mudhost with its protection.
func TestStartLeavesSavedWebAccessUntouched(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, DBFileName)
	store, err := hostapp.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := store.GetWebAuthSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Enabled, settings.Username, settings.PasswordHash = true, "player", string(hash)
	settings.ListenAddr = "0.0.0.0:8080"
	saved, err := store.SaveWebAuthSettings(settings)
	if err != nil {
		t.Fatalf("seed Web Access: %v", err)
	}
	store.Close()

	s, err := Start(dir, nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if code := get(t, s.URL); code == http.StatusUnauthorized {
		t.Fatal("desktop window would get 401: Web Access gate still active")
	}
	shutdown(t, s)

	store, err = hostapp.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after, err := store.GetWebAuthSettings()
	if err != nil {
		t.Fatal(err)
	}
	if after.Enabled != saved.Enabled || after.Username != saved.Username || after.PasswordHash != saved.PasswordHash ||
		after.ListenAddr != saved.ListenAddr || after.Revision != saved.Revision {
		t.Fatalf("desktop run changed saved Web Access settings:\n got %+v\nwant %+v", after, saved)
	}
}

type recordingOpener struct{ windows, browser []string }

func (o *recordingOpener) OpenWindow(name, title, url string) error {
	o.windows = append(o.windows, name+"|"+title+"|"+url)
	return nil
}

func (o *recordingOpener) OpenBrowser(url string) error {
	o.browser = append(o.browser, url)
	return nil
}

// The served page announces desktop mode and the UI's open requests reach
// the opener the app passed to Start.
func TestStartWiresDesktopOpener(t *testing.T) {
	opener := &recordingOpener{}
	s, err := Start(t.TempDir(), opener)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer shutdown(t, s)

	resp, err := http.Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), "window.APP_DESKTOP=true") {
		t.Fatal("served page does not announce desktop mode")
	}
	match := regexp.MustCompile(`window\.API_TOKEN="([0-9a-f]+)"`).FindSubmatch(page)
	if match == nil {
		t.Fatal("no API token in boot data")
	}

	req, _ := http.NewRequest(http.MethodPost, s.URL+"api/desktop/open", strings.NewReader(`{"url":"/settings","name":"settings","target":"window"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", string(match[1]))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("open status = %d", resp.StatusCode)
	}
	// A fresh database is English until the first-run wizard picks a language.
	if want := "settings|RubyMUD — Settings|" + s.URL + "settings"; len(opener.windows) != 1 || opener.windows[0] != want {
		t.Fatalf("windows = %q, want %q", opener.windows, want)
	}
}

// The log records sent commands, which can include typed passwords: only the
// user may read it, including a previous run's log written before this rule.
func TestOpenLogIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, LogFileName), []byte("older run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := OpenLog(dir)
	if err != nil {
		t.Fatalf("OpenLog: %v", err)
	}
	f.Close()
	for _, name := range []string{LogFileName, PrevLogFileName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s mode = %o, want 600", name, perm)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stderr closed") }

// An app started from Finder may have no usable stderr; the log file must
// still get every line.
func TestLogOutputWritesFileEvenWhenConsoleFails(t *testing.T) {
	var file strings.Builder
	out := LogOutput(&file, failingWriter{})
	if _, err := out.Write([]byte("line\n")); err != nil {
		t.Logf("write reported %v (ignored by log)", err)
	}
	if file.String() != "line\n" {
		t.Fatalf("log file got %q", file.String())
	}
}
