package storage

import "testing"

// directionalFaceOf returns the one grid/corridor row on a directed face, or nil.
func directionalFaceOf(t *testing.T, store *Store, id int64, zone string, x, y, l int, dir string) *MapEdge {
	t.Helper()
	var rows []MapEdge
	if err := store.DB().Where("map_set_id=? AND kind IN ? AND from_zone=? AND from_x=? AND from_y=? AND from_l=? AND dir=?",
		id, []string{EdgeKindGrid, EdgeKindCorridor}, zone, x, y, l, dir).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) > 1 {
		t.Fatalf("face %s %d,%d,%d %s holds %d rows", zone, x, y, l, dir, len(rows))
	}
	if len(rows) == 0 {
		return nil
	}
	return &rows[0]
}

// autorecordedCorridorSet returns an editable set where autorecord has replaced
// the derived S face of Z 0,0,0 (and the N face back) with exact corridors.
// startDoors and targetExits let a test put doors on either side.
func autorecordedCorridorSet(t *testing.T, startDoors, targetExits string) (*Store, int64) {
	t.Helper()
	store := newMapperTestStore(t)
	frozen, err := store.CreateMapSet(MapSetInput{Rooms: []Room{{Zone: "Z", X: 0, Y: 0, L: 0, Hint: "Start", Desc: "start", EDirs: `["S"]`, Doors: startDoors}}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.ForkMapSet(frozen)
	if err != nil {
		t.Fatal(err)
	}
	in := autorecordInputForTest()
	in.Fields.Exits = &targetExits
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoAutorecordRoom, Autorecord: &in}); err != nil || !found {
		t.Fatalf("autorecord found=%v err=%v", found, err)
	}
	for _, f := range []struct {
		x   int
		dir string
	}{{0, "S"}, {1, "N"}} {
		if e := directionalFaceOf(t, store, id, "Z", f.x, 0, 0, f.dir); e == nil || e.Kind != EdgeKindCorridor || e.Source != EdgeSourceAutorecord {
			t.Fatalf("face %d %s after autorecord = %+v, want an autorecord corridor", f.x, f.dir, e)
		}
	}
	return store, id
}

func assertAutorecordCorridor(t *testing.T, e *MapEdge, wantPassable bool, toX int, command string) {
	t.Helper()
	if e == nil {
		t.Fatal("corridor face vanished")
	}
	to, ok := e.To()
	if e.Kind != EdgeKindCorridor || e.Source != EdgeSourceAutorecord || e.Passable != wantPassable ||
		!ok || to != (EdgeCell{"Z", toX, 0, 0}) || e.Command != command {
		t.Fatalf("corridor face = kind=%s source=%s passable=%v to=%+v cmd=%q, want autorecord corridor passable=%v to x=%d cmd=%q",
			e.Kind, e.Source, e.Passable, to, e.Command, wantPassable, toX, command)
	}
}

// Autorecord replaces a derived grid face with an exact corridor. The derived
// face carried the door from rooms.doors, and the router reads the door from the
// edge, so the corridor has to keep it or routes walk into closed doors.
func TestAutorecordCorridorKeepsRoomDoors(t *testing.T) {
	store, id := autorecordedCorridorSet(t, `["S"]`, "(N)")
	if r := roomAt(t, store, id, "Z", 1, 0, 0); r == nil || !roomRecordsDoor(*r, "N") {
		t.Fatalf("target room doors = %+v, want N", r)
	}
	if e := directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S"); !e.Door {
		t.Errorf("source corridor lost the door from rooms.doors: %+v", e.EdgeAttrs)
	}
	if e := directionalFaceOf(t, store, id, "Z", 1, 0, 0, "N"); !e.Door {
		t.Errorf("reverse corridor lost the door from the target's rooms.doors: %+v", e.EdgeAttrs)
	}

	plain, plainID := autorecordedCorridorSet(t, `[]`, "N")
	if e := directionalFaceOf(t, plain, plainID, "Z", 0, 0, 0, "S"); e.Door {
		t.Errorf("source corridor invented a door: %+v", e.EdgeAttrs)
	}
	if e := directionalFaceOf(t, plain, plainID, "Z", 1, 0, 0, "N"); e.Door {
		t.Errorf("reverse corridor invented a door: %+v", e.EdgeAttrs)
	}
}

