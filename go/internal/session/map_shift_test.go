package session

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// shiftRooms is an invented lane, west to east: Clay Gate (0,0), Reed Hall
// (0,1), Fern Loft (0,2). The walk tests go east from the gate.
func shiftRooms() []storage.Room {
	return []storage.Room{
		editRoom(0, 0, 1, "Clay Gate", "E"),
		editRoom(0, 1, 2, "Reed Hall", "E", "W"),
		editRoom(0, 2, 3, "Fern Loft", "W"),
	}
}

func shiftEast(t *testing.T, s *Session, rooms []storage.ZoneCoord, k int) ShiftRoomsOutcome {
	t.Helper()
	out, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: rooms, Dir: "E", Distance: k})
	if err != nil || !out.Write.Applied {
		t.Fatalf("ShiftRooms = %+v, %v", out, err)
	}
	return out
}

func TestShiftRoomsCarriesThePositionAndThePendingStepAndOneUndoTakesItBack(t *testing.T) {
	s, conn := storedMapSession(t, shiftRooms())
	// OBS records only into an editable set: work on one.
	editable, err := s.store.ForkMapSet(activeSetID(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(s.sessionID, editable); err != nil {
		t.Fatal(err)
	}
	s.LoadActiveMapSet()
	if ok, exact := s.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 0, Y: 1}); !ok || !exact {
		t.Fatal("anchor on Reed Hall failed")
	}
	feedFullRoom(s, "Reed Hall", "Reed Hall без описания.", "E W")
	if _, err := s.StartMapRecording(); err != nil {
		t.Fatal(err)
	}
	// A step west is on the wire when the map is edited.
	if _, err := s.SendCommandWithTrace("w", "input"); err != nil {
		t.Fatal(err)
	}
	if conn.String() != "w\n" {
		t.Fatalf("writes = %q", conn.String())
	}

	out := shiftEast(t, s, []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, 2)
	if out.Write.Forked || out.Write.SetID != editable || len(out.Plan.Pipes) != 2 {
		t.Fatalf("write = %+v plan=%+v, want two corridor cells on the editable set", out.Write, out.Plan)
	}
	fork := editable
	if d := s.store.WriteJournal().Depth(fork); d != 1 {
		t.Fatalf("undo entries = %d, want one", d)
	}
	pos, pending := trackerState(s)
	if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 3}) || pending != 1 {
		t.Fatalf("after the shift tracker = %+v pending=%d, want green on Reed Hall's new cell with the step queued", pos, pending)
	}
	if st := s.MapRecordingState(); st.Mode != MapRecordingOff {
		t.Fatalf("recording after a hand edit = %+v, want it stopped like every hand edit", st)
	}
	// The queued step crosses the new corridor in one step and lands on the gate.
	feedFullRoom(s, "Clay Gate", "Clay Gate без описания.", "E")
	if pos, pending = trackerState(s); pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z"}) || pending != 0 {
		t.Fatalf("after the step tracker = %+v pending=%d, want green on the gate", pos, pending)
	}
	// And back east: one step over the corridor.
	if _, err := s.SendCommandWithTrace("e", "input"); err != nil {
		t.Fatal(err)
	}
	feedFullRoom(s, "Reed Hall", "Reed Hall без описания.", "E W")
	if pos, _ = trackerState(s); pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 3}) {
		t.Fatalf("back east = %+v", pos)
	}

	if _, entry, err := s.UndoTopology(); err != nil || entry.Before.Shift == nil {
		t.Fatalf("undo entry=%+v err=%v", entry, err)
	}
	if pos, _ = trackerState(s); pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 1}) {
		t.Fatalf("after the undo tracker = %+v, want Reed Hall's old cell", pos)
	}
	if r := storedRoom(t, s, fork, mapper.Coord{Zone: "Z", X: 0, Y: 1}); r == nil || r.Hint != "Reed Hall" {
		t.Fatalf("undo left %+v at Reed Hall's cell", r)
	}
	if r := storedRoom(t, s, fork, mapper.Coord{Zone: "Z", X: 0, Y: 3}); r != nil {
		t.Fatalf("undo left %+v at the shifted cell", r)
	}
}

