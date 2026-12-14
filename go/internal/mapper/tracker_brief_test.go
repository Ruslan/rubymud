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
}

// A brief block answering a command, in a cell no neighbour of which shares its
// name and exits: nothing moved, the position stands.
func TestTrackerBriefBlockAnsweringACommandWithNoTwinNextDoorStays(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 3, 0})
	tr.NoteCommand()
	pos, changed := tr.Reconcile(briefEv("Жмыхорная галерея", "W S"))
	wantAt(t, "brief block answering a command", pos, Green, Coord{"Г", 0, 3, 0})
	if changed {
		t.Errorf("a brief re-print in place must not report a change: %+v", pos)
	}
}

// A command the tracker does not know as a move (a flee, a portal word) carries
// the player into the next cell, which has the same name and exits; the brief
// block answers that command. In brief mode a look prints the full room, so such
// a block is almost always a move: it must not confirm "nothing moved" while a
// twin sits next door. It goes to the twin at 🟡, and a look settles it.
func TestTrackerBriefBlockAnsweringACommandNextToATwinDoesNotStay(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 1, 0})
	tr.NoteCommand() // «бежать»
	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "brief block next to a twin", pos, Yellow, Coord{"Г", 0, 2, 0})

	// The look shows the player really is in the twin: 🟢 there.
	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W"))
	wantAt(t, "look in the twin", pos, Green, Coord{"Г", 0, 2, 0})

	// Had the command not moved the player, the look relocates back.
	tr = NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 1, 0})
	tr.NoteCommand()
	tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "E W"))
	wantAt(t, "look in the cell the player never left", pos, Green, Coord{"Г", 0, 1, 0})
}

// The case that made it matter: Лес – Лес – a death trap. A flee from the first
// forest cell lands in the second; holding the first would let the death-trap
// guard judge "E" from there and pass a step that really walks into the trap.
// The twin need not be joined to the held cell by a recorded way: a flee or a
// portal goes where the map has no edge. Bare adjacency counts.
func TestTrackerBriefBlockAnsweringACommandSeesATwinWithNoRecordedWay(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Шуврий лес", "Ели стоят стеной.", "E W", 0),
		mkRoom("Г", 1, 0, 0, 2, "Шуврий лес", "Ели расступаются у обрыва.", "E W", 0), // south, no N/S exits
	}))
	tr.Anchor(Coord{"Г", 0, 0, 0})
	tr.NoteCommand()
	pos, _ := tr.Reconcile(briefEv("Шуврий лес", "E W"))
	wantAt(t, "brief block next to an unjoined twin", pos, Yellow, Coord{"Г", 1, 0, 0})
}

// The twin can be the cell the last step just left: a flee straight back.
// Unlike a look reprinting the arrival block, that cell is not off limits.
func TestTrackerBriefFleeBackIntoTheCellJustLeft(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 1, 0})
	walkBrief(t, tr, "E", "Жмыхорная галерея", "E W", Coord{"Г", 0, 2, 0})
	tr.NoteCommand() // «бежать», back west
	pos, _ := tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "flee back into the cell just left", pos, Yellow, Coord{"Г", 0, 1, 0})
}

// Two twins next door: the block fits either, so the position holds the cell
// at 🟡 ambiguous — never 🟢 on it, never a pick of one twin.
func TestTrackerBriefBlockAnsweringACommandBetweenTwoTwinsIsAmbiguous(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Шуврий лес", "Ели стоят стеной.", "E W", 0),
		mkRoom("Г", 0, 1, 0, 2, "Шуврий лес", "Ели шумят над головой.", "E W", 0),
		mkRoom("Г", 0, 2, 0, 3, "Шуврий лес", "Ели расступаются у обрыва.", "E W", 0),
	}))
	tr.Anchor(Coord{"Г", 0, 1, 0})
	tr.NoteCommand()
	pos, _ := tr.Reconcile(briefEv("Шуврий лес", "E W"))
	wantAt(t, "brief block between two twins", pos, Yellow, Coord{"Г", 0, 1, 0})
	if !strings.Contains(pos.Reason, "ambiguous") {
		t.Errorf("reason = %q, want the ambiguous one", pos.Reason)
	}
}

func TestTrackerBriefFleeIntoATwinKeepsTheDeathTrapGuardRight(t *testing.T) {
	tr := NewTracker(buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 0, 0, 1, "Шуврий лес", "Ели стоят стеной.", "E W", 0),
		mkRoom("Г", 0, 1, 0, 2, "Шуврий лес", "Ели расступаются у обрыва.", "E W", 0),
		mkRoom("Г", 0, 2, 0, 3, "Жмыхорный обрыв", "Под ногами пустота.", "W", 0, withDT()),
	}))
	tr.Anchor(Coord{"Г", 0, 0, 0})
	tr.NoteCommand() // «бежать»
	tr.Reconcile(briefEv("Шуврий лес", "E W"))
	j, ok := tr.StepTargetsByLikelihood("E")
	if !ok || len(j.Likely) != 1 || j.Likely[0] != (Coord{"Г", 0, 2, 0}) {
		t.Fatalf("after the flee, step E judged as %+v ok=%v, want the trap as its likely target", j, ok)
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

// The guess outlives brief steps: a recall into an unmapped twin of a room
// unique on the map has neighbours with the same names and exits as the mapped
// one's, so steps that agree prove nothing. The position stays 🟡 until a look
// confirms it, and a brief re-print in place keeps the guess too.
func TestTrackerBriefGuessHoldsThroughBriefStepsUntilALook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})
	tr.Reconcile(briefEv("Сторожка шуврина", "E"))

	tr.NoteCommand()
	pos, _ := tr.Reconcile(briefEv("Сторожка шуврина", "E")) // a re-print in place
	wantAt(t, "brief re-print of the guess", pos, Yellow, Coord{"Г", 0, 0, 0})

	tr.PushMove("E")
	pos, _ = tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "brief step from the guess", pos, Yellow, Coord{"Г", 0, 1, 0})
	if !strings.Contains(pos.Reason, "look to confirm") {
		t.Errorf("reason = %q, want it to ask for a look", pos.Reason)
	}
	tr.PushMove("E")
	pos, _ = tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
	wantAt(t, "second brief step from the guess", pos, Yellow, Coord{"Г", 0, 2, 0})

	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W"))
	wantAt(t, "look confirming the guessed walk", pos, Green, Coord{"Г", 0, 2, 0})

	// Confirmed, brief steps go green again.
	walkBrief(t, tr, "E", "Жмыхорная галерея", "W S", Coord{"Г", 0, 3, 0})
}

