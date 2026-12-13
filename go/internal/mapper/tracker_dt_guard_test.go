package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// The death-trap move guard asks the tracker where one more step leads
// (StepTargets) and the index whether a cell is an effective death trap
// (DeathTrapAt). These tests pin both halves on invented rooms.

func TestDeathTrapAtCountsAnEmptyMarkedCoordinateAndForgetsItOnUnmark(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	empty := Coord{"Z", 2, 0, 0}
	room := Coord{"Z", 1, 0, 0}
	if idx.DeathTrapAt(empty) || idx.DeathTrapAt(room) {
		t.Fatal("nothing is marked yet")
	}
	// Built from the stored annotation set (a rebuild keeps the empty mark).
	idx.ApplyAnnotationDT([]Coord{empty})
	if !idx.DeathTrapAt(empty) {
		t.Fatal("an empty coordinate marked dt must count as a death trap")
	}
	// A live annotate on a room flags the room; on an empty cell, the set.
	idx.SetAnnotationDT(room, true)
	if !idx.DeathTrapAt(room) || !idx.Room(room).IsDT {
		t.Fatal("an annotated room must be a death trap")
	}
	idx.SetAnnotationDT(empty, false)
	idx.SetAnnotationDT(room, false)
	if idx.DeathTrapAt(empty) || idx.DeathTrapAt(room) {
		t.Fatal("unmarking must clear both the empty coordinate and the room")
	}
}

func TestStepTargetsPredictsFromTheEndOfTheQueue(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	tr := NewTracker(idx)
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("no position yet (🔴): the tracker must not claim to know where a step leads")
	}
	tr.Anchor(Coord{"Z", 0, 0, 0})
	got, ok := tr.StepTargets("S")
	if !ok || len(got) != 1 || got[0] != (Coord{"Z", 1, 0, 0}) {
		t.Fatalf("first step = %v,%v, want the recorded neighbour", got, ok)
	}
	tr.PushMove("S")
	got, ok = tr.StepTargets("S")
	if !ok || len(got) != 1 || got[0] != (Coord{"Z", 2, 0, 0}) {
		t.Fatalf("step after a queued S = %v,%v, want the unknown cell beyond it", got, ok)
	}
	// 🔴 "lost at a coordinate" keeps Valid and the last coordinate (the
	// tracker's own lost-position shape): still no prediction.
	tr.pos = Position{Valid: true, Coord: Coord{"Z", 0, 0, 0}, Confidence: Red, Reason: "lost"}
	tr.pending = nil
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("a 🔴 position must not predict a step, even with a last coordinate")
	}
	tr.Invalidate("lost")
	if _, ok := tr.StepTargets("S"); ok {
		t.Fatal("a 🔴 position must not predict a step")
	}
}

// A portal (seam) step leads to its target, not to the grid neighbour: the
// guard must refuse a step whose portal ends in a death trap even though the
// coordinate next door is harmless.
func TestStepTargetsFollowsAPortalIntoADeathTrap(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("A", 0, 0, 0, 1, "Берег у переправы", "shore", "E", 4),
		mkRoom("B", 9, 9, 0, 50, "Омут", "pool", "N", 0, withDT()),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "B|на восток|50")}))
	tr := NewTracker(idx)
	tr.Anchor(Coord{"A", 0, 0, 0})
	got, ok := tr.StepTargets("E")
	if !ok || len(got) != 1 || got[0] != (Coord{"B", 9, 9, 0}) {
		t.Fatalf("portal step = %v,%v, want the portal target", got, ok)
	}
	if !idx.DeathTrapAt(got[0]) {
		t.Fatal("the portal target is a death trap")
	}
}

// A route never enters a cell that has no room, so a marked empty coordinate
// is never a hop; asked as a target it is unreachable. (The map walk and
// map-path refuse it as a death trap before planning; see session/web tests.)
func TestFindPathNeverRoutesIntoAMarkedEmptyCoordinate(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Сырой погреб", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Ржавая решётка", "b", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	empty := Coord{"Z", 2, 0, 0}
	idx.ApplyAnnotationDT([]Coord{empty})
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == empty })
	if res.Reachable {
		t.Fatalf("a route into a marked empty coordinate: %+v", res)
	}
	res = idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == (Coord{"Z", 1, 0, 0}) })
	if !res.Reachable {
		t.Fatalf("the room next to the mark must stay reachable: %+v", res)
	}
}
