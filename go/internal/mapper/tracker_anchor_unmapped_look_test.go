package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// KNOWN DEFECT, found by the from-scratch demo (e2e/mapper-demo.spec.ts). On an
// empty map set the player says "I'm here" (Anchor on an unmapped cell: yellow)
// and then looks, as the disabled Record room button's tooltip tells them to
// ("no live room received yet — look at the room first"). The look reprints
// the room the player is standing in, but Anchor cleared lastFP and the cell
// holds no room, so nothing matches and the position is lost (red): Record
// room is now refused with "position lost", and the map cannot be started
// without anchoring again. Left for a design decision on what an anchor to an
// unmapped cell should remember; remove the Skip to reproduce.
func TestTrackerLookAfterAnchorOnUnmappedCellKeepsPosition(t *testing.T) {
	t.Skip("known defect: a look after anchoring on an unmapped cell loses the position")
	tr := NewTracker(buildTestIndex(1, []storage.Room{}))
	tr.Anchor(Coord{"Z", 0, 0, 0})

	tr.NoteCommand() // "look"
	pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
	if !pos.Valid || pos.Confidence == Red || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("look after anchoring on an unmapped cell = %+v, want the anchored cell kept (yellow)", pos)
	}
}
