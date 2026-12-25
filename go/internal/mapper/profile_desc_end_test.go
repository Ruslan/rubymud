package mapper

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// A synthetic Alter Aeon-shaped room: exits AFTER the contents.
func aaRoomLines() []Line {
	return ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mBy the Copper Pump",
		"\x1b[0mThe cobbles here are slick around a squat copper pump.",
		"",
		"A gutter runs off toward the lane.",
		"",
		"",
		"\x1b[35mA dented pail lies on its side.",
		"\x1b[36mA lanky tinker hums a tune.",
		"\x1b[37m\x1b[0m[Exits: east west ]",
	)
}

func feedAll(t *testing.T, p Profile, lines []Line) []RoomEvent {
	t.Helper()
	acc := NewAccumulator(p)
	var out []RoomEvent
	for _, l := range lines {
		if ev, ok := acc.FeedLine(l); ok {
			out = append(out, ev)
		}
	}
	return out
}

// The reported problem, reproduced with the options that existed before
// desc_blank_run: a prompt stop reads the contents into the description (and
// so into the fingerprint, which then changes whenever a creature wanders in),
// a blank stop reads only the contents and names the room after a creature.
func TestDescriptionEndReproducesReportedProblem(t *testing.T) {
	base := AlterAeonSpec()
	base.Block.DescBlankRun = 0
	base.Block.ContentSGR = nil

	prompt := feedAll(t, MustCompile(base), aaRoomLines())
	if len(prompt) != 1 || !strings.Contains(prompt[0].Desc, "tinker") {
		t.Fatalf("prompt stop without desc_blank_run = %+v; expected the contents inside the description (the reported bug)", prompt)
	}

	blank := base
	blank.Block.Stops = []BlockStop{StopBlank, StopMaxLines}
	blank.Header = HeaderSpec{Rule: HeaderFirst}
	got := feedAll(t, MustCompile(blank), aaRoomLines())
	if len(got) != 1 || got[0].Hint == "By the Copper Pump" {
		t.Fatalf("blank stop = %+v; expected the wrong header (the reported bug)", got)
	}

	fixed := feedAll(t, BuiltinAlterAeon(), aaRoomLines())
	want := RoomEvent{Hint: "By the Copper Pump", Desc: "The cobbles here are slick around a squat copper pump. A gutter runs off toward the lane.", Exits: "east west"}
	if len(fixed) != 1 || fixed[0] != want {
		t.Fatalf("alter-aeon = %+v, want %+v", fixed, want)
	}
}

// The room's identity must not depend on who is standing in it.
func TestDescriptionEndKeepsFingerprintStableAcrossContents(t *testing.T) {
	empty := ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"\x1b[1mBy the Copper Pump",
		"\x1b[0mThe cobbles here are slick around a squat copper pump.",
		"",
		"A gutter runs off toward the lane.",
		"\x1b[37m\x1b[0m[Exits: east west ]",
	)
	a := feedAll(t, BuiltinAlterAeon(), aaRoomLines())
	b := feedAll(t, BuiltinAlterAeon(), empty)
	if len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Fatalf("same room with and without contents read differently:\n%+v\n%+v", a, b)
	}
}

