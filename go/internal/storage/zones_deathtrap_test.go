package storage

import "testing"

// A death trap marked on a cell nobody could record is an annotation on an empty
// coordinate. A zone rename carries it along; a move of part of the zone carries
// it when it borders the moved rooms only; undo brings it back.
func TestZoneMoveCarriesDeathTrapMarksOnEmptyCells(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "marks", Rooms: []Room{
		{Zone: "A", X: 0, Y: 0, L: 0, Hint: "carnis", EDirs: `["N","E"]`, Doors: "[]"},
		{Zone: "A", X: 0, Y: 2, L: 0, Hint: "stays", EDirs: `["W"]`, Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dt := true
	mark := func(x, y int) {
		if _, err := store.UpsertRoomAnnotation(id, "A", x, y, 0, AnnotationFields{DT: &dt}); err != nil {
			t.Fatal(err)
		}
	}
	mark(-1, 0) // north of the moved room only: goes with it
	mark(0, 1)  // between the moved room and the one that stays: stays
	mark(5, 5)  // next to no room: stays
	in := func(zone string, x, y int) bool {
		_, ok, err := store.GetRoomAnnotation(id, zone, x, y, 0)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	p, err := store.PreviewZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "B", Rooms: []ZoneCoord{{0, 0, 0}}})
	if err != nil {
		t.Fatal(err)
	}
	if p.AnnotationsMoved != 1 {
		t.Fatalf("preview moves %d annotations, want the one mark bordering the selection", p.AnnotationsMoved)
	}
	before, _, found, err := store.ApplyZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "B", Rooms: []ZoneCoord{{0, 0, 0}}, ExpectedRevision: p.Revision})
	if err != nil || !found {
		t.Fatalf("apply found=%v err=%v", found, err)
	}
	if !in("B", -1, 0) || in("A", -1, 0) || !in("A", 0, 1) || !in("A", 5, 5) {
		t.Fatal("the move must carry exactly the mark that borders only the moved room")
	}
	if ok, err := store.RestoreTopologyBefore(id, before); err != nil || !ok {
		t.Fatalf("undo ok=%v err=%v", ok, err)
	}
	if !in("A", -1, 0) || in("B", -1, 0) {
		t.Fatal("undo must bring the carried mark back")
	}

	// A rename carries every mark of the zone.
	p, err = store.PreviewZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "C", AllSource: true})
	if err != nil {
		t.Fatal(err)
	}
	before, _, found, err = store.ApplyZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "C", AllSource: true, ExpectedRevision: p.Revision})
	if err != nil || !found {
		t.Fatalf("rename found=%v err=%v", found, err)
	}
	for _, c := range [][2]int{{-1, 0}, {0, 1}, {5, 5}} {
		if !in("C", c[0], c[1]) || in("A", c[0], c[1]) {
			t.Fatalf("the rename left the mark at %v behind", c)
		}
	}
	if ok, err := store.RestoreTopologyBefore(id, before); err != nil || !ok {
		t.Fatalf("undo rename ok=%v err=%v", ok, err)
	}
	for _, c := range [][2]int{{-1, 0}, {0, 1}, {5, 5}} {
		if !in("A", c[0], c[1]) {
			t.Fatalf("undoing the rename left the mark at %v in the new zone", c)
		}
	}
}

// A mark already at a destination coordinate is a collision, not a failed write.
func TestZoneMoveCountsAMarkAtTheDestinationAsACollision(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "collide", Rooms: []Room{
		{Zone: "A", X: 0, Y: 0, L: 0, Hint: "moved", EDirs: "[]", Doors: "[]"},
		{Zone: "B", X: 9, Y: 9, L: 0, Hint: "target", EDirs: "[]", Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dt := true
	for _, zone := range []string{"A", "B"} {
		if _, err := store.UpsertRoomAnnotation(id, zone, 0, 0, 0, AnnotationFields{DT: &dt}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := store.PreviewZoneMove(id, ZoneMoveInput{SourceZone: "A", TargetZone: "B", Rooms: []ZoneCoord{{0, 0, 0}}})
	if err != nil {
		t.Fatal(err)
	}
	if p.CollisionCount != 1 {
		t.Fatalf("collisions = %d, want the mark already at (0,0,0) in B", p.CollisionCount)
	}
}

// A mark carried from an empty cell would land on a room the target zone
// already has at that coordinate: a collision, and the move is refused.
func TestZoneMoveCountsAMarkLandingOnATargetRoomAsACollision(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "m", Rooms: []Room{
		{Zone: "A", X: 0, Y: 0, L: 0, Hint: "moved", EDirs: `["N"]`, Doors: "[]"},
		{Zone: "B", X: -1, Y: 0, L: 0, Hint: "B room north", EDirs: `["S"]`, Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dt := true
	if _, err := store.UpsertRoomAnnotation(id, "A", -1, 0, 0, AnnotationFields{DT: &dt}); err != nil {
		t.Fatal(err)
	}
	in := ZoneMoveInput{SourceZone: "A", TargetZone: "B", Rooms: []ZoneCoord{{0, 0, 0}}}
	p, err := store.PreviewZoneMove(id, in)
	if err != nil {
		t.Fatal(err)
	}
	if p.CollisionCount != 1 {
		t.Fatalf("collisions = %d, want the mark landing on B's room", p.CollisionCount)
	}
	in.ExpectedRevision = p.Revision
	if _, _, _, err := store.ApplyZoneMove(id, in); err == nil {
		t.Fatal("the move must be refused")
	}
	if _, ok, _ := store.GetRoomAnnotation(id, "B", -1, 0, 0); ok {
		t.Fatal("B's room got the carried mark")
	}
}
