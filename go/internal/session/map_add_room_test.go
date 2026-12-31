package session

import (
	"fmt"
	"errors"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// addRoomRooms is an invented hamlet: a porch with an exit north only, the
// yard north of it (so a passage north is refused as occupied) and the shed
// east of the yard (a real room an OBS step can still conflict on).
func addRoomRooms() []storage.Room {
	return []storage.Room{
		editRoom(0, 0, 1, "Sandy Porch", "N"),
		editRoom(-1, 0, 2, "Lantern Yard", "S", "E"),
		editRoom(-1, 1, 3, "Rope Shed", "W"),
	}
}

func activeSetID(t *testing.T, s *Session) int64 {
	t.Helper()
	id, ok, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil || !ok {
		t.Fatalf("active set ok=%v err=%v", ok, err)
	}
	return id
}

func storedRoom(t *testing.T, s *Session, setID int64, c mapper.Coord) *storage.Room {
	t.Helper()
	var r storage.Room
	if err := s.store.DB().Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", setID, c.Zone, c.X, c.Y, c.L).First(&r).Error; err != nil {
		return nil
	}
	return &r
}

func addRoomOK(t *testing.T, s *Session, dir string, length int, hint, command string) AddRoomOutcome {
	t.Helper()
	out, err := s.AddRoom(storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z"}, Dir: dir, Length: length, Hint: hint, Command: command})
	if err != nil || !out.Write.Applied {
		t.Fatalf("AddRoom(%s,%d) = %+v, %v", dir, length, out, err)
	}
	return out
}

func TestAddRoomForksTheFrozenSetOnceAndOneUndoTakesItAllBack(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	frozen := activeSetID(t, s)
	frozenRooms, _ := s.store.ListRooms(frozen)

	out := addRoomOK(t, s, "S", 3, "Echo Room", "")
	if !out.Write.Forked || out.Write.ForkedTo == frozen || out.Write.SetID != out.Write.ForkedTo {
		t.Fatalf("write = %+v, want a fork of the frozen set", out.Write)
	}
	fork := activeSetID(t, s)
	if fork != out.Write.ForkedTo {
		t.Fatalf("active set = %d, want the fork %d", fork, out.Write.ForkedTo)
	}
	if got, _ := s.store.ListRooms(frozen); len(got) != len(frozenRooms) {
		t.Fatalf("the frozen source changed: %d rooms, had %d", len(got), len(frozenRooms))
	}
	target := mapper.Coord{Zone: "Z", X: 3}
	if r := storedRoom(t, s, fork, target); r == nil || !r.IsPlaceholder() || r.Hint != "Echo Room" {
		t.Fatalf("placeholder in the fork = %+v", r)
	}
	if out.Result.Target != (storage.EdgeCell{Zone: "Z", X: 3}) || len(out.Result.Pipes) != 2 || out.Result.SourceExitAdded || !out.Result.HiddenExit {
		t.Fatalf("result = %+v", out.Result)
	}
	if d := s.store.WriteJournal().Depth(fork); d != 1 {
		t.Fatalf("undo entries = %d, want exactly one for the whole passage", d)
	}
	s.mapMu.Lock()
	placeholder := s.mapTracker.Index().Room(target)
	pos := s.mapTracker.Position()
	s.mapMu.Unlock()
	if placeholder == nil || !placeholder.Placeholder {
		t.Fatalf("the live index does not hold the placeholder: %+v", placeholder)
	}
	if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z"}) {
		t.Fatalf("the write moved the position: %+v", pos)
	}

	if _, entry, err := s.UndoTopology(); err != nil || len(entry.Before.Rooms) != 4 {
		t.Fatalf("undo entry=%+v err=%v", entry, err)
	}
	for _, c := range []mapper.Coord{{Zone: "Z", X: 1}, {Zone: "Z", X: 2}, target} {
		if r := storedRoom(t, s, fork, c); r != nil {
			t.Fatalf("undo left %v: %+v", c, r)
		}
	}
	if r := storedRoom(t, s, fork, mapper.Coord{Zone: "Z"}); r.EDirs != `["N"]` {
		t.Fatalf("undo left the source exits at %s", r.EDirs)
	}
}