func TestShiftRoomsCarriesARunningWalkAcrossTheStretchedPassage(t *testing.T) {
	s, conn := storedMapSession(t, shiftRooms())
	if st := s.StartMapWalk(mapper.Coord{Zone: "Z", X: 0, Y: 1}); !st.Active || conn.String() != "e\n" {
		t.Fatalf("walk = %+v writes=%q", st, conn.String())
	}
	// The hop east is on the wire; Reed Hall and Fern Loft move three cells.
	// The imported set is frozen: the write forks it and the walk goes on there.
	if out := shiftEast(t, s, []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, 3); !out.Write.Forked {
		t.Fatalf("write = %+v, want a fork of the frozen set", out.Write)
	}
	if st, active := s.MapWalkSnapshot(); !active || st.State == "stopped" {
		t.Fatalf("the walk did not survive the shift: %+v", st)
	}
	feedFullRoom(s, "Reed Hall", "Reed Hall без описания.", "E W")
	pos, pending := trackerState(s)
	if pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 4}) || pending != 0 {
		t.Fatalf("landing = %+v pending=%d", pos, pending)
	}
	waitWalkDone(t, s)
	if conn.String() != "e\n" {
		t.Fatalf("writes = %q, want the one hop", conn.String())
	}
}

func waitWalkDone(t *testing.T, s *Session) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if _, active := s.MapWalkSnapshot(); !active {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := s.MapWalkSnapshot()
	t.Fatalf("the walk did not complete: %+v", st)
}

func TestShiftRoomsMovesAPausedWalkAndItsHazardPause(t *testing.T) {
	s, conn := storedMapSession(t, shiftRooms())
	set := activeSetID(t, s)
	hazard := "Loose floorboards."
	if _, err := s.store.UpsertRoomAnnotation(set, "Z", 0, 2, 0, storage.AnnotationFields{Hazard: &hazard}); err != nil {
		t.Fatal(err)
	}
	s.LoadActiveMapSet()
	if ok, _ := s.AnchorMapPosition(mapper.Coord{Zone: "Z"}); !ok {
		t.Fatal("anchor")
	}
	feedFullRoom(s, "Clay Gate", "Clay Gate без описания.", "E")
	if st := s.StartMapWalkWith(mapper.Coord{Zone: "Z", X: 0, Y: 2}, MapWalkOptions{StopBeforeHazard: true}); !st.Active {
		t.Fatalf("walk = %+v", st)
	}
	feedFullRoom(s, "Reed Hall", "Reed Hall без описания.", "E W")
	st, active := s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Ahead == nil || st.Ahead.Y != 2 {
		t.Fatalf("walk before the shift = %+v", st)
	}

	shiftEast(t, s, []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, 2)
	st, active = s.MapWalkSnapshot()
	if !active || st.State != "paused" || st.Ahead == nil || st.Ahead.Y != 4 || st.Ahead.Hazard != hazard {
		t.Fatalf("paused walk after the shift = %+v (ahead %+v), want the pause moved with the hazard cell", st, st.Ahead)
	}
	if pos, _ := trackerState(s); pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 3}) || pos.Confidence != mapper.Green {
		t.Fatalf("tracker = %+v", pos)
	}
	if st = s.ResumeMapWalk(); !st.Active {
		t.Fatalf("resume = %+v", st)
	}
	if got := conn.String(); got != "e\ne\n" {
		t.Fatalf("writes = %q, want the resumed hop into the loft", got)
	}
	feedFullRoom(s, "Fern Loft", "Fern Loft без описания.", "W")
	if pos, _ := trackerState(s); pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 4}) || pos.Confidence != mapper.Green {
		t.Fatalf("tracker after the loft = %+v", pos)
	}
	waitWalkDone(t, s)
}

