package mapper

import (
	"reflect"
	"testing"

	"rubymud/go/internal/storage"
)

// A mapped cell whose live room block prints an exit the cell does not store is
// "a new exit opened here": the map pane shows it as a potential passage while
// the player stands there, and writes nothing. Position.ExitsNewLive carries it.
//
// "Does not store" means: absent from the cell's stored printed exits (EDirs) and
// from its own legacy connectivity bits (CH). An edge DERIVED from a neighbour's
// exits line is not this cell's printed exit, so a concealed passage (drawn
// dashed) that the room starts printing still counts as newly opened.
//
// The field is reporting only: it must never move the position or change its
// confidence, and it is filled on every path where the block describes the
// mapped cell, not just on the "exits diverged" step.

func newExitIndex(rooms ...storage.Room) *Index { return buildTestIndex(1, rooms) }

// plaza is the test cell; path is its northern neighbour (prints S) and the
// way in. A parsed N edge therefore exists from plaza although plaza itself
// does not print N — the concealed-passage shape.
func plazaRooms() []storage.Room {
	return []storage.Room{
		mkRoom("Z", -1, 0, 0, 1, "Тропа в вереске", "вереск по колено", "S", chMask("S")),
		mkRoom("Z", 0, 0, 0, 2, "Каменная площадка", "щебень и мох", "E S W", chMask("E", "S", "W")),
		mkRoom("Z", 0, 1, 0, 3, "Сухой овраг", "песок и корни", "W", chMask("W")),
	}
}

func wantNew(t *testing.T, label string, pos Position, want ...string) {
	t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !reflect.DeepEqual(pos.ExitsNewLive, want) {
		t.Fatalf("%s: ExitsNewLive = %v, want %v (pos %+v)", label, pos.ExitsNewLive, want, pos)
	}
}

func TestNewLiveExitOnDivergedArrival(t *testing.T) {
	idx := newExitIndex(plazaRooms()...)
	if e := idx.Room(Coord{"Z", 0, 0, 0}).GridEdge("N"); e == nil || !e.Passable {
		t.Fatalf("precondition: the neighbour's S must materialize a concealed N edge from the plaza")
	}
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")

	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	if pos.Coord != (Coord{"Z", 0, 0, 0}) || pos.Confidence != Yellow || !pos.EventDescribesCell {
		t.Fatalf("diverged arrival = %+v, want the step-5a 🟡 at the plaza (unchanged semantics)", pos)
	}
	wantNew(t, "diverged arrival", pos, "N")
}

func TestNewLiveExitKeptByALookAndClearedWhenItCloses(t *testing.T) {
	tr := NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))

	tr.NoteCommand() // a look
	pos, changed := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	if changed || pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("look with the exit still open = %+v changed=%v, want the same 🟡", pos, changed)
	}
	wantNew(t, "look, exit still open", pos, "N")

	tr.NoteCommand() // the passage shut again: the block reads as mapped
	pos, changed = tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W"))
	if !changed || pos.Confidence != Green {
		t.Fatalf("look with the mapped exits = %+v changed=%v, want 🟢 (existing step-0 rule)", pos, changed)
	}
	wantNew(t, "look, exit closed", pos)
}

func TestNewLiveExitClearsWhenThePlayerLeaves(t *testing.T) {
	tr := NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	tr.PushMove("E")
	pos, _ := tr.Reconcile(ev("Сухой овраг", "песок и корни", "W"))
	if pos.Coord != (Coord{"Z", 0, 1, 0}) || pos.Confidence != Green {
		t.Fatalf("step east = %+v", pos)
	}
	wantNew(t, "after leaving", pos)
}

