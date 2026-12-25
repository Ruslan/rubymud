package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// The synthetic marsh: from Reed Bank, north then east reaches Heron Rock, but
// northeast reaches Willow Hollow — a different room, laid out two cells away
// because the grid cell NE of Reed Bank is Heron Rock's. Exits are printed as
// words, as an English Diku mud does.
func marshIndex(t *testing.T) *Index {
	t.Helper()
	rooms := []storage.Room{
		mkRoom("Marsh", 0, 0, 0, 1, "Reed Bank", "reeds", "north northeast", 0),
		mkRoom("Marsh", -1, 0, 0, 2, "Mud Flat", "mud", "south east", 0),
		mkRoom("Marsh", -1, 1, 0, 3, "Heron Rock", "a rock", "west", 0),
		mkRoom("Marsh", -2, 2, 0, 4, "Willow Hollow", "willows", "southwest", 0),
	}
	edges := storage.DeriveEdges(1, rooms)
	// The derived NE face of Reed Bank points at Heron Rock's cell (the layout
	// hint); the recorded corridor owns that face instead, as reconciliation
	// leaves it (TestDiagonalLayoutCollisionAndCorridor in storage).
	kept := edges[:0]
	for _, e := range edges {
		if (e.FromX == 0 && e.FromY == 0 && e.Dir == "NE") || (e.FromX == -2 && e.FromY == 2 && e.Dir == "SW") {
			continue
		}
		kept = append(kept, e)
	}
	z, l := "Marsh", 0
	ax, ay, wx, wy := 0, 0, -2, 2
	kept = append(kept,
		storage.MapEdge{Kind: storage.EdgeKindCorridor, Source: storage.EdgeSourceReconciled, Passable: true, FromZone: z, Dir: "NE", ToZone: &z, ToX: &wx, ToY: &wy, ToL: &l, Command: "northeast", EdgeAttrs: storage.EdgeAttrs{Weight: 1}},
		storage.MapEdge{Kind: storage.EdgeKindCorridor, Source: storage.EdgeSourceReconciled, Passable: true, FromZone: z, FromX: -2, FromY: 2, Dir: "SW", ToZone: &z, ToX: &ax, ToY: &ay, ToL: &l, Command: "southwest", EdgeAttrs: storage.EdgeAttrs{Weight: 1}},
	)
	idx := BuildIndexWithEdges(1, rooms, kept)
	aa := BuiltinAlterAeon()
	idx.SetMoves(aa.Moves())
	return idx
}

func TestDiagonalRoutesAreIndependentOfTwoGridSteps(t *testing.T) {
	idx := marshIndex(t)
	reed := Coord{"Marsh", 0, 0, 0}
	toWillow := idx.FindPath(reed, func(r *IndexRoom) bool { return r.Hint == "Willow Hollow" })
	if !toWillow.Reachable || len(toWillow.Steps) != 1 || toWillow.Steps[0].Dir != "ne" || toWillow.Steps[0].Command != "northeast" {
		t.Fatalf("route to Willow Hollow = %+v, want one northeast step", toWillow.Steps)
	}
	toHeron := idx.FindPath(reed, func(r *IndexRoom) bool { return r.Hint == "Heron Rock" })
	if !toHeron.Reachable || len(toHeron.Steps) != 2 || toHeron.Steps[0].Command != "n" || toHeron.Steps[1].Command != "e" {
		t.Fatalf("route to Heron Rock = %+v, want n then e (never northeast)", toHeron.Steps)
	}
	back := idx.FindPath(Coord{"Marsh", -2, 2, 0}, func(r *IndexRoom) bool { return r.Hint == "Reed Bank" })
	if !back.Reachable || len(back.Steps) != 1 || back.Steps[0].Command != "southwest" {
		t.Fatalf("route back = %+v", back.Steps)
	}
}

func TestDiagonalStepIsTrackedToItsOwnRoom(t *testing.T) {
	tr := NewTracker(marshIndex(t))
	tr.Anchor(Coord{"Marsh", 0, 0, 0})
	aa := BuiltinAlterAeon()
	dir, ok := aa.Moves().MoveDir("northeast")
	if !ok || dir != "NE" {
		t.Fatalf("northeast = %q,%v", dir, ok)
	}
	tr.PushMove(dir)
	pos, _ := tr.Reconcile(ev("Willow Hollow", "willows", "southwest"))
	if !pos.Valid || pos.Confidence != Green || pos.Coord != (Coord{"Marsh", -2, 2, 0}) {
		t.Fatalf("after northeast: %+v, want green at Willow Hollow", pos)
	}
	tr.PushMove("SW")
	tr.PushMove("N")
	tr.PushMove("E")
	tr.Reconcile(ev("Reed Bank", "reeds", "north northeast"))
	tr.Reconcile(ev("Mud Flat", "mud", "south east"))
	pos, _ = tr.Reconcile(ev("Heron Rock", "a rock", "west"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Marsh", -1, 1, 0}) {
		t.Fatalf("after sw, n, e: %+v, want green at Heron Rock", pos)
	}
}

// A room on the diagonal cell is no candidate without a diagonal edge: a
// six-direction map (RMUD) keeps exactly the neighbour candidates it had.
func TestBareDiagonalAdjacencyIsNoNeighbour(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Start", "start", "N", 0),
		mkRoom("Z", -1, 0, 0, 2, "North", "north", "S", 0),
		mkRoom("Z", -1, 1, 0, 3, "Corner", "corner", "W", 0),
		// A twin far away: the fingerprint is not unique, so only neighbour
		// adjacency could pick the diagonal one.
		mkRoom("Z", 9, 9, 0, 4, "Corner", "corner", "W", 0),
	}
	idx := buildTestIndex(1, rooms)
	if e := idx.Room(Coord{"Z", 0, 0, 0}).GridEdge("NE"); e != nil {
		t.Fatalf("six-direction room grew a NE edge: %+v", e)
	}
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	// Following someone (no queued step) into the corner room: not a neighbour.
	pos, _ := tr.Reconcile(ev("Corner", "corner", "W"))
	if pos.Coord == (Coord{"Z", -1, 1, 0}) {
		t.Fatalf("bare diagonal adjacency resolved the position: %+v", pos)
	}
}