func TestShiftRoomsRefusalLeavesNoFork(t *testing.T) {
	s, _ := storedMapSession(t, shiftRooms())
	frozen := activeSetID(t, s)
	sets, _ := s.store.ListMapSets()
	// Reed Hall alone east: its passage to Fern Loft lies ahead of it.
	_, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: []storage.ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 1})
	if !errors.Is(err, storage.ErrShiftCompresses) {
		t.Fatalf("err = %v", err)
	}
	if got := activeSetID(t, s); got != frozen {
		t.Fatalf("a refused shift switched the session to %d", got)
	}
	if after, _ := s.store.ListMapSets(); len(after) != len(sets) {
		t.Fatal("a refused shift left a fork")
	}
	plan, _, err := s.PreviewShiftRooms(storage.ShiftRoomsInput{Zone: "Z", From: &storage.ZoneCoord{}, Dir: "E", Distance: 2})
	if err != nil || len(plan.Moved) != 2 || len(plan.Pipes) != 2 {
		t.Fatalf("quick preview = %+v, %v", plan, err)
	}
}

func TestShiftRoomsMovesAPeerSessionsPosition(t *testing.T) {
	writer, _ := storedMapSession(t, shiftRooms())
	// The first write forks; peers share the editable fork from then on.
	mustWrite(t, writer, storage.TopologyOp{Kind: storage.TopoSetMutableExits, Zone: "Z", MutableExits: []string{"N"}})
	setID := activeSetID(t, writer)
	rec, err := writer.store.CreateSession("peer", "localhost", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.store.SetActiveMapSetID(rec.ID, setID); err != nil {
		t.Fatal(err)
	}
	rooms, _ := writer.store.ListRooms(setID)
	edges, _ := writer.store.ListMapEdges(setID)
	tr := mapper.NewTracker(mapper.BuildIndexWithEdges(setID, rooms, edges))
	tr.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 2})
	peer := &Session{sessionID: rec.ID, store: writer.store, mapTracker: tr, clients: map[int]clientSink{}}
	manager := NewManager(writer.store)
	manager.sessions[writer.sessionID] = writer
	manager.sessions[peer.sessionID] = peer

	out := shiftEast(t, writer, []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, 2)
	manager.RefreshSharedShift(out.Write.SetID, writer.sessionID, out.Plan)
	if pos := peer.mapTracker.Position(); !pos.Valid || pos.Coord != (mapper.Coord{Zone: "Z", X: 0, Y: 4}) || pos.Confidence != mapper.Green {
		t.Fatalf("peer = %+v, want Fern Loft's new cell", pos)
	}
}

// Gate (0,0) E→ Hall (0,1); Hall's step S faces an empty death-trap cell
// beside Tower (1,0), which keeps the mark. After Hall moves two cells east
// its step S still meets a mark (the copy), and Tower's step E still does.
func TestShiftRoomsKeepsTheDeathTrapGuardOnBothSides(t *testing.T) {
	rooms := []storage.Room{
		editRoom(0, 0, 1, "Gate", "E"),
		editRoom(0, 1, 2, "Hall", "W", "S"),
		editRoom(1, 0, 3, "Tower", "N"),
	}
	s, _ := storedMapSession(t, rooms)
	set := activeSetID(t, s)
	yes := true
	if _, err := s.store.UpsertRoomAnnotation(set, "Z", 1, 1, 0, storage.AnnotationFields{DT: &yes}); err != nil {
		t.Fatal(err)
	}
	s.LoadActiveMapSet()
	risk := func(at mapper.Coord, dir string) bool {
		t.Helper()
		if ok, _ := s.AnchorMapPosition(at); !ok {
			t.Fatalf("anchor %v", at)
		}
		s.mapMu.Lock()
		defer s.mapMu.Unlock()
		r, _, _ := s.stepRiskLocked(dir)
		return r == trapLikely
	}
	if !risk(mapper.Coord{Zone: "Z", X: 0, Y: 1}, "S") || !risk(mapper.Coord{Zone: "Z", X: 1, Y: 0}, "E") {
		t.Fatal("the fixture's steps are not guarded")
	}
	if _, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: []storage.ZoneCoord{{X: 0, Y: 1}}, Dir: "E", Distance: 2}); err != nil {
		t.Fatal(err)
	}
	if !risk(mapper.Coord{Zone: "Z", X: 0, Y: 3}, "S") {
		t.Fatal("the moved Hall's step S lost its death-trap guard")
	}
	if !risk(mapper.Coord{Zone: "Z", X: 1, Y: 0}, "E") {
		t.Fatal("Tower's step E lost its death-trap guard")
	}
}

