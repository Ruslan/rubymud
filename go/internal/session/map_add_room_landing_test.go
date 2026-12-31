package session

import (
	"errors"
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// OBS never writes another room's block into a placeholder: the step onto it
// is refused by a line the tracker does not know, and a trigger (or a flee)
// carries the player into the yard next door instead. The tracker does not
// confirm the placeholder, so the job is dropped and OBS stops with a reason;
// the placeholder keeps its typed name and stays a placeholder.
func TestOBSDoesNotFillAPlaceholderWithTheBlockOfAnotherRoom(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	addRoomOK(t, s, "S", 1, "Guessed Name", "")
	set := activeSetID(t, s)
	target := mapper.Coord{Zone: "Z", X: 1}
	feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N S")
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendCommandWithTrace("s", "input"); err != nil {
		t.Fatal(err)
	}
	// Refused; a trigger moves the player north into the yard.
	feedFullRoom(s, "Lantern Yard", "Lantern Yard без описания.", "S E")

	if pos, _ := trackerState(s); pos.Valid && pos.Coord == target && pos.Confidence == mapper.Green {
		t.Fatalf("the yard's block confirmed the placeholder: %+v", pos)
	}
	st := s.MapRecordingState()
	if st.Mode != MapRecordingOff || (st.Reason != "position lost" && !strings.Contains(st.Reason, "placeholder not confirmed")) {
		t.Fatalf("OBS state = %+v, want stopped (position lost / placeholder not confirmed)", st)
	}
	s.mapMu.Lock()
	writes := s.mapRecordingWrites
	s.mapMu.Unlock()
	if writes != 0 {
		t.Fatalf("an autorecord write is still reserved: %d", writes)
	}
	time.Sleep(100 * time.Millisecond)
	if r := storedRoom(t, s, set, target); r == nil || !r.IsPlaceholder() || r.Hint != "Guessed Name" || r.Desc != "" {
		t.Fatalf("placeholder after the foreign block = %+v", r)
	}
}

// A lost position predicts nothing: after an unqueued unknown block (🔴) a
// typed step and any block never land on the placeholder, and OBS cannot
// start from there.
func TestALostPositionDoesNotLandOnAPlaceholder(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	addRoomOK(t, s, "S", 1, "Guessed Name", "")
	target := mapper.Coord{Zone: "Z", X: 1}
	feedFullRoom(s, "Unknown Glade", "Nobody mapped this glade.", "N")
	if pos, _ := trackerState(s); pos.Confidence != mapper.Red {
		t.Fatalf("after an unqueued unknown block = %+v, want red", pos)
	}
	if _, err := s.StartMapRecording(); err == nil {
		t.Fatal("OBS started from a lost position")
	}
	if _, err := s.SendCommandWithTrace("s", "input"); err != nil {
		t.Fatal(err)
	}
	feedFullRoom(s, "Other Glade", "Still not on the map.", "N")
	if pos, _ := trackerState(s); pos.Valid && pos.Coord == target && pos.Confidence == mapper.Green {
		t.Fatalf("a step from a lost position confirmed the placeholder: %+v", pos)
	}
}

// The gate itself: a placeholder job stands only on the tracker's 🟢
// confirmation of that very cell. Today a refused placeholder step leaves the
// tracker 🔴 (OBS stops as "position lost" before the job runs); the gate keeps
// the write out for any other outcome too — 🟡 on the placeholder, or any
// confidence elsewhere.
func TestPlaceholderAutorecordJobNeedsTheTrackersGreenOnThatCell(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	addRoomOK(t, s, "S", 1, "Guessed Name", "")
	feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N S")
	target := mapper.Coord{Zone: "Z", X: 1}
	for _, tc := range []struct {
		name  string
		pos   mapper.Position
		keeps bool
	}{
		{"green on the placeholder", mapper.Position{Valid: true, Coord: target, Confidence: mapper.Green, EventDescribesCell: true}, true},
		{"yellow on the placeholder", mapper.Position{Valid: true, Coord: target, Confidence: mapper.Yellow, EventDescribesCell: true}, false},
		{"green elsewhere", mapper.Position{Valid: true, Coord: mapper.Coord{Zone: "Z", X: -1}, Confidence: mapper.Green, EventDescribesCell: true}, false},
		{"green without the block describing it", mapper.Position{Valid: true, Coord: target, Confidence: mapper.Green}, false},
	} {
		if _, err := s.StartMapRecording(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		s.mapMu.Lock()
		s.mapRecordingWrites = 1
		job := &mapAutorecordJob{Epoch: s.mapRecordingEpoch, Target: target, Placeholder: true}
		got := s.dropPlaceholderAutorecordLocked(job, tc.pos)
		mode, reason, writes := s.mapRecordingMode, s.mapRecordingReason, s.mapRecordingWrites
		s.mapRecordingWrites = 0
		s.mapMu.Unlock()
		if tc.keeps {
			if got != job || mode == MapRecordingOff {
				t.Fatalf("%s: job=%v mode=%s, want the job kept", tc.name, got, mode)
			}
		} else if got != nil || mode != MapRecordingOff || writes != 0 || !strings.Contains(reason, "placeholder not confirmed") {
			t.Fatalf("%s: job=%v mode=%s writes=%d reason=%q, want dropped", tc.name, got, mode, writes, reason)
		}
		s.StopMapRecording("test")
		s.AnchorMapPosition(mapper.Coord{Zone: "Z"})
		feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N S")
	}
	// A job for an ordinary unknown cell is not this gate's business.
	plain := &mapAutorecordJob{Target: target}
	if got := s.dropPlaceholderAutorecordLocked(plain, mapper.Position{}); got != plain {
		t.Fatal("a non-placeholder job was dropped")
	}
}

// The session reads seam commands the way the tracker does (mapper.SeamDir):
// a passable seam "на юг" from the porch already is its passage south.
func TestAddRoomRefusesTheDirectionOfAnImportedSeam(t *testing.T) {
	rooms := append(addRoomRooms(), storage.Room{Zone: "Quay", X: 7, Y: 7, Tag: intPtr(9), Hint: "Far Quay", Desc: "Ropes.", EDirs: "[]", Doors: "[]"})
	s, _ := storedMapSession(t, rooms, "Quay|на юг|9")
	if got := mapper.SeamDir("на юг"); got != "S" {
		t.Fatalf("SeamDir(на юг) = %q", got)
	}
	_, err := s.AddRoom(storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z"}, Dir: "S", Length: 3})
	if !errors.Is(err, storage.ErrAddRoomFaceTaken) {
		t.Fatalf("add S beside the southern seam err = %v, want ErrAddRoomFaceTaken", err)
	}
	addRoomOK(t, s, "W", 2, "", "")
}
