package mapper

import (
	"path/filepath"
	"testing"

	"rubymud/go/internal/storage"
)

// createdCorridorIndex builds an index from a real store in which one passage
// was created by TopoAddRoom («Добавить комнату…») and an identical one was
// imported the legacy way, side by side:
//
//	(0,0) Pebble Hall  --S-->  pipe (1,0)  pipe (2,0)  placeholder (3,0)   [created]
//	(0,10) Gravel Hall --S-->  pipe (1,10) pipe (2,10) Slate End (3,10)   [imported]
func createdCorridorIndex(t *testing.T) (*Index, *storage.Store, int64) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pipe := func(x, y int) storage.Room {
		return storage.Room{Zone: "Z", X: x, Y: y, Exits: "NS", EDirs: "[]", Doors: "[]", Ch: 3, Pipe: true, Fingerprint: "pipe"}
	}
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Pebble Hall", "Small round pebbles.", "N", 0),
		mkRoom("Z", 0, 10, 0, 2, "Gravel Hall", "Coarse gravel.", "S", 0),
		pipe(1, 10), pipe(2, 10),
		mkRoom("Z", 3, 10, 0, 3, "Slate End", "Slate walls.", "N", 0),
	}
	for i := range rooms {
		if rooms[i].Pipe {
			rooms[i].Tag = nil
		}
	}
	id, err := store.CreateMapSet(storage.MapSetInput{Name: "corridors", Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ApplyTopologyOp(id, storage.TopologyOp{Kind: storage.TopoAddRoom, AddRoom: &storage.AddRoomInput{
		SeamDir: SeamDir,
		Source:  storage.EdgeCell{Zone: "Z"}, Dir: "S", Length: 3,
	}}); err != nil || !found {
		t.Fatalf("add room found=%v err=%v", found, err)
	}
	return reloadIndex(t, store, id), store, id
}

func reloadIndex(t *testing.T, store *storage.Store, id int64) *Index {
	t.Helper()
	all, err := store.ListRooms(id)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := store.ListMapEdges(id)
	if err != nil {
		t.Fatal(err)
	}
	return BuildIndexWithEdges(id, all, edges)
}

func TestCreatedCorridorIsIndistinguishableFromAnImportedOne(t *testing.T) {
	idx, _, _ := createdCorridorIndex(t)
	for _, step := range []int{1, 2} {
		created := idx.Room(Coord{"Z", step, 0, 0})
		imported := idx.Room(Coord{"Z", step, 10, 0})
		if created == nil || imported == nil {
			t.Fatalf("pipe cells missing: %v %v", created, imported)
		}
		if created.Pipe != imported.Pipe || created.Ch != imported.Ch || created.Hint != imported.Hint ||
			created.Desc != imported.Desc || created.Exits != imported.Exits || len(created.EDirs) != len(imported.EDirs) ||
			created.Fingerprint != imported.Fingerprint || created.Placeholder {
			t.Fatalf("created pipe %+v differs from imported %+v", created, imported)
		}
		for _, dir := range []string{"N", "S", "E", "W"} {
			c, i := created.GridEdge(dir), imported.GridEdge(dir)
			if (c == nil) != (i == nil) {
				t.Fatalf("pipe %d face %s: created %v imported %v", step, dir, c, i)
			}
			if c != nil && (c.Kind != i.Kind || c.Source != i.Source || c.Passable != i.Passable) {
				t.Fatalf("pipe %d face %s: created %+v imported %+v", step, dir, c, i)
			}
		}
	}
	if !idx.Room(Coord{"Z", 3, 0, 0}).Placeholder {
		t.Fatal("created target is not a placeholder in the index")
	}

	// One hop, one command, both ways — exactly as the imported corridor routes.
	for _, tc := range []struct {
		from, to Coord
		cmd      string
	}{
		{Coord{"Z", 0, 0, 0}, Coord{"Z", 3, 0, 0}, "s"},
		{Coord{"Z", 3, 0, 0}, Coord{"Z", 0, 0, 0}, "n"},
		{Coord{"Z", 0, 10, 0}, Coord{"Z", 3, 10, 0}, "s"},
	} {
		res := idx.FindPath(tc.from, func(r *IndexRoom) bool { return r.Coord == tc.to })
		if !res.Reachable || len(res.Steps) != 1 || res.Steps[0].Cells != 3 || res.Steps[0].To != tc.to || res.Steps[0].Command != tc.cmd {
			t.Fatalf("route %v -> %v = %+v", tc.from, tc.to, res)
		}
	}
}

func TestTrackerWalksIntoACreatedPlaceholderAndBackAtGreen(t *testing.T) {
	idx, _, _ := createdCorridorIndex(t)
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})

	// One server step crosses the pipe run; the block is the real room the
	// placeholder stands for, whose text the map does not have yet.
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N E"))
	if !pos.Valid || pos.Confidence != Green || pos.Coord != (Coord{"Z", 3, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("arrival on the placeholder = %+v, want green on {Z 3,0,0} describing the cell", pos)
	}
	// A look in place keeps it (the same block again).
	tr.NoteCommand()
	if pos, _ = tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N E")); pos.Confidence != Green || pos.Coord != (Coord{"Z", 3, 0, 0}) {
		t.Fatalf("look on the placeholder = %+v", pos)
	}
	// And back through the corridor to the source, confirmed by its text: the
	// hall still prints only N (the passage south is a hidden exit).
	tr.PushMove("N")
	if pos, _ = tr.Reconcile(ev("Pebble Hall", "Small round pebbles.", "N")); pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("walk back = %+v", pos)
	}

	// A mapper-owned hop (map walk) lands on the placeholder the same way.
	tr.ExpectLanding(Coord{"Z", 0, 0, 0}, Coord{"Z", 3, 0, 0}, "S")
	if pos, _ = tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N E")); pos.Confidence != Green || pos.Coord != (Coord{"Z", 3, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("hop onto the placeholder = %+v", pos)
	}
}

func TestTrackerStillVetoesARealRoomWithOtherText(t *testing.T) {
	idx, _, _ := createdCorridorIndex(t)
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 10, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N E"))
	if pos.Confidence != Red {
		t.Fatalf("a real room with other text = %+v, want the text veto (red)", pos)
	}
}

func TestTrackerNeverSearchesItsWayOntoAPlaceholder(t *testing.T) {
	idx, _, _ := createdCorridorIndex(t)
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 2, 0, 0})
	// No step queued (a trigger moved the player): the neighbour search and the
	// global resync must not pick the placeholder for an unknown block.
	pos, _ := tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N E"))
	if pos.Valid && pos.Coord == (Coord{"Z", 3, 0, 0}) && pos.Confidence == Green {
		t.Fatalf("an unqueued block was searched onto the placeholder: %+v", pos)
	}
}
