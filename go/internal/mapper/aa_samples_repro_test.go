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
