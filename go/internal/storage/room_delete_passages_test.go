package storage

import (
	"reflect"
	"testing"
)

// An interior room (a crossroads) is deleted together with its passages: the
// grid faces it shared, a manual portal into it and one out of it. The count a
// confirm dialog shows is the passages a player sees (a two-way passage once);
// Undo puts every row back literally.
func TestDeleteInteriorRoomCountsItsPassagesAndUndoRestoresThem(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "cross", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 1, Hint: "North arm", Exits: "S", EDirs: `["S"]`, Doors: `[]`, Ch: 2},
		{Zone: "Z", X: 1, Y: 1, Hint: "Crossroads", Exits: "N S W", EDirs: `["N","S","W"]`, Doors: `[]`, Ch: 1 | 2 | 8},
		{Zone: "Z", X: 2, Y: 1, Hint: "South arm", Exits: "N", EDirs: `["N"]`, Doors: `[]`, Ch: 1},
		{Zone: "Z", X: 1, Y: 0, Hint: "West arm", Exits: "E", EDirs: `["E"]`, Doors: `[]`, Ch: 4},
		{Zone: "Far", X: 5, Y: 5, Hint: "Far hut", Exits: "", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	cross := EdgeCell{Zone: "Z", X: 1, Y: 1}
	far := EdgeCell{Zone: "Far", X: 5, Y: 5}
	for _, op := range []TopologyOp{
		{Kind: TopoCreatePortal, Zone: far.Zone, X: far.X, Y: far.Y, Portal: &PortalTarget{Zone: "Z", X: 1, Y: 1}, PortalCommand: "climb rope"},
		{Kind: TopoCreatePortal, Zone: "Z", X: 1, Y: 1, Portal: &PortalTarget{Zone: far.Zone, X: far.X, Y: far.Y}, PortalCommand: "enter hatch"},
	} {
		if _, found, err := store.ApplyTopologyOp(id, op); err != nil || !found {
			t.Fatalf("seed %s found=%v err=%v", op.Kind, found, err)
		}
	}
	edgesBefore, err := store.ListMapEdges(id)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.CountRoomPassages(id, cross)
	if err != nil {
		t.Fatal(err)
	}
	// As a player sees them: the way to each of three neighbours once (its
	// two directed rows are one passage), and the two portals.
	if n != 5 {
		t.Fatalf("passages = %d, want 5", n)
	}
	if n, err := store.CountRoomPassages(id, EdgeCell{Zone: "Z", X: 0, Y: 1}); err != nil || n != 1 {
		t.Fatalf("north arm passages = %d (%v), want 1", n, err)
	}
	if _, _, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoDeleteLeafRoom, Zone: "Z", X: 1, Y: 1}); err == nil {
		t.Fatal("the crossroads passed for a leaf")
	}
	before, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoDeleteRoom, Zone: "Z", X: 1, Y: 1})
	if err != nil || !found {
		t.Fatalf("delete found=%v err=%v", found, err)
	}
	if roomAt(t, store, id, "Z", 1, 1, 0) != nil {
		t.Fatal("room survived")
	}
	if n, err := store.CountRoomPassages(id, cross); err != nil || n != 0 {
		t.Fatalf("passages left after the delete = %d (%v)", n, err)
	}
	if applied, err := store.RestoreTopologyBefore(id, before); err != nil || !applied {
		t.Fatalf("undo applied=%v err=%v", applied, err)
	}
	edgesAfter, err := store.ListMapEdges(id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(edgeKeys(edgesBefore), edgeKeys(edgesAfter)) {
		t.Fatalf("undo did not restore the passages:\nbefore %v\nafter  %v", edgeKeys(edgesBefore), edgeKeys(edgesAfter))
	}
}

func edgeKeys(edges []MapEdge) map[string]bool {
	out := map[string]bool{}
	for _, e := range edges {
		to := ""
		if c, ok := e.To(); ok {
			to = c.Zone + ":" + string(rune('0'+c.X)) + string(rune('0'+c.Y))
		}
		out[e.Kind+"/"+e.Source+"/"+e.FromZone+":"+string(rune('0'+e.FromX))+string(rune('0'+e.FromY))+"/"+e.Dir+"/"+e.Command+"->"+to] = true
	}
	return out
}
