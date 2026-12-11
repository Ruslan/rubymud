package web

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// serveForHostGuard runs a server on a real loopback listener, because the
// Host guard is decided by the address the server actually bound.
func serveForHostGuard(t *testing.T, listener WebListenerConfig, auth BasicAuth, mcp MCPConfig) (*Server, string) {
	t.Helper()
	base, _ := setupTestServer(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	addr := "127.0.0.1:" + port
	if listener.CurrentAddr == "" {
		listener.CurrentAddr = addr
	}
	if listener.ConfiguredAddr == "" {
		listener.ConfiguredAddr = addr
	}
	s, err := NewWithWebListenerConfig(listener, base.manager, base.store, t.TempDir(), auth, mcp)
	if err != nil {
		_ = ln.Close()
		t.Fatalf("NewWithWebListenerConfig: %v", err)
	}
	if listener.DesktopMode {
		s.SetDesktopOpener(&fakeDesktopOpener{})
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	t.Cleanup(func() {
		_ = s.Close()
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Serve: %v", err)
		}
	})
	return s, port
}

// hostRequest dials the server's loopback port but presents host as the Host
// header, which is exactly what a browser sends after a DNS rebinding.
func hostRequest(t *testing.T, s *Server, port, host, method, path, body string, header http.Header) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:"+port+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Host = host
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s (Host %s): %v", method, path, host, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func dialWSWithHost(port, host, origin, token string) (*websocket.Conn, *http.Response, error) {
	header := http.Header{}
	header.Set("Host", host)
	if origin != "" {
		header.Set("Origin", origin)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	return dialer.Dial("ws://127.0.0.1:"+port+"/ws?token="+token, header)
}

// A rebinding page (evil.example resolving to 127.0.0.1) is same-origin with
// itself, so Origin checks cannot tell it apart. Only the Host header can:
// the local server must refuse every name but its own loopback address.
func TestLoopbackListenerRefusesForeignHostNames(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{}, BasicAuth{}, MCPConfig{Enabled: true})
	token := s.apiToken
	tokenHeader := http.Header{"X-Session-Token": {token}}
	otherPort := "1"
	if port == "1" {
		otherPort = "2"
	}
	foreign := []string{
		"evil.example:" + port,
		"evil.example",
		"127.0.0.1:" + otherPort,
		"localhost:" + otherPort,
		"127.0.0.1.evil.example:" + port,
		"localhost.evil.example:" + port,
	}
	for _, host := range foreign {
		for _, tc := range []struct {
			method, path, body string
			header             http.Header
		}{
			{http.MethodGet, "/", "", nil},
			{http.MethodGet, "/index.html", "", nil},
			{http.MethodGet, "/settings", "", nil},
			{http.MethodGet, "/settings/logs", "", nil},
			{http.MethodGet, "/api/app/settings", "", tokenHeader},
			{http.MethodGet, "/api/sessions/?token=" + token, "", nil},
			{http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}}},
		} {
			code, body := hostRequest(t, s, port, host, tc.method, tc.path, tc.body, tc.header)
			if code != http.StatusMisdirectedRequest {
				t.Errorf("Host %s %s %s: status = %d, want 421; body=%.120q", host, tc.method, tc.path, code, body)
			}
			if strings.Contains(body, token) {
				t.Errorf("Host %s %s %s: response carries the API token", host, tc.method, tc.path)
			}
		}
		conn, resp, err := dialWSWithHost(port, host, "http://"+host, token)
		if err == nil {
			conn.Close()
			t.Errorf("Host %s: WebSocket upgrade succeeded", host)
		} else if resp == nil || resp.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("Host %s: WebSocket upgrade = %v (%v), want 421", host, err, resp)
		}
	}
}

func TestLoopbackListenerServesItsOwnNames(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{}, BasicAuth{}, MCPConfig{})
	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port, "LocalHost:" + port, "[::1]:" + port} {
		code, body := hostRequest(t, s, port, host, http.MethodGet, "/", "", nil)
		if code != http.StatusOK || !strings.Contains(body, "window.API_TOKEN=") {
			t.Errorf("Host %s GET /: status = %d, boot injected = %v", host, code, strings.Contains(body, "window.API_TOKEN="))
		}
		code, _ = hostRequest(t, s, port, host, http.MethodGet, "/api/app/settings", "", http.Header{"X-Session-Token": {s.apiToken}})
		if code != http.StatusOK {
			t.Errorf("Host %s GET /api/app/settings: status = %d", host, code)
		}
		conn, resp, err := dialWSWithHost(port, host, "http://"+host, s.apiToken)
		if err != nil {
			t.Errorf("Host %s: WebSocket upgrade failed: %v (%v)", host, err, resp)
			continue
		}
		conn.Close()
	}
}

