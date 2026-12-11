package storage

import (
	"reflect"
	"testing"
)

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
	assertCorridor(t, e, EdgeSourceAutorecord, wantPassable, toX, command)
}

func assertCorridor(t *testing.T, e *MapEdge, source string, wantPassable bool, toX int, command string) {
	t.Helper()
	if e == nil {
		t.Fatal("corridor face vanished")
	}
	to, ok := e.To()
	if e.Kind != EdgeKindCorridor || e.Source != source || e.Passable != wantPassable ||
		!ok || to != (EdgeCell{"Z", toX, 0, 0}) || e.Command != command {
		t.Fatalf("corridor face = kind=%s source=%s passable=%v to=%+v cmd=%q, want %s corridor passable=%v to x=%d cmd=%q",
			e.Kind, e.Source, e.Passable, to, e.Command, source, wantPassable, toX, command)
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
// (the unique face index covers corridors, so a blind grid insert failed). A mark
// makes the corridor the player's own (source=manual) while keeping its exact
// endpoint and command; auto on a manual corridor re-opens it. Undo is exact.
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
		// The reverse side is touched only by a paired mark.
		reverseSource := EdgeSourceManual
		if oneWay {
			reverseSource = EdgeSourceAutorecord
		}
		check := func(stage, forwardSource string, forward bool, reverseSource string, reverse bool) {
			t.Helper()
			t.Logf("oneWay=%v %s", oneWay, stage)
			assertCorridor(t, directionalFaceOf(t, store, id, "Z", 0, 0, 0, "S"), forwardSource, forward, 1, "s")
			assertCorridor(t, directionalFaceOf(t, store, id, "Z", 1, 0, 0, "N"), reverseSource, reverse, 0, "n")
		}

		blockBefore := apply(TopoBlockManualEdge)
		check("blocked", EdgeSourceManual, false, reverseSource, oneWay)
		apply(TopoAddManualEdge)
		check("reopened", EdgeSourceManual, true, reverseSource, true)
		apply(TopoBlockManualEdge)
		apply(TopoRemoveManualEdge)
		check("auto", EdgeSourceManual, true, reverseSource, true)

		apply(TopoBlockManualEdge)
		if _, err := store.RestoreTopologyBefore(id, blockBefore); err != nil {
			t.Fatalf("undo block: %v", err)
		}
		check("block undone", EdgeSourceAutorecord, true, EdgeSourceAutorecord, true)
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

// reconciledCorridorSet returns an editable copy of reconciliationFixture after
// the player walked N from 1,1 and arrived at 0,0: 1,1 N is a reconciled
// corridor to 0,0, and the disproven reverse 0,1 S is a grid tombstone.
func reconciledCorridorSet(t *testing.T) (*Store, int64) {
	t.Helper()
	store, frozen := reconciliationFixture(t)
	id, err := store.ForkMapSet(frozen)
	if err != nil {
		t.Fatal(err)
	}
	set, err := store.GetMapSet(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyReconciliation(id, ReconciliationInput{
		Source: EdgeCell{"Z", 1, 1, 0}, Dir: "N", Target: EdgeCell{"Z", 0, 0, 0}, Command: "climb rope",
		ExpectedRevision: set.TopologyRevision,
	}); err != nil {
		t.Fatal(err)
	}
	if e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N"); e == nil || e.Kind != EdgeKindCorridor || e.Source != EdgeSourceReconciled || !e.Passable {
		t.Fatalf("1,1 N after reconciliation = %+v, want a passable reconciled corridor", e)
	}
	if e := directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S"); e == nil || e.Kind != EdgeKindGrid || !isEdgeTombstone(*e) {
		t.Fatalf("0,1 S after reconciliation = %+v, want a grid tombstone", e)
	}
	return store, id
}

// makeCorridorTombstone rewrites the reconciled corridor on 1,1 N into the
// tombstone shape (reconciled, impassable, no command): what the earlier
// keep-source block left behind on a reconciled corridor.
func makeCorridorTombstone(t *testing.T, store *Store, id int64) MapEdge {
	t.Helper()
	if err := store.DB().Model(&MapEdge{}).Where("map_set_id=? AND kind=? AND from_zone='Z' AND from_x=1 AND from_y=1 AND from_l=0 AND dir='N'", id, EdgeKindCorridor).
		Updates(map[string]any{"passable": false, "command": ""}).Error; err != nil {
		t.Fatal(err)
	}
	e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N")
	if e == nil || e.Kind != EdgeKindCorridor || !isEdgeTombstone(*e) {
		t.Fatalf("corridor tombstone = %+v", e)
	}
	return *e
}

// sameFace compares two face rows ignoring the row id.
func sameFace(a, b MapEdge) bool {
	a.ID, b.ID = 0, 0
	return reflect.DeepEqual(a, b)
}

// Hand-blocking a reconciled corridor is the player's own wall: it must become a
// manual row (shown as blocked), not a reconciled impassable row, which is the
// hidden tombstone shape.
func TestHandBlockReconciledCorridorIsManualWall(t *testing.T) {
	store, id := reconciledCorridorSet(t)
	before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoBlockManualEdge, Zone: "Z", X: 1, Y: 1, L: 0, Dir: "N"})
	if err != nil || !found {
		t.Fatalf("block: found=%v err=%v", found, err)
	}
	e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N")
	if e == nil {
		t.Fatal("blocked corridor vanished")
	}
	to, ok := e.To()
	if e.Kind != EdgeKindCorridor || e.Source != EdgeSourceManual || e.Passable || !ok || to != (EdgeCell{"Z", 0, 0, 0}) || e.Command != "climb rope" {
		t.Fatalf("blocked corridor = %+v, want a manual impassable corridor to 0,0 keeping its command", e)
	}
	rooms, err := store.ListSlimRooms(id, "Z")
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, r := range rooms {
		if r.X != 1 || r.Y != 1 || r.L != 0 {
			continue
		}
		for _, c := range r.CO {
			if c.Dir == "N" {
				shown = c.Source == EdgeSourceManual && !c.Passable
			}
		}
	}
	if !shown {
		t.Fatal("slim payload does not carry the blocked corridor as a manual impassable row")
	}
	if g := directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S"); g == nil || !isEdgeTombstone(*g) {
		t.Fatalf("the unrelated tombstone changed: %+v", g)
	}
	if _, err := store.RestoreTopologyBefore(id, before); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N"); e == nil || e.Kind != EdgeKindCorridor || e.Source != EdgeSourceReconciled || !e.Passable || e.Command != "climb rope" {
		t.Fatalf("undo left %+v, want the reconciled corridor", e)
	}
}

