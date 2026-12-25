package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestCreateEmptyMapSetIsEditableAndEmpty(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateEmptyMapSet("  Fresh World  ")
	if err != nil {
		t.Fatalf("CreateEmptyMapSet: %v", err)
	}
	set, err := store.GetMapSet(id)
	if err != nil {
		t.Fatalf("GetMapSet: %v", err)
	}
	if set.Name != "Fresh World" || !set.Editable || set.ForkedFromID != nil || set.SourceArchive != "" {
		t.Fatalf("unexpected set: %+v", set)
	}
	if set.ZoneCount != 0 || set.RoomCount != 0 || set.SeamCount != 0 || set.ImportedAt == nil {
		t.Fatalf("an empty set must have no content and a creation time: %+v", set)
	}
	zones, err := store.ListZones(id)
	if err != nil || len(zones) != 0 {
		t.Fatalf("ListZones = %v, %v; want none", zones, err)
	}

	// The first room lands in the set itself: no copy-on-write fork is needed.
	hint, desc, exits := "Near the old well", "A muddy yard.", "east"
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Yard", Fields: RoomFields{Hint: &hint, Desc: &desc, Exits: &exits}}); err != nil || !found {
		t.Fatalf("upsert into empty set: found=%v err=%v", found, err)
	}
	rooms, err := store.ListRooms(id)
	if err != nil || len(rooms) != 1 || rooms[0].Hint != hint {
		t.Fatalf("rooms = %+v, %v", rooms, err)
	}
	sets, err := store.ListMapSets()
	if err != nil || len(sets) != 1 {
		t.Fatalf("ListMapSets = %+v, %v; want exactly the one set (no fork)", sets, err)
	}
}

func TestCreateEmptyMapSetRejectsBadNames(t *testing.T) {
	store := newMapperTestStore(t)
	for _, name := range []string{"", "   ", "bad\x07name", strings.Repeat("я", 257)} {
		if _, err := store.CreateEmptyMapSet(name); !errors.Is(err, ErrInvalidMapSetName) {
			t.Errorf("CreateEmptyMapSet(%q) err = %v, want ErrInvalidMapSetName", name, err)
		}
	}
	if sets, _ := store.ListMapSets(); len(sets) != 0 {
		t.Fatalf("a refused name must not create a set: %+v", sets)
	}
}
