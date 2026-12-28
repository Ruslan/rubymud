package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// A map-walk hop across a seam or a portal is not a grid step, so it is not in
// the FIFO; ExpectLanding tells the tracker where it lands. These tests pin how
// the block after it is read.

// hopCoastIndex is an invented coast: (0,0) leaves by a seam to zone Хруп,
// whose landing (5,5) has the same name and exits as the grid neighbour (1,0)
// south of the seam's origin, and differs from it only by its description.
func hopCoastIndex(seam string) *Index {
	rooms := []storage.Room{
		mkRoom("Кромь", 0, 0, 0, 1, "Кромка Шурши", "Мокрый песок у самой воды.", "N S", 0),
		mkRoom("Кромь", 1, 0, 0, 2, "Над ямой Хрупы", "Мелкая вода над песчаной ямой.", "N E S", 0),
		mkRoom("Хруп", 5, 5, 0, 3, "Над ямой Хрупы", "Тёмная вода над глубокой ямой.", "N E S", 0),
		mkRoom("Хруп", 6, 5, 0, 4, "Плёс Хрупы", "Тихая заводь среди камней.", "N", 0),
	}
	return BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], seam)}))
}

var (
	hopOrigin  = Coord{"Кромь", 0, 0, 0}
	hopTwin    = Coord{"Кромь", 1, 0, 0}
	hopLanding = Coord{"Хруп", 5, 5, 0}
)

func TestTrackerHopLandingSettlesABriefTwinOfAGridNeighbour(t *testing.T) {
	// Without the hop, the brief block fits the seam landing and the cell
	// south of the origin alike: the tracker must not guess.
	tr := NewTracker(hopCoastIndex("Хруп|лезть на скалу|3"))
	tr.Anchor(hopOrigin)
	pos, _ := tr.Reconcile(briefEv("Над ямой Хрупы", "N E S"))
	if pos.Confidence != Yellow || pos.Coord != hopOrigin || pos.EventDescribesCell {
		t.Fatalf("hop-less brief twin = %+v, want the ambiguous yellow at the origin", pos)
	}

	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	pos, _ = tr.Reconcile(briefEv("Над ямой Хрупы", "N E S"))
	wantAt(t, "hop into the brief twin", pos, Green, hopLanding)
	if !pos.EventDescribesCell {
		t.Fatalf("hop landing does not describe the cell: %+v", pos)
	}
	if _, _, ok := tr.ExpectedLanding(); ok {
		t.Fatal("the hop outlived the block that answered it")
	}
	// The next step goes on from the landing.
	walkBrief(t, tr, "S", "Плёс Хрупы", "N", Coord{"Хруп", 6, 5, 0})
}

func TestTrackerHopIsOneShotAndOnlyFromItsOrigin(t *testing.T) {
	tr := NewTracker(hopCoastIndex("Хруп|лезть на скалу|3"))

	// A block that is not the landing (another name) consumes the hop and is
	// decided as if none were outstanding: here the unique full block of the
	// origin, reprinted after a passage that did not take the player.
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	pos, _ := tr.Reconcile(RoomEvent{Hint: "Кромка Шурши", Desc: "Мокрый песок у самой воды.", Exits: "N S"})
	wantAt(t, "a block that is the origin", pos, Green, hopOrigin)
	if _, _, ok := tr.ExpectedLanding(); ok {
		t.Fatal("a block that did not land the hop left it outstanding")
	}

	// A hop recorded from another cell than the position says nothing.
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopTwin, hopLanding, "")
	pos, _ = tr.Reconcile(briefEv("Над ямой Хрупы", "N E S"))
	if pos.Confidence != Yellow || pos.Coord != hopOrigin {
		t.Fatalf("hop from elsewhere = %+v, want the ambiguous yellow at the origin", pos)
	}
}

func TestTrackerHopIsDroppedByEverythingThatMovesThePositionByFiat(t *testing.T) {
	idx := hopCoastIndex("Хруп|лезть на скалу|3")
	for name, drop := range map[string]func(*Tracker){
		"anchor":      func(tr *Tracker) { tr.Anchor(hopOrigin) },
		"invalidate":  func(tr *Tracker) { tr.Invalidate("lost") },
		"new index":   func(tr *Tracker) { tr.SetIndex(idx) },
		"queued move": func(tr *Tracker) { tr.PushMove("S") },
		"refusal":     func(tr *Tracker) { tr.CancelHead() },
	} {
		tr := NewTracker(idx)
		tr.Anchor(hopOrigin)
		tr.ExpectLanding(hopOrigin, hopLanding, "")
		drop(tr)
		if _, _, ok := tr.ExpectedLanding(); ok {
			t.Fatalf("%s kept the outstanding hop", name)
		}
	}

	// A rebuilt index keeps it while its landing exists.
	tr := NewTracker(idx)
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	tr.SetIndexPreservingPosition(hopCoastIndex("Хруп|лезть на скалу|3"))
	if from, to, ok := tr.ExpectedLanding(); !ok || from != hopOrigin || to != hopLanding {
		t.Fatalf("rebuilt index dropped the hop: from=%v to=%v ok=%v", from, to, ok)
	}
}

