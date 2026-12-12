package walkfixture

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
)

// feedBlock runs rendered output through the real builtin rmud detector the
// way the session does: a prompt line, the block, a blank line.
func feedBlock(t *testing.T, lines []string) (mapper.RoomEvent, bool) {
	t.Helper()
	det := mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{})
	var got mapper.RoomEvent
	ok := false
	for _, l := range append(append([]string{"", RenderPrompt("N", 1)}, lines...), "") {
		if ev, emitted := det.Feed(mapper.StrippedLine(l)); emitted {
			got, ok = ev, true
		}
	}
	return got, ok
}

func TestRenderedRoomRoundTripsThroughTheRMUDProfile(t *testing.T) {
	for _, exits := range []string{"N", "N E S W", "(N) E S (W) U D", "E U", "none", "S (D)"} {
		room := Room{ID: 1, Hint: hintText(3), Desc: wrapLines(descText(5, 300), 62), Exits: exits, Noise: []string{noiseText(2)}}
		ev, ok := feedBlock(t, RenderRoom(room, exits, false))
		if !ok {
			t.Fatalf("%s: no room event", exits)
		}
		wantExits := exits
		if exits == "none" {
			wantExits = "none"
		}
		if ev.Hint != room.Hint || ev.Desc != strings.Join(room.Desc, " ") || ev.Exits != wantExits || ev.Obscured {
			t.Fatalf("%s: got %+v\nwant hint=%q desc=%q", exits, ev, room.Hint, strings.Join(room.Desc, " "))
		}
		if mapimport.Fingerprint(ev.Hint, ev.Desc, ev.Exits) != room.Fingerprint(exits) {
			t.Fatalf("%s: fingerprint differs from Room.Fingerprint", exits)
		}
	}
	// A short description still gets the whole minimap column.
	short := Room{ID: 2, Hint: hintText(4), Desc: []string{"Здесь " + pseudo(9, nounTails) + "."}, Exits: "N S"}
	if ev, ok := feedBlock(t, RenderRoom(short, short.Exits, false)); !ok || ev.Hint != short.Hint || ev.Desc != short.Desc[0] {
		t.Fatalf("short block: %+v %v", ev, ok)
	}
}

func TestRenderedDarkRoomIsObscured(t *testing.T) {
	room := Room{ID: 1, Hint: "x", Desc: []string{"y"}, Exits: "N S"}
	ev, ok := feedBlock(t, RenderRoom(room, "N S", true))
	if !ok || !ev.Obscured || ev.Hint != "" || ev.Exits != "N S" {
		t.Fatalf("dark block: %+v %v", ev, ok)
	}
}

func TestServerRefusalLinesAreRMUDRefusals(t *testing.T) {
	det := mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{})
	for kind, line := range refusalLines {
		if !det.IsMoveRefusal(line) {
			t.Fatalf("%s: %q is not a refusal for the rmud profile", kind, line)
		}
	}
	for _, lines := range sayLines {
		for _, line := range lines {
			if det.IsMoveRefusal(line) {
				t.Fatalf("message %q would read as a refusal", line)
			}
		}
	}
}

func TestAllowedCommands(t *testing.T) {
	for _, ok := range []string{"север", "с", "n", "вверх", "см", "беж", "откр две", "откр две восток"} {
		if !AllowedCommand(ok) {
			t.Fatalf("%q should be allowed", ok)
		}
	}
	for _, bad := range []string{"откр две дверь", "say hello", "откр две север юг", "убить"} {
		if AllowedCommand(bad) {
			t.Fatalf("%q must not be allowed", bad)
		}
	}
}

func obs(id int64, hint, desc, exits string) *Observation {
	return &Observation{LogID: id, Hint: hint, Desc: desc, Exits: exits,
		FP: mapimport.Fingerprint(hint, desc, exits), TextFP: mapimport.Fingerprint(hint, desc, "")}
}

// A synthetic recorded walk (invented text): a 2x2 loop of two twin rooms
// and two distinct ones, a refusal, a door, a look and a flee back.
func syntheticEvents() []Event {
	twin := func(id int64, exits string) *Observation {
		return obs(id, "Тестовый зал", "Ровный пол тестового зала.", exits)
	}
	return []Event{
		{Kind: EventRelocated, LogID: 1, Room: twin(1, "E S")},
		{Kind: EventMove, LogID: 2, Command: "восток", Dir: "E", Room: twin(2, "S W")},
		{Kind: EventRefused, LogID: 3, Command: "в", Dir: "E", Text: "Увы, Вы не можете идти в этом направлении."},
		{Kind: EventMove, LogID: 4, Command: "ю", Dir: "S", Room: obs(4, "Тестовая ниша", "Ниша для проверки.", "N (W)")},
		{Kind: EventCommand, LogID: 5, Command: "откр дверь запад"},
		{Kind: EventMove, LogID: 6, Command: "запад", Dir: "W", Room: obs(6, "Тестовая келья", "Келья для проверки.", "N (E)")},
		{Kind: EventMove, LogID: 7, Command: "с", Dir: "N", Room: twin(7, "E S")},
		{Kind: EventRelocated, LogID: 8, Room: twin(8, "E S")},
		{Kind: EventCommand, LogID: 9, Command: "беж"},
		{Kind: EventRelocated, LogID: 10, Room: obs(10, "Тестовая ниша", "Ниша для проверки.", "N (W)"), Context: []string{"> беж"}},
	}
}

