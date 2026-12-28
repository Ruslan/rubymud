package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestCheckPprofAddrAcceptsOnlyLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:6060", "127.0.0.2:6060", "[::1]:6060", "localhost:6060", "127.0.0.1:0"} {
		if err := checkPprofAddr(addr); err != nil {
			t.Errorf("checkPprofAddr(%q) = %v, want accepted", addr, err)
		}
	}
	for _, addr := range []string{"", "6060", ":6060", "0.0.0.0:6060", "[::]:6060", "192.168.1.5:6060", "10.0.0.1:6060", "example.com:6060", "127.0.0.1:http", "127.0.0.1:70000"} {
		if err := checkPprofAddr(addr); err == nil {
			t.Errorf("checkPprofAddr(%q) accepted, want refused", addr)
		}
	}
}

func TestStartPprofServesTheProfilerOnLoopback(t *testing.T) {
	if _, err := startPprof("0.0.0.0:0"); err == nil {
		t.Fatal("startPprof on all interfaces succeeded, want refused")
	}
	ln, err := startPprof("127.0.0.1:0")
	if err != nil {
		t.Fatalf("startPprof: %v", err)
	}
	defer ln.Close()
	resp, err := http.Get("http://" + ln.Addr().String() + "/debug/pprof/goroutine?debug=1")
	if err != nil {
		t.Fatalf("GET goroutine profile: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "goroutine profile:") {
		t.Fatalf("goroutine profile: status %d, body %.200q", resp.StatusCode, body)
	}
}

// DNS rebinding: a page whose name resolves to 127.0.0.1 reaches the
// listener with its own Host. It must be refused like on the game's web
// server; the command line (it may carry --mcp-token) is never served.
func TestPprofRefusesAForeignHostAndHidesTheCommandLine(t *testing.T) {
	ln, err := startPprof("127.0.0.1:0")
	if err != nil {
		t.Fatalf("startPprof: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	get := func(host, path string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s (Host %s): %v", path, host, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	for _, host := range []string{fmt.Sprintf("evil.example:%d", port), "127.0.0.1:1", fmt.Sprintf("localhost.evil.example:%d", port)} {
		if code, body := get(host, "/debug/pprof/goroutine?debug=1"); code != http.StatusMisdirectedRequest || strings.Contains(body, "goroutine profile:") {
			t.Errorf("Host %s: status %d, want 421 and no profile", host, code)
		}
	}
	for _, host := range []string{fmt.Sprintf("localhost:%d", port), fmt.Sprintf("[::1]:%d", port)} {
		if code, _ := get(host, "/debug/pprof/goroutine?debug=1"); code != http.StatusOK {
			t.Errorf("Host %s: status %d, want 200", host, code)
		}
	}
	if code, body := get(ln.Addr().String(), "/debug/pprof/cmdline"); code != http.StatusNotFound {
		t.Errorf("cmdline: status %d body %.100q, want 404", code, body)
	}
}