// The guess survives a brief re-print in place before the look confirms it.
// A dark room or a pipe corridor shows no name: it confirms nothing, so the
// guess passes through it and the brief step after it is still 🟡.
func TestTrackerBriefGuessHoldsThroughAHintlessRoom(t *testing.T) {
	for _, hintless := range []RoomEvent{{Exits: "E W", Obscured: true}, {Exits: "E W"}} {
		tr := NewTracker(briefGalleryIndex())
		tr.Anchor(Coord{"Г", 1, 3, 0})
		tr.Reconcile(briefEv("Сторожка шуврина", "E"))

		tr.PushMove("E")
		pos, _ := tr.Reconcile(hintless)
		wantAt(t, "hint-less room after the guess", pos, Yellow, Coord{"Г", 0, 1, 0})

		tr.PushMove("E")
		pos, _ = tr.Reconcile(briefEv("Жмыхорная галерея", "E W"))
		wantAt(t, "brief step after the hint-less room", pos, Yellow, Coord{"Г", 0, 2, 0})
		if !strings.Contains(pos.Reason, "look to confirm") {
			t.Errorf("reason = %q, want it to ask for a look", pos.Reason)
		}
		tr.NoteLook()
		pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Под ногами хрустят осколки шуврьего стекла.", "E W"))
		wantAt(t, "look confirming the walk", pos, Green, Coord{"Г", 0, 2, 0})
	}
}

func TestTrackerBriefGuessSurvivesARePrintBeforeTheLook(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 1, 3, 0})
	tr.Reconcile(briefEv("Сторожка шуврина", "E"))
	tr.NoteCommand()
	tr.Reconcile(briefEv("Сторожка шуврина", "E"))
	tr.NoteLook()
	pos, _ := tr.Reconcile(ev("Сторожка шуврина", "Тесная сторожка, пахнет жмыхорой.", "E"))
	wantAt(t, "look after a re-print of the guess", pos, Green, Coord{"Г", 0, 0, 0})
}

// A look after brief steps, on a cell whose stored description is outdated:
// name and exits agree, the description does not. Full mode walking in holds
// such a cell at 🟡 "map may be outdated"; so does the look here, instead of 🔴.
func TestTrackerLookAfterBriefStepsOnAnOutdatedDescriptionIsYellow(t *testing.T) {
	tr := NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 2, 0})
	walkBrief(t, tr, "E", "Жмыхорная галерея", "W S", Coord{"Г", 0, 3, 0})
	tr.NoteLook()
	pos, _ := tr.Reconcile(ev("Жмыхорная галерея", "Лестницу из зябрины недавно разобрали на дрова.", "W S"))
	wantAt(t, "look on an outdated description", pos, Yellow, Coord{"Г", 0, 3, 0})
	if !pos.EventDescribesCell || !strings.Contains(pos.Reason, "map may be outdated") {
		t.Fatalf("outdated look = %+v, want it to describe the cell and say the map may be outdated", pos)
	}
	// The same look after a full-mode arrival is not this case (unchanged).
	tr = NewTracker(briefGalleryIndex())
	tr.Anchor(Coord{"Г", 0, 2, 0})
	tr.PushMove("E")
	tr.Reconcile(ev("Жмыхорная галерея", "Галерея кончается лестницей из зябрины.", "W S"))
	tr.NoteLook()
	pos, _ = tr.Reconcile(ev("Жмыхорная галерея", "Лестницу из зябрины недавно разобрали на дрова.", "W S"))
	if pos.Confidence != Red {
		t.Fatalf("full-mode look on another description = %+v, want red as before", pos)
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

// The scan probe asks which exits the live room shows; after a brief step
// through an open hatch that answer comes from the brief block.
func TestObservedMutableExitVariantReadsABriefBlock(t *testing.T) {
	withMutable := func(r *storage.Room) { r.MutableExits = `["D"]` }
	idx := buildTestIndex(1, []storage.Room{
		mkRoom("Г", 0, 1, 0, 2, "Склад жмыхоры", "Ящики жмыхоры стоят до потолка, в полу люк.", "W", 0, withMutable),
	})
	room := idx.Room(Coord{"Г", 0, 1, 0})
	added, removed, ok := room.ObservedMutableExitVariant(briefEv("Склад жмыхоры", "W D"))
	if !ok || len(added) != 1 || added[0] != "D" || len(removed) != 0 {
		t.Fatalf("brief block through the hatch: added=%v removed=%v ok=%v", added, removed, ok)
	}
	if _, _, ok := room.ObservedMutableExitVariant(ev("Склад жмыхоры", "Ящики жмыхоры стоят до потолка, в полу люк.", "W D")); !ok {
		t.Fatal("a full block through the hatch is still read as before")
	}
	if _, _, ok := room.ObservedMutableExitVariant(briefEv("Сторожка шуврина", "W D")); ok {
		t.Fatal("a brief block of another name is no variant")
	}
}
