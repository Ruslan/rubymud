package session

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

func russianLocalCommandStore(t *testing.T) *storage.Store {
	t.Helper()
	store := newTestStore(t)
	if err := store.EnsureSessionProfiles(1, "TestSession"); err != nil {
		t.Fatalf("EnsureSessionProfiles failed: %v", err)
	}
	if err := store.SetSetting(appi18n.LanguageSettingKey, "ru"); err != nil {
		t.Fatalf("SetSetting language: %v", err)
	}
	return store
}

func lastLogText(t *testing.T, store *storage.Store) string {
	t.Helper()
	logs, err := store.RecentLogs(1, 10)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	if len(logs) == 0 {
		t.Fatal("no log entries")
	}
	return logs[len(logs)-1].RawText
}

// The refusal names the Settings control the way the Russian Settings page
// labels it.
func TestDisabledLocalCommandsExplainInRussian(t *testing.T) {
	store := russianLocalCommandStore(t)
	v := vm.New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload(): %v", err)
	}
	sess := &Session{sessionID: 1, conn: &recordingConn{}, store: store, vm: v, clients: map[int]clientSink{}}

	for _, tc := range []struct{ command, want string }{
		{"#exec {/bin/echo} {nope}", "#exec выключен. Чтобы им пользоваться, включите «Разрешить #exec» в Настройках → «Приложение»."},
		{"#webfetch {https://example.invalid/items.txt} {q} {orc}", "#webfetch выключен. Чтобы им пользоваться, включите «Разрешить #webfetch» в Настройках → «Приложение»."},
	} {
		if _, err := sess.SendCommandWithTrace(tc.command, "input"); err != nil {
			t.Fatalf("SendCommandWithTrace(%q): %v", tc.command, err)
		}
		if got := lastLogText(t, store); !strings.Contains(got, tc.want) {
			t.Fatalf("%s: log = %q, want %q", tc.command, got, tc.want)
		}
	}
}

func TestLocalExecNoticesInRussian(t *testing.T) {
	sess := &Session{store: russianLocalCommandStore(t)}
	if got := sess.runLocalExec("items_db_client", nil); len(got) != 1 || got[0] != "#exec: путь нужно указать явно, например ./items_db_client" {
		t.Fatalf("bare path lines = %q", got)
	}
	if runtime.GOOS == "windows" {
		return
	}
	scriptPath := filepath.Join(t.TempDir(), "many_lines")
	script := "#!/bin/sh\ni=0\nwhile [ $i -lt 250 ]; do echo $i; i=$((i+1)); done\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write test script: %v", err)
	}
	lines := sess.runLocalExec(scriptPath, nil)
	if got := lines[len(lines)-1]; got != "#exec: вывод обрезан после 200 строк" {
		t.Fatalf("truncation notice = %q (lines %d)", got, len(lines))
	}
}

func TestLocalWebFetchNoticesInRussian(t *testing.T) {
	sess := &Session{store: russianLocalCommandStore(t)}
	if got := sess.runLocalWebFetch("http://example.com/", "q", "x"); len(got) != 1 || got[0] != "#webfetch: разрешены только адреса https://" {
		t.Fatalf("http rejection = %q", got)
	}
	if got := sess.runLocalWebFetch("https://127.0.0.1/", "q", "x"); len(got) != 1 || got[0] != "#webfetch: адрес 127.0.0.1 закрыт: он частный или локальный" {
		t.Fatalf("private address rejection = %q", got)
	}

	status := http.StatusOK
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	defer server.Close()
	oldResolver := resolvePublicHostFunc
	oldClient := webFetchHTTPClientFunc
	resolvePublicHostFunc = func(ctx context.Context, host string) (net.IP, error) { return net.ParseIP("93.184.216.34"), nil }
	webFetchHTTPClientFunc = func() *http.Client {
		client := server.Client()
		client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		return client
	}
	defer func() { resolvePublicHostFunc = oldResolver; webFetchHTTPClientFunc = oldClient }()

	if got := sess.runLocalWebFetch(server.URL+"/items.txt", "q", "x"); len(got) != 1 || got[0] != "#webfetch: пустой ответ" {
		t.Fatalf("empty response = %q", got)
	}
	status = http.StatusNotFound
	if got := sess.runLocalWebFetch(server.URL+"/items.txt", "q", "x"); len(got) != 1 || got[0] != "#webfetch: ответ HTTP 404" {
		t.Fatalf("HTTP status = %q", got)
	}
}

// A refusal raised inside the HTTP client keeps the request's method and URL.
func TestLocalErrorTextTranslatesInsideHTTPClientErrors(t *testing.T) {
	refusal := newLocalError(appi18n.LocalWebFetchTooManyRedirects, map[string]string{"limit": "3"})
	err := &url.Error{Op: "Get", URL: "https://example.com/a", Err: refusal}
	if got, want := localErrorText(appi18n.Russian, err), `Get "https://example.com/a": остановлено после 3 перенаправлений`; got != want {
		t.Fatalf("ru = %q, want %q", got, want)
	}
	if got, want := localErrorText(appi18n.English, err), err.Error(); got != want {
		t.Fatalf("en = %q, want %q", got, want)
	}
	if got := localErrorText(appi18n.Russian, os.ErrNotExist); got != os.ErrNotExist.Error() {
		t.Fatalf("system error = %q, want it as Go reports it", got)
	}
}
