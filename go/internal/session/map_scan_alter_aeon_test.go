package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// scanFormsDetector reads Alter Aeon rooms but probes with a distance/short-range
// scan section (synthetic, Alter Aeon's own `scan` shape). The builtin probes
// with `exits`; this keeps distance_pattern and near_directions covered end to
// end.
func scanFormsDetector() mapper.RoomDetector {
	spec := mapper.AlterAeonSpec()
	spec.Scan = &mapper.ScanSpec{
		Command: "scan",
		Directions: []mapper.ScanDirectionSpec{
			{Dir: "N", Prefix: "North"}, {Dir: "E", Prefix: "East"},
			{Dir: "S", Prefix: "South"}, {Dir: "W", Prefix: "West"},
			{Dir: "U", Prefix: "Up"}, {Dir: "D", Prefix: "Down"},
			{Dir: "NE", Prefix: "Northeast"}, {Dir: "NW", Prefix: "Northwest"},
			{Dir: "SE", Prefix: "Southeast"}, {Dir: "SW", Prefix: "Southwest"},
		},
		DistancePattern: `^([0-9]+)\s*-\s*`,
		NearDirections: []mapper.ScanDirectionSpec{
			{Dir: "N", Prefix: "(north)"}, {Dir: "E", Prefix: "(east)"},
			{Dir: "S", Prefix: "(south)"}, {Dir: "W", Prefix: "(west)"},
			{Dir: "U", Prefix: "(up)"}, {Dir: "D", Prefix: "(down)"},
			{Dir: "NE", Prefix: "(northeast)"}, {Dir: "NW", Prefix: "(northwest)"},
			{Dir: "SE", Prefix: "(southeast)"}, {Dir: "SW", Prefix: "(southwest)"},
		},
	}
	return mapper.NewSpecDetector(mapper.MustCompile(spec), mapper.DetectorInfo{Key: "scan-forms"})
}

// Alter Aeon's probe is `exits` (synthetic text, the real reply's shape). OBS
// sends it in a frontier room; every exit the map does not know yet, a
// diagonal and up/down included, gets the destination room's name as its
// hint, without the padding and the " - "; the header, the exit the map
// already knows and the blank lines give nothing; the prompt ends the reply.
func TestMapScanAlterAeonExitsReply(t *testing.T) {
	s, conn, messages := scanHarness(t)
	tag, westTag := 1, 2
	room := storage.Room{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tag, Hint: "Mill Yard", Desc: "a yard", Exits: "north west northeast up down", EDirs: `["N","W","NE","U","D"]`, Doors: `[]`}
	west := storage.Room{Zone: "Z", X: 0, Y: -1, L: 0, Tag: &westTag, Hint: "Grain Shed", Desc: "a shed", Exits: "east", EDirs: `["E"]`, Doors: `[]`}
	tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{room, west}))
	tr.Anchor(mapper.Coord{Zone: "Z"})
	s.mapTracker = tr
	s.mapDetector = mapper.NewSpecDetector(mapper.BuiltinAlterAeon(), mapper.DetectorInfo{Key: "alter-aeon"})
	s.lastRoom = mapper.RoomEvent{Hint: "Mill Yard", Desc: "a yard", Exits: "north west northeast up down"}
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "exits\n" })
	for _, line := range []string{
		"You can go the following directions:",
		"north        - A Small Lean-to",
		"west         - Grain Shed",
		"northeast    - Under a Leaning Oak",
		"up           - A Dusty Loft",
		"down         - Too dark to tell",
		"",
		"",
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
	} {
		s.observeIncomingLine(strings.ReplaceAll(strings.ReplaceAll(line, "\x1b[1m", ""), "\x1b[0m", ""), line)
	}
	var got ServerMsg
	waitFor(t, func() bool {
		for _, msg := range messages.snapshot() {
			if msg.Type == "room_scan" {
				got = msg
				return true
			}
		}
		return false
	})
	hints := map[string]string{}
	for _, h := range got.RoomScan {
		hints[h.Dir] = h.Hint
	}
	want := map[string]string{"N": "A Small Lean-to", "NE": "Under a Leaning Oak", "U": "A Dusty Loft", "D": ""} // a dark exit gives no name (scan.hint_ignore)
	if len(hints) != len(want) {
		t.Fatalf("hints = %v, want %v", hints, want)
	}
	for dir, hint := range want {
		if hints[dir] != hint {
			t.Fatalf("hints = %v, want %v", hints, want)
		}
	}
}

