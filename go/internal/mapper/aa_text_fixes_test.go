package mapper

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"rubymud/go/internal/mapimport"
)

// Synthetic Alter Aeon-shaped text, invented names and prose.

// Walking out of (or into) a town prints a line before the room name. Bold
// like the name, it must not be taken for it, with or without a blank line
// between, and in plain colour it was never a candidate.
func TestAlterAeonTownLineBeforeTheName(t *testing.T) {
	want := RoomEvent{Hint: "A Muddy Crossroads", Desc: "Cart ruts cross in the mud.", Exits: "north east"}
	for name, town := range map[string][]string{
		"bold":            {"\x1b[1mYou have left Grumbleford."},
		"bold_then_blank": {"\x1b[1mYou have entered Grumbleford.", ""},
		"bold_with_reset": {"\x1b[1mYou have left Grumbleford.\x1b[0m"},
		"plain":           {"\x1b[37m\x1b[0mYou have left Grumbleford."},
	} {
		lines := []string{"\x1b[1m<120hp 80m 150mv>\x1b[0m", ""}
		lines = append(lines, town...)
		lines = append(lines,
			"\x1b[1mA Muddy Crossroads",
			"\x1b[0mCart ruts cross in the mud.",
			"\x1b[37m\x1b[0m[Exits: north east ]",
		)
		got := feedAll(t, BuiltinAlterAeon(), ansiLines(lines...))
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: events = %+v, want %+v", name, got, want)
		}
	}
}

// header.skip on its own: a bold line before the name that does not read
// like a finished sentence would otherwise be taken for the name (the bold
// run only extends past prose). Only the skip pattern keeps it out.
func TestHeaderSkipAloneKeepsANonProseLineFromTheName(t *testing.T) {
	lines := ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1m[Entering: Grumbleford]",
		"\x1b[1mA Muddy Crossroads",
		"\x1b[0mCart ruts cross in the mud.",
		"\x1b[37m\x1b[0m[Exits: north east ]",
	)
	spec := AlterAeonSpec()
	spec.Header.Skip = nil
	if got := feedAll(t, MustCompile(spec), lines); len(got) != 1 || got[0].Hint != "[Entering: Grumbleford]" {
		t.Fatalf("without skip: events = %+v (the case must need the skip)", got)
	}
	spec.Header.Skip = []string{`^\[Entering: .+\]$`}
	if got := feedAll(t, MustCompile(spec), lines); len(got) != 1 || got[0].Hint != "A Muddy Crossroads" {
		t.Fatalf("with skip: events = %+v", got)
	}
}

// Two bold lines in a row: the room name is the last one. A narration line the
// format does not know (no skip pattern) still does not steal the name.
func TestAnsiLineStartNameIsTheLastOfABoldRun(t *testing.T) {
	got := feedAll(t, BuiltinAlterAeon(), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mThe gate guard waves you through.",
		"\x1b[1mInside the Toll Gate",
		"\x1b[0mA narrow passage under a stone arch.",
		"[Exits: south ]",
	))
	if len(got) != 1 || got[0].Hint != "Inside the Toll Gate" || got[0].Desc != "A narrow passage under a stone arch." {
		t.Fatalf("events = %+v", got)
	}
}

// A parenthesised help paragraph inside the room text (several lines, opening
// with "(" and closing with ")") is not the description, whether a blank line
// separates it or not. A line that merely opens with "(" and never closes
// stays.
func TestAlterAeonParenthesisedAsideIsNotDescription(t *testing.T) {
	got := feedAll(t, BuiltinAlterAeon(), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mA Mossy Shrine",
		"\x1b[0mA ring of mossy stones circles a little altar.",
		"",
		"(Shrines like this one are resting stones. A resting stone lets you",
		"hop between the stones you have touched.  Say 'homeward' to come",
		"back here.)",
		"",
		"\x1b[1m\x1b[33mThe stars wheel slowly overhead.",
		"\x1b[37m\x1b[0m[Exits: north ]",
		"",
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mA Mossy Shrine",
		"\x1b[0mA ring of mossy stones circles a little altar.",
		"(Shrines like this one are resting stones.)",
		"\x1b[37m\x1b[0m[Exits: north ]",
		"",
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mA Leaning Tower",
		"\x1b[0mThe tower leans badly",
		"(to the east) over the river.",
		"\x1b[37m\x1b[0m[Exits: down ]",
	))
	if len(got) != 3 {
		t.Fatalf("events = %+v", got)
	}
	for i := 0; i < 2; i++ {
		if got[i].Desc != "A ring of mossy stones circles a little altar." {
			t.Errorf("event %d desc = %q", i, got[i].Desc)
		}
	}
	if mapimport.Fingerprint(got[0].Hint, got[0].Desc, got[0].Exits) != mapimport.Fingerprint(got[1].Hint, got[1].Desc, got[1].Exits) {
		t.Error("the aside changed the room's identity")
	}
	if got[2].Desc != "The tower leans badly (to the east) over the river." {
		t.Errorf("an unclosed parenthesis lost description: %q", got[2].Desc)
	}
}

