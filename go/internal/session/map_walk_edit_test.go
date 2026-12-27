package session

import (
	"encoding/json"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// A map edit (a room renamed or given an exit, a cell deleted, a death trap
// marked) while a walk is under way. The edit rebuilds the tracker's index; a
// walk whose way it leaves intact must go on, and the position must stand
// wherever its cell still exists.

func editRoom(x, y, tag int, hint string, dirs ...string) storage.Room {
	edirs, _ := json.Marshal(dirs)
	return storage.Room{Zone: "Z", X: x, Y: y, Tag: intPtr(tag), Hint: hint, Desc: hint + " без описания.",
		Exits: strings.Join(dirs, " "), EDirs: string(edirs), Doors: "[]"}
}

// editWalkHarness stores rooms as the session's active (editable) map set,
// anchors at (0,0) and starts a walk to target. seams are legacy seam entries
// leaving rooms[0].
func editWalkHarness(t *testing.T, rooms []storage.Room, target mapper.Coord, seams ...string) (*Session, *recordingConn) {
	t.Helper()
	s, _, _, _, _ := profileHarness(t)
	conn := &recordingConn{}
	s.conn = conn
	s.vm = vm.New(s.store, s.sessionID)
	in := storage.MapSetInput{Name: "active", Rooms: rooms}
	if len(seams) > 0 {
		in.LegacySeams = []storage.LegacySeamDraft{{From: storage.EdgeCell{Zone: rooms[0].Zone, X: rooms[0].X, Y: rooms[0].Y, L: rooms[0].L}, Entries: seams}}
	}
	id, err := s.store.CreateMapSet(in)
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	if err := s.store.SetActiveMapSetID(s.sessionID, id); err != nil {
		t.Fatalf("SetActiveMapSetID: %v", err)
	}
	s.LoadActiveMapSet()
	if ok, exact := s.AnchorMapPosition(mapper.Coord{Zone: rooms[0].Zone, X: rooms[0].X, Y: rooms[0].Y, L: rooms[0].L}); !ok || !exact {
		t.Fatalf("AnchorMapPosition = (%v, %v)", ok, exact)
	}
	if st := s.StartMapWalk(target); !st.Active {
		t.Fatalf("walk did not start: %+v", st)
	}
	return s, conn
}

// lineRooms: (0,0) -> (1,0) -> (2,0), walked south.
func lineRooms() []storage.Room {
	return []storage.Room{
		editRoom(0, 0, 1, "Шуршащий двор", "S"),
		editRoom(1, 0, 2, "Хрупкий мост", "N", "S"),
		editRoom(2, 0, 3, "Пыльный тупик", "N"),
	}
}

func trackerState(s *Session) (mapper.Position, int) {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	return s.mapTracker.Position(), s.mapTracker.PendingCount()
}

func mustWrite(t *testing.T, s *Session, op storage.TopologyOp) {
	t.Helper()
	res, err := s.WriteTopology(op)
	if err != nil || !res.Applied {
		t.Fatalf("WriteTopology(%s) = %+v, %v", op.Kind, res, err)
	}
}

// The reported case: an agent renames rooms and adds an exit through
// mud_room_upsert while the walk's first hop is on the wire. The position, the
// hop and the walk all stand; the renamed target confirms by its new name.
func TestMapWalkGoesOnThroughAnEditThatLeavesItsWayIntact(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	if got := conn.String(); got != "s\n" {
		t.Fatalf("start writes = %q", got)
	}

	renamed, exits := "Пыльный закуток", "S U"
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoUpsertRoom, Zone: "Z", X: 2, Fields: storage.RoomFields{Hint: &renamed}})
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoUpsertRoom, Zone: "Z", Fields: storage.RoomFields{Exits: &exits}})

	pos, pending := trackerState(s)
	if !pos.Valid || pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z"}) || pending != 1 {
		t.Fatalf("after the edits tracker = %+v pending=%d, want green at the start with the hop queued", pos, pending)
	}
	if st, active := s.MapWalkSnapshot(); !active || st.State != "running" {
		t.Fatalf("after the edits walk = %+v active=%v, want it running", st, active)
	}

	feedBriefRoom(s, "Хрупкий мост", "N S")
	if got := conn.String(); got != "s\ns\n" {
		t.Fatalf("writes after the first landing = %q, want the next hop", got)
	}
	feedBriefRoom(s, renamed, "N")
	if st, active := s.MapWalkSnapshot(); active {
		t.Fatalf("walk did not complete on the renamed target: %+v", st)
	}
	pos, _ = trackerState(s)
	if pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 2}) {
		t.Fatalf("final position = %+v", pos)
	}
}

