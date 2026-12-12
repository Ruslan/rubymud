//go:build e2e

// Command e2e-walk-mud serves one anonymized walk fixture (e2e/fixtures/walks)
// as a deterministic loopback MUD for the live E2E: the same ready line and
// JSONL trace protocol as e2e-five-room-mud.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"rubymud/go/internal/e2e/walkfixture"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "loopback listen address")
	trace := flag.String("trace", "", "JSONL command trace path")
	fixturePath := flag.String("fixture", "", "walk fixture JSON")
	pushDelay := flag.Duration("push-delay", 300*time.Millisecond, "pause before a scripted server push")
	boundaryLag := flag.Duration("boundary-lag", 20*time.Millisecond, "delay before a room block's trailing blank line")
	control := flag.String("control", "", "directory whose release-<step> files release scripted server pushes")
	pushOnScan := flag.Bool("push-on-scan", false, "send a due server push as soon as the client sends scan")
	flag.Parse()
	if *trace == "" || *fixturePath == "" {
		fatal(fmt.Errorf("--trace and --fixture are required"))
	}
	fixture, err := walkfixture.LoadFixture(*fixturePath)
	if err != nil {
		fatal(err)
	}
	server, err := walkfixture.Listen(*listen, *trace, fixture, walkfixture.ServerOptions{PushDelay: *pushDelay, BoundaryLag: *boundaryLag, ControlDir: *control, PushOnScan: *pushOnScan})
	if err != nil {
		fatal(err)
	}
	addr := server.Addr().(*net.TCPAddr)
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"ready": true, "host": "127.0.0.1", "port": addr.Port}); err != nil {
		_ = server.Close()
		fatal(err)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	if err := server.Close(); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
