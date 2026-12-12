package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// Found by the from-scratch demo (e2e/mapper-demo.spec.ts). On an empty map
// set the player says "I'm here" (Anchor on an unmapped cell: yellow) and then
// looks, as the disabled Record room button's tooltip tells them to ("no live
// room received yet — look at the room first"). The look reprints the room the
// player is standing in; Anchor had cleared lastFP and the cell holds no room,
// so nothing matched and the position was lost (red): Record room was refused
// with "position lost" and the map could not be started without anchoring
// again.
//
// The rule now: the first look after an anchor on an unmapped cell that
// nothing in the map explains is the anchored room's own block. The position
// stays (yellow, describing the cell, so Record room can write it), and the
// block is remembered like any block that put us on a cell.
func TestTrackerLookAfterAnchorOnUnmappedCellKeepsPosition(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{}))
	tr.Anchor(Coord{"Z", 0, 0, 0})

	tr.NoteCommand() // "look"
	pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
	if !pos.Valid || pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("look after anchoring on an unmapped cell = %+v, want the anchored cell kept (yellow, describing the cell)", pos)
	}

	// The block is now the cell's own: a second look is "the same block again".
	tr.NoteCommand()
	if pos, _ = tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W")); pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("second look = %+v, want the anchored cell kept", pos)
	}
}

// The anchor stands in for one block only, and only for a look: a block the
// player did not ask for (following, a push) after the anchor is a move, and a
// look that prints a different room than the one already adopted is not this
// cell.
func TestTrackerAnchorOnUnmappedCellAdoptsOnlyTheFirstLook(t *testing.T) {
	t.Run("a push is not a look", func(t *testing.T) {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		if pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W")); pos.Confidence != Red {
			t.Fatalf("unasked block after an unmapped anchor = %+v, want lost (nothing explains a move)", pos)
		}
	})
	t.Run("only the first look", func(t *testing.T) {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteCommand()
		tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
		tr.NoteCommand()
		if pos, _ := tr.Reconcile(ev("Другая келья", "совсем иная келья", "E")); pos.Confidence != Red {
			t.Fatalf("a different room on the next look = %+v, want lost", pos)
		}
	})
	t.Run("a room the map holds elsewhere is not the new cell", func(t *testing.T) {
		twinA := mkRoom("Z", 5, 5, 0, 1, "Келья-близнец", "одна из двух", "N", 0)
		twinB := mkRoom("Z", 7, 7, 0, 2, "Келья-близнец", "одна из двух", "N", 0)
		tr := NewTracker(buildTestIndex(1, []storage.Room{twinA, twinB}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteCommand()
		if pos, _ := tr.Reconcile(ev("Келья-близнец", "одна из двух", "N")); pos.Confidence != Red {
			t.Fatalf("look printing a mapped twin after an unmapped anchor = %+v, want lost as before", pos)
		}
	})
	t.Run("a mapped cell explains it first", func(t *testing.T) {
		east := mkRoom("Z", 0, 1, 0, 1, "Соседняя келья", "келья за стеной", "W", 0)
		tr := NewTracker(buildTestIndex(1, []storage.Room{east}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteCommand()
		if pos, _ := tr.Reconcile(ev("Соседняя келья", "келья за стеной", "W")); pos.Coord != (Coord{"Z", 0, 1, 0}) {
			t.Fatalf("look matching the mapped neighbour = %+v, want the neighbour (the map's evidence comes first, as before)", pos)
		}
	})
}