func TestAnonymizeKeepsGeometryAndTwinsAndDropsRealText(t *testing.T) {
	f, err := Anonymize(syntheticEvents(), Selection{Name: "synthetic", Title: "t", About: "a", From: 0, To: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Rooms) != 4 {
		t.Fatalf("rooms = %d, want 4: %+v", len(f.Rooms), f.Rooms)
	}
	byID := map[int]Room{}
	for _, r := range f.Rooms {
		byID[r.ID] = r
		for _, real := range []string{"Тестов", "Ниша", "Келья", "зал"} {
			if strings.Contains(r.Hint+strings.Join(r.Desc, " "), real) {
				t.Fatalf("room %d keeps real text %q: %+v", r.ID, real, r)
			}
		}
	}
	start := byID[f.Start]
	if start.X != 0 || start.Y != 0 || start.Exits != "E S" {
		t.Fatalf("start room: %+v", start)
	}
	// Steps: move E, refused E, move S, open, move W, move N, look, relocate.
	kinds := []string{}
	for _, s := range f.Steps {
		kinds = append(kinds, s.Kind)
	}
	want := "move refused move action move move look relocate"
	if strings.Join(kinds, " ") != want {
		t.Fatalf("steps %q, want %q", strings.Join(kinds, " "), want)
	}
	east := byID[f.Steps[0].To]
	if east.Y != 1 || east.Hint != start.Hint || strings.Join(east.Desc, "") != strings.Join(start.Desc, "") || east.ID == start.ID {
		t.Fatalf("twin rooms must share invented text and stay distinct: %+v vs %+v", east, start)
	}
	niche, cell := byID[f.Steps[2].To], byID[f.Steps[4].To]
	if niche.Hint == cell.Hint || niche.Hint == start.Hint {
		t.Fatalf("distinct real rooms must get distinct names")
	}
	if f.Steps[3].Cmd != "откр две запад" || f.Steps[3].Say != "door_opened" {
		t.Fatalf("door opener: %+v", f.Steps[3])
	}
	if f.Steps[5].To != f.Start || f.Steps[6].To != f.Start {
		t.Fatalf("the loop must close on the start room: %+v", f.Steps[5:7])
	}
	if last := f.Steps[7]; last.To != niche.ID || last.Say != "flee" || last.Cmd != "беж" {
		t.Fatalf("flee: %+v", last)
	}
	again, err := Anonymize(syntheticEvents(), Selection{Name: "synthetic", Title: "t", About: "a", From: 0, To: 100})
	if err != nil || again.Rooms[0].Hint != f.Rooms[0].Hint || again.Zone != f.Zone {
		t.Fatalf("anonymization must be deterministic")
	}
}

func TestExpectRecordsALoopOnceAndResyncsAFlee(t *testing.T) {
	f, err := Anonymize(syntheticEvents(), Selection{Name: "synthetic", From: 0, To: 100})
	if err != nil {
		t.Fatal(err)
	}
	exp, err := Expect(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Rooms) != 4 {
		t.Fatalf("rooms %+v", exp.Rooms)
	}
	// Three recorded passages (E, S, W), two faces each; the closing N step
	// lands on the seeded start room and writes nothing.
	if len(exp.Edges) != 6 {
		t.Fatalf("edges %+v", exp.Edges)
	}
	doors := 0
	for _, e := range exp.Edges {
		if e.Door {
			doors++
		}
	}
	if doors != 2 {
		t.Fatalf("the W passage keeps its door on both faces: %+v", exp.Edges)
	}
	last := exp.Steps[len(exp.Steps)-1]
	if last.Mode != "recording" || last.Confidence != "green" || last.Position != (Coord{1, 1, 0}) {
		t.Fatalf("flee into the recorded niche must resync green: %+v", last)
	}
	for i, s := range exp.Steps {
		if s.Mode != "recording" || s.Confidence != "green" {
			t.Fatalf("step %d: %+v", i, s)
		}
	}
}

func TestExpectStopsOnDarkAndRearmsOnAKnownRoom(t *testing.T) {
	a := Room{ID: 1, Hint: "A", Desc: []string{"a"}, Exits: "E"}
	b := Room{ID: 2, Hint: "B", Desc: []string{"b"}, Exits: "E W"}
	c := Room{ID: 3, Hint: "C", Desc: []string{"c"}, Exits: "W"}
	f := &Fixture{Format: FixtureFormat, Name: "dark", Zone: "Z", Start: 1, Rooms: []Room{a, b, c}, Steps: []Step{
		{Kind: StepMove, Cmd: "в", Dir: "E", To: 2},
		{Kind: StepMove, Cmd: "в", Dir: "E", To: 3, Dark: true},
		{Kind: StepMove, Cmd: "з", Dir: "W", To: 2},
		{Kind: StepMove, Cmd: "в", Dir: "E", To: 3},
	}}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	exp, err := Expect(f)
	if err != nil {
		t.Fatal(err)
	}
	got := []ExpectStep{exp.Steps[1], exp.Steps[2], exp.Steps[3]}
	if got[0].Mode != "off" || got[0].Reason != "room_obscured" || got[0].Confidence != "yellow" {
		t.Fatalf("dark step: %+v", got[0])
	}
	if got[1].Confidence != "green" || !got[1].Rearm {
		t.Fatalf("back on a known room the player re-arms OBS: %+v", got[1])
	}
	if got[2].Created != 3 || got[2].Position != (Coord{0, 2, 0}) {
		t.Fatalf("the lit room is recorded after re-arming: %+v", got[2])
	}
}
