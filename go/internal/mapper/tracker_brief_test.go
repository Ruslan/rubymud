package mapper

import (
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

// RMUD's brief mode (краткий режим) prints a step's room as its name and exits
// only; a look still prints the whole room. These tests pin how the tracker reads
// such a block: its empty description is UNKNOWN, so it is matched on name and
// exits plus the movement context, and it never settles a position that name and
// exits cannot settle.

// briefGalleryIndex is an invented gallery: a gatehouse, two rooms with the same
// name and exits (different descriptions), a third of that name with other
// exits, and a yard south of it.
//
//	(0,0) Сторожка шуврина   (0,1) Жмыхорная галерея A   (0,2) Жмыхорная галерея B   (0,3) Жмыхорная галерея C
//	                                                                            (1,3) Зябринный двор
func briefGalleryIndex() *Index {
	return buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Сторожка шуврина", "Тесная сторожка, пахнет жмыхорой.", "E", 0),
		mkRoom("Г", 0, 1, 0, 2, "Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "E W", 0),
		mkRoom("Г", 0, 2, 0, 3, "Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W", 0),
		mkRoom("Г", 0, 3, 0, 4, "Жмыхорная галерея", "Галерея кончается лестницей из зябрины.", "W S", 0),
		mkRoom("Г", 1, 3, 0, 5, "Зябринный двор", "Посреди двора темнеет колодец, обвитый жмыхорой.", "N", 0),
	})
}

func briefEv(hint, exits string) RoomEvent {
	return RoomEvent{Hint: hint, Exits: exits, Brief: true}
}

func wantAt(t *testing.T, what string, pos Position, conf Confidence, c Coord) {
	t.Helper()
	if !pos.Valid || pos.Confidence != conf || pos.Coord != c {
		t.Fatalf("%s: position %+v, want %s at %v", what, pos, conf, c)
	}
}

func walkBrief(t *testing.T, tr *Tracker, dir, hint, exits string, want Coord) {
	t.Helper()
	tr.PushMove(dir)
	pos, _ := tr.Reconcile(briefEv(hint, exits))
	wantAt(t, "brief step "+dir+" into "+hint, pos, Green, want)
	if !pos.EventDescribesCell {
		t.Fatalf("brief step %s: the block describes the cell, got %+v", dir, pos)
	}
}

func TestTrackerBriefStepsFollowByNameAndExits(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 0, 0})
	// (0,1) and (0,2) are name+exits twins: only the step tells them apart, and it does.
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 1, 0})
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 2, 0})
	walkBrief(t, tr, "E", "Жмыхорная галерея", "W S", Coord{"Г", 0, 3, 0})
	walkBrief(t, tr, "S", "Зябринный двор", "N", Coord{"Г", 1, 3, 0})
	walkBrief(t, tr, "N", "Жмыхорная галерея", "(W) S", Coord{"Г", 0, 3, 0}) // a door marker is not identity
}

// The same steps as a FULL block with an empty description must not change: an
// empty Desc there means "this room has no description", and the rooms here all
// have one. Only Brief makes the description unknown.
func TestTrackerEmptyDescriptionWithoutBriefIsStillCompared(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 0, 0})
	tr.PushMove("E")
	pos, _ := tr.Reconcile(ev("Жмыхорная галерея", "", "E W"))
	if pos.Confidence == Green {
		t.Fatalf("a full block with an empty description matched a described room: %+v", pos)
	}
}

func TestTrackerBriefStepsAroundAFullLook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 0, 0})
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 1, 0})

	tr.NoteLook() // a look prints the full room even in brief mode
	pos, changed := tr.Reconcile(ev("Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "E W"))
	wantAt(t, "look after brief steps", pos, Green, Coord{"Г", 0, 1, 0})
	if changed {
		t.Errorf("a look in place must not report a change: %+v", pos)
	}

	// Brief again: a step without a description is not a mismatch with the full
	// block the position now rests on.
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 2, 0})
	walkBrief(t, tr, "W", "Жмыхорная галерея", "E W", Coord{"Г", 0, 1, 0})

	// A brief re-print answering a command keeps the position too.
	tr.NoteCommand()
	pos, changed = tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "brief block answering a command", pos, Green, Coord{"Г", 0, 1, 0})
	if changed {
		t.Errorf("a brief re-print in place must not report a change: %+v", pos)
	}
}

// A recall drops the player into one of two name+exits twins. The brief block
// cannot tell which: the tracker must not jump to either, and the look that
// follows relocates by its description.
func TestTrackerBriefRecallIntoTwinsWaitsForALook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})

	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W")) // the recall's room, nothing queued
	if pos.Confidence == Green {
		t.Fatalf("a brief block that fits two rooms went green: %+v", pos)
	}
	if pos.Coord == (Coord{"Г", 0, 1, 0}) || pos.Coord == (Coord{"Г", 0, 2, 0}) {
		t.Fatalf("a brief block that fits two rooms picked one of them: %+v", pos)
	}
	if pos.Reason != BriefLostReason {
		t.Errorf("reason = %q, want the brief-room reason", pos.Reason)
	}

	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W"))
	wantAt(t, "look after the recall", pos, Green, Coord{"Г", 0, 2, 0})

	walkBrief(t, tr, "W", "Жмыхорная галерея", "E W", Coord{"Г", 0, 1, 0})
}

