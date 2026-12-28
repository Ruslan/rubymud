package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"strconv"
	"time"

	"rubymud/go/internal/web"
)

// checkPprofAddr accepts only a loopback host:port for the --pprof listener:
// an IP literal in 127.0.0.0/8 or ::1, or "localhost". The profiler exposes
// goroutine stacks (command text, file paths) and has no authentication, so
// an address that could reach another machine (":6060", "0.0.0.0:6060", a
// LAN address or a host name) is refused rather than served.
func checkPprofAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--pprof %q: want a loopback host:port such as 127.0.0.1:6060: %w", addr, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("--pprof %q: bad port", addr)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("--pprof %q: the profiler listens on a loopback address only (127.0.0.1, ::1 or localhost)", addr)
}

// pprofHandler serves the net/http/pprof pages on their usual /debug/pprof/
// paths, on a mux of its own, to requests whose Host names this loopback
// listener on port (anything else gets 421, as the game's web server does:
// a DNS-rebinding page could otherwise read goroutine stacks, which hold
// command text). /debug/pprof/cmdline is left out: it would show an
// --mcp-token given on the command line.
//
// Importing net/http/pprof also registers these pages on
// http.DefaultServeMux (its init does). No server of this process serves
// DefaultServeMux: the game's web server has its own router
// (TestGameServerDoesNotServeDefaultServeMux in internal/web).
func pprofHandler(port string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/debug/pprof/cmdline" {
			http.NotFound(w, r)
			return
		}
		pprof.Index(w, r)
	})
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !web.LoopbackHostName(r.Host, port) {
			http.Error(w, "Misdirected Request: the profiler answers only to 127.0.0.1, localhost or [::1] on port "+port, http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// startPprof listens on addr (checked by checkPprofAddr, and the bound
// address checked again, so "localhost" resolving elsewhere is refused too)
// and serves the profiler until the process exits.
func startPprof(addr string) (net.Listener, error) {
	if err := checkPprofAddr(addr); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("--pprof: %w", err)
	}
	if tcp, ok := ln.Addr().(*net.TCPAddr); !ok || !tcp.IP.IsLoopback() {
		_ = ln.Close()
		return nil, fmt.Errorf("--pprof %q: bound to %s, which is not a loopback address", addr, ln.Addr())
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	srv := &http.Server{Handler: pprofHandler(port), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Printf("pprof server stopped: %v", err)
		}
	}()
	return ln, nil
}
