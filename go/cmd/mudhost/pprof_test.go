package main

import (
	"io"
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
