package mapper

import (
	"testing"
	"time"

	"rubymud/go/internal/storage"
)

// A look is answered by a room block, always and in order. A server that is
// still processing earlier commands answers it late: a field log has look
// replies 3.0–4.7 s after the look, with a tail to ~10 s, each queued behind a
// batch of the player's own earlier commands. Read with the three-second window
// of an ordinary command, such a reply looked like a block nobody asked for, the
// current cell was left out of every search, and the look lost the position (🔴)
// or moved it into an identical room next door. These tests pin that a command
// the room format names as a look stays outstanding until a block answers it,
// up to lookAnswerWindow counted from the look itself, while any other command
// keeps lookReplyWindow.

func TestTrackerLookAnsweredLateKeepsPositionBesideIdenticalNeighbour(t *testing.T) {
	tr := NewTracker(identicalCorridorIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteLook()
	clock.advance(4500 * time.Millisecond) // queued behind earlier commands

	pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("late look reply beside an identical neighbour = %+v, want 🟢 on the current cell", pos)
	}
}

func TestTrackerLookAnsweredLateKeepsPositionWithDistantTwin(t *testing.T) {
	// No neighbour matches and the fingerprint is not unique (a twin far away):
	// read as an unexplained push the block was a "true loss".
	tr := NewTracker(twinCellIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 1, 0})
	tr.NoteLook()
	clock.advance(9 * time.Second)

	pos, _ := tr.Reconcile(ev("Тестовая келья", "аскетичная келья", "W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("late look reply with a distant twin = %+v, want 🟢 on the current cell", pos)
	}
}

func TestTrackerLookAnswerWindowIsBounded(t *testing.T) {
	// A look whose block never came (blinded, link stalled) does not hold the
	// position forever: past lookAnswerWindow a block is read as a move again.
	tr := NewTracker(identicalCorridorIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteLook()
	clock.advance(lookAnswerWindow + time.Millisecond)

	pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("block after the look answer window = %+v, want the move to the identical cell east", pos)
	}
}

func TestTrackerLateChatIsStillNotALook(t *testing.T) {
	// Only a look is sure to be answered by a block. Chat or an action sent four
	// seconds ago keeps the ordinary window: a block now is a move.
	tr := NewTracker(identicalCorridorIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteCommand()
	clock.advance(4500 * time.Millisecond)

	pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("block 4.5 s after chat = %+v, want the move to the identical cell east", pos)
	}
}

func TestTrackerLateLookIsSpentByTheFirstBlock(t *testing.T) {
	// The look is answered by ONE block. A second identical block after it (the
	// leader dragged the player next door) answers nothing and is a move.
	tr := NewTracker(identicalCorridorIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteLook()
	clock.advance(5 * time.Second)
	if pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W")); pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("precondition: the late look = %+v", pos)
	}
	pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("block after the look was answered = %+v, want the move east", pos)
	}
}

func TestTrackerStaleLookDoesNotOutliveItsWindowThroughChat(t *testing.T) {
	// The look was answered by a line, not a room (asleep, blind): no block ever
	// spends it. Chat sent afterwards must not keep it alive: its bound counts
	// from the look, so 16 s later a block 6 s after the chat is read with the
	// chat's ordinary window — as the move it is.
	tr := NewTracker(identicalCorridorIndex())
	clock := withFakeClock(tr)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteLook()
	clock.advance(10 * time.Second)
	tr.NoteCommand() // chat
	clock.advance(6 * time.Second)

	pos, _ := tr.Reconcile(ev("Коридор", "коридор в копоти", "E W"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 1, 0}) {
		t.Fatalf("push 16 s after a block-less look = %+v, want the move to the identical cell east", pos)
	}
}

func TestTrackerAnchorForgetsALookSentBeforeIt(t *testing.T) {
	// A look sent before the anchor (and answered by no block) is not a look at
	// the anchored cell: after "I'm here" on an unmapped cell, chat and a pushed
	// room must not pass for the look the adoption rule waits for.
	tr := NewTracker(buildTestIndex(1, []storage.Room{}))
	clock := withFakeClock(tr)
	tr.NoteLook()
	clock.advance(time.Second)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	clock.advance(time.Second)
	tr.NoteCommand() // chat
	clock.advance(time.Second)

	if pos, _ := tr.Reconcile(ev("Чужая келья", "келья, куда увёл проводник", "N")); pos.Confidence != Red {
		t.Fatalf("pushed room after an anchor that followed a look = %+v, want lost: only a look sent after the anchor names the cell", pos)
	}
}