// A tombstone is not a passage. Marking its face open or blocked replaces it with
// an ordinary manual row to the grid neighbour, exactly as on a grid face; it
// must not resurrect the disproven corridor (empty command). Undo restores both
// tombstones literally.
func TestMarkOnCorridorTombstoneFaceReplacesIt(t *testing.T) {
	for _, kind := range []TopologyOpKind{TopoAddManualEdge, TopoBlockManualEdge} {
		store, id := reconciledCorridorSet(t)
		tomb := makeCorridorTombstone(t, store, id)
		gridTomb := *directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S")
		before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: kind, Zone: "Z", X: 1, Y: 1, L: 0, Dir: "N"})
		if err != nil || !found {
			t.Fatalf("%s: found=%v err=%v", kind, found, err)
		}
		wantPassable := kind == TopoAddManualEdge
		for _, f := range []struct {
			x, y int
			dir  string
			to   EdgeCell
		}{{1, 1, "N", EdgeCell{"Z", 0, 1, 0}}, {0, 1, "S", EdgeCell{"Z", 1, 1, 0}}} {
			e := directionalFaceOf(t, store, id, "Z", f.x, f.y, 0, f.dir)
			if e == nil {
				t.Fatalf("%s: face %d,%d %s is empty", kind, f.x, f.y, f.dir)
			}
			to, ok := e.To()
			if e.Kind != EdgeKindGrid || e.Source != EdgeSourceManual || e.Passable != wantPassable || !ok || to != f.to {
				t.Fatalf("%s: face %d,%d %s = %+v, want a manual grid row passable=%v to %+v", kind, f.x, f.y, f.dir, e, wantPassable, f.to)
			}
		}
		var corridors int64
		if err := store.DB().Model(&MapEdge{}).Where("map_set_id=? AND kind=? AND from_zone='Z' AND from_x=1 AND from_y=1", id, EdgeKindCorridor).Count(&corridors).Error; err != nil {
			t.Fatal(err)
		}
		if corridors != 0 {
			t.Fatalf("%s resurrected the disproven corridor", kind)
		}
		if _, err := store.RestoreTopologyBefore(id, before); err != nil {
			t.Fatalf("%s undo: %v", kind, err)
		}
		if e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N"); e == nil || !sameFace(*e, tomb) {
			t.Fatalf("%s undo: 1,1 N = %+v, want the corridor tombstone %+v", kind, e, tomb)
		}
		if e := directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S"); e == nil || !sameFace(*e, gridTomb) {
			t.Fatalf("%s undo: 0,1 S = %+v, want the grid tombstone %+v", kind, e, gridTomb)
		}
	}
}