func TestTrackerBriefWithNoPositionStaysUnknownUntilALook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	if pos.Valid || pos.Reason != BriefUnknownReason {
		t.Fatalf("an ambiguous brief block with no position = %+v, want unknown with the brief reason", pos)
	}
	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "E W"))
	wantAt(t, "look from an unknown position", pos, Green, Coord{"Г", 0, 1, 0})
}

// A brief block whose name and exits are unique in the map places a player who
// has no movement context, but only at 🟡: the map need not hold every room of
// that name. The look's full block turns it 🟢.
func TestTrackerBriefUniqueRoomIsYellowUntilALookConfirmsIt(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})

	pos, _ := tr.Reconcile(briefEv("Сторожка шуврина", "E"))
	wantAt(t, "brief block unique in the map", pos, Yellow, Coord{"Г", 0, 0, 0})
	if !strings.Contains(pos.Reason, "look to confirm") || !pos.EventDescribesCell {
		t.Fatalf("brief unique guess = %+v, want a reason asking for a look", pos)
	}

	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Сторожка шуврина", "Тесная сторожка, пахнет жмыхорой.", "E"))
	wantAt(t, "look confirming the brief guess", pos, Green, Coord{"Г", 0, 0, 0})
}

// The look disproves the guess: same name and exits, another description. That
// is a room the map does not have, not the guessed cell.
func TestTrackerBriefGuessDisprovedByTheLook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})
	tr.Reconcile(briefEv("Сторожка шуврина", "E"))

	tr.NoteLook()
	pos, _ := tr.Reconcile(ev("Сторожка шуврина", "Совсем другая сторожка, с очагом из зябрины.", "E"))
	if pos.Confidence != Red {
		t.Fatalf("a look that contradicts the brief guess = %+v, want red", pos)
	}
}

// The guess does not outlive a move: after a brief step from it, a look at the
// new cell is an ordinary look.
func TestTrackerBriefGuessIsSpentByTheNextBlock(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})
	tr.Reconcile(briefEv("Сторожка шуврина", "E"))
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 1, 0})
	if tr.briefGuess {
		t.Fatal("briefGuess survived a step")
	}
}

// Following someone (nothing queued) into one of two adjacent name+exits twins:
// hold the position at 🟡 rather than guess a side.
func TestTrackerBriefFollowBetweenTwinsDoesNotGuess(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "E W", 0),
		mkRoom("Г", 0, 1, 0, 2, "Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W", 0),
		mkRoom("Г", 0, 2, 0, 3, "Жмыхорная галерея", "Здесь пахнет шуврьим лаком.", "E W", 0),
	}))
	tr.Anchor(Coord{"Г", 0, 1, 0})
	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "following between twins", pos, Yellow, Coord{"Г", 0, 1, 0})
	if pos.EventDescribesCell {
		t.Errorf("an ambiguous brief block must not describe the held cell: %+v", pos)
	}
}

// Dead reckoning works as in full mode: a name that agrees with exits that do
// not is 🟡 on the predicted cell; a name that contradicts is the text veto.
func TestTrackerBriefStepMismatchesAsInFullMode(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 0, 0})
	tr.PushMove("E")
	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W U"))
	wantAt(t, "brief step with a new exit", pos, Yellow, Coord{"Г", 0, 1, 0})
	if len(pos.ExitsAddedLive) != 1 || pos.ExitsAddedLive[0] != "U" {
		t.Errorf("exit diff = %+v, want +U", pos)
	}

	tr = NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 0, 0})
	tr.PushMove("E")
	pos, _ = tr.Reconcile(briefEv("Зябринный двор", "N"))
	if pos.Confidence != Red {
		t.Fatalf("a brief step whose name contradicts the predicted cell = %+v, want red", pos)
	}
}

// A hatch marked mutable may be open in a brief step exactly as in a full one.
func TestTrackerBriefStepThroughAMutableExit(t *testing.T) {
	withMutable := func(r *storage.Room) { r.MutableExits = `["D"]` }
	tr := NewTracker(buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Сторожка шуврина", "Тесная сторожка, пахнет жмыхорой.", "E", 0),
		mkRoom("Г", 0, 1, 0, 2, "Склад жмыхоры", "Ящики жмыхоры стоят до потолка, в полу люк.", "W", 0, withMutable),
	}))
	tr.Anchor(Coord{"Г", 0, 0, 0})
	walkBrief(t, tr, "E", "Склад жмыхоры", "W D", Coord{"Г", 0, 1, 0})
}