// A reload with nothing changed is the plainest intact edit.
func TestMapWalkTopologyReloadKeepsAnIntactRoute(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	s.reloadPreservingPosition()
	if st, active := s.MapWalkSnapshot(); !active || st.State != "running" || st.Total != 2 {
		t.Fatalf("walk after a reload = %+v active=%v", st, active)
	}
	confirmWalkAt(s, mapper.Coord{Zone: "Z", X: 1})
	if got := conn.String(); got != "s\ns\n" {
		t.Fatalf("writes after the reload = %q, want the tail", got)
	}
}

// The untravelled tail is replanned on the edited map: a death trap marked on
// the cell it was to go through sends it round the other way.
func TestMapWalkReplansItsTailAroundAnEdit(t *testing.T) {
	// (0,0) -s-> (1,0); from there (2,0) then (2,1), or (1,1) then (2,1).
	rooms := []storage.Room{
		editRoom(0, 0, 1, "Шуршащий двор", "S"),
		editRoom(1, 0, 2, "Хрупкий мост", "N", "S", "E"),
		editRoom(2, 0, 3, "Пыльный тупик", "N", "E"),
		editRoom(1, 1, 4, "Скрипучий настил", "W", "S"),
		editRoom(2, 1, 5, "Тихий причал", "N", "W"),
	}
	s, conn := editWalkHarness(t, rooms, mapper.Coord{Zone: "Z", X: 2, Y: 1})
	s.mapWalkMu.Lock()
	via := s.mapWalk.steps[1].To
	s.mapWalkMu.Unlock()
	other := mapper.Coord{Zone: "Z", X: 2}
	if via == other {
		other = mapper.Coord{Zone: "Z", X: 1, Y: 1}
	}

	if !s.ApplyDTMark("Z", via.X, via.Y, via.L, true, nil) {
		t.Fatal("ApplyDTMark returned false")
	}
	pos, pending := trackerState(s)
	if pos.Confidence != mapper.Green || pending != 1 {
		t.Fatalf("death-trap mark moved the tracker: %+v pending=%d", pos, pending)
	}
	s.mapWalkMu.Lock()
	tail := s.mapWalk.steps[1].To
	s.mapWalkMu.Unlock()
	if tail != other {
		t.Fatalf("tail goes through %v, want round the trap through %v", tail, other)
	}
	confirmWalkAt(s, mapper.Coord{Zone: "Z", X: 1})
	if got := conn.String(); got == "s\n" || strings.Count(got, "\n") != 2 {
		t.Fatalf("writes after the landing = %q, want one more hop", got)
	}
}

// An edit that leaves no way to the target stops the walk once the hop on the
// wire has landed; the position is not touched.
func TestMapWalkStopsAfterItsHopWhenAnEditCutsTheWay(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoDeleteRoom, Zone: "Z", X: 2})

	if st, active := s.MapWalkSnapshot(); !active || st.State != "stopping" {
		t.Fatalf("walk after its target was deleted = %+v active=%v, want stopping", st, active)
	}
	pos, pending := trackerState(s)
	if pos.Confidence != mapper.Green || pending != 1 {
		t.Fatalf("tracker after the cut = %+v pending=%d, want the hop still queued", pos, pending)
	}
	feedBriefRoom(s, "Хрупкий мост", "N S")
	if _, active := s.MapWalkSnapshot(); active {
		t.Fatal("walk outlived its landed hop")
	}
	if got := conn.String(); got != "s\n" {
		t.Fatalf("a cut walk sent a tail: %q", got)
	}
	pos, _ = trackerState(s)
	if pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z", X: 1}) {
		t.Fatalf("position after the landing = %+v", pos)
	}
}

// Deleting the cell the hop is landing on leaves nothing to reconcile it with:
// the walk and the FIFO go, as before.
func TestMapWalkEditDeletingTheHopLandingDropsTheWalkAndFIFO(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoDeleteRoom, Zone: "Z", X: 1})

	if _, active := s.MapWalkSnapshot(); active {
		t.Fatal("walk survived the deletion of its hop's landing")
	}
	pos, pending := trackerState(s)
	if pos.Valid || pos.Confidence != mapper.Red || pending != 0 {
		t.Fatalf("tracker = %+v pending=%d, want red with the FIFO dropped", pos, pending)
	}
	confirmWalkAt(s, mapper.Coord{Zone: "Z", X: 1})
	if got := conn.String(); got != "s\n" {
		t.Fatalf("a dropped walk sent a tail: %q", got)
	}
}

