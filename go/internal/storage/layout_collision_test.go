package storage

import (
	"errors"
	"testing"
)

// An explicit placement onto a cell another room already shows on is refused
// with a typed error naming the cell and its occupant, so the web layer can
// localize it.
func TestReconciliationPlacementOntoOccupiedCellIsTyped(t *testing.T) {
	store := newMapperTestStore(t)
	id := layoutLineSet(t, store)
	move := []LayoutMutation{{Cell: EdgeCell{"Z", 2, 0, 0}, Layout: &RoomLayout{DisplayX: 1}}}
	err := store.ValidateReconciliationPreview(id, EdgeCell{"Z", 0, 0, 0}, move)
	var collision *DisplayCollisionError
	if !errors.As(err, &collision) {
		t.Fatalf("preview err=%v, want DisplayCollisionError", err)
	}
	if collision.Display != (EdgeCell{"Z", 1, 0, 0}) || collision.OccupantHint != "Hall" {
		t.Fatalf("collision=%+v", collision)
	}
	rev := layoutTestRevision(t, store, id)
	_, err = store.ApplyReconciliation(id, ReconciliationInput{Source: EdgeCell{"Z", 2, 0, 0}, Dir: "N", Target: EdgeCell{"Z", 0, 0, 0}, Command: "N", Layouts: move, ExpectedRevision: rev})
	if !errors.As(err, &collision) || collision.OccupantHint != "Hall" {
		t.Fatalf("apply err=%v, want DisplayCollisionError naming Hall", err)
	}
	err = store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 2, DisplayX: 1}})
	if !errors.As(err, &collision) || collision.OccupantHint != "Hall" {
		t.Fatalf("upsert err=%v, want DisplayCollisionError naming Hall", err)
	}
}

// A room written at its LOGICAL coordinate (record, autorecord, MCP upsert) is
// never refused because another room is drawn there: presentation must not stop
// mapping. The resulting overlap is reported, not repaired, and it must not
// block an unrelated placement elsewhere in the same set.
func TestLegacyOverlapDoesNotBlockUnrelatedPlacement(t *testing.T) {
	store := newMapperTestStore(t)
	id := layoutLineSet(t, store)
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 2, DisplayX: 7, DisplayY: 0}}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoUpsertRoom, Zone: "Z", X: 7, Fields: RoomFields{Hint: strPtr("Late")}}); err != nil || !found {
		t.Fatalf("logical write refused for a presentation overlap: found=%v err=%v", found, err)
	}
	// Both rooms reach the canvas on the same display cell, which is what the
	// pane marks as an overlap.
	slim, err := store.ListSlimRooms(id, "Z")
	if err != nil {
		t.Fatal(err)
	}
	onCell := 0
	for _, r := range slim {
		dx := r.X
		if r.PX != nil {
			dx = *r.PX
		}
		if dx == 7 {
			onCell++
		}
	}
	if onCell != 2 {
		t.Fatalf("rooms shown on display (7,0,0)=%d, want 2: %+v", onCell, slim)
	}
	if got := layoutRows(t, store, id); len(got) != 1 || got[0].X != 2 || got[0].DisplayX != 7 {
		t.Fatalf("existing placement was moved: %#v", got)
	}

	rev := layoutTestRevision(t, store, id)
	move := []LayoutMutation{{Cell: EdgeCell{"Z", 0, 0, 0}, Layout: &RoomLayout{DisplayX: -3}}}
	if err := store.ValidateReconciliationPreview(id, EdgeCell{"Z", 1, 0, 0}, move); err != nil {
		t.Fatalf("unrelated preview blocked by legacy overlap: %v", err)
	}
	if _, err := store.ApplyReconciliation(id, ReconciliationInput{Source: EdgeCell{"Z", 0, 0, 0}, Dir: "S", Target: EdgeCell{"Z", 1, 0, 0}, Command: "S", Layouts: move, ExpectedRevision: rev}); err != nil {
		t.Fatalf("unrelated apply blocked by legacy overlap: %v", err)
	}
	if err := store.UpsertRoomLayouts(id, []RoomLayout{{Zone: "Z", X: 1, DisplayX: -4}}); err != nil {
		t.Fatalf("unrelated layout write blocked by legacy overlap: %v", err)
	}
}
