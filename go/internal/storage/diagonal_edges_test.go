package storage

import (
	"strings"
	"testing"
)

func diagRoom(x, y int, hint string, dirs ...string) Room {
	ex := buildExitFields(dirs, nil)
	return Room{Zone: "Marsh", X: x, Y: y, Hint: hint, EDirs: ex.edirs, Ch: ex.ch, Exits: ex.exits, Doors: "[]"}
}

func findEdge(edges []MapEdge, x, y int, dir string) *MapEdge {
	for i := range edges {
		e := &edges[i]
		if e.FromX == x && e.FromY == y && e.Dir == dir && (e.Kind == EdgeKindGrid || e.Kind == EdgeKindCorridor) {
			return e
		}
	}
	return nil
}

func TestDiagonalExitFieldsAndBits(t *testing.T) {
	ex := buildExitFields([]string{"SW", "N", "NE"}, map[string]bool{"NE": true})
	if ex.edirs != `["N","NE","SW"]` || ex.exits != "N (NE) SW" || ex.ch != 1|1<<6|1<<9 {
		t.Fatalf("exit fields = %+v", ex)
	}
	if got := dirsFromChMask(ex.ch); strings.Join(got, ",") != "N,NE,SW" {
		t.Fatalf("dirsFromChMask = %v", got)
	}
	// Six-direction values are unchanged.
	six := buildExitFields([]string{"D", "N", "E"}, nil)
	if six.edirs != `["N","E","D"]` || six.exits != "N E D" || six.ch != 1|4|32 {
		t.Fatalf("six-direction fields changed: %+v", six)
	}
}

// Derivation creates a diagonal grid edge only from a room's own data: never
// for permissive rooms (no exit data) and never for a room whose explicit data
// lacks it, so a six-direction map grows no diagonal edges.
func TestDiagonalDerivationIsOptIn(t *testing.T) {
	permissive := func(x, y int) Room { return Room{Zone: "Marsh", X: x, Y: y, Hint: "p", EDirs: "[]", Doors: "[]"} }
	rooms := []Room{
		diagRoom(0, 0, "Reed Bank", "NE"),
		diagRoom(-1, 1, "Heron Rock", "SW"),
		// Permissive rooms diagonal to each other: cardinal fallback only.
		permissive(10, 10), permissive(9, 11), permissive(10, 11),
		// Explicit six-direction rooms on a diagonal: no edge.
		diagRoom(20, 20, "Six A", "N", "E"), diagRoom(19, 21, "Six B", "S", "W"),
	}
	edges := DeriveEdges(1, rooms)
	ne, sw := findEdge(edges, 0, 0, "NE"), findEdge(edges, -1, 1, "SW")
	if ne == nil || sw == nil {
		t.Fatalf("explicit diagonal pair not derived: NE=%v SW=%v", ne, sw)
	}
	if to, ok := ne.To(); !ok || to != (EdgeCell{"Marsh", -1, 1, 0}) {
		t.Fatalf("NE target = %+v", to)
	}
	for _, e := range edges {
		if isDiagonalDir(e.Dir) && e.FromX >= 9 {
			t.Fatalf("diagonal edge derived without diagonal data: %+v", e)
		}
	}
	if findEdge(edges, 10, 10, "E") == nil {
		t.Fatal("permissive cardinal fallback must stay")
	}
	// One-sided: the far room's own SW is enough, like a cardinal back-link.
	edges = DeriveEdges(1, []Room{diagRoom(0, 0, "a", "N"), diagRoom(-1, 1, "b", "SW")})
	if findEdge(edges, 0, 0, "NE") == nil {
		t.Fatal("a back-link on the far room must connect, as for cardinals")
	}
}

// NE does not lead where N then E leads. Recording NE into the cell the N+E
// room already holds is refused exactly like a cardinal layout collision; the
// diagonal room then lives elsewhere, joined by an exact corridor, and the map
// keeps both: NE to one room, N+E to another.
func TestDiagonalLayoutCollisionAndCorridor(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateEmptyMapSet("Marsh map")
	if err != nil {
		t.Fatal(err)
	}
	upsert := func(x, y int, hint string, exits string) {
		t.Helper()
		desc := "A synthetic marsh cell."
		if _, _, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Marsh", X: x, Y: y, Fields: RoomFields{Hint: &hint, Desc: &desc, Exits: &exits}}); err != nil {
			t.Fatalf("upsert %s: %v", hint, err)
		}
	}
	upsert(0, 0, "Reed Bank", "north northeast")
	upsert(-1, 0, "Mud Flat", "south east")
	upsert(-1, 1, "Heron Rock", "west")

	hint, desc, exits := "Willow Hollow", "Drooping willows.", "southwest"
	_, _, err = store.ApplyTopologyOp(id, TopologyOp{Kind: TopoAutorecordRoom, Autorecord: &AutorecordInput{
		Source: EdgeCell{"Marsh", 0, 0, 0}, Target: EdgeCell{"Marsh", -1, 1, 0}, Dir: "NE", Command: "northeast",
		Fields: RoomFields{Hint: &hint, Desc: &desc, Exits: &exits}, RecordBatchID: "b1",
	}})
	if err == nil || !strings.Contains(err.Error(), "occupied") {
		t.Fatalf("NE onto the N+E room's cell: err = %v, want the occupied-cell refusal", err)
	}

	// The reconciliation places the diagonal room on a free cell with an exact corridor.
	upsert(-2, 2, "Willow Hollow", "southwest")
	set, _ := store.GetMapSet(id)
	if _, err := store.ApplyReconciliation(id, ReconciliationInput{
		Source: EdgeCell{"Marsh", 0, 0, 0}, Dir: "NE", Target: EdgeCell{"Marsh", -2, 2, 0},
		Command: "northeast", ExpectedRevision: set.TopologyRevision,
	}); err != nil {
		t.Fatalf("corridor: %v", err)
	}
	edges, err := store.ListMapEdges(id)
	if err != nil {
		t.Fatal(err)
	}
	ne := findEdge(edges, 0, 0, "NE")
	if ne == nil || ne.Kind != EdgeKindCorridor {
		t.Fatalf("A NE = %+v, want the exact corridor", ne)
	}
	if to, _ := ne.To(); to != (EdgeCell{"Marsh", -2, 2, 0}) {
		t.Fatalf("A NE leads to %+v, want Willow Hollow", to)
	}
	n, e := findEdge(edges, 0, 0, "N"), findEdge(edges, -1, 0, "E")
	if n == nil || e == nil {
		t.Fatalf("N+E path lost: N=%v E=%v", n, e)
	}
	if to, _ := e.To(); to != (EdgeCell{"Marsh", -1, 1, 0}) {
		t.Fatalf("N+E leads to %+v, want Heron Rock", to)
	}
	// A later room write must not resurrect a grid NE into Heron Rock.
	upsert(0, 0, "Reed Bank", "north northeast")
	edges, _ = store.ListMapEdges(id)
	if ne := findEdge(edges, 0, 0, "NE"); ne == nil || ne.Kind != EdgeKindCorridor {
		t.Fatalf("after re-recording A, NE = %+v", ne)
	}
}