func TestDescriptionEndCompileRules(t *testing.T) {
	cases := []struct {
		name string
		edit func(*ProfileSpec)
		want string
	}{
		{"blank stop makes the run dead", func(s *ProfileSpec) {
			s.Block.Stops = []BlockStop{StopBlank, StopPrompt}
			s.Block.DescBlankRun = 2
		}, "desc_blank_run needs"},
		{"a content colour that is only a reset", func(s *ProfileSpec) { s.Block.ContentSGR = []string{"0"} }, "must name a colour"},
		{"the same colour written twice", func(s *ProfileSpec) { s.Block.ContentSGR = []string{"1;33", "33;1"} }, "duplicate content SGR"},
		{"run too long", func(s *ProfileSpec) { s.Block.DescBlankRun = 9 }, "between 1 and 8"},
		{"negative run", func(s *ProfileSpec) { s.Block.DescBlankRun = -1 }, "between 1 and 8"},
		{"bad sgr", func(s *ProfileSpec) { s.Block.ContentSGR = []string{"3x"} }, "content SGR"},
		{"empty sgr", func(s *ProfileSpec) { s.Block.ContentSGR = []string{""} }, "content SGR"},
		{"duplicate sgr", func(s *ProfileSpec) { s.Block.ContentSGR = []string{"35", "35"} }, "duplicate content SGR"},
		{"too many sgr", func(s *ProfileSpec) { s.Block.ContentSGR = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"} }, "at most 8"},
		{"line start needs ansi rule", func(s *ProfileSpec) { s.Header = HeaderSpec{Rule: HeaderFirst, ANSILineStart: true} }, "ansi_line_start needs"},
	}
	for _, tc := range cases {
		spec := AlterAeonSpec()
		tc.edit(&spec)
		if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	// Content colours alone work with any stop, the blank stop included.
	spec := RMUDSpec()
	spec.Block.ContentSGR = []string{"36"}
	if _, err := Compile(spec); err != nil {
		t.Fatalf("content_sgr with a blank stop: %v", err)
	}
}

// The original ansi_delimited rule is unchanged: the colour anywhere in the
// line, closed by the next escape; a line with no closing escape is skipped.
func TestANSIDelimitedWithoutLineStartUnchanged(t *testing.T) {
	spec := AlterAeonSpec()
	spec.Header.ANSILineStart = false
	spec.Block.DescBlankRun, spec.Block.ContentSGR = 0, nil
	got := feedAll(t, MustCompile(spec), ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"\x1b[1mOpen-ended name",
		"\x1b[0mA plain room with a \x1b[1mbold\x1b[0m word.",
		"[Exits: north ]",
	))
	if len(got) != 1 || got[0].Hint != "bold" {
		t.Fatalf("legacy ansi_delimited = %+v, want the closed bold word as before", got)
	}
}

// The stored JSON of the shipped formats must not change: every field added for
// Alter Aeon is omitempty. Hashes of the bytes before the change.
func TestBuiltinSpecJSONUnchanged(t *testing.T) {
	for _, tc := range []struct {
		spec ProfileSpec
		hash string
	}{
		{RMUDSpec(), "fc28d26eeede3667140bad8009d2dfbccce04a020241eab19438f7afd1a573d9"},
		{DikuENSpec(), "f61d60cd1b43173100a0c8b11f5541919057a6a0051239c223d8ecc553f3184d"},
	} {
		b, err := MarshalSpec(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != tc.hash {
			t.Errorf("%s spec JSON changed: %s\n%s", tc.spec.Name, got, b)
		}
	}
}

// The new fields round-trip through JSON (Settings stores the spec as JSON).
func TestAlterAeonSpecJSONRoundTrip(t *testing.T) {
	b, err := MarshalSpec(AlterAeonSpec())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"content_sgr":["1;33","35","36"]`, `"ansi_line_start":true`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("spec JSON lacks %s: %s", key, b)
		}
	}
	p, err := CompileJSON(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if got := feedAll(t, p, aaRoomLines()); len(got) != 1 || strings.Contains(got[0].Desc, "tinker") {
		t.Fatalf("round-tripped spec = %+v", got)
	}
}

func BenchmarkAlterAeonFeedNonExitsLine(b *testing.B) {
	acc := NewAccumulator(BuiltinAlterAeon())
	l := ansiLine("\x1b[36mA lanky tinker hums a tune.\x1b[0m")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		acc.FeedLine(l)
	}
}

func TestLeadingSGRState(t *testing.T) {
	for raw, want := range map[string]string{
		"\x1b[35mA pail":               "35",
		"\x1b[0m\x1b[35mA pail":        "35",
		"\x1b[1m\x1b[33mDawn light":    "1;33",
		"\x1b[1;33mDawn light":         "1;33",
		"\x1b[33m\x1b[0m\x1b[36mA dog": "36",
		"\x1b[0mPlain description":     "",
		"\x1b[mPlain":                  "",
		"No colour at all":             "",
		"\x1b[2JClear screen":          "",
		// Normalised: attributes are a set, off codes cancel, and the 0 of an
		// extended colour is a colour; a leading non-SGR CSI is skipped.
		"\x1b[33;1mx":                "1;33",
		"\x1b[1m\x1b[22m\x1b[33mx":   "33",
		"\x1b[0;35mx":                "35",
		"\x1b[38;5;0mx":              "38;5;0",
		"\x1b[48;5;0m\x1b[1mx":       "1;48;5;0",
		"\x1b[38;2;0;0;0mx":          "38;2;0;0;0",
		"\x1b[K\x1b[35mx":            "35",
		"\x1b[37m\x1b[0m\x1b[1mName": "1",
		"\x1b[033mx":                 "33",
	} {
		got, ok := leadingSGRState(raw)
		if got != want || ok != (want != "") {
			t.Errorf("%q = %q,%v want %q", raw, got, ok, want)
		}
	}
}

// The blank-line rule remains available as an option for other formats.
func TestDescBlankRunStillWorksAsAnOption(t *testing.T) {
	spec := AlterAeonSpec()
	spec.Block.ContentSGR = nil
	spec.Block.DescBlankRun = 2
	got := feedAll(t, MustCompile(spec), aaRoomLines())
	if len(got) != 1 || strings.Contains(got[0].Desc, "tinker") || !strings.Contains(got[0].Desc, "gutter") {
		t.Fatalf("desc_blank_run = %+v", got)
	}
}

// Only a line DRAWN in a non-description colour is content: a wrapped
// description line that starts with a highlighted word is not (synthetic).
func TestContentColourMustHoldToTheEndOfTheLine(t *testing.T) {
	p := BuiltinAlterAeon()
	for raw, want := range map[string]bool{
		"\x1b[1m\x1b[33mcarved marker\x1b[37m\x1b[0m stands by the door.": false,
		"\x1b[1m\x1b[33mPale light seeps in from outside.":                true,
		"\x1b[1m\x1b[33mPale light seeps in.\x1b[37m\x1b[0m":              true,
		"\x1b[0m\x1b[35mA pail with \x1b[1mbright\x1b[0m\x1b[35m trim.":   true,
		"\x1b[36mA heron\x1b[0m":                                          true,
		"\x1b[0mPlain description.":                                       false,
	} {
		if got := p.leadingSGRIsContent(raw); got != want {
			t.Errorf("%q content=%v, want %v", raw, got, want)
		}
	}
	got := feedAll(t, p, ansiLines(
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
		"",
		"\x1b[1mThe Lantern Loft",
		"\x1b[0mRows of unlit lanterns hang from the beams, and an old",
		"\x1b[1m\x1b[33mcarved marker\x1b[37m\x1b[0m stands by the door.",
		"",
		"\x1b[1m\x1b[33mPale light seeps in from outside.",
		"",
		"\x1b[36mA sleepy lamplighter dozes here.",
		"[Exits: east ]",
	))
	want := "Rows of unlit lanterns hang from the beams, and an old carved marker stands by the door."
	if len(got) != 1 || got[0].Desc != want || got[0].Hint != "The Lantern Loft" {
		t.Fatalf("events = %+v, want desc %q", got, want)
	}
}
