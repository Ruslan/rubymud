package session

import (
	"testing"

	"rubymud/go/internal/mapper"
)

// A MUD line's movement decisions come after its trigger effects
// (line_gate.go): a trigger on the line that answers a step may change a
// death trap's safety condition before the next step is judged.

// The line that drains the queue a held step waits for also fires a trigger
// that sets fly=0: the held step is judged after that trigger ran, so it is
// refused instead of being sent into the no-fly cell.
func TestDTConditionHeldStepIsJudgedAfterTheSameLinesTriggers(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markCond(t, 0, 1, yes(), "fly", "1")
	h.anchor(0, 0)
	h.conn.Reset()
	h.send(t, "s;e", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("before the reply the wire holds %q, want only s", got)
	}
	h.send(t, "#var {fly} {1}", "input")
	h.send(t, "#action {^Решётка заперта.$} {#var {fly} {0}}", "input")
	h.s.mapMu.Lock()
	h.s.mapDetector = &refusingDetector{refusal: "Решётка заперта."}
	h.s.mapMu.Unlock()
	h.s.processLine("Решётка заперта.")
	if v, _ := h.s.vm.Variable("fly"); v != "0" {
		t.Fatalf("fly = %q, want the trigger's 0", v)
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("held e was sent into the no-fly cell although its line set fly=0: wire %q", got)
	}
}

// The room event that confirms a walk hop arrives with a line whose trigger
// sets fly=0: the next hop, into the no-fly cell, is judged after that trigger
// and the walk stops before the trap.
func TestDTConditionWalkHopIsJudgedAfterTheSameLinesTriggers(t *testing.T) {
	h := noFlyWalkHarness(t)
	h.send(t, "#var {fly} {1}", "input")
	h.send(t, "#action {^PROMPT$} {#var {fly} {0}}", "input")
	h.conn.Reset()
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 3, Y: 0, L: 0})
	if !st.Active || st.Total != 3 {
		t.Fatalf("walk with fly=1 = %+v, want the 3-hop short way", st)
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("first hop %q, want s", got)
	}
	h.s.mapMu.Lock()
	h.s.mapDetector = &queuedWalkDetector{events: []mapper.RoomEvent{{Hint: "Край пустоты", Desc: "Край пустоты", Exits: "N S E"}}}
	h.s.mapMu.Unlock()
	h.s.processLine("PROMPT")
	if v, _ := h.s.vm.Variable("fly"); v != "0" {
		t.Fatalf("fly = %q, want the trigger's 0", v)
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("walk hop into the no-fly cell was sent although its line set fly=0: wire %q", got)
	}
	if snap, active := h.s.MapWalkSnapshot(); active {
		t.Fatalf("the walk goes on after fly=0: %+v", snap)
	}
	if !h.hasLog(t, "The safety condition fly = 1 no longer holds — route stopped before a death trap.") {
		t.Fatal("the stop notice is missing from the game output")
	}
}
