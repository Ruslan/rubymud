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
// paths, on a mux of its own: nothing is registered on http.DefaultServeMux
// and nothing of it reaches the game's web server.
func pprofHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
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
	srv := &http.Server{Handler: pprofHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			log.Printf("pprof server stopped: %v", err)
		}
	}()
	return ln, nil
}