// Reconciliation replaces the face with a corridor to the room the player
// actually reached; the door recorded on the source side stays on that face.
func TestReconciliationCorridorKeepsSourceRoomDoor(t *testing.T) {
	store := newMapperTestStore(t)
	frozen, err := store.CreateMapSet(MapSetInput{Rooms: []Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Hint: "Start", Desc: "start", EDirs: `["S"]`, Doors: `["S"]`},
		{Zone: "Z", X: 1, Y: 0, L: 0, Hint: "Assumed", Desc: "assumed", EDirs: `["N"]`, Doors: `[]`},
		{Zone: "Z", X: 5, Y: 0, L: 0, Hint: "Actual", Desc: "actual", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.ForkMapSet(frozen)
	if err != nil {
		t.Fatal(err)
	}
	if e := directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S"); e == nil || !e.Door {
		t.Fatalf("derived face before reconciliation = %+v, want a door", e)
	}
	set, err := store.GetMapSet(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyReconciliation(id, ReconciliationInput{
		Source: EdgeCell{"Z", 0, 0, 0}, Dir: "S", Target: EdgeCell{"Z", 5, 0, 0}, Command: "s",
		ExpectedRevision: set.TopologyRevision,
	}); err != nil {
		t.Fatal(err)
	}
	e := directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S")
	if e == nil || e.Kind != EdgeKindCorridor {
		t.Fatalf("face after reconciliation = %+v, want a corridor", e)
	}
	if !e.Door {
		t.Errorf("reconciled corridor lost the door from rooms.doors: %+v", e.EdgeAttrs)
	}
}

// Open/blocked/auto marks must work on a face autorecord turned into a corridor
// (the unique face index covers corridors, so a blind grid insert failed), keep
// the corridor's exact endpoint, command and provenance, and undo exactly.
func TestManualMarksAddressCorridorFace(t *testing.T) {
	for _, oneWay := range []bool{true, false} {
		store, id := autorecordedCorridorSet(t, `[]`, "N")
		apply := func(kind TopologyOpKind) TopologyBefore {
			t.Helper()
			before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: kind, Zone: "Z", X: 0, Y: 0, L: 0, Dir: "S", OneWay: oneWay})
			if err != nil || !found {
				t.Fatalf("%s oneWay=%v: found=%v err=%v", kind, oneWay, found, err)
			}
			return before
		}
		check := func(stage string, forward, reverse bool) {
			t.Helper()
			t.Logf("oneWay=%v %s", oneWay, stage)
			assertAutorecordCorridor(t, directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S"), forward, 1, "s")
			assertAutorecordCorridor(t, directionalFaceOf(t, store, id, "Z", 1, 0, 0, "N"), reverse, 0, "n")
		}

		blockBefore := apply(TopoBlockManualEdge)
		check("blocked", false, oneWay)
		apply(TopoAddManualEdge)
		check("reopened", true, true)
		apply(TopoBlockManualEdge)
		apply(TopoRemoveManualEdge)
		check("auto", true, true)

		apply(TopoBlockManualEdge)
		if _, err := store.RestoreTopologyBefore(id, blockBefore); err != nil {
			t.Fatalf("undo block: %v", err)
		}
		check("block undone", true, true)
	}
}

// Edge attributes (door, phrase, ...) must be settable on a corridor face
// without turning it back into a grid row, and undo restores them literally.
func TestSetEdgeAttrsAddressesCorridorFace(t *testing.T) {
	store, id := autorecordedCorridorSet(t, `[]`, "N")
	door := true
	before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoSetEdgeAttrs, Zone: "Z", X: 0, Y: 0, L: 0, Dir: "S",
		Attrs: EdgeAttrPatch{Door: &door, OpenCmd: strPtr("open gate")}})
	if err != nil || !found {
		t.Fatalf("set attrs on corridor: found=%v err=%v", found, err)
	}
	e := directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S")
	assertAutorecordCorridor(t, e, true, 1, "s")
	if !e.Door || e.OpenCmd != "open gate" {
		t.Fatalf("corridor attrs = %+v, want door with open command", e.EdgeAttrs)
	}
	if _, err := store.RestoreTopologyBefore(id, before); err != nil {
		t.Fatalf("undo: %v", err)
	}
	e = directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S")
	assertAutorecordCorridor(t, e, true, 1, "s")
	if e.Door || e.OpenCmd != "" {
		t.Fatalf("undo left corridor attrs %+v", e.EdgeAttrs)
	}
}
