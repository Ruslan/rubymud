package storage

import "testing"

// A room's screen position is part of the room: deleting the room must take
// its room_layouts row in the same transaction, and Undo must put it back
// exactly. A row left behind is invisible, still reserves its display cell in
// idx_room_layouts_display, and is inherited by any later room created at the
// same logical coordinate.
func layoutLineSet(t *testing.T, store *Store) int64 {
	t.Helper()
	id, err := store.CreateMapSet(MapSetInput{Name: "line", Rooms: []Room{
		{Zone: "Z", X: 0, Hint: "Gate", Exits: "S", EDirs: `["S"]`, Doors: `[]`, Ch: 2},
		{Zone: "Z", X: 1, Hint: "Hall", Exits: "N S", EDirs: `["N","S"]`, Doors: `[]`, Ch: 3},
		{Zone: "Z", X: 2, Hint: "Nook", Exits: "N", EDirs: `["N"]`, Doors: `[]`, Ch: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func layoutTestRevision(t *testing.T, store *Store, id int64) int64 {
	t.Helper()
	set, err := store.GetMapSet(id)
	if err != nil {
		t.Fatal(err)
	}
	return set.TopologyRevision
}

func layoutRows(t *testing.T, store *Store, id int64) []RoomLayout {
	t.Helper()
	got, err := store.ListRoomLayouts(id, "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDeleteRoomTakesItsScreenPositionAndUndoRestoresIt(t *testing.T) {
	for _, kind := range []TopologyOpKind{TopoDeleteLeafRoom, TopoDeleteRoom} {
		t.Run(string(kind), func(t *testing.T) {
			store := newMapperTestStore(t)
			id := layoutLineSet(t, store)
			if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 2, DisplayX: 2, DisplayY: 5, Pinned: true}}); err != nil {
				t.Fatal(err)
			}
			want := layoutRows(t, store, id)
			if len(want) != 1 {
				t.Fatalf("seed layouts=%#v", want)
			}

			before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: kind, Zone: "Z", X: 2})
			if err != nil || !found {
				t.Fatalf("delete found=%v err=%v", found, err)
			}
			if got := layoutRows(t, store, id); len(got) != 0 {
				t.Fatalf("screen position survived its room: %#v", got)
			}

			if applied, err := store.RestoreTopologyBeforeAtRevision(id, before, before.Revision+1); err != nil || !applied {
				t.Fatalf("undo applied=%v err=%v", applied, err)
			}
			got := layoutRows(t, store, id)
			if len(got) != 1 || got[0].DisplayX != 2 || got[0].DisplayY != 5 || !got[0].Pinned || got[0].UpdatedAt != want[0].UpdatedAt {
				t.Fatalf("undo restored layouts=%#v, want %#v", got, want)
			}
		})
	}
}

// The orphan's display cell must be free again after the delete: placing
// another room there is a legitimate screen move, not a collision.
func TestDeletedRoomReleasesItsDisplayCell(t *testing.T) {
	store := newMapperTestStore(t)
	id := layoutLineSet(t, store)
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 2, DisplayX: 2, DisplayY: 5}}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoDeleteLeafRoom, Zone: "Z", X: 2}); err != nil || !found {
		t.Fatalf("delete found=%v err=%v", found, err)
	}
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 0, DisplayX: 2, DisplayY: 5}}); err != nil {
		t.Fatalf("display cell still reserved by the deleted room: %v", err)
	}
}

// A later room at the deleted room's logical coordinate is a different room:
// it must show at its own logical cell, not at the dead room's placement.
func TestRoomRecreatedAtDeletedCoordinateDoesNotInheritPlacement(t *testing.T) {
	store := newMapperTestStore(t)
	id := layoutLineSet(t, store)
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 2, DisplayX: 2, DisplayY: 5}}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoDeleteLeafRoom, Zone: "Z", X: 2}); err != nil || !found {
		t.Fatalf("delete found=%v err=%v", found, err)
	}
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Z", X: 2, Fields: RoomFields{Hint: strPtr("Other")}}); err != nil || !found {
		t.Fatalf("upsert found=%v err=%v", found, err)
	}
	slim, err := store.ListSlimRooms(id, "Z")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range slim {
		if r.X == 2 && r.PX != nil {
			t.Fatalf("new room inherited the deleted room's screen position: px=%d py=%d", *r.PX, *r.PY)
		}
	}
}
