//go:build e2e

// Command e2e-script-mud runs the loopback test MUD of the scripting live E2E
// (go/internal/e2e/scriptmud): the same ready line as e2e-five-room-mud plus
// the port of its loopback HTTP control side (POST /push, GET /received).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"rubymud/go/internal/e2e/scriptmud"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "loopback game listen address")
	control := flag.String("control", "127.0.0.1:0", "loopback control (HTTP) listen address")
	flag.Parse()
	server, err := scriptmud.Listen(*listen, *control)
	if err != nil {
		fatal(err)
	}
	ready := map[string]any{"ready": true, "host": "127.0.0.1", "port": server.GameAddr().Port, "control_port": server.ControlAddr().Port}
	if err := json.NewEncoder(os.Stdout).Encode(ready); err != nil {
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
