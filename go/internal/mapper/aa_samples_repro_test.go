package mapper

import "testing"

// A movement narration line (bold yellow) before the room name, a name line
// that opens with resets before its bold, a tutorial hint in plain colour after
// the time-of-day line, and an exits line with no leading SGR. Synthetic text.
func TestAlterAeonNameAfterNarrationLine(t *testing.T) {
	got := feedAll(t, BuiltinAlterAeon(), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1m\x1b[33mYou duck under the rope and onto the jetty.",
		"\x1b[37m\x1b[0m\x1b[1mAlong a Tarred Jetty",
		"\x1b[0mPlanks creak over grey water. A \x1b[1m\x1b[33mbrass bell\x1b[37m\x1b[0m hangs on a post.",
		"",
		"\x1b[1m\x1b[33mRain drums on the boards.",
		"",
		"\x1b[37m\x1b[0mType 'west' to walk back to the shore.",
		"[Exits: east west ]",
	))
	if len(got) != 1 {
		t.Fatalf("events = %+v", got)
	}
	want := RoomEvent{Hint: "Along a Tarred Jetty", Desc: "Planks creak over grey water. A brass bell hangs on a post.", Exits: "east west"}
	if got[0].Hint != want.Hint || got[0].Desc != want.Desc || got[0].Exits != want.Exits {
		t.Fatalf("event = %+v, want %+v", got[0], want)
	}
}

// In-game help prints the exits line's shape with a placeholder; it must not
// become a room. A door's parentheses and the none token stay exits lines.
func TestAlterAeonHelpExitsLineIsNoRoom(t *testing.T) {
	p := BuiltinAlterAeon()
	got := feedAll(t, p, ansiLines(
		"<120hp 80m 150mv>",
		"Every room ends with a line like this one:",
		"[Exits: <directions> ]",
	))
	if len(got) != 0 {
		t.Fatalf("help text became a room: %+v", got)
	}
	for line, want := range map[string]bool{
		"[Exits: <directions> ]":       false,
		"[Exits: north and south ]":    false,
		"[Exits: east (west) ]":        true,
		"[Exits: none ]":               true,
		"[Exits: north ne southwest ]": true,
	} {
		if _, ok := p.ParseExits(line); ok != want {
			t.Errorf("ParseExits(%q) ok=%v, want %v", line, ok, want)
		}
	}
	scan, _ := p.Scan()
	if scan.RoomLine("[Exits: <directions> ]") || !scan.RoomLine("[Exits: east ]") {
		t.Fatal("scan RoomLine disagrees with ParseExits")
	}
}

// RMUD does not opt in: its captures parse exactly as before, whatever the
// tokens (letters, Russian words, doors in parentheses).
func TestRMUDExitsTokensUnchecked(t *testing.T) {
	if BuiltinRMUD().Spec().Exits.KnownTokens {
		t.Fatal("rmud opted into known_tokens")
	}
	for _, line := range []string{"[ Exits: n e (s) ]", "[ Exits: с ю ]", "[ Exits: whatever ]"} {
		if _, ok := ParseExits(line); !ok {
			t.Errorf("RMUD no longer parses %q", line)
		}
	}
}

// A shop's name line changes colour inside it: a highlighted command word, then
// the shop's web address in another colour. The name is the whole visible line
// (the address included: it is the same every visit, so the fingerprint stays
// stable), not the text up to the first colour change. Synthetic text.
func TestAlterAeonNameKeepsColourChangesInside(t *testing.T) {
	got := feedAll(t, BuiltinAlterAeon(), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mThe Dusty Junk Pile ('\x1b[33mlist\x1b[37m\x1b[0m' to see items) - \x1b[1m\x1b[35mhttp://example.test:8080/shops/12345",
		"\x1b[0mOld crates and broken chairs are stacked against the wall.",
		"\x1b[37m\x1b[0m[Exits: south ]",
	))
	want := "The Dusty Junk Pile ('list' to see items) - http://example.test:8080/shops/12345"
	if len(got) != 1 || got[0].Hint != want {
		t.Fatalf("events = %+v, want hint %q", got, want)
	}
	if got[0].Desc != "Old crates and broken chairs are stacked against the wall." {
		t.Fatalf("desc = %q", got[0].Desc)
	}
}

// The original ansi_delimited rule (no ansi_line_start) still ends the name at
// the next escape, wherever the start colour opens in the line.
func TestANSIDelimitedWithoutLineStartStillStopsAtTheNextEscape(t *testing.T) {
	spec := AlterAeonSpec()
	spec.Header.ANSILineStart = false
	got := feedAll(t, MustCompile(spec), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mThe Dusty Junk Pile ('\x1b[33mlist\x1b[37m\x1b[0m' to see items)",
		"\x1b[0mOld crates and broken chairs are stacked against the wall.",
		"\x1b[37m\x1b[0m[Exits: south ]",
	))
	if len(got) != 1 || got[0].Hint != "The Dusty Junk Pile ('" {
		t.Fatalf("events = %+v", got)
	}
}
