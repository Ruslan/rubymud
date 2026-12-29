package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// A corridor Вход(0) -> pipe P1(1) -> pipe P2(2) -> Выход(3) -> Тупик(4); the
// pipe run collapses to one command, so its corridor cells are only in Passed.
func knowledgeCorridor() *Index {
	return buildTestIndex(1, []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Вход", "entry", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Коридор", "", "N S", 0, withPipe()),
		mkRoom("Z", 2, 0, 0, 3, "Коридор", "", "N S", 0, withPipe()),
		mkRoom("Z", 3, 0, 0, 4, "Выход", "exit", "N S", 0),
		mkRoom("Z", 4, 0, 0, 5, "Тупик", "end", "N", 0),
	})
}

func TestPipeRunStepListsPassedCells(t *testing.T) {
	idx := knowledgeCorridor()
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == "Выход" })
	if !res.Reachable || len(res.Steps) != 1 {
		t.Fatalf("route = %+v, want one collapsed hop", res)
	}
	want := []Coord{{"Z", 1, 0, 0}, {"Z", 2, 0, 0}}
	if got := res.Steps[0].Passed; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Passed = %+v, want %+v", got, want)
	}
}

// Route warnings list every entered cell after the start with a hazard or a
// strategy — a corridor cell of a collapsed pipe run and the destination
// included, the start excluded — and never change the route.
func TestRouteWarningsCoverPipeCellsAndDestination(t *testing.T) {
	idx := knowledgeCorridor()
	idx.ApplyKnowledge(map[Coord]CellKnowledge{
		{"Z", 0, 0, 0}: {Hazard: "start hazard is not on the route"},
		{"Z", 2, 0, 0}: {Hazard: "сквозняк"},
		{"Z", 4, 0, 0}: {Strategy: "постучать дважды"},
	})
	res := idx.FindPath(Coord{"Z", 0, 0, 0}, func(r *IndexRoom) bool { return r.Hint == "Тупик" })
	if !res.Reachable || len(res.Steps) != 2 {
		t.Fatalf("route = %+v", res)
	}
	got := idx.RouteWarnings(res.Steps, 1)
	if len(got) != 2 {
		t.Fatalf("warnings = %+v, want 2", got)
	}
	if got[0].Step != 1 || got[0].Cell != (Coord{"Z", 2, 0, 0}) || got[0].Hazard != "сквозняк" || got[0].Hint != "Коридор" {
		t.Errorf("pipe warning = %+v", got[0])
	}
	if got[1].Step != 2 || got[1].Cell != (Coord{"Z", 4, 0, 0}) || got[1].Strategy != "постучать дважды" || got[1].Hazard != "" {
		t.Errorf("destination warning = %+v", got[1])
	}
	// Numbering follows the caller's offset (a walk's remaining tail).
	if tail := idx.RouteWarnings(res.Steps[1:], 2); len(tail) != 1 || tail[0].Step != 2 {
		t.Errorf("tail warnings = %+v", tail)
	}
	// HopHazards: the strategy-only cell is no hazard; a passed cell is skipped.
	if h := idx.HopHazards(res.Steps[0], nil); len(h) != 1 || h[0].Cell != (Coord{"Z", 2, 0, 0}) || h[0].Hazard != "сквозняк" {
		t.Errorf("HopHazards = %+v", h)
	}
	if h := idx.HopHazards(res.Steps[0], map[Coord]bool{{"Z", 2, 0, 0}: true}); len(h) != 0 {
		t.Errorf("HopHazards reported a passed cell: %+v", h)
	}
	if h := idx.HopHazards(res.Steps[1], nil); len(h) != 0 {
		t.Errorf("a strategy alone was reported as a hazard: %+v", h)
	}
	// Both corridor cells of one pipe-run hop are reported together.
	idx.SetKnowledge(Coord{"Z", 1, 0, 0}, CellKnowledge{Hazard: "лужа"})
	if h := idx.HopHazards(res.Steps[0], nil); len(h) != 2 || h[0].Cell != (Coord{"Z", 1, 0, 0}) || h[1].Cell != (Coord{"Z", 2, 0, 0}) {
		t.Errorf("two hazards of one hop = %+v", h)
	}
	idx.SetKnowledge(Coord{"Z", 1, 0, 0}, CellKnowledge{})
	// Clearing the knowledge removes the warning.
	idx.SetKnowledge(Coord{"Z", 2, 0, 0}, CellKnowledge{})
	if got := idx.RouteWarnings(res.Steps, 1); len(got) != 1 {
		t.Errorf("after clearing = %+v", got)
	}
}

// RouteCosts answers many targets in one pass: the command count (pipe runs
// collapsed) and weight of each reachable one; unreachable, roomless and
// death-trap targets are absent.
func TestRouteCostsManyTargets(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Вход", "entry", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Коридор", "", "N S", 0, withPipe()),
		mkRoom("Z", 2, 0, 0, 3, "Коридор", "", "N S", 0, withPipe()),
		mkRoom("Z", 3, 0, 0, 4, "Выход", "exit", "N S", 0),
		mkRoom("Z", 4, 0, 0, 5, "Ловушка", "trap", "N", 0, withDT()),
		mkRoom("Q", 0, 0, 0, 6, "Остров", "island", "", 0),
	}
	idx := buildTestIndex(1, rooms)
	start := Coord{"Z", 0, 0, 0}
	costs := idx.RouteCosts(start, []Coord{
		{"Z", 3, 0, 0}, // Выход: one collapsed command, weight 3
		{"Z", 1, 0, 0}, // a corridor cell: one command
		{"Z", 4, 0, 0}, // death trap
		{"Q", 0, 0, 0}, // unreachable
		{"Z", 9, 9, 0}, // no room
		start,          // here
	}, nil)
	if c, ok := costs[Coord{"Z", 3, 0, 0}]; !ok || c.Steps != 1 || c.Weight != 3 {
		t.Errorf("Выход = %+v %v", c, ok)
	}
	if c, ok := costs[Coord{"Z", 1, 0, 0}]; !ok || c.Steps != 1 || c.Weight != 1 {
		t.Errorf("corridor = %+v %v", c, ok)
	}
	if c, ok := costs[start]; !ok || c.Steps != 0 {
		t.Errorf("start = %+v %v", c, ok)
	}
	for _, c := range []Coord{{"Z", 4, 0, 0}, {"Q", 0, 0, 0}, {"Z", 9, 9, 0}} {
		if got, ok := costs[c]; ok {
			t.Errorf("%v should be unreachable, got %+v", c, got)
		}
	}
	// Each cost matches what FindPath would route.
	res := idx.FindPath(start, func(r *IndexRoom) bool { return r.Hint == "Выход" })
	if len(res.Steps) != costs[Coord{"Z", 3, 0, 0}].Steps || res.TotalWeight != costs[Coord{"Z", 3, 0, 0}].Weight {
		t.Errorf("RouteCosts disagrees with FindPath: %+v vs %+v", costs[Coord{"Z", 3, 0, 0}], res)
	}
}
