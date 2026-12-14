package session

import (
	"testing"

	"rubymud/go/internal/mapper"
)

// A room in RMUD's brief mode (name and exits only) has no description to
// record or to compare. OBS stops on it with a reason that says so — never a
// conflict that would offer to write an empty description, never a new room —
// while the tracker still follows the step.
func TestMapRecordingBriefLandingStopsWithoutConflictAndTheStepIsFollowed(t *testing.T) {
	s := recordingHarness()
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	s.observeOutgoingMove("s", "input")
	for _, line := range []string{
		"",
		"912ж 377б -4400123о 7310м Выходы:С>",
		"Expected",
		"[ Exits: N ]",
	} {
		s.observeIncomingLine(line, line)
	}

	state := s.MapRecordingState()
	if state.Mode != MapRecordingOff || state.Conflict != nil || state.Pending != 0 || state.Reason != MapRecordingBriefRoomReason {
		t.Fatalf("brief landing state=%+v", state)
	}
	if s.mapRecordingWrites != 0 {
		t.Fatalf("a brief landing reserved an autorecord write")
	}
	pos := s.mapTracker.Position()
	if !pos.Valid || pos.Coord != (mapper.Coord{Zone: "Z", X: 1}) || pos.Confidence != mapper.Green {
		t.Fatalf("brief step was not followed: %+v", pos)
	}

	// The live room is brief: OBS cannot start on it either.
	if _, err := s.StartMapRecording(); err == nil || err.Error() != MapRecordingBriefLiveRoomReason {
		t.Fatalf("start on a brief live room: err=%v", err)
	}
}

// A block without the minimap column that the heuristics read as a name and a
// description (here a prompt they do not recognise above the name) is followed
// as usual, but OBS records nothing from it and does not start on it: RMUD's
// full mode always prints the minimap.
func TestMapRecordingNoColumnBlockStopsAndRefusesToStart(t *testing.T) {
	s := recordingHarness()
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	s.observeOutgoingMove("s", "input")
	for _, line := range []string{"", "HP:404 MV:127 $", "Expected", "[ Exits: N ]"} {
		s.observeIncomingLine(line, line)
	}
	state := s.MapRecordingState()
	if state.Mode != MapRecordingOff || state.Conflict != nil || state.Reason != MapRecordingNoColumnRoomReason {
		t.Fatalf("no-column landing state=%+v", state)
	}
	if s.mapRecordingWrites != 0 {
		t.Fatal("a no-column block reserved an autorecord write")
	}
	// The misread name lost the position; anchor again, as the player would.
	s.mapMu.Lock()
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 1})
	s.mapMu.Unlock()
	if _, err := s.StartMapRecording(); err == nil || err.Error() != MapRecordingNoColumnLiveRoomReason {
		t.Fatalf("start on a no-column live room: err=%v", err)
	}
}

// A brief block onto a cell the map does not have must not create a room: it
// would carry an empty description and never match the room seen in full mode.
func TestMapRecordingBriefLandingOnUnknownCellCreatesNothing(t *testing.T) {
	s := recordingHarness()
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	s.observeOutgoingMove("s", "input")
	s.mapMu.Lock()
	conflict, job := s.observeMapRecordingRoomLockedForAutorecord(mapper.RoomEvent{Hint: "Somewhere new", Exits: "N E", Brief: true})
	state := s.mapRecordingStateLocked()
	s.mapMu.Unlock()
	if conflict || job != nil {
		t.Fatalf("brief block made conflict=%v job=%+v", conflict, job)
	}
	if state.Mode != MapRecordingOff || state.Reason != MapRecordingBriefRoomReason {
		t.Fatalf("brief block state=%+v", state)
	}
}