func TestNewLiveExitIgnoresTheCellsOwnConnectivityBits(t *testing.T) {
	// The cell's own CH says N although its exits line does not: the map already
	// knows that passage as this cell's, so printing it is not news.
	rooms := plazaRooms()
	rooms[1] = mkRoom("Z", 0, 0, 0, 2, "Каменная площадка", "щебень и мох", "E S W", chMask("N", "E", "S", "W"))
	tr := NewTracker(newExitIndex(rooms...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	wantNew(t, "CH-backed exit", pos)
}

// inconsistentPlaza stores a raw exits line that prints U while the parsed EDirs
// lacks it (an old import). The fingerprint follows the raw line, so a block
// printing U matches the cell exactly and every GREEN path resolves it — yet
// the map never drew U. Those paths must report it too.
func inconsistentPlaza() []storage.Room {
	rooms := plazaRooms()
	r := mkRoom("Z", 0, 0, 0, 2, "Каменная площадка", "щебень и мох", "E S W U", chMask("E", "S", "W"))
	r.EDirs = `["E","S","W"]`
	rooms[1] = r
	return rooms
}

func TestNewLiveExitOnAConfirmedGreenStep(t *testing.T) {
	tr := NewTracker(newExitIndex(inconsistentPlaza()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W U"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("confirmed step = %+v, want 🟢 (a new exit must not demote it)", pos)
	}
	wantNew(t, "confirmed green step", pos, "U")
}

func TestNewLiveExitOnAGreenNeighbourMatch(t *testing.T) {
	tr := NewTracker(newExitIndex(inconsistentPlaza()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	// Nothing sent: the server moved the player (following).
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W U"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("neighbour match = %+v, want 🟢", pos)
	}
	wantNew(t, "green neighbour match", pos, "U")
}

func TestNewLiveExitOnAUniqueFingerprintResync(t *testing.T) {
	tr := NewTracker(newExitIndex(inconsistentPlaza()...))
	// No position at all: only the unique fingerprint can place us.
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W U"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("fingerprint resync = %+v, want 🟢", pos)
	}
	wantNew(t, "unique fingerprint resync", pos, "U")
}

func TestNewLiveExitOnALookInPlace(t *testing.T) {
	tr := NewTracker(newExitIndex(inconsistentPlaza()...))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteCommand()
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W U"))
	if pos.Confidence != Green || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("look in place = %+v, want the same 🟢", pos)
	}
	wantNew(t, "step-0 look in place", pos, "U")
}

func TestNewLiveExitIgnoresDeclaredMutableExits(t *testing.T) {
	// A direction the player declared mutable (a hatch that opens and closes) is
	// known-variable, not news: no highlight, and no re-announcement every time
	// it opens or shuts. The position itself stays the mutable-variant 🟢.
	rooms := plazaRooms()
	rooms[1].MutableExits = `["D"]`
	tr := NewTracker(newExitIndex(rooms...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "E S W D"))
	if pos.Confidence != Green || len(pos.ExitsAddedLive) != 1 {
		t.Fatalf("mutable landing = %+v, want 🟢 with the existing +D diff", pos)
	}
	wantNew(t, "mutable landing", pos)
}

func TestNewLiveExitOnAnUnmarkedCurrentRoomVariant(t *testing.T) {
	tr := NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	if pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("unmarked variant = %+v, want the existing 🟡", pos)
	}
	wantNew(t, "unmarked current-room variant", pos, "N")
}

func TestNewLiveExitOnlyOnAMappedDescribedCell(t *testing.T) {
	// Unmapped ground: the ghost cell has no stored exits to compare with.
	tr := NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", 0, 1, 0})
	tr.PushMove("E")
	pos, _ := tr.Reconcile(ev("Неведомая поляна", "", "N W"))
	if pos.Valid && tr.CurrentRoom() != nil {
		t.Fatalf("precondition: expected an unmapped cell, got %+v", pos)
	}
	wantNew(t, "unmapped cell", pos)

	// Text veto (🔴): the block describes another room.
	tr = NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	pos, _ = tr.Reconcile(ev("Совсем другое место", "иное", "N E S W"))
	if pos.Confidence != Red {
		t.Fatalf("precondition: text veto should be 🔴, got %+v", pos)
	}
	wantNew(t, "text veto", pos)
}

func TestNewLiveExitFollowsATopologyRewrite(t *testing.T) {
	rooms := plazaRooms()
	tr := NewTracker(newExitIndex(rooms...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))

	// An unrelated write rebuilds the index: still standing there, still new.
	tr.SetIndexPreservingPosition(newExitIndex(rooms...))
	wantNew(t, "unrelated rewrite", tr.Position(), "N")

	// «Обновить клетку из живого стейта» records N: no longer new.
	rooms[1] = mkRoom("Z", 0, 0, 0, 2, "Каменная площадка", "щебень и мох", "N E S W", chMask("N", "E", "S", "W"))
	tr.SetIndexPreservingPosition(newExitIndex(rooms...))
	wantNew(t, "after recording the exit", tr.Position())

	// A manual anchor asserts a cell no block has described yet.
	tr.Anchor(Coord{"Z", 0, 0, 0})
	wantNew(t, "after anchor", tr.Position())
}

func TestNewLiveExitNeedsTheDescriptionNotJustTheName(t *testing.T) {
	// Step 5a holds a 🟡 on the predicted cell when only the NAME matches. Two
	// different forest rooms share a name all over a real map, so the block may
	// describe another room entirely: its exits say nothing about this cell.
	tr := NewTracker(newExitIndex(
		mkRoom("Z", 0, 0, 0, 1, "Лес", "густой ельник", "S", chMask("S")),
		mkRoom("Z", 1, 0, 0, 2, "Лес", "редкий березняк", "N", chMask("N")),
	))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Лес", "болотистая низина, кочки и осока", "N E W"))
	if pos.Confidence != Yellow || pos.Coord != (Coord{"Z", 1, 0, 0}) || !pos.EventDescribesCell {
		t.Fatalf("precondition: name-only step-5a 🟡 on the predicted cell, got %+v", pos)
	}
	wantNew(t, "name-only guess", pos)

	// A look reprinting the same foreign block keeps it unflagged.
	tr.NoteCommand()
	pos, _ = tr.Reconcile(ev("Лес", "болотистая низина, кочки и осока", "N E W"))
	wantNew(t, "name-only guess, look", pos)
}

// gatehouseIndex is a cell with NO exit data of its own (edirs [], ch 0) whose
// faces carry hand-written rows of every provenance, the way storage
// materializes them.
func gatehouseIndex(mutable string) *Index {
	cell := mkRoom("Z", 0, 0, 0, 1, "Сторожка", "пустая сторожка", "", 0)
	if mutable != "" {
		cell.MutableExits = mutable
	}
	row := func(kind, source, dir string, passable bool) storage.MapEdge {
		d := dirDelta[dir]
		e := storage.MapEdge{MapSetID: 1, Kind: kind, Source: source, Passable: passable,
			FromZone: "Z", FromX: 0, FromY: 0, FromL: 0, Dir: dir}
		to := storage.EdgeCell{Zone: "Z", X: d.DX, Y: d.DY, L: d.DL}
		e.SetTo(&to)
		return e
	}
	return BuildIndexWithEdges(1, []storage.Room{cell}, []storage.MapEdge{
		row(storage.EdgeKindCorridor, storage.EdgeSourceAutorecord, "N", true), // walked and recorded
		row(storage.EdgeKindGrid, storage.EdgeSourceReconciled, "E", true),     // reconciled passage
		row(storage.EdgeKindGrid, storage.EdgeSourceManual, "W", false),        // the player's own "no way"
		row(storage.EdgeKindGrid, storage.EdgeSourceParsed, "S", true),         // only the neighbour prints it
		row(storage.EdgeKindGrid, storage.EdgeSourceGrid, "U", true),           // bare adjacency
		row(storage.EdgeKindGrid, storage.EdgeSourceReconciled, "D", false),    // tombstone: no way through
	})
}

func TestNewLiveExitRespectsEdgesStoredOnTheCell(t *testing.T) {
	tr := NewTracker(gatehouseIndex(""))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	pos, _ := tr.Reconcile(ev("Сторожка", "пустая сторожка", "N E S W U D"))
	if !pos.EventDescribesCell || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("precondition: the block describes the gatehouse, got %+v", pos)
	}
	// Stored on the cell: autorecorded corridor N, reconciled passage E, and every
	// impassable row on its own face (manual mark W, reconciliation tombstone D):
	// the tracker refuses to step through those, so an arrow there would lead the
	// player into a 🔴. Not stored: a neighbour-implied parsed S, an adjacency
	// fallback U.
	wantNew(t, "provenance", pos, "S", "U")
}