// A look sent before the hop is answered first: its reply (the origin
// reprinted) leaves the position and the hop alone, and the hop's own block —
// a word-for-word copy of the origin — then lands it.
func TestTrackerLookSentBeforeAHopIsAnsweredFirst(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Кромь", 0, 0, 0, 1, "Над ямой Хрупы", "Мелкая вода над песчаной ямой.", "N E S", 0),
		mkRoom("Хруп", 5, 5, 0, 3, "Над ямой Хрупы", "Мелкая вода над песчаной ямой.", "N E S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "Хруп|лезть на скалу|3")}))
	tr := NewTracker(idx)
	tr.Anchor(hopOrigin)
	tr.NoteLook()
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	ev := RoomEvent{Hint: "Над ямой Хрупы", Desc: "Мелкая вода над песчаной ямой.", Exits: "N E S"}
	pos, _ := tr.Reconcile(ev)
	wantAt(t, "the look's reply", pos, Green, hopOrigin)
	if _, _, ok := tr.ExpectedLanding(); !ok {
		t.Fatal("the look's reply consumed the hop")
	}
	pos, _ = tr.Reconcile(ev)
	wantAt(t, "the hop's block, a copy of its origin", pos, Green, hopLanding)
}

// A hop's landing that shows an exit the map lacks is the step-5a case: the
// same name, the exits diverged, 🟡 at the landing with the diff.
func TestTrackerHopLandingWithAnExtraExitIsAssumedYellow(t *testing.T) {
	tr := NewTracker(hopCoastIndex("Хруп|на север|3"))
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "N")
	pos, _ := tr.Reconcile(briefEv("Над ямой Хрупы", "N E S U"))
	wantAt(t, "hop landing with +U", pos, Yellow, hopLanding)
	if !pos.EventDescribesCell || !pos.OnlyExitsAdded || len(pos.ExitsAddedLive) != 1 || pos.ExitsAddedLive[0] != "U" {
		t.Fatalf("hop landing with +U = %+v, want the cell described with only U added", pos)
	}
	if want := "assumed (5,5,0) by N (exits diverged — map may be outdated); exits +U"; pos.Reason != want {
		t.Fatalf("reason = %q, want %q", pos.Reason, want)
	}
}

// OnlyExitsAdded is what lets a walk go on from a 🟡 step; it must mean
// exactly "the predicted cell, grown a passage".
func TestTrackerOnlyExitsAddedMarksAGrownPassageOnly(t *testing.T) {
	idx := buildTestIndex(1, []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Шуршащий двор", "Двор, усыпанный стружкой.", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Хрупкий мост", "Мост из тонких досок.", "N S", 0),
	})
	for _, tc := range []struct {
		name string
		ev   RoomEvent
		want bool
	}{
		{"brief, an exit added", briefEv("Хрупкий мост", "N S U"), true},
		{"full, an exit added", RoomEvent{Hint: "Хрупкий мост", Desc: "Мост из тонких досок.", Exits: "N S U"}, true},
		{"brief, an exit removed", briefEv("Хрупкий мост", "N"), false},
		{"brief, one added and one removed", briefEv("Хрупкий мост", "N U"), false},
		{"full, an exit added but another description", RoomEvent{Hint: "Хрупкий мост", Desc: "Совсем другой мост.", Exits: "N S U"}, false},
	} {
		tr := NewTracker(idx)
		tr.Anchor(Coord{"Z", 0, 0, 0})
		tr.PushMove("S")
		pos, _ := tr.Reconcile(tc.ev)
		wantAt(t, tc.name, pos, Yellow, Coord{"Z", 1, 0, 0})
		if pos.OnlyExitsAdded != tc.want {
			t.Fatalf("%s: OnlyExitsAdded = %v, want %v (%+v)", tc.name, pos.OnlyExitsAdded, tc.want, pos)
		}
	}
}

// A position a brief block only guessed (no movement context) stays a guess
// through the steps after it, so a step from it into a grown room does not
// carry the mark a walk would go on from.
func TestTrackerOnlyExitsAddedIsNotSetOnAStepFromABriefGuess(t *testing.T) {
	idx := buildTestIndex(1, []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Шуршащий двор", "Двор, усыпанный стружкой.", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Хрупкий мост", "Мост из тонких досок.", "N S", 0),
	})
	tr := NewTracker(idx)
	pos, _ := tr.Reconcile(briefEv("Шуршащий двор", "S"))
	wantAt(t, "brief guess", pos, Yellow, Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	pos, _ = tr.Reconcile(briefEv("Хрупкий мост", "N S U"))
	wantAt(t, "step from the guess into the grown room", pos, Yellow, Coord{"Z", 1, 0, 0})
	if pos.OnlyExitsAdded {
		t.Fatalf("a step from a brief guess carries OnlyExitsAdded: %+v", pos)
	}
}

