package mapper

import (
	"path/filepath"
	"testing"

	"rubymud/go/internal/storage"
)

// placeholderIndex: a hall with a placeholder added south of it by hand, a
// real room west, a real room east at the end of a legacy pipe corridor, both
// with text twins far away (their blocks resolve to no single room), and a far
// room with unique text.
//
//	(0,-1) Reed Room <-W- (0,0) Brass Hall -E-> pipe (0,1) pipe (0,2) (0,3) Willow Room
//	                         |S
//	                   placeholder (1,0)
//	(5,5) Far Cellar   (9,9) Reed Room twin   (9,10) Willow Room twin
func placeholderIndex(t *testing.T) *Index {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pipe := func(x, y int) storage.Room {
		return storage.Room{Zone: "Z", X: x, Y: y, Exits: "EW", EDirs: "[]", Doors: "[]", Ch: 4 | 8, Pipe: true, Fingerprint: "pipe"}
	}
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Brass Hall", "A hall of brass.", "S E W", 2|4|8),
		mkRoom("Z", 0, -1, 0, 2, "Reed Room", "Reeds by the wall.", "E", 4),
		pipe(0, 1), pipe(0, 2),
		mkRoom("Z", 0, 3, 0, 3, "Willow Room", "Willow branches.", "W", 8),
		mkRoom("Z", 5, 5, 0, 4, "Far Cellar", "Cold and far.", "N", 1),
		mkRoom("Z", 9, 9, 0, 5, "Reed Room", "Reeds by the wall.", "E", 4),
		mkRoom("Z", 9, 10, 0, 6, "Willow Room", "Willow branches.", "W", 8),
	}
	id, err := store.CreateMapSet(storage.MapSetInput{Name: "placeholder", Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.ApplyTopologyOp(id, storage.TopologyOp{Kind: storage.TopoAddRoom, AddRoom: &storage.AddRoomInput{
		Source: storage.EdgeCell{Zone: "Z"}, Dir: "S", Length: 1, Hint: "Guessed Name",
	}}); err != nil || !found {
		t.Fatalf("add room found=%v err=%v", found, err)
	}
	return reloadIndex(t, store, id)
}

var placeholderCell = Coord{"Z", 1, 0, 0}

func onPlaceholder(pos Position) bool {
	return pos.Valid && pos.Coord == placeholderCell && pos.Confidence == Green
}

// A lost position predicts nothing: a typed step from 🔴 never lands on a
// placeholder, whatever block arrives.
func TestPlaceholderIsNotConfirmedFromALostPosition(t *testing.T) {
	tr := NewTracker(placeholderIndex(t))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	pos, _ := tr.Reconcile(ev("Unknown Glade", "Nobody mapped this.", "N"))
	if pos.Confidence != Red {
		t.Fatalf("unqueued unknown block = %+v, want red", pos)
	}
	tr.PushMove("S")
	if pos, _ = tr.Reconcile(ev("Other Glade", "Still unmapped.", "N")); onPlaceholder(pos) {
		t.Fatalf("a step from a lost position confirmed the placeholder: %+v", pos)
	}
}

// A step refused by a line the tracker does not know leaves it queued; the
// block of the next step (here through a pipe corridor) is that step's room,
// never the placeholder.
func TestPlaceholderIsNotConfirmedByTheBlockOfAnotherStep(t *testing.T) {
	tr := NewTracker(placeholderIndex(t))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S") // refused by the game; the tracker never hears why
	tr.PushMove("E")
	pos, _ := tr.Reconcile(ev("Willow Room", "Willow branches.", "W"))
	if onPlaceholder(pos) {
		t.Fatalf("the east room's block confirmed the southern placeholder: %+v", pos)
	}
}

// A refused step followed by a move the tracker cannot see (a flee, a
// trigger) into the room next door: that room's block is the neighbour, not
// the placeholder.
func TestPlaceholderIsNotConfirmedByANeighboursBlock(t *testing.T) {
	tr := NewTracker(placeholderIndex(t))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	pos, _ := tr.Reconcile(ev("Reed Room", "Reeds by the wall.", "E"))
	if onPlaceholder(pos) {
		t.Fatalf("the west room's block confirmed the southern placeholder: %+v", pos)
	}
}

// A block that is uniquely a known room elsewhere is that room, not the
// placeholder the step predicted.
func TestPlaceholderIsNotConfirmedByAKnownRoomsBlock(t *testing.T) {
	tr := NewTracker(placeholderIndex(t))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	if pos, _ := tr.Reconcile(ev("Far Cellar", "Cold and far.", "N")); onPlaceholder(pos) {
		t.Fatalf("a known room's block confirmed the placeholder: %+v", pos)
	}
}

// The placeholder's typed name is no identity: a brief block with that name
// and its exits never finds it by search or resync.
func TestPlaceholderNameIsNoSearchKey(t *testing.T) {
	idx := placeholderIndex(t)
	p := idx.Room(placeholderCell)
	if p == nil || !p.Placeholder {
		t.Fatalf("placeholder missing: %+v", p)
	}
	if got := idx.roomsWithKey(p.Fingerprint); len(got) != 0 {
		t.Fatalf("placeholder is a fingerprint key: %+v", got)
	}
	if got := idx.roomsWithKey(p.BriefFingerprint); len(got) != 0 {
		t.Fatalf("placeholder is a brief key: %+v", got)
	}
	tr := NewTracker(idx)
	tr.Anchor(Coord{"Z", 0, 0, 0})
	brief := RoomEvent{Hint: "Guessed Name", Exits: "N", Brief: true}
	if pos, _ := tr.Reconcile(brief); onPlaceholder(pos) {
		t.Fatalf("an unqueued brief block found the placeholder by its typed name: %+v", pos)
	}
}

// The trustworthy case still works: a step from green onto the placeholder
// with a block the map does not know.
func TestPlaceholderIsConfirmedByAStepFromGreen(t *testing.T) {
	tr := NewTracker(placeholderIndex(t))
	tr.Anchor(Coord{"Z", 0, 0, 0})
	tr.PushMove("S")
	if pos, _ := tr.Reconcile(ev("Mossy Grotto", "Moss everywhere.", "N")); !onPlaceholder(pos) || !pos.EventDescribesCell {
		t.Fatalf("step from green = %+v, want green on the placeholder", pos)
	}
}
