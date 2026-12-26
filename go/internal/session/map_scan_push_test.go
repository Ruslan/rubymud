package session

import (
	"testing"

	"rubymud/go/internal/mapper"
)

// Found by the field walk "follow-chain" (e2e/mapper-walks.spec.ts). With OBS
// on, the mapper sends `scan` after a green room and keeps the reply away from
// the room detector until its boundary. A room block the server pushes BEFORE
// the scan reply (following a leader, a flee, a summons — following is the most
// frequent relocation in the recorded session) used to be swallowed whole by
// that capture: the tracker never saw the player leave, stayed GREEN on the old
// cell, and the next recorded step started from the wrong room.
//
// The contract now: the format's exits line inside the reply window ends the
// window without publishing hints, and the lines the window held go to the
// detector ahead of it, so the pushed block is parsed whole. The scan reply
// arriving after it is ordinary output.
func TestMapRecordingAutoScanEndsAtAPushedRoomBlockAndHandsItToTheDetector(t *testing.T) {
	s, conn, messages := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	// The server moved the player (a leader walked on) before answering scan,
	// with an unrelated line in front of the block.
	for _, line := range []string{
		"Шуршун прошуршал мимо.",
		"Вы шагаете следом за проводником.",
		"Чужая комната",
		".........|..........      Совсем другая комната.",
		".........[*]........ Здесь пахнет хмарью.",
		"[ Exits: N ]",
		"",
	} {
		s.observeIncomingLine(line, line)
	}
	room, seen := s.LastRoomEvent()
	if !seen || room.Hint != "Чужая комната" || room.Desc != "Совсем другая комната. Здесь пахнет хмарью." || room.Exits != "N" {
		t.Fatalf("the pushed room block did not reach the room detector whole; last room = %+v", room)
	}
	if pos := s.mapTracker.Position(); pos.Confidence == mapper.Green && pos.Coord == (mapper.Coord{Zone: "Z"}) {
		t.Fatalf("tracker still green on the cell the player left: %+v", pos)
	}

	// The scan reply, now late, describes nothing the mapper asked about any
	// more: no hints for the old cell, and it cannot make a room.
	for _, line := range []string{" На востоке: Тропа за хмарью.", ""} {
		s.observeIncomingLine(line, line)
	}
	for _, msg := range messages.snapshot() {
		if msg.Type == "room_scan" {
			t.Fatalf("a scan window ended by a room block published hints: %+v", msg)
		}
	}
	if after, _ := s.LastRoomEvent(); after != room {
		t.Fatalf("the late scan reply became a room: %+v", after)
	}
}

// A window that ends without its own boundary — max-lines or the timeout —
// did not see a whole reply, and what it held may be the start of a room block
// whose exits line has not arrived yet. Those lines reach the detector, so the
// block is not cut; a window closed by its boundary still drops them
// (TestMapRecordingAutoScanKeepsItsWholeReplyFromTheDetectorAndCancelsOnOutboundCommand).
func TestMapRecordingAutoScanWindowThatGivesUpReleasesWhatItHeld(t *testing.T) {
	name := "Комната за сырой хмарью"
	body := ".........[*]........ Здесь капает с потолка."
	wantRoom := func(t *testing.T, s *Session) {
		t.Helper()
		for _, line := range []string{"[ Exits: N ]", ""} {
			s.observeIncomingLine(line, line)
		}
		room, seen := s.LastRoomEvent()
		if !seen || room.Hint != name || room.Desc != "Здесь капает с потолка." {
			t.Fatalf("the room block straddling the window's end was cut: %+v", room)
		}
	}
	t.Run("max-lines", func(t *testing.T) {
		s, conn, _ := scanHarness(t)
		if _, err := s.StartMapRecording(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return conn.String() == "scan\n" })
		s.mapMu.Lock()
		maxLines := s.mapScanCapture.config.MaxLines
		s.mapMu.Unlock()
		// Chatter fills the window up to its last two lines, which are the
		// start of a room block; the window ends on the block's body line.
		for i := 0; i < maxLines-2; i++ {
			line := "Шуршун ворочается во сне."
			s.observeIncomingLine(line, line)
		}
		s.observeIncomingLine(name, name)
		s.observeIncomingLine(body, body)
		s.mapMu.Lock()
		open := s.mapScanCapture != nil
		s.mapMu.Unlock()
		if open {
			t.Fatal("the scan window did not end at max-lines")
		}
		wantRoom(t, s)
	})
	t.Run("timeout", func(t *testing.T) {
		s, conn, _ := scanHarness(t)
		if _, err := s.StartMapRecording(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return conn.String() == "scan\n" })
		s.observeIncomingLine(name, name)
		s.observeIncomingLine(body, body)
		s.mapMu.Lock()
		token := s.mapScanCapture.token
		s.mapMu.Unlock()
		s.expireMapScan(token)
		wantRoom(t, s)
	})
}