func TestNewLiveExitFieldShapeWithMutableHatchAndCorridors(t *testing.T) {
	// edirs [], ch 0, mutable D, and its own recorded corridor N: printing N and
	// D is nothing new; the neighbour-implied S still is.
	tr := NewTracker(gatehouseIndex(`["D"]`))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	pos, _ := tr.Reconcile(ev("Сторожка", "пустая сторожка", "N S D"))
	wantNew(t, "recorded corridor + mutable hatch", pos, "S")
}

func TestNewLiveExitAnchorElsewhereForgetsTheBlock(t *testing.T) {
	// A shown new exit, then a manual anchor to ANOTHER cell, then an index
	// rebuild: the old block must not be re-read against the new cell.
	tr := NewTracker(newExitIndex(plazaRooms()...))
	tr.Anchor(Coord{"Z", -1, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Каменная площадка", "щебень и мох", "N E S W"))
	wantNew(t, "precondition", pos, "N")

	tr.Anchor(Coord{"Z", 0, 1, 0})
	tr.SetIndexPreservingPosition(newExitIndex(plazaRooms()...))
	wantNew(t, "anchored elsewhere, then rebuilt", tr.Position())
}

func TestNewLiveExitNeverPointsThroughAnImpassableRow(t *testing.T) {
	// The cell stores E and carries a reconciled tombstone on S. The game prints
	// S anyway; predict() refuses that face, so walking the arrow would turn the
	// position 🔴. Impassable on the cell's own face counts as stored.
	cell := mkRoom("Z", 0, 0, 0, 1, "Застава", "шлагбаум и будка", "E", chMask("E"))
	tomb := storage.MapEdge{MapSetID: 1, Kind: storage.EdgeKindGrid, Source: storage.EdgeSourceReconciled,
		Passable: false, FromZone: "Z", FromX: 0, FromY: 0, FromL: 0, Dir: "S"}
	to := storage.EdgeCell{Zone: "Z", X: 1, Y: 0, L: 0}
	tomb.SetTo(&to)
	tr := NewTracker(BuildIndexWithEdges(1, []storage.Room{cell}, []storage.MapEdge{tomb}))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	pos, _ := tr.Reconcile(ev("Застава", "шлагбаум и будка", "E S"))
	if !pos.EventDescribesCell || pos.Coord != (Coord{"Z", 0, 0, 0}) {
		t.Fatalf("precondition: the block describes the cell, got %+v", pos)
	}
	wantNew(t, "impassable reconciled row", pos)
}

func TestNewLiveExitExactFingerprintNeedsNoDescription(t *testing.T) {
	// A room recorded with an empty description is still identified exactly by
	// its fingerprint; the name+description fallback cannot speak for it. Its raw
	// exits line prints U while the parsed EDirs lacks it (an old import), so the
	// exact block flags U.
	r := mkRoom("Z", 0, 0, 0, 1, "Пустой зал", "", "E U", chMask("E"))
	r.EDirs = `["E"]`
	tr := NewTracker(newExitIndex(r))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.NoteCommand()
	pos, _ := tr.Reconcile(ev("Пустой зал", "", "E U"))
	if pos.Confidence != Green || !pos.EventDescribesCell {
		t.Fatalf("precondition: look in place stays 🟢, got %+v", pos)
	}
	wantNew(t, "exact fingerprint, empty description", pos, "U")
}
