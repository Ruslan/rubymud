package mapper

import (
	"strings"
	"testing"
)

// Alter Aeon-shaped scan output (synthetic text): the direction is repeated per
// line, with a distance; North must not swallow Northeast.
func TestAlterAeonScanMatch(t *testing.T) {
	p := BuiltinAlterAeon()
	scan, ok := p.Scan()
	if !ok {
		t.Fatal("alter-aeon has no scan")
	}
	cases := []struct {
		line          string
		dir, hint     string
		ok, neighbour bool
	}{
		{"Northeast 1 - a crooked elm", "NE", "a crooked elm", true, true},
		{"Northeast 2 - a cooper", "NE", "", true, false},
		{"North 1 - a tin peddler", "N", "a tin peddler", true, true},
		{"  West 1 - a hedge   ", "W", "a hedge", true, true},
		{"Southwest 10 - far away", "SW", "", true, false},
		{"Southwest 01 - leading zero", "SW", "leading zero", true, true},
		{"Northern lights flicker.", "", "", false, false},
		{"Upstairs someone laughs.", "", "", false, false},
		{"You scan the surrounding area...", "", "", false, false},
		{"East - no distance", "E", "", true, false},
		// The short-range form: no distance, always the neighbouring room.
		{"(east) A cave mouth opens onto a grotto.", "E", "A cave mouth opens onto a grotto.", true, true},
		{"(northeast) a rope bridge", "NE", "a rope bridge", true, true},
		{"(north) a reed bed", "N", "a reed bed", true, true},
		{"(up)", "U", "", true, true},
		{"(eastward) not a prefix", "", "", false, false},
		// The most common shape: the word padded to a column, padding after
		// the dash too.
		{"North     1 -       a lantern post", "N", "a lantern post", true, true},
		{"Southwest 1 -       a goat", "SW", "a goat", true, true},
		{"East      3 -       a windmill", "E", "", true, false},
		{"West      1   -   a mossy stone", "W", "a mossy stone", true, true},
	}
	for _, tc := range cases {
		dir, hint, ok, neighbour := scan.MatchNeighbour(tc.line)
		if dir != tc.dir || hint != tc.hint || ok != tc.ok || neighbour != tc.neighbour {
			t.Errorf("%q = (%q,%q,%v,%v), want (%q,%q,%v,%v)", tc.line, dir, hint, ok, neighbour, tc.dir, tc.hint, tc.ok, tc.neighbour)
		}
	}
}

// RMUD's scan is unchanged: its prefixes end in ':' so the word boundary never
// applies, and there is no distance pattern.
func TestRMUDScanMatchUnchanged(t *testing.T) {
	p := BuiltinRMUD()
	scan, _ := p.Scan()
	for line, want := range map[string][2]string{
		"На севере: тролль":    {"N", "тролль"},
		"На севере:тролль":     {"N", "тролль"},
		"На севере:":           {"N", ""},
		"Наверху: летучая":     {"U", "летучая"},
		"Внизу:   нора   ":     {"D", "нора"},
		"Вдалеке на севере: x": {"", ""},
	} {
		dir, hint, ok := scan.Match(line)
		if dir != want[0] || hint != want[1] || ok != (want[0] != "") {
			t.Errorf("%q = (%q,%q,%v), want %v", line, dir, hint, ok, want)
		}
	}
}