// A death trap marked on the very cell the hop is landing on: the hop is on
// the wire, so the walk stops when it lands, and never goes on from a trap.
func TestMapWalkDTMarkOnTheHopLandingStopsAfterTheHop(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	if !s.ApplyAnnotationDT("Z", 1, 0, 0, true) {
		t.Fatal("ApplyAnnotationDT returned false")
	}
	if st, active := s.MapWalkSnapshot(); !active || st.State != "stopping" {
		t.Fatalf("walk after the mark = %+v active=%v, want stopping", st, active)
	}
	pos, pending := trackerState(s)
	if !pos.Valid || pos.Confidence != mapper.Green || pending != 1 {
		t.Fatalf("tracker after the mark = %+v pending=%d", pos, pending)
	}
	confirmWalkAt(s, mapper.Coord{Zone: "Z", X: 1})
	if _, active := s.MapWalkSnapshot(); active {
		t.Fatal("walk outlived its hop onto a death trap")
	}
	if got := conn.String(); got != "s\n" {
		t.Fatalf("walk went on from a death trap: %q", got)
	}
}

// A paused walk has nothing in flight; an edit leaves it paused and the
// position standing, and Resume replans on the edited map.
func TestMapWalkPausedWalkAndPositionSurviveAnEdit(t *testing.T) {
	s, _ := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	s.ObserveMapWalkRefusal()
	s.mapMu.Lock()
	s.mapTracker.CancelHead()
	s.mapMu.Unlock()
	if st, _ := s.MapWalkSnapshot(); st.State != "paused" {
		t.Fatalf("walk after a refusal = %+v, want paused", st)
	}
	s.reloadPreservingPosition()
	if st, active := s.MapWalkSnapshot(); !active || st.State != "paused" || !st.CanResume {
		t.Fatalf("paused walk after an edit = %+v active=%v, want still paused and resumable", st, active)
	}
	pos, _ := trackerState(s)
	if pos.Confidence != mapper.Green || pos.Coord != (mapper.Coord{Zone: "Z"}) {
		t.Fatalf("position after an edit = %+v", pos)
	}
}

// Choosing the active set again rebuilds it; its coordinates still mean what
// they did, so the position and the walk stand.
func TestMapWalkReselectingTheActiveSetKeepsPositionAndWalk(t *testing.T) {
	s, conn := editWalkHarness(t, lineRooms(), mapper.Coord{Zone: "Z", X: 2})
	id, _, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetActiveMapSet(id); err != nil {
		t.Fatal(err)
	}
	pos, pending := trackerState(s)
	if pos.Confidence != mapper.Green || pending != 1 {
		t.Fatalf("tracker after choosing the same set = %+v pending=%d", pos, pending)
	}
	confirmWalkAt(s, mapper.Coord{Zone: "Z", X: 1})
	if got := conn.String(); got != "s\ns\n" {
		t.Fatalf("writes = %q, want the walk to go on", got)
	}
}

// A seam hop's exact landing survives the rebuild with it.
func TestMapWalkSeamHopSurvivesAnEdit(t *testing.T) {
	rooms := []storage.Room{
		{Zone: "Кромь", Tag: intPtr(1), Hint: "Кромка Шурши", Desc: "Мокрый песок у самой воды.", Exits: "N S", EDirs: `["N","S"]`, Doors: "[]"},
		{Zone: "Кромь", X: 1, Tag: intPtr(2), Hint: "Над ямой Хрупы", Desc: "Мелкая вода над песчаной ямой.", Exits: "N E S", EDirs: `["N","E","S"]`, Doors: "[]"},
		{Zone: "Хруп", X: 5, Y: 5, Tag: intPtr(3), Hint: "Над ямой Хрупы", Desc: "Тёмная вода над глубокой ямой.", Exits: "N E S", EDirs: `["N","E","S"]`, Doors: "[]"},
		{Zone: "Хруп", X: 6, Y: 5, Tag: intPtr(4), Hint: "Плёс Хрупы", Desc: "Тихая заводь среди камней.", Exits: "N", EDirs: `["N"]`, Doors: "[]"},
	}
	s, conn := editWalkHarness(t, rooms, mapper.Coord{Zone: "Хруп", X: 6, Y: 5}, "Хруп|лезть на скалу|3")
	if got := conn.String(); got != "лезть на скалу\n" {
		t.Fatalf("start writes = %q", got)
	}
	note := "заметка"
	mustWrite(t, s, storage.TopologyOp{Kind: storage.TopoUpsertRoom, Zone: "Хруп", X: 6, Y: 5, Fields: storage.RoomFields{Note: &note}})
	feedBriefRoom(s, "Над ямой Хрупы", "N E S")
	if got := conn.String(); got != "лезть на скалу\ns\n" {
		t.Fatalf("writes after the seam landing = %q, want the next hop", got)
	}
}
