package fiveroom

import "testing"

// The no-fly chasm: its middle kills a walker, lets a flyer pass, and the
// affects list says whether the character flies; the way round is always safe.
func TestNoFlyChasmKillsOnlyAWalker(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{DeathTrap: true, NoFly: true})
	if w.Current().Exits != NoFlyYardExits {
		t.Fatalf("yard exits = %q", w.Current().Exits)
	}
	if room, moved := w.Apply("запад"); !moved || room.Hint != NoFlyEdgeHint {
		t.Fatalf("запад from the yard = %+v moved=%v", room, moved)
	}
	if reply, _ := w.FlightCommand("аффекты"); reply != NoFlyAffectNone {
		t.Fatalf("affects on the ground = %q", reply)
	}
	if reply, _ := w.FlightCommand("взлететь"); reply != NoFlyTookOff || !w.Flying() {
		t.Fatalf("take off = %q flying=%v", reply, w.Flying())
	}
	if reply, _ := w.FlightCommand("аффекты"); reply != NoFlyAffectFlying {
		t.Fatalf("affects in the air = %q", reply)
	}
	for _, step := range []string{"w", "w", "e", "e"} {
		if _, moved := w.Apply(step); !moved || w.Dead() {
			t.Fatalf("flying %s: moved=%v dead=%v", step, moved, w.Dead())
		}
	}
	if reply, _ := w.FlightCommand("приземлиться"); reply != NoFlyLanded || w.Flying() {
		t.Fatalf("land = %q flying=%v", reply, w.Flying())
	}
	for _, step := range []string{"s", "w", "w", "n"} {
		if _, moved := w.Apply(step); !moved || w.Dead() {
			t.Fatalf("the way round %s: moved=%v dead=%v", step, moved, w.Dead())
		}
	}
	if w.Current().Hint != NoFlyFarHint {
		t.Fatalf("the way round ends at %q", w.Current().Hint)
	}
	if _, moved := w.Apply("e"); !moved || !w.Dead() {
		t.Fatalf("walking into the no-fly cell must kill: moved=%v dead=%v", moved, w.Dead())
	}
	if _, ok := NewWorldWithOptions(WorldOptions{DeathTrap: true}).FlightCommand("взлететь"); ok {
		t.Fatal("flight commands belong to the no-fly world only")
	}
}
