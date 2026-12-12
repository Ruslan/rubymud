//go:build walkextract

// Command e2e-walk-anonymize turns selected windows of a raw walk (the private
// JSONL written by e2e-walk-extract under tmp/) into committed fixtures:
// invented room text on the walk's real geometry, plus the mapper outcome the
// design predicts (walkfixture.Expect).
//
//	go run -tags=walkextract ./cmd/e2e-walk-anonymize --events ../tmp/walks/events.jsonl \
//	    --select ../tmp/walks/selections.json --out ../e2e/fixtures/walks
//
// The selections file is a JSON array of walkfixture.Selection. It names log
// id ranges of the private log and is kept under tmp/ with the raw walk.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"rubymud/go/internal/e2e/walkfixture"
)

func main() {
	eventsPath := flag.String("events", "", "raw walk JSONL (tmp/ only)")
	selectPath := flag.String("select", "", "selections JSON")
	outDir := flag.String("out", "", "fixture output directory")
	check := flag.Bool("check", false, "only report, write nothing")
	flag.Parse()
	if *eventsPath == "" || *selectPath == "" || (*outDir == "" && !*check) {
		fatal(fmt.Errorf("--events, --select and --out are required"))
	}
	events, err := readEvents(*eventsPath)
	if err != nil {
		fatal(err)
	}
	var selections []walkfixture.Selection
	data, err := os.ReadFile(*selectPath)
	if err != nil {
		fatal(err)
	}
	if err := json.Unmarshal(data, &selections); err != nil {
		fatal(err)
	}
	failed := false
	for _, sel := range selections {
		f, err := walkfixture.Anonymize(events, sel)
		if err != nil {
			fmt.Printf("%-22s ANONYMIZE FAILED: %v\n", sel.Name, err)
			failed = true
			continue
		}
		exp, err := walkfixture.Expect(f)
		if err != nil {
			fmt.Printf("%-22s rooms=%d steps=%d EXPECT FAILED: %v\n", sel.Name, len(f.Rooms), len(f.Steps), err)
			failed = true
			continue
		}
		f.Expect = exp
		kinds := map[string]int{}
		for _, s := range f.Steps {
			kinds[s.Kind]++
			if s.Dark {
				kinds["dark"]++
			}
			if s.Exits != "" {
				kinds["exits_override"]++
			}
		}
		modes := map[string]int{}
		for _, s := range exp.Steps {
			modes[s.Mode+"/"+s.Confidence]++
			if s.Rearm {
				modes["rearm"]++
			}
		}
		fmt.Printf("%-22s rooms=%d steps=%d recorded=%d edges=%d kinds=%v states=%v\n", sel.Name, len(f.Rooms), len(f.Steps), len(exp.Rooms), len(exp.Edges), kinds, modes)
		if *check {
			continue
		}
		if err := os.MkdirAll(*outDir, 0o755); err != nil {
			fatal(err)
		}
		out, err := walkfixture.MarshalFixture(f)
		if err != nil {
			fatal(err)
		}
		if err := os.WriteFile(filepath.Join(*outDir, sel.Name+".json"), out, 0o644); err != nil {
			fatal(err)
		}
	}
	if failed {
		os.Exit(1)
	}
}

func readEvents(path string) ([]walkfixture.Event, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []walkfixture.Event
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 16<<20)
	for scanner.Scan() {
		var e walkfixture.Event
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, scanner.Err()
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
