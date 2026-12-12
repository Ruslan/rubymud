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
	"strings"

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
		out, err := marshalFixture(f)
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

// marshalFixture writes one room, step or expectation entry per line: small,
// and a regenerated fixture diffs line by line.
func marshalFixture(f *walkfixture.Fixture) ([]byte, error) {
	var b strings.Builder
	field := func(name string, v any, last bool) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "  %q: %s", name, data)
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
		return nil
	}
	list := func(indent, name string, n int, item func(int) any, last bool) error {
		fmt.Fprintf(&b, "%s%q: [", indent, name)
		for i := 0; i < n; i++ {
			data, err := json.Marshal(item(i))
			if err != nil {
				return err
			}
			b.WriteString("\n" + indent + "  ")
			b.Write(data)
			if i < n-1 {
				b.WriteString(",")
			}
		}
		if n > 0 {
			b.WriteString("\n" + indent)
		}
		b.WriteString("]")
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
		return nil
	}
	b.WriteString("{\n")
	for _, kv := range []struct {
		k string
		v any
	}{{"format", f.Format}, {"name", f.Name}, {"title", f.Title}, {"about", f.About}, {"zone", f.Zone}, {"start", f.Start}} {
		if err := field(kv.k, kv.v, false); err != nil {
			return nil, err
		}
	}
	if err := list("  ", "rooms", len(f.Rooms), func(i int) any { return f.Rooms[i] }, false); err != nil {
		return nil, err
	}
	if err := list("  ", "steps", len(f.Steps), func(i int) any { return f.Steps[i] }, false); err != nil {
		return nil, err
	}
	b.WriteString("  \"expect\": {\n")
	e := f.Expect
	if err := list("    ", "rooms", len(e.Rooms), func(i int) any { return e.Rooms[i] }, false); err != nil {
		return nil, err
	}
	if err := list("    ", "edges", len(e.Edges), func(i int) any { return e.Edges[i] }, false); err != nil {
		return nil, err
	}
	if err := list("    ", "steps", len(e.Steps), func(i int) any { return e.Steps[i] }, true); err != nil {
		return nil, err
	}
	b.WriteString("  }\n}\n")
	var check walkfixture.Fixture
	if err := json.Unmarshal([]byte(b.String()), &check); err != nil {
		return nil, fmt.Errorf("fixture writer produced invalid JSON: %w", err)
	}
	return []byte(b.String()), nil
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
