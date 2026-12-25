package mapper

import (
	"encoding/json"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

// Movement commands are a property of the server on the other end
// (ProfileSpec.MoveCommands), not of shared code: «с» is north on RMUD and
// nothing on an English Diku. These tests pin the builtins, the absent-field
// default that keeps stored formats working, validation, and the two places a
// format's own words are used besides the session: its own look/scan checks
// and the command a route sends.

func TestBuiltinDikuENMovesAreEnglishOnly(t *testing.T) {
	p := BuiltinDikuEN()
	for cmd, want := range map[string]string{"n": "N", "north": "N", "S": "S", "east": "E", "w": "W", "up": "U", "d": "D"} {
		if d, ok := p.Moves().MoveDir(cmd); !ok || d != want {
			t.Errorf("diku-en MoveDir(%q) = %q,%v, want %q", cmd, d, ok, want)
		}
	}
	for _, cmd := range []string{"с", "север", "вверх", "вн"} {
		if _, ok := p.Moves().MoveDir(cmd); ok {
			t.Errorf("diku-en treats the Russian %q as a step", cmd)
		}
	}
}

func TestRouteStepCommandIsTheFirstWord(t *testing.T) {
	// The builtins keep what routes always sent: the English letter.
	rmud, diku := BuiltinRMUD(), BuiltinDikuEN()
	for _, moves := range []*MoveTable{DefaultMoves(), rmud.Moves(), diku.Moves()} {
		for dir, want := range map[string]string{"N": "n", "S": "s", "E": "e", "W": "w", "U": "u", "D": "d"} {
			if got := moves.StepCommand(dir); got != want {
				t.Errorf("StepCommand(%s) = %q, want %q", dir, got, want)
			}
		}
	}
	custom := customMovesSpec(t)
	p, err := Compile(custom)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Moves().StepCommand("N"); got != "сев" {
		t.Errorf("a format's own first word is what a route sends: got %q", got)
	}
}

func TestRouteSendsTheSessionFormatsStepCommand(t *testing.T) {
	rooms := attrChain()
	idx := BuildIndexWithEdges(1, rooms, storage.DeriveEdges(1, rooms))
	if res := routeAToC(t, idx); !res.Reachable || res.Steps[0].Command != "e" {
		t.Fatalf("an index nobody told sends the default step: %+v", res)
	}
	p, err := Compile(customMovesSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	idx.SetMoves(p.Moves())
	res := routeAToC(t, idx)
	if !res.Reachable || res.Steps[0].Command != "вос" {
		t.Fatalf("route step = %+v, want the format's east word «вос»", res.Steps)
	}
	if res.Steps[0].Dir != "e" {
		t.Errorf("Dir stays the canonical letter: %q", res.Steps[0].Dir)
	}
}

// customMovesSpec is an RMUD-shaped format that walks with invented
// three-letter abbreviations only.
func customMovesSpec(t *testing.T) ProfileSpec {
	t.Helper()
	spec := RMUDSpec()
	spec.Name = "custom-moves"
	spec.MoveCommands = map[string][]string{
		"N": {"сев", "north"}, "S": {"юж"}, "E": {"вос"}, "W": {"зап"}, "U": {"вве"}, "D": {"вни"},
	}
	return spec
}

func TestMoveCommandsAbsentInJSONKeepTheDefaultVocabulary(t *testing.T) {
	// A format stored before the field existed has no "move_commands" key and
	// must keep recognising every word it did, Russian and English.
	spec := RMUDSpec()
	spec.Name = "stored-before-moves"
	spec.MoveCommands = nil
	raw, err := MarshalSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"move_commands"`) {
		t.Fatalf("a nil MoveCommands must marshal as an ABSENT field: %s", raw)
	}
	p, err := CompileJSON(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	for word := range moveWordSet(defaultMoveCommands) {
		if _, ok := p.Moves().MoveDir(word); !ok {
			t.Errorf("absent move_commands lost the default word %q", word)
		}
	}
	if spec := p.Spec(); spec.MoveCommands != nil {
		t.Errorf("the stored form must stay absent through a round trip: %v", spec.MoveCommands)
	}
}

func TestMoveCommandsExplicitInJSONAreUsedAsIs(t *testing.T) {
	raw, err := MarshalSpec(customMovesSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	p, err := CompileJSON(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := p.Moves().MoveDir("СЕВ"); !ok || d != "N" {
		t.Errorf("custom word, case-insensitive: %q %v", d, ok)
	}
	for _, word := range []string{"с", "n", "восток"} {
		if _, ok := p.Moves().MoveDir(word); ok {
			t.Errorf("an explicit list replaces the default: %q is still a step", word)
		}
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back["move_commands"]; !ok {
		t.Errorf("an explicit list must be stored: %s", raw)
	}
}

func TestMoveCommandsAreValidated(t *testing.T) {
	full := func() map[string][]string { return customMovesSpec(t).MoveCommands }
	cases := map[string]func(m map[string][]string){
		"unknown direction":    func(m map[string][]string) { m["NNE"] = []string{"ссв"} },
		"lowercase diagonal":   func(m map[string][]string) { m["ne"] = []string{"св"} },
		"diagonal word reused": func(m map[string][]string) { m["NE"] = []string{"сев"} },
		"missing direction":    func(m map[string][]string) { delete(m, "D") },
		"empty direction":      func(m map[string][]string) { m["U"] = nil },
		"empty word":           func(m map[string][]string) { m["U"] = []string{"вве", " "} },
		"multi-word":           func(m map[string][]string) { m["E"] = []string{"на восток"} },
		"one word, two directions": func(m map[string][]string) {
			m["E"] = []string{"вос", "зап"}
		},
		"same word twice, case folded": func(m map[string][]string) { m["N"] = []string{"сев", "СЕВ"} },
		"too long":                     func(m map[string][]string) { m["N"] = []string{strings.Repeat("с", maxMoveWordRunes+1)} },
		"too many": func(m map[string][]string) {
			m["N"] = nil
			for i := 0; i <= maxMoveWordsPerDir; i++ {
				m["N"] = append(m["N"], "сев"+strings.Repeat("в", i))
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := customMovesSpec(t)
			spec.MoveCommands = full()
			mutate(spec.MoveCommands)
			if _, err := Compile(spec); err == nil {
				t.Fatalf("compiled a format with invalid movement commands: %v", spec.MoveCommands)
			}
		})
	}
}

func TestMoveCommandDuplicateMessagesNameTheDirections(t *testing.T) {
	spec := customMovesSpec(t)
	spec.MoveCommands["N"] = []string{"сев", "СЕВ"}
	if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "listed twice for N") {
		t.Errorf("same-direction duplicate: %v", err)
	}
	spec = customMovesSpec(t)
	spec.MoveCommands["E"] = []string{"вос", "зап"}
	if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "listed for both E and W") && !strings.Contains(err.Error(), "listed for both W and E") {
		t.Errorf("cross-direction duplicate: %v", err)
	}
}

func TestLookAndScanCommandsAreCheckedAgainstTheFormatsOwnMoves(t *testing.T) {
	// "l" is look on a Diku and nothing else; a format that made it a step
	// cannot also call it a look. And «с» is a fine look command for a format
	// whose north is spelled otherwise — the check asks THIS format's words.
	spec := DikuENSpec()
	spec.MoveCommands = map[string][]string{"N": {"n", "l"}, "S": {"s"}, "E": {"e"}, "W": {"w"}, "U": {"u"}, "D": {"d"}}
	if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "look command") {
		t.Fatalf("a look command that is this format's step must be refused, got %v", err)
	}
	spec = customMovesSpec(t)
	spec.LookCommands = []string{"с"}
	if _, err := Compile(spec); err != nil {
		t.Fatalf("«с» is no step in this format, so it may be a look: %v", err)
	}
	spec = customMovesSpec(t)
	spec.Scan.Command = "сев"
	if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "scan command") {
		t.Fatalf("a scan command that is this format's step must be refused, got %v", err)
	}
}

func TestMoveCommandsSpecIsDeepCopied(t *testing.T) {
	spec := customMovesSpec(t)
	p, err := Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	spec.MoveCommands["N"][0] = "changed"
	got := p.Spec()
	if got.MoveCommands["N"][0] != "сев" {
		t.Fatalf("the profile shares its input's slices: %v", got.MoveCommands)
	}
	got.MoveCommands["E"][0] = "changed"
	if again := p.Spec(); again.MoveCommands["E"][0] != "вос" {
		t.Fatalf("Spec() hands out the profile's own slices: %v", again.MoveCommands)
	}
	if d := DefaultMoveCommands(); &d["N"][0] == &defaultMoveCommands["N"][0] {
		t.Fatal("DefaultMoveCommands hands out the package table")
	}
}

func TestZeroProfileAndForeignDetectorUseTheDefaultMoves(t *testing.T) {
	var zero Profile
	if d, ok := zero.Moves().MoveDir("с"); !ok || d != "N" {
		t.Errorf("zero Profile MoveDir(с) = %q,%v", d, ok)
	}
	if DetectorMoves(nil) != DefaultMoves() {
		t.Error("a nil detector must answer the default vocabulary")
	}
	if DetectorMoves(nonAnsweringDetector{}) != DefaultMoves() {
		t.Error("a detector without MoveMatcher must answer the default vocabulary")
	}
	diku := NewSpecDetector(BuiltinDikuEN(), DetectorInfo{})
	if _, ok := DetectorMoves(diku).MoveDir("с"); ok {
		t.Error("a declarative detector must answer its own format's vocabulary")
	}
}

type nonAnsweringDetector struct{}

func (nonAnsweringDetector) Feed(Line) (RoomEvent, bool) { return RoomEvent{}, false }
func (nonAnsweringDetector) Reset()                      {}
func (nonAnsweringDetector) Describe() DetectorInfo      { return DetectorInfo{} }

func moveWordSet(m map[string][]string) map[string]bool {
	out := map[string]bool{}
	for _, words := range m {
		for _, w := range words {
			out[w] = true
		}
	}
	return out
}

// Diagonals are optional: a vocabulary may name some, all or none of them, and
// a route sends the first word of each. A diagonal it does not name falls back
// to the full English word, never the two-letter code (the client's speedwalk
// would split "ne" into "n" and "e").
func TestMoveCommandsDiagonalsAreOptional(t *testing.T) {
	spec := customMovesSpec(t)
	spec.MoveCommands["NE"] = []string{"northeast", "ne"}
	spec.MoveCommands["SW"] = []string{"southwest", "sw"}
	p, err := Compile(spec)
	if err != nil {
		t.Fatalf("compile with diagonals: %v", err)
	}
	moves := p.Moves()
	for word, want := range map[string]string{"ne": "NE", "NorthEast": "NE", "sw": "SW"} {
		if got, ok := moves.MoveDir(word); !ok || got != want {
			t.Errorf("MoveDir(%q) = %q,%v want %q", word, got, ok, want)
		}
	}
	if _, ok := moves.MoveDir("nw"); ok {
		t.Error("an unnamed diagonal must not be a step")
	}
	if got := moves.StepCommand("NE"); got != "northeast" {
		t.Errorf("StepCommand(NE) = %q", got)
	}
	if got := moves.StepCommand("NW"); got != "northwest" {
		t.Errorf("StepCommand(NW) fallback = %q, want the full word", got)
	}
	if !moves.HasDiagonals() || DefaultMoves().HasDiagonals() {
		t.Error("HasDiagonals: custom true, default false")
	}
	// The default vocabulary (RMUD) gains no diagonal step.
	for _, word := range []string{"ne", "northeast", "св"} {
		if _, ok := DefaultMoves().MoveDir(word); ok {
			t.Errorf("default vocabulary treats %q as a step", word)
		}
	}
}
