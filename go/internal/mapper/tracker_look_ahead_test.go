package mapper

import (
	"testing"
	"time"

	"rubymud/go/internal/storage"
)

// A look whose room has not come back yet when a step is sent ("см", then a
// walk's step a moment later): replies come in order, so the next block is the
// look's, and the step's comes after it.

// pierRowIndex is an invented pier: (0,0) a corner, then (1,0) and (2,0) word
// for word the same room, then (3,0) the pier's end.
func pierRowIndex() *Index {
	return buildTestIndex(1, []storage.Room{
		mkRoom("П", 0, 0, 0, 1, "Шаткий настил", "Доски скрипят над водой.", "S W", 0),
		mkRoom("П", 1, 0, 0, 2, "Длинный настил", "Мокрые доски уходят вдаль.", "N S", 0),
		mkRoom("П", 2, 0, 0, 3, "Длинный настил", "Мокрые доски уходят вдаль.", "N S", 0),
		mkRoom("П", 3, 0, 0, 4, "Конец настила", "Дальше только вода.", "N W", 0),
	})
}

func TestTrackerLookSentBeforeAStepIsNotTakenForTheStep(t *testing.T) {
	first, second := Coord{"П", 1, 0, 0}, Coord{"П", 2, 0, 0}
	look := RoomEvent{Hint: "Длинный настил", Desc: "Мокрые доски уходят вдаль.", Exits: "N S"}

	// Brief mode: the look prints the full room, the step a brief one.
	tr := NewTracker(pierRowIndex())
	tr.Anchor(first)
	tr.NoteLook()
	tr.PushMove("S")
	pos, _ := tr.Reconcile(look)
	wantAt(t, "the look's reply", pos, Green, first)
	if tr.PendingCount() != 1 {
		t.Fatalf("the look's reply consumed the step: pending=%d", tr.PendingCount())
	}
	pos, _ = tr.Reconcile(briefEv("Длинный настил", "N S"))
	wantAt(t, "the step's brief block", pos, Green, second)

	// Full mode: both replies are full and identical; order alone decides.
	tr = NewTracker(pierRowIndex())
	tr.Anchor(first)
	tr.NoteLook()
	tr.PushMove("S")
	pos, _ = tr.Reconcile(look)
	wantAt(t, "full mode: the look's reply", pos, Green, first)
	pos, _ = tr.Reconcile(look)
	wantAt(t, "full mode: the step's block", pos, Green, second)
}

// A look answered before the step was sent leaves nothing outstanding: the
// next block is the step's.
func TestTrackerLookAnsweredBeforeTheStepDoesNotHoldIt(t *testing.T) {
	tr := NewTracker(pierRowIndex())
	tr.Anchor(Coord{"П", 1, 0, 0})
	tr.NoteLook()
	tr.Reconcile(RoomEvent{Hint: "Длинный настил", Desc: "Мокрые доски уходят вдаль.", Exits: "N S"})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(briefEv("Длинный настил", "N S"))
	wantAt(t, "the step", pos, Green, Coord{"П", 2, 0, 0})
}

// A block that cannot be the look's reply (another room) is decided as
// before: the step's own block, the look having printed nothing.
func TestTrackerLookAheadIgnoresABlockOfAnotherRoom(t *testing.T) {
	tr := NewTracker(pierRowIndex())
	tr.Anchor(Coord{"П", 2, 0, 0})
	tr.NoteLook()
	tr.PushMove("S")
	pos, _ := tr.Reconcile(briefEv("Конец настила", "N W"))
	wantAt(t, "the step's block", pos, Green, Coord{"П", 3, 0, 0})
	if tr.PendingCount() != 0 {
		t.Fatalf("pending = %d", tr.PendingCount())
	}
}

// pierClock is pierRowIndex with a controlled clock.
func pierClock() (*Tracker, *time.Time) {
	now := time.Unix(5000, 0)
	tr := NewTracker(pierRowIndex())
	tr.SetClock(func() time.Time { return now })
	return tr, &now
}

// A look the server answers with a refusal line (asleep: no room is printed)
// is answered by that line. It must not stay outstanding and claim the next
// step's block — in full mode a word-for-word copy of the cell, which would
// leave the position green one cell behind.
func TestTrackerLookRefusedWithoutARoomDoesNotClaimTheNextStep(t *testing.T) {
	tr, now := pierClock()
	tr.Anchor(Coord{"П", 1, 0, 0})
	tr.NoteLook()
	tr.CancelHead() // the refusal line, nothing queued
	*now = now.Add(2 * time.Second)
	tr.NoteCommand() // waking up, standing
	tr.PushMove("S")
	pos, _ := tr.Reconcile(RoomEvent{Hint: "Длинный настил", Desc: "Мокрые доски уходят вдаль.", Exits: "N S"})
	wantAt(t, "the step's full block", pos, Green, Coord{"П", 2, 0, 0})
	if tr.PendingCount() != 0 {
		t.Fatalf("the step is still queued: %d", tr.PendingCount())
	}
}

// A look that went unanswered expires like any look: a block long after it
// is no longer its reply, so a stale step queued behind it is cleared by a
// fresh look the usual way (reconcile step 5d) instead of staying queued.
func TestTrackerLookAheadExpiresWithItsLook(t *testing.T) {
	tr, now := pierClock()
	tr.Anchor(Coord{"П", 2, 0, 0})
	tr.NoteLook() // printed nothing
	*now = now.Add(time.Second)
	tr.PushMove("S") // refused in words the format does not know
	*now = now.Add(time.Minute)
	tr.NoteLook()
	pos, _ := tr.Reconcile(RoomEvent{Hint: "Длинный настил", Desc: "Мокрые доски уходят вдаль.", Exits: "N S"})
	wantAt(t, "a fresh look a minute later", pos, Green, Coord{"П", 2, 0, 0})
	if tr.PendingCount() != 0 {
		t.Fatalf("the stale step is still queued: %d", tr.PendingCount())
	}
	// A look answered late but within its window still holds the step.
	tr, now = pierClock()
	tr.Anchor(Coord{"П", 2, 0, 0})
	tr.NoteLook()
	*now = now.Add(time.Second)
	tr.PushMove("S")
	*now = now.Add(8 * time.Second)
	pos, _ = tr.Reconcile(RoomEvent{Hint: "Длинный настил", Desc: "Мокрые доски уходят вдаль.", Exits: "N S"})
	wantAt(t, "a late look reply", pos, Green, Coord{"П", 2, 0, 0})
	if tr.PendingCount() != 1 {
		t.Fatalf("a look answered within its window lost the step: pending=%d", tr.PendingCount())
	}
}
