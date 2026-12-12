package session

import (
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// The movement vocabulary is the session's room format's (ProfileSpec.
// MoveCommands): it decides which sent commands enter the tracker's queue and
// what a route sends for each hop. Like the door template it must follow the
// format through every install and the index through every rebuild.

// customMovesFormat stores a format that walks with invented three-letter
// words only, and makes it the session's format.
func customMovesFormat(t *testing.T, s *Session, store *storage.Store) {
	t.Helper()
	spec := mapper.RMUDSpec()
	spec.Name = "custom-moves"
	spec.MoveCommands = map[string][]string{
		"N": {"сев"}, "S": {"юж"}, "E": {"вос"}, "W": {"зап"}, "U": {"вве"}, "D": {"вни"},
	}
	blob, err := mapper.MarshalSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := store.CreateMapperProfile("custom-moves", string(blob))
	if err != nil {
		t.Fatalf("CreateMapperProfile: %v", err)
	}
	if err := store.SetSessionMapperFormat(s.sessionID, mapper.FormatRefForDB(prof.ID)); err != nil {
		t.Fatalf("SetSessionMapperFormat: %v", err)
	}
}

func routeSouthCommand(t *testing.T, s *Session) string {
	t.Helper()
	var cmd string
	s.WithMapTracker(func(tr *mapper.Tracker) {
		res := tr.Index().FindPath(mapper.Coord{Zone: "Z"}, func(r *mapper.IndexRoom) bool { return r.Hint == "b" })
		if !res.Reachable || len(res.Steps) != 1 {
			t.Fatalf("route a->b: %+v", res)
		}
		cmd = res.Steps[0].Command
	})
	return cmd
}

func TestSessionQueuesOnlyItsFormatsMoveCommands(t *testing.T) {
	s, store := doorSyncHarness(t)
	customMovesFormat(t, s, store)
	s.LoadMapperProfile()

	for _, cmd := range []string{"с", "юг", "n"} {
		if _, ok := s.moveDir(cmd); ok {
			t.Errorf("%q is no step in this format, yet the session takes it for one", cmd)
		}
	}
	if d, ok := s.moveDir("юж"); !ok || d != "S" {
		t.Errorf("moveDir(юж) = %q,%v, want S", d, ok)
	}

	before := 0
	s.WithMapTracker(func(tr *mapper.Tracker) { before = tr.PendingCount() })
	s.observeOutgoingMove("с", "input")
	s.observeOutgoingMove("юж", "input")
	var pending []string
	s.WithMapTracker(func(tr *mapper.Tracker) { pending = tr.Pending() })
	if len(pending) != before+1 || pending[len(pending)-1] != "S" {
		t.Errorf("queued steps = %v, want only the format's «юж» (S)", pending)
	}
}

func TestRouteStepCommandFollowsTheFormatAndTheIndex(t *testing.T) {
	s, store := doorSyncHarness(t)
	s.LoadMapperProfile() // rmud: the English letter, as routes always sent
	s.LoadActiveMapSet()
	if got := routeSouthCommand(t, s); got != "s" {
		t.Fatalf("rmud route step = %q, want %q", got, "s")
	}

	// A new format under the same index (installDetectorLocked).
	customMovesFormat(t, s, store)
	s.LoadMapperProfile()
	if got := routeSouthCommand(t, s); got != "юж" {
		t.Fatalf("after the format changed the route still sends %q", got)
	}
	// A new index under the same format (LoadActiveMapSet, then a topology write).
	s.LoadActiveMapSet()
	if got := routeSouthCommand(t, s); got != "юж" {
		t.Errorf("the rebuilt index lost the format's step command: %q", got)
	}
	if _, err := s.WriteTopology(storage.TopologyOp{
		Kind: storage.TopoSetEdgeAttrs, Zone: "Z", X: 0, Y: 0, L: 0, Dir: "S",
		Attrs: storage.EdgeAttrPatch{Weight: floatPtrS(2)},
	}); err != nil {
		t.Fatalf("WriteTopology: %v", err)
	}
	if got := routeSouthCommand(t, s); got != "юж" {
		t.Errorf("a map edit dropped the format's step command: %q", got)
	}
}

func TestSessionWithoutAFormatUsesTheDefaultMoveCommands(t *testing.T) {
	s := &Session{}
	for cmd, want := range map[string]string{"с": "N", "north": "N", "вниз": "D"} {
		if d, ok := s.moveDir(cmd); !ok || d != want {
			t.Errorf("moveDir(%q) = %q,%v, want %q", cmd, d, ok, want)
		}
	}
	if s.Moves() != nil {
		t.Error("no format installed: Moves() should be nil (the default vocabulary)")
	}
}

func floatPtrS(f float64) *float64 { return &f }
