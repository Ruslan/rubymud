package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// Movement refusals are a property of the mud on the other end, so the session
// asks the ROOM-FORMAT PROFILE whether a line is one. These drive the real
// observeIncomingLine path with the builtin rmud detector the harness installs.

// TestObserveIncomingClosedBarrierVariantsCancelHead is the field miss: RMUD
// names each door after its builder keyword («Люк», «Дверца», «Решетка»,
// «Двери»), and every one of those replies used to fall through to the detector,
// leaving the refused step queued for the next room block to consume.
func TestObserveIncomingClosedBarrierVariantsCancelHead(t *testing.T) {
	for _, line := range []string{
		"Люк закрыт.",
		"Дверца закрыта.",
		"Решетка закрыта.",
		"Двери закрыты.",
		"Увы, Вы не можете идти в этом направлении.",
		"Вы слишком устали.",
		"Сделать это во сне, что ли?",
	} {
		t.Run(line, func(t *testing.T) {
			s, _, _ := trackerHarness(t)
			s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
			s.mapTracker.PushMove("S")

			s.observeIncomingLine(line, line)

			if n := s.mapTracker.PendingCount(); n != 0 {
				t.Fatalf("refusal %q left %d queued step(s); the next room block would consume it", line, n)
			}
			if got := s.mapTracker.Position().Coord; got.X != 0 {
				t.Fatalf("position moved on a refusal: %+v", got)
			}
		})
	}
}

// TestObserveIncomingLookAroundListingIsNotARefusal is the false positive: the
// RMUD look-around command lists every exit with its door state on an INDENTED
// continuation line. A substring match read "дверь закрыта" there as a refusal
// and cancelled a move that the server was about to perform.
func TestObserveIncomingLookAroundListingIsNotARefusal(t *testing.T) {
	s, _, _ := trackerHarness(t)
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
	s.mapTracker.PushMove("S")

	for _, line := range []string{
		"     На юге: Вторая.",
		"            дверь закрыта.",
		"     Внизу: ничего особенного.",
		"            люк закрыт.",
	} {
		s.observeIncomingLine(line, line)
	}
	if n := s.mapTracker.PendingCount(); n != 1 {
		t.Fatalf("look-around listing cancelled a real move: pending = %d, want 1", n)
	}

	for _, line := range []string{"", "Вторая", ".[ ].....      two", "[ Exits: N ]"} {
		s.observeIncomingLine(line, line)
	}
	if got := s.mapTracker.Position().Coord; got.X != 1 {
		t.Fatalf("the real move did not land: %+v", got)
	}
}

// TestStoredProfileWithoutRefusalsKeepsTheLegacyRule is the upgrade path: a
// user's room format saved before ProfileSpec.Refusals existed has no such key,
// and must keep refusing exactly what it refused before — no more, no less.
func TestStoredProfileWithoutRefusalsKeepsTheLegacyRule(t *testing.T) {
	s, store, sessID, _, _ := profileHarness(t)
	spec := mapper.RMUDSpec()
	spec.Name = "stored-before-refusals"
	spec.Refusals = nil
	raw, err := mapper.MarshalSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"refusals":`) {
		t.Fatalf("precondition: the stored spec must lack the field: %s", raw)
	}
	prof, err := store.CreateMapperProfile(spec.Name, string(raw))
	if err != nil {
		t.Fatalf("CreateMapperProfile: %v", err)
	}
	if err := store.SetSessionMapperFormat(sessID, storage.MapperFormatDBRef(prof.ID)); err != nil {
		t.Fatal(err)
	}
	s.LoadMapperProfile()

	for line, wantCancel := range map[string]bool{
		"Дверь закрыта.": true,  // a legacy phrase
		"Люк закрыт.":    false, // not one: a legacy profile did not know it
	} {
		s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
		s.mapTracker.PushMove("S")
		s.observeIncomingLine(line, line)
		if got := s.mapTracker.PendingCount() == 0; got != wantCancel {
			t.Errorf("legacy profile, %q: cancelled=%v, want %v", line, got, wantCancel)
		}
	}
}

// refusalPanicDetector is a contributed detector whose optional refusal matcher
// panics. The matcher runs on every line, ahead of Feed, so it needs the same
// blast-radius boundary.
type refusalPanicDetector struct{}

const refusalPanicKey = "_test_panic_refusal"

func (refusalPanicDetector) Feed(mapper.Line) (mapper.RoomEvent, bool) {
	return mapper.RoomEvent{}, false
}
func (refusalPanicDetector) Reset() {}
func (refusalPanicDetector) Describe() mapper.DetectorInfo {
	return mapper.DetectorInfo{Key: refusalPanicKey, Title: "Refusal matcher that panics (test only)", MUD: "none", Provenance: mapper.ProvenanceContributed, Description: "test only"}
}
func (refusalPanicDetector) IsMoveRefusal(string) bool { panic("contributed refusal matcher exploded") }

func init() {
	mapper.RegisterDetector(func() mapper.RoomDetector { return refusalPanicDetector{} })
}

func TestPanickingRefusalMatcherFallsBackLikeAPanickingFeed(t *testing.T) {
	s, store, sessID, _, _ := profileHarness(t)
	assignDetector(t, s, sessID, store, refusalPanicKey)

	s.observeIncomingLine("Люк закрыт.", "Люк закрыт.")

	ref, _, warn := s.MapperProfileStatus()
	if ref != mapper.BuiltinRef(mapper.DefaultDetectorKey) || warn == "" {
		t.Fatalf("after a refusal-matcher panic: ref=%q warn=%q, want the reported default fallback", ref, warn)
	}
	// The fallback answers refusals from its own profile.
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
	s.mapTracker.PushMove("S")
	s.observeIncomingLine("Люк закрыт.", "Люк закрыт.")
	if n := s.mapTracker.PendingCount(); n != 0 {
		t.Fatalf("the fallback detector did not cancel the refused step: pending=%d", n)
	}
}