// A distance scan reply (synthetic text): ten directions with whole
// words, the direction repeated per thing seen, a distance on every line, the
// prompt as the boundary. Only distance 1 describes the unknown neighbour; all
// of a direction's distance-1 lines are kept; North never takes Northeast.
func TestMapScanAlterAeonRepeatedLinesDistanceAndDiagonals(t *testing.T) {
	s, conn, messages := scanHarness(t)
	tag := 1
	room := storage.Room{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tag, Hint: "Mill Yard", Desc: "a yard", Exits: "north west northeast", EDirs: `["N","W","NE"]`, Doors: `[]`}
	tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{room}))
	tr.Anchor(mapper.Coord{Zone: "Z"})
	s.mapTracker = tr
	s.mapDetector = scanFormsDetector()
	s.lastRoom = mapper.RoomEvent{Hint: "Mill Yard", Desc: "a yard", Exits: "north west northeast"}
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })
	for _, line := range []string{
		"You scan the surrounding area...",
		"Northeast 1 - a crooked elm",
		"Northeast 1 - a tin peddler",
		"Northeast 2 - a cooper",
		"North 1 - a rain barrel",
		"West 2 - a smithy",
		"\x1b[1m<120hp 80m 150mv>\x1b[0m",
	} {
		s.observeIncomingLine(strings.ReplaceAll(strings.ReplaceAll(line, "\x1b[1m", ""), "\x1b[0m", ""), line)
	}
	var got ServerMsg
	waitFor(t, func() bool {
		for _, msg := range messages.snapshot() {
			if msg.Type == "room_scan" {
				got = msg
				return true
			}
		}
		return false
	})
	hints := map[string]string{}
	for _, h := range got.RoomScan {
		hints[h.Dir] = h.Hint
	}
	if hints["NE"] != "a crooked elm; a tin peddler" || hints["N"] != "a rain barrel" {
		t.Fatalf("hints = %v", hints)
	}
	if _, far := hints["W"]; far || strings.Contains(hints["NE"], "cooper") {
		t.Fatalf("a distance-2 line became a neighbour hint: %v", hints)
	}
}

// The short-range reply form (synthetic text): the direction lowercase in
// parentheses, no distance, every line about the neighbouring room.
func TestMapScanAlterAeonShortRangeForm(t *testing.T) {
	s, conn, messages := scanHarness(t)
	tag := 1
	room := storage.Room{Zone: "Z", X: 0, Y: 0, L: 0, Tag: &tag, Hint: "Damp Gallery", Desc: "a gallery", Exits: "east west", EDirs: `["E","W"]`, Doors: `[]`}
	tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{room}))
	tr.Anchor(mapper.Coord{Zone: "Z"})
	s.mapTracker = tr
	s.mapDetector = scanFormsDetector()
	s.lastRoom = mapper.RoomEvent{Hint: "Damp Gallery", Desc: "a gallery", Exits: "east west"}
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })
	for _, line := range []string{
		"You scan the surrounding area...",
		"(east) A cave mouth opens onto a grotto.",
		"(west) A narrow stair climbs into the dark.",
		"<120hp 80m 150mv>",
	} {
		s.observeIncomingLine(line, line)
	}
	var got ServerMsg
	waitFor(t, func() bool {
		for _, msg := range messages.snapshot() {
			if msg.Type == "room_scan" {
				got = msg
				return true
			}
		}
		return false
	})
	hints := map[string]string{}
	for _, h := range got.RoomScan {
		hints[h.Dir] = h.Hint
	}
	if hints["E"] != "A cave mouth opens onto a grotto." || hints["W"] != "A narrow stair climbs into the dark." || len(hints) != 2 {
		t.Fatalf("hints = %v", hints)
	}
}