// Clay Gate (0,0) — Reed Hall (0,1) — Fern Loft (0,2), Reed and Fern marked
// as death traps. Fern's unmark commits just before the shift and its live
// apply lands between the shift's index build and the swap: replaying it at
// Fern's old cell would unmark Reed Hall, which the shift put there.
func TestShiftRoomsDoesNotReplayARacingMarkOntoTheRoomThatMovedIn(t *testing.T) {
	s, _ := storedMapSession(t, shiftRooms())
	editable, err := s.store.ForkMapSet(activeSetID(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(s.sessionID, editable); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	for _, y := range []int{1, 2} {
		if _, err := s.store.UpsertRoomAnnotation(editable, "Z", 0, y, 0, storage.AnnotationFields{DT: &yes}); err != nil {
			t.Fatal(err)
		}
	}
	s.LoadActiveMapSet()
	s.AnchorMapPosition(mapper.Coord{Zone: "Z"})
	if _, err := s.store.UpsertRoomAnnotation(editable, "Z", 0, 2, 0, storage.AnnotationFields{DT: &no}); err != nil {
		t.Fatal(err)
	}
	s.testAfterIndexBuild = func() {
		s.testAfterIndexBuild = nil
		s.ApplyAnnotationDT("Z", 0, 2, 0, false)
	}
	out, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, Dir: "E", Distance: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		y    int
		hint string
	}{{2, "Reed Hall"}, {3, "Fern Loft"}} {
		a, _, _ := s.store.GetRoomAnnotation(out.Write.SetID, "Z", 0, c.y, 0)
		s.mapMu.Lock()
		live := s.mapTracker.Index().DeathTrapAt(mapper.Coord{Zone: "Z", X: 0, Y: c.y})
		r := s.mapTracker.Index().Room(mapper.Coord{Zone: "Z", X: 0, Y: c.y})
		s.mapMu.Unlock()
		if r == nil || r.Hint != c.hint || a.DT != live {
			t.Fatalf("(0,%d) holds %+v: stored dt=%v, live=%v", c.y, r, a.DT, live)
		}
	}
}

// A position on an empty cell does not move with the rooms; when the shift
// puts a corridor cell or a moved room there, the rebuilt index would keep it
// (the cell now holds a room) and silently name that room: it is lost (red).
func TestShiftRoomsLosesAPositionOnAnEmptyCellItFills(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   mapper.Coord
	}{{"a corridor cell", mapper.Coord{Zone: "Z", X: 0, Y: 3}}, {"the moved room", mapper.Coord{Zone: "Z", X: 0, Y: 4}}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := storedMapSession(t, shiftRooms())
			if ok, exact := s.AnchorMapPosition(tc.at); !ok || exact {
				t.Fatalf("anchor on the empty cell ok=%v exact=%v", ok, exact)
			}
			shiftEast(t, s, []storage.ZoneCoord{{X: 0, Y: 2}}, 2)
			pos, _ := trackerState(s)
			if pos.Valid || pos.Confidence != mapper.Red {
				t.Fatalf("position after the shift = %+v, want lost", pos)
			}
		})
	}
}

// guardOfEveryStep is the death-trap step guard of every room of the active
// set in each of the ten directions, keyed by the room's name: what the copy
// rule must keep across a shift, read from the guard itself.
func guardOfEveryStep(t *testing.T, s *Session) map[string]trapRisk {
	t.Helper()
	rooms, err := s.store.ListRooms(activeSetID(t, s))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]trapRisk{}
	for _, r := range rooms {
		if r.Pipe {
			continue
		}
		if ok, _ := s.AnchorMapPosition(mapper.Coord{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L}); !ok {
			t.Fatalf("anchor %s", r.Hint)
		}
		for _, dir := range []string{"N", "S", "E", "W", "U", "D", "NE", "NW", "SE", "SW"} {
			s.mapMu.Lock()
			risk, _, _ := s.stepRiskLocked(dir)
			s.mapMu.Unlock()
			out[r.Hint+" "+dir] = risk
		}
	}
	return out
}

