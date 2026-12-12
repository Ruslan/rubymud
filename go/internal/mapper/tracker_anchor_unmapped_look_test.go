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
// The rule now, one for every anchor: the first reply to a look command (one
// the room format names, see ProfileSpec.LookCommands) after an anchor on an
// unmapped cell is that cell's block, unless a recorded room carries it (then
// it is evidence of that room). The position stays yellow and describes the
// cell, so Record room can write it — after showing it in its preview.
func TestTrackerLookAfterAnchorOnUnmappedCellKeepsPosition(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{}))
	tr.Anchor(Coord{"Z", 0, 0, 0})

	tr.NoteLook()
	pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
	if !pos.Valid || pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("look after anchoring on an unmapped cell = %+v, want the anchored cell kept (yellow, describing the cell)", pos)
	}

	// The block is now the cell's own: a second look is "the same block again".
	tr.NoteLook()
	if pos, _ = tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W")); pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("second look = %+v, want the anchored cell kept", pos)
	}
}

// Only a look's reply, only the first, and only a block no recorded room
// carries.
func TestTrackerAnchorOnUnmappedCellAdoptsOnlyALookReply(t *testing.T) {
	unmapped := func() *Tracker {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		return tr
	}
	t.Run("a push is not a look", func(t *testing.T) {
		tr := unmapped()
		if pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W")); pos.Confidence != Red {
			t.Fatalf("unasked block after an unmapped anchor = %+v, want lost (nothing explains a move)", pos)
		}
	})
	t.Run("chat answered by a pushed room is not a look", func(t *testing.T) {
		tr := unmapped()
		tr.NoteCommand() // chat, an action: not one of the format's look commands
		if pos, _ := tr.Reconcile(ev("Чужая келья", "келья, куда увёл проводник", "N")); pos.Confidence != Red {
			t.Fatalf("pushed room after chat = %+v, want lost: only a look's reply names the anchored cell", pos)
		}
	})
	t.Run("only the first look", func(t *testing.T) {
		tr := unmapped()
		tr.NoteLook()
		tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
		tr.NoteLook()
		if pos, _ := tr.Reconcile(ev("Другая келья", "совсем иная келья", "E")); pos.Confidence != Red {
			t.Fatalf("a different room on the next look = %+v, want lost", pos)
		}
	})
	t.Run("a look spent by a move is not outstanding", func(t *testing.T) {
		tr := unmapped()
		tr.NoteLook()
		tr.PushMove("E")
		tr.CancelHead() // refused
		if pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W")); pos.Confidence != Red {
			t.Fatalf("block after look+move = %+v, want lost: the move's reply came after the look's", pos)
		}
	})
	t.Run("a room the map holds elsewhere is not the new cell", func(t *testing.T) {
		twinA := mkRoom("Z", 5, 5, 0, 1, "Келья-близнец", "одна из двух", "N", 0)
		twinB := mkRoom("Z", 7, 7, 0, 2, "Келья-близнец", "одна из двух", "N", 0)
		tr := NewTracker(buildTestIndex(1, []storage.Room{twinA, twinB}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteLook()
		if pos, _ := tr.Reconcile(ev("Келья-близнец", "одна из двух", "N")); pos.Confidence != Red {
			t.Fatalf("look printing a mapped twin after an unmapped anchor = %+v, want lost as before", pos)
		}
	})
	t.Run("a mapped cell explains it first", func(t *testing.T) {
		east := mkRoom("Z", 0, 1, 0, 1, "Соседняя келья", "келья за стеной", "W", 0)
		tr := NewTracker(buildTestIndex(1, []storage.Room{east}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteLook()
		if pos, _ := tr.Reconcile(ev("Соседняя келья", "келья за стеной", "W")); pos.Coord != (Coord{"Z", 0, 1, 0}) {
			t.Fatalf("look matching the mapped neighbour = %+v, want the neighbour (the map's evidence comes first, as before)", pos)
		}
	})
}

// Formerly TestTrackerAnchorForgetsTheLastLook, which required that text seen
// at the cell left behind never describe a newly anchored unmapped cell. That
// guarantee is dropped on purpose: it made a player who corrects a wrong
// position on new ground without moving (anchor, look, anchor elsewhere, look)
// lose the position and the ability to record, and it depended on which block
// the tracker happened to remember (a second anchor in a row erased it). A fresh
// look reply after an explicit anchor is the player's own statement of where
// that text is, not stale text; nothing is written until Record room shows the
// room in its preview. Text a recorded room carries still never moves to the
// anchored cell, and a block that answers no look is still not adopted.
func TestTrackerReanchorOnUnmappedCellAdoptsTheNextLookReply(t *testing.T) {
	block := ev("Тестовая кладовая", "уютное пространство", "N")
	held := func(t *testing.T, pos Position, at Coord) {
		t.Helper()
		if pos.Confidence != Yellow || pos.Coord != at || !pos.EventDescribesCell {
			t.Fatalf("look after the re-anchor = %+v, want the block adopted at %v (yellow, describing the cell)", pos, at)
		}
	}
	t.Run("after a step onto new ground", func(t *testing.T) {
		tr := NewTracker(linearIndex())
		tr.Anchor(Coord{"Z", 2, 0, 0})
		tr.PushMove("S")
		tr.Reconcile(block) // unmapped (3,0): yellow, this block remembered
		tr.Anchor(Coord{"Z", 9, 9, 0})
		tr.NoteLook()
		pos, _ := tr.Reconcile(block)
		held(t, pos, Coord{"Z", 9, 9, 0})
	})
	t.Run("single re-anchor", func(t *testing.T) {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteLook()
		tr.Reconcile(block)
		tr.Anchor(Coord{"Z", 4, 4, 0})
		tr.NoteLook()
		pos, _ := tr.Reconcile(block)
		held(t, pos, Coord{"Z", 4, 4, 0})
	})
	t.Run("double anchor", func(t *testing.T) {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteLook()
		tr.Reconcile(block)
		tr.Anchor(Coord{"Z", 4, 4, 0})
		tr.Anchor(Coord{"Z", 6, 6, 0})
		tr.NoteLook()
		pos, _ := tr.Reconcile(block)
		held(t, pos, Coord{"Z", 6, 6, 0})
	})
	t.Run("not on a reply to something else", func(t *testing.T) {
		tr := NewTracker(buildTestIndex(1, []storage.Room{}))
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.NoteLook()
		tr.Reconcile(block)
		tr.Anchor(Coord{"Z", 4, 4, 0})
		tr.NoteCommand()
		if pos, _ := tr.Reconcile(block); pos.Confidence != Red {
			t.Fatalf("non-look reply after a re-anchor = %+v, want lost", pos)
		}
	})
}