func TestAddRoomRefusalsDoNotLeaveAForkBehind(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	frozen := activeSetID(t, s)
	sets, _ := s.store.ListMapSets()
	for _, tc := range []struct {
		in   storage.AddRoomInput
		want error
	}{
		// The default room format has no diagonals.
		{storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z"}, Dir: "NE", Length: 1}, ErrAddRoomUnknownDirection},
		{storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z"}, Dir: "N", Length: 1}, storage.ErrAddRoomOccupied},
		{storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z", X: 5}, Dir: "S", Length: 1}, storage.ErrAddRoomSourceMissing},
		{storage.AddRoomInput{Source: storage.EdgeCell{Zone: "Z"}, Dir: "D", Length: 2}, storage.ErrAddRoomLongNotFlat},
	} {
		if _, err := s.AddRoom(tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("AddRoom(%+v) err=%v, want %v", tc.in, err, tc.want)
		}
	}
	if got := activeSetID(t, s); got != frozen {
		t.Fatalf("a refused add switched the session to %d", got)
	}
	if after, _ := s.store.ListMapSets(); len(after) != len(sets) {
		t.Fatalf("a refused add left a fork: %d sets, had %d", len(after), len(sets))
	}
}

func TestMapWalkThroughACreatedCorridorIsOneHopAndLandsGreen(t *testing.T) {
	s, conn := storedMapSession(t, addRoomRooms())
	addRoomOK(t, s, "S", 3, "", "")
	target := mapper.Coord{Zone: "Z", X: 3}
	if st := s.StartMapWalk(target); !st.Active || st.Total != 1 {
		t.Fatalf("walk = %+v, want one hop", st)
	}
	if got := conn.String(); got != "s\n" {
		t.Fatalf("walk writes = %q, want one step for the whole corridor", got)
	}
	feedFullRoom(s, "Mossy Grotto", "Moss grows over every stone here.", "N E")
	pos, pending := trackerState(s)
	if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != target || pending != 0 {
		t.Fatalf("after the hop tracker = %+v pending=%d", pos, pending)
	}
	if _, active := s.MapWalkSnapshot(); active {
		t.Fatal("the walk did not complete on the placeholder")
	}
	// And back by one command.
	if st := s.StartMapWalk(mapper.Coord{Zone: "Z"}); !st.Active || st.Total != 1 {
		t.Fatalf("walk back = %+v", st)
	}
	if got := conn.String(); got != "s\nn\n" {
		t.Fatalf("writes = %q", got)
	}
	feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N")
	if pos, _ := trackerState(s); pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z"}) {
		t.Fatalf("back at the porch = %+v", pos)
	}
}

func waitRoomHint(t *testing.T, s *Session, setID int64, c mapper.Coord, hint string) *storage.Room {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r := storedRoom(t, s, setID, c); r != nil && r.Hint == hint {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("room %v never took hint %q: %+v", c, hint, storedRoom(t, s, setID, c))
	return nil
}

func TestOBSFillsAPlaceholderButStillConflictsOnARealRoom(t *testing.T) {
	s, _ := storedMapSession(t, addRoomRooms())
	addRoomOK(t, s, "S", 2, "", "")
	set := activeSetID(t, s)
	// OBS starts from a complete live room: the porch, as the game prints it.
	feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N")
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendCommandWithTrace("s", "input"); err != nil {
		t.Fatal(err)
	}
	feedFullRoom(s, "Mossy Grotto", "Moss grows over every stone here.", "N E")
	target := mapper.Coord{Zone: "Z", X: 2}
	filled := waitRoomHint(t, s, set, target, "Mossy Grotto")
	if filled.IsPlaceholder() || filled.Desc == "" || filled.RecordSource != storage.EdgeSourceAutorecord {
		t.Fatalf("filled = %+v", filled)
	}
	if st := s.MapRecordingState(); st.Mode == MapRecordingConflict || st.Conflict != nil {
		t.Fatalf("OBS conflicted on the placeholder: %+v", st)
	}
	if pos, _ := trackerState(s); pos.Confidence != mapper.Green || pos.Coord != target {
		t.Fatalf("after the fill tracker = %+v", pos)
	}
	// The pipe chain is still what connects the porch to the room.
	if r := storedRoom(t, s, set, mapper.Coord{Zone: "Z", X: 1}); r == nil || !r.Pipe || r.Ch != 3 {
		t.Fatalf("pipe after the fill = %+v", r)
	}

	// A REAL room whose text differs still raises the conflict exactly as before.
	s.StopMapRecording("test")
	if ok, exact := s.AnchorMapPosition(mapper.Coord{Zone: "Z", X: -1}); !ok || !exact {
		t.Fatal("anchor on the yard failed")
	}
	feedFullRoom(s, "Lantern Yard", "Lantern Yard без описания.", "S E")
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendCommandWithTrace("e", "input"); err != nil {
		t.Fatal(err)
	}
	feedFullRoom(s, "Wrong Shed", "Nothing like the shed on the map.", "W")
	st := s.MapRecordingState()
	if st.Mode != MapRecordingConflict || st.Reason != "occupied expected room content mismatch" {
		t.Fatalf("real-room mismatch state = %+v, want the occupied-room conflict", st)
	}
}

// The case the traversal command exists for: the player reaches the cell by a
// trigger or a special command. Typing the command is not a movement the
// tracker queues (mapper.MoveTable.MoveDir: a phrase is not a direction), so
// the arrival block is not confirmed on the placeholder; «Я здесь» and
// «Обновить комнату» then fill it. A map walk, which knows the hop, lands on
// it green.
func TestPassageByCommandArrivalAnchorAndUpdateFillThePlaceholder(t *testing.T) {
	s, conn := storedMapSession(t, addRoomRooms())
	out := addRoomOK(t, s, "D", 1, "", "pull lever")
	if !out.Result.HiddenExit {
		t.Fatalf("result = %+v, want the passage as a hidden exit with the command", out.Result)
	}
	set := activeSetID(t, s)
	below := mapper.Coord{Zone: "Z", L: -1}

	// A map walk sends the command instead of the direction and lands green.
	if st := s.StartMapWalk(below); !st.Active {
		t.Fatalf("walk = %+v", st)
	}
	if got := conn.String(); got != "pull lever\n" {
		t.Fatalf("walk writes = %q, want the traversal command", got)
	}
	feedFullRoom(s, "Damp Cellar", "Water drips from the low ceiling.", "U")
	if pos, _ := trackerState(s); pos.Confidence != mapper.Green || pos.Coord != below {
		t.Fatalf("walk landing = %+v", pos)
	}
	if ok, _ := s.AnchorMapPosition(mapper.Coord{Zone: "Z"}); !ok {
		t.Fatal("re-anchor failed")
	}

	// Typed by hand: not a queued step; the block is not placed on the
	// placeholder by the tracker.
	if _, err := s.SendCommandWithTrace("pull lever", "input"); err != nil {
		t.Fatal(err)
	}
	if _, pending := trackerState(s); pending != 0 {
		t.Fatalf("a typed traversal command was queued as a step (%d pending)", pending)
	}
	feedFullRoom(s, "Damp Cellar", "Water drips from the low ceiling.", "U")
	if pos, _ := trackerState(s); pos.Valid && pos.Coord == below && pos.Confidence == mapper.Green {
		t.Fatalf("the tracker placed an unqueued block on the placeholder: %+v", pos)
	}

	// «Я здесь» on the placeholder, then «Обновить комнату из живого стейта».
	if ok, exact := s.AnchorMapPosition(below); !ok || !exact {
		t.Fatalf("anchor on the placeholder = (%v, %v), want an exact anchor", ok, exact)
	}
	st := s.LiveRecordState()
	if !st.RoomSeen || !st.RoomExists || !st.Position.EventDescribesCell || st.Position.Confidence != mapper.Green || st.Room.Hint != "Damp Cellar" {
		t.Fatalf("record state after the anchor = %+v", st)
	}
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoUpsertRoom, Zone: below.Zone, X: below.X, Y: below.Y, L: below.L,
		Fields: storage.RoomFields{Hint: &st.Room.Hint, Desc: &st.Room.Desc, Exits: &st.Room.Exits}})
	r := storedRoom(t, s, set, below)
	if r == nil || r.IsPlaceholder() || r.Hint != "Damp Cellar" || r.Desc == "" {
		t.Fatalf("updated placeholder = %+v", r)
	}
	// The passage keeps its command after the room is recorded.
	s.mapMu.Lock()
	face := s.mapTracker.Index().Room(mapper.Coord{Zone: "Z"}).GridEdge("D")
	s.mapMu.Unlock()
	if face == nil || face.Phrase != "pull lever" || face.To == nil || *face.To != below {
		t.Fatalf("down face after the record = %+v", face)
	}
}

// A passage added in a direction the source room does not print (long, or one
// cell without a command) leaves the room's exits as the game prints them:
// standing in it, the tracker still matches its exits line — green, not
// «exits diverged from the map».
func TestAddRoomInAnUnprintedDirectionKeepsTheSourceMatching(t *testing.T) {
	for _, length := range []int{3, 1} {
		t.Run(fmt.Sprintf("length %d", length), func(t *testing.T) {
			s, _ := storedMapSession(t, addRoomRooms())
			out := addRoomOK(t, s, "S", length, "", "")
			if out.Result.SourceExitAdded || !out.Result.HiddenExit {
				t.Fatalf("result = %+v, want a hidden exit and the exits line unchanged", out.Result)
			}
			if ok, _ := s.AnchorMapPosition(mapper.Coord{Zone: "Z"}); !ok {
				t.Fatal("anchor")
			}
			feedFullRoom(s, "Sandy Porch", "Sandy Porch без описания.", "N")
			if pos, _ := trackerState(s); !pos.Valid || pos.Coord != (mapper.Coord{Zone: "Z"}) || pos.Confidence != mapper.Green {
				t.Fatalf("in the source room after the add: %+v, want green", pos)
			}
		})
	}
}
