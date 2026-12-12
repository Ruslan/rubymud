// perf-fixture writes a synthetic benchmark database (see internal/perfgen):
// a long invented game log and map sets of a real installation's shape. Its
// one session dials 127.0.0.1:4099 only, so a mudhost started on the file
// cannot reach a game.
//
//	go run ./cmd/perf-fixture -db ../tmp/perf-fixture.db -log-lines 300000
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"rubymud/go/internal/perfgen"
)

func main() {
	path := flag.String("db", "", "path of the database to create (must not exist)")
	logLines := flag.Int("log-lines", 300000, "log rows to generate")
	mapSets := flag.Int("map-sets", 2, "map sets to generate (82 zones, ~8.2k rooms each)")
	flag.Parse()
	if *path == "" {
		log.Fatal("perf-fixture: -db is required")
	}
	if _, err := os.Stat(*path); err == nil {
		log.Fatalf("perf-fixture: %s already exists; it only creates new files", *path)
	}
	started := time.Now()
	db, err := perfgen.BuildDatabase(*path, *logLines, *mapSets)
	if err != nil {
		log.Fatalf("perf-fixture: %v", err)
	}
	defer db.Store.Close()
	fmt.Printf("perf-fixture: %s: session %d, %d log lines, map sets %v, %s\n",
		*path, db.SessionID, db.LogLines, db.MapSetIDs, time.Since(started).Round(time.Millisecond))
}