// ignore_lines drops matching body lines from the description without ending
// it; the rest of the description stays.
func TestIgnoreLinesDropDescriptionLines(t *testing.T) {
	spec := AlterAeonSpec()
	spec.Block.IgnoreLines = []string{`^The wind (?:rises|dies down)\.$`}
	p := MustCompile(spec)
	got := feedAll(t, p, ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"\x1b[1mA Windy Ledge",
		"\x1b[0mA thin ledge clings to the cliff.",
		"The wind rises.",
		"Far below, waves break.",
		"[Exits: up ]",
	))
	if len(got) != 1 || got[0].Desc != "A thin ledge clings to the cliff. Far below, waves break." {
		t.Fatalf("events = %+v", got)
	}
	spec.Block.IgnoreLines = []string{"("}
	if _, err := Compile(spec); err == nil {
		t.Fatal("a broken ignore pattern compiled")
	}
}

// A non-direction word in the exits line (something to enter) keeps the room:
// the directions are read as usual and the word stays in the exits text.
// Doors listed after the exits (autodoor) are exits too, written as doors.
func TestAlterAeonExitsWithSpecialWordsAndDoors(t *testing.T) {
	p := BuiltinAlterAeon()
	for line, want := range map[string]string{
		"[Exits: north west tree ]":                     "north west tree",
		"[Exits: north south west ] [Doors: east ]":     "north south west (east)",
		"[Exits: none ] [Doors: north up ]":             "(north) (up)",
		"[Exits: east ]  [Doors: south ]":               "east (south)",
		"[Exits: north (west) ]":                        "north (west)",
		"[Exits: north statue ] [Doors: west ]":         "north statue (west)",
		"[Exits: southeast hole ladder ]":               "southeast hole ladder",
		"[Exits: <directions> ]":                        "",
		"[Exits: north and south ]":                     "",
		"[Exits: what you make of them ]":               "",
		"[Exits: north ] and some more text":            "",
		"[Exits: north ] [Doors: <directions> ]":        "",
		"[Exits: tree ]":                                "tree",
		"[Exits: north ] [Doors: east ] [Doors: west ]": "",
	} {
		inner, ok := p.ParseExits(line)
		if want == "" {
			if ok {
				t.Errorf("ParseExits(%q) = %q, want no exits line", line, inner)
			}
			continue
		}
		if !ok || inner != want {
			t.Errorf("ParseExits(%q) = %q,%v, want %q", line, inner, ok, want)
		}
	}
	dirs, doors := mapimport.NormExits("north south west (east)")
	if !reflect.DeepEqual(dirs, []string{"E", "N", "S", "W"}) || !reflect.DeepEqual(doors, []string{"E"}) {
		t.Fatalf("doors segment normalises to %v / %v", dirs, doors)
	}
	if d, _ := mapimport.NormExits("north west tree"); !reflect.DeepEqual(d, []string{"N", "W"}) {
		t.Fatalf("special word normalises to %v", d)
	}
	got := feedAll(t, p, ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"\x1b[1mBeneath an Old Oak",
		"\x1b[0mRoots knot the ground under a hollow oak.",
		"\x1b[37m\x1b[0m[Exits: north west tree ]",
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"\x1b[1mA Shuttered Hall",
		"\x1b[0mDust lies thick on the boards.",
		"\x1b[37m\x1b[0m[Exits: north south west ] [Doors: east ]",
	))
	if len(got) != 2 || got[0].Exits != "north west tree" || got[1].Exits != "north south west (east)" {
		t.Fatalf("events = %+v", got)
	}
}

// RMUD and diku-en do not opt into any of this: their specs carry none of the
// new fields, so their stored JSON is what it was.
func TestTextFixesAreOptIn(t *testing.T) {
	for _, spec := range []ProfileSpec{RMUDSpec(), DikuENSpec()} {
		if spec.Block.ParenAsides || len(spec.Block.IgnoreLines) > 0 || len(spec.Header.Skip) > 0 {
			t.Errorf("%s opted in", spec.Name)
		}
	}
}

// At night Alter Aeon's `exits` answers "Too dark to tell." for every exit:
// not a room name, so no hint (scan.hint_ignore, case-insensitive, the
// trailing period optional). Formats without the field are unchanged.
func TestAlterAeonScanIgnoresTooDarkToTell(t *testing.T) {
	p := BuiltinAlterAeon()
	scan, ok := p.Scan()
	if !ok {
		t.Fatal("alter-aeon has no scan")
	}
	for _, line := range []string{"north        - Too dark to tell.", "north - too dark to tell", "north        - TOO DARK TO TELL."} {
		dir, hint, isScan, neighbour := scan.MatchNeighbour(line)
		if dir != "N" || hint != "" || !isScan || !neighbour {
			t.Errorf("%q: dir=%q hint=%q scan=%v neighbour=%v", line, dir, hint, isScan, neighbour)
		}
	}
	if _, hint, _, _ := scan.MatchNeighbour("east         - A dark alley"); hint != "A dark alley" {
		t.Errorf("a real name was dropped: %q", hint)
	}
	for _, spec := range []ProfileSpec{RMUDSpec(), DikuENSpec()} {
		raw, _ := json.Marshal(spec)
		if strings.Contains(string(raw), "hint_ignore") {
			t.Errorf("%s spec JSON has hint_ignore", spec.Name)
		}
	}
}
