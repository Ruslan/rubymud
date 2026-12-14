//go:build e2e

// Command e2e-five-room-mud runs the loopback-only deterministic TCP fixture.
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

	"rubymud/go/internal/e2e/fiveroom"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "loopback listen address")
	trace := flag.String("trace", "", "JSONL command trace path")
	darkRoom := flag.Int("dark-room", 0, "room id hidden until the client sends torch")
	roomBoundary := flag.Bool("room-boundary", false, "append the RMUD blank boundary after each room")
	oneWayRavine := flag.Bool("one-way-ravine", false, "replay the one-way ravine room pair")
	dynamicCrate := flag.Bool("dynamic-crate", false, "replay the crate that reveals a down exit")
	hiddenHatch := flag.Bool("hidden-hatch", false, "replay concealed W/E plus delayed lever/button hatch")
	doorCorridor := flag.Bool("door-corridor", false, "two rooms joined by one closed door marked in both exits")
	deathTrap := flag.Bool("death-trap", false, "a ledge whose north is a deadly room that ends the game")
	noFly := flag.Bool("no-fly", false, "with --death-trap: a chasm west of the yard whose middle kills unless flying")
	moveReplyDelayMS := flag.Int("move-reply-delay-ms", 0, "hold back each step's room block this long, as a lagging MUD")
	brief := flag.Bool("brief", false, "brief mode: steps print name and exits only, a look the full room; prompts end with IAC GA")
	flag.Parse()
	if *trace == "" {
		fatal(fmt.Errorf("--trace is required"))
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		fatal(fmt.Errorf("--listen must be loopback host:port"))
	}
	server, err := fiveroom.ListenWithOptions(*listen, *trace, fiveroom.Options{
		DarkRoom: *darkRoom, RoomBoundary: *roomBoundary, OneWayRavine: *oneWayRavine, DynamicCrate: *dynamicCrate, HiddenHatch: *hiddenHatch,
		DoorCorridor: *doorCorridor, DeathTrap: *deathTrap, NoFly: *noFly,
		MoveReplyDelay: time.Duration(*moveReplyDelayMS) * time.Millisecond,
		Brief:          *brief,
	})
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