// Across a shift no room's step guard changes: a corridor ending in a marked
// empty cell (the guard walks a step through the run), a mark between a moved
// and a staying room, and a diagonal one.
func TestShiftRoomsKeepsEveryStepGuard(t *testing.T) {
	pipe := func(y int) storage.Room {
		return storage.Room{Zone: "Z", X: 0, Y: y, Pipe: true, Ch: 12, Exits: "EW", EDirs: "[]", Doors: "[]"}
	}
	for _, tc := range []struct {
		name  string
		rooms []storage.Room
		marks [][2]int
		set   []storage.ZoneCoord
		dir   string
		// refused: no copy can keep the guard, so the shift is refused
		// (ErrShiftDTGuard naming these trap cells) and nothing changes.
		refused []storage.ZoneCoord
	}{
		{"a pipe run ending in the mark", []storage.Room{pipe(1), pipe(2), editRoom(0, 3, 2, "Hall", "W"), editRoom(1, 0, 3, "Tower", "S")},
			[][2]int{{0, 0}}, []storage.ZoneCoord{{Y: 1}, {Y: 2}, {Y: 3}}, "E", nil},
		{"a mark between both sides", []storage.Room{editRoom(0, 0, 1, "Gate", "E"), editRoom(0, 1, 2, "Hall", "W", "S"), editRoom(1, 0, 3, "Tower", "N")},
			[][2]int{{1, 1}}, []storage.ZoneCoord{{Y: 1}}, "E", nil},
		{"a diagonal mark", []storage.Room{editRoom(0, 0, 1, "Gate", "E"), editRoom(0, 1, 2, "Hall", "W"), editRoom(2, 0, 3, "Shed", "N")},
			[][2]int{{1, 1}}, []storage.ZoneCoord{{Y: 1}}, "E", nil},
		// (a) Hall has no exit south, but the guard judges that step too: it
		// faced the mark, and after the shift it would face the Shed, a room
		// that stays — no copy can go there.
		{"a step without an exit whose copy cell holds a room", []storage.Room{editRoom(0, 0, 1, "Gate", "E"), editRoom(0, 1, 2, "Hall", "W"),
			editRoom(1, 0, 3, "Tower", "N"), editRoom(1, 3, 4, "Shed")},
			[][2]int{{1, 1}}, []storage.ZoneCoord{{Y: 1}}, "E", []storage.ZoneCoord{{X: 1, Y: 1}}},
		// (b) Hall stays; its step west crosses a north–south pipe from the
		// side and the guard walks on into the mark. The pipe moves away.
		{"a staying room's step through the side of a moving pipe", []storage.Room{
			{Zone: "Z", X: 0, Y: 2, Pipe: true, Ch: 3, Exits: "NS", EDirs: "[]", Doors: "[]"}, editRoom(0, 3, 2, "Hall")},
			[][2]int{{0, 1}}, []storage.ZoneCoord{{Y: 2}}, "W", []storage.ZoneCoord{{X: 0, Y: 1}}},
		// (b) the same across a lone pipe on a diagonal.
		{"a staying room's diagonal step through a moving pipe", []storage.Room{
			{Zone: "Z", X: 1, Y: 1, Pipe: true, Ch: 3, Exits: "NS", EDirs: "[]", Doors: "[]"}, editRoom(2, 2, 2, "Hall")},
			[][2]int{{0, 0}}, []storage.ZoneCoord{{X: 1, Y: 1}}, "N", []storage.ZoneCoord{{X: 0, Y: 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := storedMapSession(t, tc.rooms)
			set := activeSetID(t, s)
			yes := true
			for _, m := range tc.marks {
				if _, err := s.store.UpsertRoomAnnotation(set, "Z", m[0], m[1], 0, storage.AnnotationFields{DT: &yes}); err != nil {
					t.Fatal(err)
				}
			}
			s.LoadActiveMapSet()
			want := guardOfEveryStep(t, s)
			in := storage.ShiftRoomsInput{Zone: "Z", Rooms: tc.set, Dir: tc.dir, Distance: 2}
			if tc.refused != nil {
				var ref *storage.ShiftRefusal
				if _, _, err := s.PreviewShiftRooms(in); !errors.Is(err, storage.ErrShiftDTGuard) || !errors.As(err, &ref) || !reflect.DeepEqual(ref.Cells, tc.refused) {
					t.Fatalf("preview: %v, want the guard refusal at %v", err, tc.refused)
				}
				if _, err := s.ShiftRooms(in); !errors.Is(err, storage.ErrShiftDTGuard) {
					t.Fatalf("write: %v, want the guard refusal", err)
				}
			} else if out, err := s.ShiftRooms(in); err != nil || !out.Write.Applied {
				t.Fatalf("ShiftRooms = %+v, %v", out, err)
			}
			if got := guardOfEveryStep(t, s); !reflect.DeepEqual(got, want) {
				for k, v := range want {
					if got[k] != v {
						t.Errorf("%s: guard %v before, %v after", k, v, got[k])
					}
				}
			}
		})
	}
}

// The unmark of Fern Loft commits before the shift; its live apply comes after
// the swap (the annotate handler was descheduled in between). It must not take
// the mark off Reed Hall, which the shift put on that cell.
func TestShiftRoomsLateDeathTrapApplyReadsStorage(t *testing.T) {
	s, _ := storedMapSession(t, shiftRooms())
	editable, err := s.store.ForkMapSet(activeSetID(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(s.sessionID, editable); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	for _, y := range []int{1, 2} {
		if _, err := s.store.UpsertRoomAnnotation(editable, "Z", 0, y, 0, storage.AnnotationFields{DT: &yes}); err != nil {
			t.Fatal(err)
		}
	}
	s.LoadActiveMapSet()
	s.AnchorMapPosition(mapper.Coord{Zone: "Z"})
	if _, err := s.store.UpsertRoomAnnotation(editable, "Z", 0, 2, 0, storage.AnnotationFields{DT: &no}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: []storage.ZoneCoord{{X: 0, Y: 1}, {X: 0, Y: 2}}, Dir: "E", Distance: 1}); err != nil {
		t.Fatal(err)
	}
	s.ApplyAnnotationDT("Z", 0, 2, 0, false) // the late live apply
	s.mapMu.Lock()
	reed := s.mapTracker.Index().DeathTrapAt(mapper.Coord{Zone: "Z", X: 0, Y: 2})
	fern := s.mapTracker.Index().DeathTrapAt(mapper.Coord{Zone: "Z", X: 0, Y: 3})
	s.mapMu.Unlock()
	if !reed || fern {
		t.Fatalf("live marks: Reed Hall (0,2) %v, Fern Loft (0,3) %v; storage holds true, false", reed, fern)
	}
}

// A hazard written on Fern Loft before the shift whose live apply comes after
// the swap must not land on Reed Hall, which the shift put on that cell.
func TestShiftRoomsLateKnowledgeApplyReadsStorage(t *testing.T) {
	s, _ := storedMapSession(t, shiftRooms())
	editable, err := s.store.ForkMapSet(activeSetID(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(s.sessionID, editable); err != nil {
		t.Fatal(err)
	}
	s.LoadActiveMapSet()
	s.AnchorMapPosition(mapper.Coord{Zone: "Z"})
	hazard := "Falling slates."
	if _, err := s.store.UpsertRoomAnnotation(editable, "Z", 0, 2, 0, storage.AnnotationFields{Hazard: &hazard}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ShiftRooms(storage.ShiftRoomsInput{Zone: "Z", Rooms: []storage.ZoneCoord{{X: 0, Y: 2}}, Dir: "E", Distance: 1}); err != nil {
		t.Fatal(err)
	}
	s.ApplyKnowledge("Z", 0, 2, 0, mapper.CellKnowledge{Hazard: hazard}) // the late live apply
	s.mapMu.Lock()
	idx := s.mapTracker.Index()
	moved, _ := idx.KnowledgeAt(mapper.Coord{Zone: "Z", X: 0, Y: 3})
	stayed, _ := idx.KnowledgeAt(mapper.Coord{Zone: "Z", X: 0, Y: 2})
	s.mapMu.Unlock()
	if moved.Hazard != hazard || stayed.Hazard != "" {
		t.Fatalf("live hazard: moved room (0,3) %q, cell it left (0,2) %q", moved.Hazard, stayed.Hazard)
	}
}