func TestDesktopOpenRefusesForeignHostNames(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{ExternallyManaged: true, DesktopMode: true}, BasicAuth{}, MCPConfig{})
	opener := s.desktopOpener.(*fakeDesktopOpener)
	host := "evil.example:" + port
	code, _ := hostRequest(t, s, port, host, http.MethodPost, "/api/desktop/open",
		`{"url":"/settings","name":"settings","target":"window"}`,
		http.Header{"X-Session-Token": {s.apiToken}, "Content-Type": {"application/json"}, "Origin": {"http://" + host}})
	if code != http.StatusMisdirectedRequest || len(opener.calls) != 0 {
		t.Fatalf("desktop open via Host %s: status = %d, opener calls = %+v", host, code, opener.calls)
	}
	own := "127.0.0.1:" + port
	code, _ = hostRequest(t, s, port, own, http.MethodPost, "/api/desktop/open",
		`{"url":"/settings","name":"settings","target":"window"}`,
		http.Header{"X-Session-Token": {s.apiToken}, "Content-Type": {"application/json"}, "Origin": {"http://" + own}})
	if code != http.StatusNoContent || len(opener.calls) != 1 {
		t.Fatalf("desktop open via own Host: status = %d, opener calls = %+v", code, opener.calls)
	}
}

// With Web Access on, a rebinding page has no Basic Auth credentials (the
// browser keeps them per origin), so the documented TLS reverse proxy in
// front of a loopback listener keeps forwarding its public Host name.
func TestLoopbackListenerBehindProxyWithWebAccessKeepsPublicHost(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{}, BasicAuth{User: "web-user", Pass: "web-pass"}, MCPConfig{})
	auth := http.Header{"Authorization": {"Basic " + basicAuthValue("web-user", "web-pass")}}
	code, body := hostRequest(t, s, port, "mud.example.com", http.MethodGet, "/", "", auth)
	if code != http.StatusOK || !strings.Contains(body, "window.API_TOKEN=") {
		t.Fatalf("proxied GET / with credentials: status = %d", code)
	}
	code, body = hostRequest(t, s, port, "mud.example.com", http.MethodGet, "/", "", nil)
	if code != http.StatusUnauthorized || strings.Contains(body, s.apiToken) {
		t.Fatalf("proxied GET / without credentials: status = %d", code)
	}
}

// A bearer-protected MCP endpoint keeps its own guard: the bearer token is not
// available to a rebinding page, and an MCP-only proxy may forward its name.
func TestBearerMCPKeepsItsOwnGuardUnderForeignHost(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{}, BasicAuth{}, MCPConfig{Enabled: true, Token: "mcp-secret"})
	code, _ := hostRequest(t, s, port, "mcp.example.com", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}})
	if code != http.StatusUnauthorized {
		t.Fatalf("bearer MCP without token via foreign Host: status = %d, want 401 from the MCP guard", code)
	}
	code, _ = hostRequest(t, s, port, "mcp.example.com", http.MethodGet, "/", "", nil)
	if code != http.StatusMisdirectedRequest {
		t.Fatalf("app page via foreign Host next to bearer MCP: status = %d, want 421", code)
	}
}

func basicAuthValue(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}

func TestLoopbackHostName(t *testing.T) {
	for _, tc := range []struct {
		host, port string
		want       bool
	}{
		{"127.0.0.1:8080", "8080", true},
		{"127.0.0.2:8080", "8080", true},
		{"localhost:8080", "8080", true},
		{"[::1]:8080", "8080", true},
		{"localhost", "80", true},
		{"[::1]", "80", true},
		{"localhost", "8080", false},
		{"", "8080", false},
		{":8080", "8080", false},
		{"localhost.:8080", "8080", false},
		{"evil.example:8080", "8080", false},
		{"10.0.0.1:8080", "8080", false},
		{"0.0.0.0:8080", "8080", false},
		{"[::1]:8081", "8080", false},
	} {
		if got := loopbackHostName(tc.host, tc.port); got != tc.want {
			t.Errorf("loopbackHostName(%q, %q) = %v, want %v", tc.host, tc.port, got, tc.want)
		}
	}
}