// Attributes describe a passage; a tombstone face has none, of either kind.
func TestSetEdgeAttrsRefusesTombstoneFace(t *testing.T) {
	store, id := reconciledCorridorSet(t)
	makeCorridorTombstone(t, store, id)
	door := true
	for _, f := range []struct {
		x, y int
		dir  string
	}{{1, 1, "N"}, {0, 1, "S"}} {
		prior := *directionalFaceOf(t, store, id, "Z", f.x, f.y, 0, f.dir)
		_, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoSetEdgeAttrs, Zone: "Z", X: f.x, Y: f.y, L: 0, Dir: f.dir,
			Attrs: EdgeAttrPatch{Door: &door, Phrase: strPtr("squeeze")}})
		if err != nil {
			t.Fatalf("%d,%d %s: %v", f.x, f.y, f.dir, err)
		}
		if found {
			t.Errorf("%d,%d %s: attributes were accepted on a tombstone face", f.x, f.y, f.dir)
		}
		if e := directionalFaceOf(t, store, id, "Z", f.x, f.y, 0, f.dir); e == nil || !sameFace(*e, prior) {
			t.Errorf("%d,%d %s: tombstone changed to %+v", f.x, f.y, f.dir, e)
		}
	}
}

// "auto" hands a face back to the derivation, and a tombstone exists precisely
// to stop the derivation recreating a disproven reverse: auto keeps it.
func TestAutoMarkKeepsTombstone(t *testing.T) {
	for _, oneWay := range []bool{true, false} {
		store, id := reconciledCorridorSet(t)
		tomb := makeCorridorTombstone(t, store, id)
		gridTomb := *directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S")
		for _, f := range []struct {
			x, y int
			dir  string
		}{{1, 1, "N"}, {0, 1, "S"}} {
			if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoRemoveManualEdge, Zone: "Z", X: f.x, Y: f.y, L: 0, Dir: f.dir, OneWay: oneWay}); err != nil || !found {
				t.Fatalf("auto %d,%d %s oneWay=%v: found=%v err=%v", f.x, f.y, f.dir, oneWay, found, err)
			}
			if e := directionalFaceOf(t, store, id, "Z", 1, 1, 0, "N"); e == nil || !sameFace(*e, tomb) {
				t.Fatalf("auto %d,%d %s oneWay=%v: 1,1 N = %+v, want the corridor tombstone", f.x, f.y, f.dir, oneWay, e)
			}
			if e := directionalFaceOf(t, store, id, "Z", 0, 1, 0, "S"); e == nil || !sameFace(*e, gridTomb) {
				t.Fatalf("auto %d,%d %s oneWay=%v: 0,1 S = %+v, want the grid tombstone", f.x, f.y, f.dir, oneWay, e)
			}
		}
	}
}
