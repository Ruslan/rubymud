package mapper

import (
	"path/filepath"
	"testing"

	"rubymud/go/internal/storage"
)

// The storage cap on a stretched corridor is this package's pipe skip.
func TestShiftPipeRunCapIsTheTrackerSkip(t *testing.T) {
	if storage.ShiftMaxPipeRun != maxPipeSkip {
		t.Fatalf("storage.ShiftMaxPipeRun = %d, mapper.maxPipeSkip = %d", storage.ShiftMaxPipeRun, maxPipeSkip)
	}
}

// stretchedIndex is four invented passages east, each stretched by three cells
// («Удлинить проход» on a selection of the east rooms):
//
//	x=0  Amber Hall  — Basalt Room              plain
//	x=2  Coral Hall (door E) — Dusk Room        door on the near side
//	x=4  Ember Hall  — Flint Room (door W)      door recorded on the far side only
//	x=6  Garnet Hall — Hazel Room               an exact corridor recorded by OBS
func stretchedIndex(t *testing.T) *Index {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doors := func(d string) func(*storage.Room) { return func(r *storage.Room) { r.Doors = d } }
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Amber Hall", "Amber walls.", "E", chMask("E")),
		mkRoom("Z", 0, 1, 0, 2, "Basalt Room", "Black stone.", "W", chMask("W")),
		mkRoom("Z", 2, 0, 0, 3, "Coral Hall", "Pink walls.", "E", chMask("E"), doors(`["E"]`)),
		mkRoom("Z", 2, 1, 0, 4, "Dusk Room", "Dim light.", "W", chMask("W")),
		mkRoom("Z", 4, 0, 0, 5, "Ember Hall", "Warm walls.", "E", chMask("E")),
		mkRoom("Z", 4, 1, 0, 6, "Flint Room", "Sharp stones.", "W", chMask("W"), doors(`["W"]`)),
		mkRoom("Z", 6, 0, 0, 7, "Garnet Hall", "Red walls.", "E", chMask("E")),
		mkRoom("Z", 6, 1, 0, 8, "Hazel Room", "Nut shells.", "W", chMask("W")),
	}
	id, err := store.CreateMapSet(storage.MapSetInput{Name: "stretch", Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	// OBS's exact corridor on Garnet Hall's east face.
	to := storage.EdgeCell{Zone: "Z", X: 6, Y: 1}
	corridor := storage.MapEdge{MapSetID: id, Kind: storage.EdgeKindCorridor, Source: storage.EdgeSourceAutorecord, Passable: true,
		FromZone: "Z", FromX: 6, Dir: "E", Command: "e", EdgeAttrs: storage.EdgeAttrs{Weight: 1}}
	corridor.SetTo(&to)
	db := store.DB()
	if err := db.Where("map_set_id=? AND from_x=6 AND from_y=0 AND dir='E'", id).Delete(&storage.MapEdge{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&corridor).Error; err != nil {
		t.Fatal(err)
	}
	in := storage.ShiftRoomsInput{Zone: "Z", Dir: "E", Distance: 3,
		Rooms: []storage.ZoneCoord{{X: 0, Y: 1}, {X: 2, Y: 1}, {X: 4, Y: 1}, {X: 6, Y: 1}}}
	if _, found, err := store.ApplyTopologyOp(id, storage.TopologyOp{Kind: storage.TopoShiftRooms, Shift: &in}); err != nil || !found {
		t.Fatalf("shift found=%v err=%v", found, err)
	}
	idx := reloadIndex(t, store, id)
	idx.SetDoorOpenTemplate(RMUDSpec().DoorOpen)
	return idx
}

func TestStretchedPassagesRouteAsOneHopBothWays(t *testing.T) {
	idx := stretchedIndex(t)
	for _, tc := range []struct {
		name     string
		from, to Coord
		cmd      string
		cells    int
		door     bool
	}{
		{"plain east", Coord{"Z", 0, 0, 0}, Coord{"Z", 0, 4, 0}, "e", 4, false},
		{"plain west", Coord{"Z", 0, 4, 0}, Coord{"Z", 0, 0, 0}, "w", 4, false},
		{"near door east", Coord{"Z", 2, 0, 0}, Coord{"Z", 2, 4, 0}, "e", 4, true},
		{"near door west", Coord{"Z", 2, 4, 0}, Coord{"Z", 2, 0, 0}, "w", 4, true},
		{"far door east", Coord{"Z", 4, 0, 0}, Coord{"Z", 4, 4, 0}, "e", 4, true},
		{"far door west", Coord{"Z", 4, 4, 0}, Coord{"Z", 4, 0, 0}, "w", 4, true},
		{"corridor east", Coord{"Z", 6, 0, 0}, Coord{"Z", 6, 4, 0}, "e", 1, false},
		{"corridor west", Coord{"Z", 6, 4, 0}, Coord{"Z", 6, 0, 0}, "w", 4, false},
	} {
		res := idx.FindPath(tc.from, func(r *IndexRoom) bool { return r.Coord == tc.to })
		if !res.Reachable || len(res.Steps) != 1 {
			t.Fatalf("%s: %+v, want one hop", tc.name, res)
		}
		st := res.Steps[0]
		if st.To != tc.to || st.Command != tc.cmd || st.Cells != tc.cells || (st.OpenAction != "") != tc.door {
			t.Fatalf("%s: step %+v", tc.name, st)
		}
	}
}

func TestTrackerWalksAStretchedPassageGreenInOneStep(t *testing.T) {
	idx := stretchedIndex(t)
	for _, tc := range []struct {
		from, to               Coord
		dir, hint, desc, exits string
	}{
		{Coord{"Z", 0, 0, 0}, Coord{"Z", 0, 4, 0}, "E", "Basalt Room", "Black stone.", "W"},
		{Coord{"Z", 0, 4, 0}, Coord{"Z", 0, 0, 0}, "W", "Amber Hall", "Amber walls.", "E"},
		{Coord{"Z", 4, 0, 0}, Coord{"Z", 4, 4, 0}, "E", "Flint Room", "Sharp stones.", "W"},
		{Coord{"Z", 6, 0, 0}, Coord{"Z", 6, 4, 0}, "E", "Hazel Room", "Nut shells.", "W"},
		{Coord{"Z", 6, 4, 0}, Coord{"Z", 6, 0, 0}, "W", "Garnet Hall", "Red walls.", "E"},
	} {
		tr := NewTracker(idx)
		tr.Anchor(tc.from)
		tr.PushMove(tc.dir)
		pos, _ := tr.Reconcile(ev(tc.hint, tc.desc, tc.exits))
		if !pos.Valid || pos.Confidence != Green || pos.Coord != tc.to || tr.PendingCount() != 0 {
			t.Fatalf("%v %s → %+v, want green on %v", tc.from, tc.dir, pos, tc.to)
		}
	}
}
