//go:build e2e

// Command e2e-mapper-fixture seeds an isolated live-E2E SQLite database.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"rubymud/go/internal/e2e/mapperfixture"
)

func main() {
	runDir := flag.String("run-dir", "", "isolated E2E run directory")
	dbPath := flag.String("db", "", "SQLite path inside run-dir")
	mudHost := flag.String("mud-host", "127.0.0.1", "test MUD loopback host")
	mudPort := flag.Int("mud-port", 0, "test MUD port")
	autorecord := flag.Bool("autorecord", false, "seed only the anchor room for the continuous autorecord E2E")
	oneWayRavine := flag.Bool("one-way-ravine", false, "seed the one-way ravine room pair")
	dynamicCrate := flag.Bool("dynamic-crate", false, "seed the mutable-exit crate rooms")
	hiddenHatch := flag.Bool("hidden-hatch", false, "seed concealed W/E plus delayed lever/button hatch")
	doorCorridor := flag.Bool("door-corridor", false, "seed only the door world's anchor room")
	deathTrap := flag.Bool("death-trap", false, "seed only the death-trap world's yard")
	deathTrapTarget := flag.Bool("death-trap-target", false, "with --death-trap: also the ledge and the target beyond the marked deadly cell")
	noFly := flag.Bool("no-fly", false, "with --death-trap: the yard open west and the whole no-fly chasm, nothing marked")
	noMapSet := flag.Bool("no-map-set", false, "seed no map set; write a synthetic import ZIP into run-dir")
	mapDebts := flag.Bool("map-debts", false, "seed the loop plus a Room 1 corridor, a placed leaf annex and a legacy screen overlap")
	walk := flag.String("walk", "", "seed only the start room of this walk fixture (e2e/fixtures/walks)")
	walkEmpty := flag.Bool("walk-empty", false, "with --walk: seed an empty editable map set (from-scratch demo)")
	brief := flag.Bool("brief", false, "seed the brief-mode gallery with full descriptions")
	flag.Parse()
	if *runDir == "" || *dbPath == "" {
		fatal(fmt.Errorf("--run-dir and --db are required"))
	}
	result, err := mapperfixture.Seed(mapperfixture.Options{
		RunDir: *runDir, DBPath: *dbPath, MUDHost: *mudHost, MUDPort: *mudPort,
		Autorecord: *autorecord, OneWayRavine: *oneWayRavine, DynamicCrate: *dynamicCrate, HiddenHatch: *hiddenHatch,
		DoorCorridor: *doorCorridor, DeathTrap: *deathTrap, DeathTrapTarget: *deathTrapTarget, NoFly: *noFly, NoMapSet: *noMapSet, MapDebts: *mapDebts, WalkFixture: *walk, WalkEmpty: *walkEmpty,
		Brief: *brief,
	})
	if err != nil {
		fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
