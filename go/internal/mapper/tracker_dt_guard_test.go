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

// A target behind a death trap: «Сухой колодец» (3,0) is reached from the start
// (0,0) only through the trap at (2,0) — a recorded room with a mark, or the
// empty marked cell nobody could record. The router refuses and says why; once a
// detour is on the map it takes the detour and never the trap.
func TestFindPathSaysWhenTheOnlyRouteGoesThroughADeathTrap(t *testing.T) {
	start, trap, target := Coord{"Z", 0, 0, 0}, Coord{"Z", 2, 0, 0}, Coord{"Z", 3, 0, 0}
	toTarget := func(r *IndexRoom) bool { return r.Coord == target }
	line := func(withTrapRoom bool, startExits, targetExits string) []storage.Room {
		rooms := []storage.Room{
			mkRoom("Z", 0, 0, 0, 1, "Глиняный спуск", "a", startExits, 0),
			mkRoom("Z", 1, 0, 0, 2, "Осыпь", "b", "N S", 0),
			mkRoom("Z", 3, 0, 0, 4, "Сухой колодец", "d", targetExits, 0),
		}
		if withTrapRoom {
			rooms = append(rooms, mkRoom("Z", 2, 0, 0, 3, "Провал", "c", "N S", 0))
		}
		return rooms
	}
	for _, tc := range []struct {
		name     string
		trapRoom bool
	}{{"recorded trap room", true}, {"empty marked cell", false}} {
		t.Run(tc.name, func(t *testing.T) {
			rooms := line(tc.trapRoom, "S", "N")
			idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
			if tc.trapRoom {
				if res := idx.FindPath(start, toTarget); !res.Reachable {
					t.Fatalf("precondition: unmarked, the straight way is a route: %+v", res)
				}
			}
			idx.ApplyAnnotationDT([]Coord{trap})
			res := idx.FindPath(start, toTarget)
			if res.Reachable || !res.TrapOnly || res.Reason != "the only known route to the target goes through a death trap" {
				t.Fatalf("want a trap-only refusal, got %+v", res)
			}

			// The detour, east and around: the route takes it, never the trap.
			rooms = append(line(tc.trapRoom, "S E", "N E"),
				mkRoom("Z", 0, 1, 0, 5, "Ивняк", "e", "W S", 0),
				mkRoom("Z", 1, 1, 0, 6, "Брод", "f", "N S", 0),
				mkRoom("Z", 2, 1, 0, 7, "Галечник", "g", "N S", 0),
				mkRoom("Z", 3, 1, 0, 8, "Плёс", "h", "N W", 0),
			)
			idx = BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
			idx.ApplyAnnotationDT([]Coord{trap})
			res = idx.FindPath(start, toTarget)
			if !res.Reachable || res.TrapOnly || len(res.Steps) != 5 {
				t.Fatalf("want the 5-step detour, got %+v", res)
			}
			for _, st := range res.Steps {
				if st.To == trap {
					t.Fatalf("the detour route enters the trap: %+v", res.Steps)
				}
			}
		})
	}
}

func TestFindPathKeepsPlainNoRouteWhenATrapIsNotTheCause(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Глиняный спуск", "a", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Осыпь", "b", "N S", 0),
		mkRoom("Z", 2, 0, 0, 3, "Провал", "c", "N", 0), // a dead end
		mkRoom("Z", 5, 5, 0, 4, "Сухой колодец", "d", "N", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	idx.ApplyAnnotationDT([]Coord{{"Z", 2, 0, 0}})
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Coord == (Coord{"Z", 5, 5, 0}) })
	if res.Reachable || res.TrapOnly || res.Reason != "no route to target in the active set" {
		t.Fatalf("a trap the route could not use anyway must not be blamed: %+v", res)
	}
}