func TestScanPrefixOverlapAndDistanceValidation(t *testing.T) {
	ok := AlterAeonSpec()
	if _, err := Compile(ok); err != nil {
		t.Fatalf("whole-word overlapping prefixes must compile: %v", err)
	}
	for name, mutate := range map[string]func(*ProfileSpec){
		"prefix ending in punctuation overlaps": func(s *ProfileSpec) {
			s.Scan.Directions = []ScanDirectionSpec{{Dir: "N", Prefix: "N:"}, {Dir: "NE", Prefix: "N: east"}}
		},
		"word prefix continued by a space overlaps": func(s *ProfileSpec) {
			s.Scan.Directions = []ScanDirectionSpec{{Dir: "N", Prefix: "North"}, {Dir: "NE", Prefix: "North east"}}
		},
		"distance without a group": func(s *ProfileSpec) { s.Scan.DistancePattern = `^\d+ - ` },
		"distance with two groups": func(s *ProfileSpec) { s.Scan.DistancePattern = `^(\d+)( - )` },
		"distance bad regex":       func(s *ProfileSpec) { s.Scan.DistancePattern = `^(\d+` },
		"distance multi-line":      func(s *ProfileSpec) { s.Scan.DistancePattern = "^(\\d+)\n" },
		"eleven directions": func(s *ProfileSpec) {
			s.Scan.Directions = append(s.Scan.Directions, ScanDirectionSpec{Dir: "N", Prefix: "Nord"})
		},
		"unknown direction": func(s *ProfileSpec) { s.Scan.Directions[0].Dir = "NNE" },
	} {
		s := AlterAeonSpec()
		mutate(&s)
		if _, err := Compile(s); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	b, _ := MarshalSpec(AlterAeonSpec())
	if !strings.Contains(string(b), `"distance_pattern"`) {
		t.Fatalf("distance pattern not serialized: %s", b)
	}
}

func TestNearScanDirectionsValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(*ScanSpec)
		want string
	}{
		"near prefix repeats a far one": {func(s *ScanSpec) { s.NearDirections = []ScanDirectionSpec{{Dir: "E", Prefix: "East"}} }, "duplicate scan prefix"},
		"near direction twice": {func(s *ScanSpec) {
			s.NearDirections = []ScanDirectionSpec{{Dir: "E", Prefix: "(e)"}, {Dir: "E", Prefix: "(east)"}}
		}, "duplicate near scan direction"},
		"near bad direction": {func(s *ScanSpec) { s.NearDirections = []ScanDirectionSpec{{Dir: "NNE", Prefix: "(x)"}} }, "not one of"},
		"near prefixes overlap": {func(s *ScanSpec) {
			s.NearDirections = []ScanDirectionSpec{{Dir: "E", Prefix: "(east)"}, {Dir: "W", Prefix: "(east) far"}}
		}, "overlap"},
	} {
		t.Run(name, func(t *testing.T) {
			spec := AlterAeonSpec()
			spec.Scan.NearDirections = nil
			tc.mut(spec.Scan)
			if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	// Only the near form is enough on its own.
	spec := AlterAeonSpec()
	spec.Scan.Directions = nil
	p, err := Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	scan, _ := p.Scan()
	if got := strings.Join(scan.Dirs(), ","); got != "N,E,S,W,U,D,NE,NW,SE,SW" {
		t.Fatalf("Dirs = %s", got)
	}
}

// Alter Aeon's prompt also comes in a fight form, with more fields and the
// target after it (synthetic text).
func TestAlterAeonPromptAndRefusals(t *testing.T) {
	p := BuiltinAlterAeon()
	for _, line := range []string{
		"<120hp 80m 150mv>",
		"<71hp 67m 180mv 32ac> a wounded weasel <pretty hurt>",
		"<-3hp 0m 12mv>",
	} {
		if !p.looksLikePrompt(line) || !p.isBlockStop(line) {
			t.Errorf("prompt not recognised: %q", line)
		}
	}
	for _, line := range []string{"<120hp 80m>", "120hp 80m 150mv>", "<12hp 3m 4mv <x>>"} {
		if p.looksLikePrompt(line) {
			t.Errorf("not a prompt but matched: %q", line)
		}
	}
	for line, want := range map[string]bool{
		"Alas, you cannot go that way.":                                    true,
		"(use the 'exits' or 'look' commands to see which way you can go)": false,
		"The rockfall blocks your way.":                                    true,
		"Old Merrow blocks your path, preventing you from passing.":        true,
		"A thick hedge is blocking your way, so you stop.":                 true,
		"You can't just walk away from a fight!":                           true,
		"Tobin says, 'the troll blocks your way, friend.'":                 false,
		"You walk north.": false,
	} {
		if got := p.IsRefusal(line); got != want {
			t.Errorf("IsRefusal(%q) = %v, want %v", line, got, want)
		}
	}
}
