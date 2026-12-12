package session

import (
	"testing"

	"rubymud/go/internal/mapper"
)

// KNOWN DEFECT, found by the field walk "follow-chain" (e2e/mapper-walks.spec.ts,
// KNOWN_DEFECTS). With OBS on, the mapper sends `scan` after a green room and
// captures every following line until a blank/boundary, keeping it away from
// the room detector. A room block the server pushes BEFORE the scan reply
// (following a leader, a flee, a summons) is swallowed whole by that capture:
// the tracker never sees the player leave and stays GREEN on the old cell,
// and the next recorded step starts from the wrong room. Following is the most
// frequent relocation in the recorded session.
//
// Fixing it changes the scan isolation contract pinned by
// TestMapRecordingAutoScanIsolatesDetectorAndCancelsOnOutboundCommand, so it
// is left for a design decision; remove the Skip to reproduce.
func TestMapRecordingAutoScanDoesNotSwallowAPushedRoomBlock(t *testing.T) {
	t.Skip("known defect: a room block pushed before the scan reply is swallowed by the scan capture (see comment)")
	s, conn, _ := scanHarness(t)
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return conn.String() == "scan\n" })

	// The server moved the player (a leader walked on) before answering scan.
	for _, line := range []string{
		"Вы шагаете следом за проводником.",
		"Чужая комната",
		"Совсем другая комната.",
		"[ Exits: N ]",
		"",
	} {
		s.observeIncomingLine(line, line)
	}
	room, seen := s.LastRoomEvent()
	if !seen || room.Hint != "Чужая комната" {
		t.Fatalf("the pushed room block never reached the room detector; last room = %+v", room)
	}
	if pos := s.mapTracker.Position(); pos.Confidence == mapper.Green && pos.Coord == (mapper.Coord{Zone: "Z"}) {
		t.Fatalf("tracker still green on the cell the player left: %+v", pos)
	}
}