// An edit that brings the cell under a 🟡 "exits diverged" position up to date
// confirms it: the block it rests on is now that cell's own.
func TestTrackerEditThatRecordsTheGrownExitConfirmsTheCell(t *testing.T) {
	before := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Шуршащий двор", "Двор, усыпанный стружкой.", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Хрупкий мост", "Мост из тонких досок.", "N S", 0),
	}
	after := []storage.Room{
		before[0],
		mkRoom("Z", 1, 0, 0, 2, "Хрупкий мост", "Мост из тонких досок.", "N S U", 0),
	}
	tr := NewTracker(buildTestIndex(1, before))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(briefEv("Хрупкий мост", "N S U"))
	wantAt(t, "step into the grown room", pos, Yellow, Coord{"Z", 1, 0, 0})

	tr.SetIndexPreservingPosition(buildTestIndex(1, after))
	pos = tr.Position()
	wantAt(t, "after the edit recorded U", pos, Green, Coord{"Z", 1, 0, 0})
	if len(pos.ExitsAddedLive)+len(pos.ExitsRemovedMap) != 0 || pos.Reason != "" {
		t.Fatalf("confirmed cell still carries the divergence: %+v", pos)
	}

	// An unrelated edit leaves a divergence that still stands alone.
	tr = NewTracker(buildTestIndex(1, before))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	tr.Reconcile(briefEv("Хрупкий мост", "N S U"))
	tr.SetIndexPreservingPosition(buildTestIndex(1, before))
	wantAt(t, "after an edit elsewhere", tr.Position(), Yellow, Coord{"Z", 1, 0, 0})
}

// A look typed while a hop is on the wire is answered after the hop's block,
// exactly as after a queued step: its reply (the landing reprinted) is a look,
// not a move into the landing's word-for-word twin next door.
func TestTrackerLookTypedDuringAHopIsALook(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Кромь", 0, 0, 0, 1, "Кромка Шурши", "Мокрый песок у самой воды.", "N S", 0),
		mkRoom("Хруп", 5, 5, 0, 3, "Пустая ниша", "Голые стены из шуршанника.", "N S", 0),
		mkRoom("Хруп", 6, 5, 0, 4, "Пустая ниша", "Голые стены из шуршанника.", "N S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "Хруп|лезть на скалу|3")}))
	tr := NewTracker(idx)
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	tr.NoteLook()
	ev := RoomEvent{Hint: "Пустая ниша", Desc: "Голые стены из шуршанника.", Exits: "N S"}
	pos, _ := tr.Reconcile(ev)
	wantAt(t, "hop block", pos, Green, hopLanding)
	pos, _ = tr.Reconcile(ev)
	wantAt(t, "the look's reply", pos, Green, hopLanding)
}

// The same name with the exits diverged settles a hop on its landing only
// when no cell next door is the block exactly; one that is wins, as it did
// before the hop was known.
func TestTrackerHopLandingByNameDoesNotOutweighAnExactNeighbour(t *testing.T) {
	rooms := []storage.Room{
		mkRoom("Кромь", 0, 0, 0, 1, "Кромка Шурши", "Мокрый песок у самой воды.", "N S", 0),
		mkRoom("Кромь", 1, 0, 0, 2, "Над ямой Хрупы", "Мелкая вода над песчаной ямой.", "N E S U", 0),
		mkRoom("Хруп", 5, 5, 0, 3, "Над ямой Хрупы", "Тёмная вода над глубокой ямой.", "N E S", 0),
	}
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, []storage.LegacySeamDraft{seamDraft(rooms[0], "Хруп|лезть на скалу|3")}))
	tr := NewTracker(idx)
	tr.Anchor(hopOrigin)
	tr.ExpectLanding(hopOrigin, hopLanding, "")
	pos, _ := tr.Reconcile(briefEv("Над ямой Хрупы", "N E S U"))
	wantAt(t, "a block that is the neighbour exactly", pos, Green, hopTwin)
}

// OnlyExitsAdded never chains: the step after a grown room starts from a 🟡.
func TestTrackerOnlyExitsAddedOnlyFromAGreenCell(t *testing.T) {
	idx := buildTestIndex(1, []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Шуршащий лес", "Лес.", "S", 0),
		mkRoom("Z", 1, 0, 0, 2, "Шуршащий лес", "Лес.", "N S", 0),
		mkRoom("Z", 2, 0, 0, 3, "Шуршащий лес", "Лес.", "N S", 0),
	})
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(briefEv("Шуршащий лес", "N S E"))
	if pos.Confidence != Yellow || !pos.OnlyExitsAdded {
		t.Fatalf("first grown room = %+v, want yellow with OnlyExitsAdded", pos)
	}
	tr.PushMove("S")
	pos, _ = tr.Reconcile(briefEv("Шуршащий лес", "N S W"))
	wantAt(t, "second grown room", pos, Yellow, Coord{"Z", 2, 0, 0})
	if pos.OnlyExitsAdded {
		t.Fatalf("a step from a yellow cell carries OnlyExitsAdded: %+v", pos)
	}
}