// A room block that arrives inside the reply window is handed back to the
// detector whole, including its lines that look like scan lines: Alter Aeon's
// probe prefixes are bare direction words, and a wrapped description line may
// start with one ("north is a gate …"). Such a line used to be kept back as a
// scan line and the description lost it mid-sentence. Synthetic text.
func TestMapRecordingAutoScanHandsBackDescriptionLinesThatLookLikeScanLines(t *testing.T) {
	s, conn, _ := scanHarness(t)
	s.mapDetector = mapper.NewSpecDetector(mapper.BuiltinAlterAeon(), mapper.DetectorInfo{Key: "alter-aeon"})
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "exits\n" })
	for _, raw := range []string{
		"\x1b[1mA Windy Lane",
		"\x1b[0mThe lane bends between two hedges. To the",
		"north is a gate in the taller hedge, and to the",
		"east the lane opens onto a square.",
		"\x1b[37m\x1b[0m[Exits: north east ]",
	} {
		s.observeIncomingLine(stripANSI(raw), raw)
	}
	room, seen := s.LastRoomEvent()
	want := "The lane bends between two hedges. To the north is a gate in the taller hedge, and to the east the lane opens onto a square."
	if !seen || room.Hint != "A Windy Lane" || room.Desc != want {
		t.Fatalf("pushed room = %+v, want desc %q", room, want)
	}
}

// A night-time "Too dark to tell." answer is no hint, and a name the same
// room's exit got from an earlier scan on this connection is kept for it.
func TestMapScanKeepsAKnownHintWhenTheAnswerIsTooDark(t *testing.T) {
	s, conn, messages := scanHarness(t)
	s.mapDetector = mapper.NewSpecDetector(mapper.BuiltinAlterAeon(), mapper.DetectorInfo{Key: "alter-aeon"})
	lastScan := func() []RoomScanHint {
		var hints []RoomScanHint
		for _, m := range messages.snapshot() {
			if m.Type == "room_scan" {
				hints = m.RoomScan
			}
		}
		return hints
	}
	reply := func(lines ...string) {
		for _, raw := range append([]string{"You can go the following directions:"}, append(lines, "\x1b[1m<120hp 80m 150mv>\x1b[0m")...) {
			s.observeIncomingLine(stripANSI(raw), raw)
		}
	}
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "exits\n" })
	reply("east         - A sunny square", "up           - Too dark to tell.")
	if got := lastScan(); len(got) != 2 || got[0] != (RoomScanHint{Dir: "E", Hint: "A sunny square"}) || got[1] != (RoomScanHint{Dir: "U", Hint: ""}) {
		t.Fatalf("first scan hints %+v", got)
	}
	s.StopMapRecording("test")
	conn.Reset()
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "exits\n" })
	reply("east         - Too dark to tell.", "up           - Too dark to tell.")
	if got := lastScan(); len(got) != 2 || got[0] != (RoomScanHint{Dir: "E", Hint: "A sunny square"}) || got[1].Hint != "" {
		t.Fatalf("night scan hints %+v, want the known name kept", got)
	}
}
