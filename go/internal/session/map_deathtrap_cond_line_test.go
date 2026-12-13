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

// A replacement walk queued while a hop is in flight starts on the line that
// confirms the hop: it is planned after that line's triggers, so with fly=0 it
// takes the way round instead of stepping into the no-fly cell.
func TestDTConditionReplacementWalkIsPlannedAfterTheSameLinesTriggers(t *testing.T) {
	h := noFlyWalkHarness(t)
	h.send(t, "#var {fly} {1}", "input")
	h.send(t, "#action {^PROMPT$} {#var {fly} {0}}", "input")
	h.conn.Reset()
	if st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0}); !st.Active {
		t.Fatalf("first walk: %+v", st)
	}
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("first hop %q, want s", got)
	}
	// A new destination beyond the no-fly cell while s is in flight.
	h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 3, Y: 0, L: 0})
	h.s.mapMu.Lock()
	h.s.mapDetector = &queuedWalkDetector{events: []mapper.RoomEvent{{Hint: "Край пустоты", Desc: "Край пустоты", Exits: "N S E"}}}
	h.s.mapMu.Unlock()
	h.s.processLine("PROMPT")
	if v, _ := h.s.vm.Variable("fly"); v != "0" {
		t.Fatalf("fly = %q, want the trigger's 0", v)
	}
	if got := h.conn.String(); got != "s\ne\n" {
		t.Fatalf("replacement walk after fly=0 sent %q, want s then the way round (e)", got)
	}
	if snap, active := h.s.MapWalkSnapshot(); !active || snap.Total != 4 || len(snap.Conditions) != 0 {
		t.Fatalf("replacement walk = %+v active=%v, want the 4-hop way round", snap, active)
	}
}

// A walk started from outside (REST, MCP) while a MUD line is being read sends
// its first hop only once that line's triggers ran.
func TestDTConditionWalkStartedDuringALineWaitsForItsTriggers(t *testing.T) {
	h := noFlyWalkHarness(t)
	h.send(t, "#var {fly} {1}", "input")
	h.conn.Reset()
	h.anchor(1, 0)
	h.s.beginLine()
	st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 3, Y: 0, L: 0})
	if !st.Active {
		h.s.endLine()
		t.Fatalf("walk with fly=1 = %+v", st)
	}
	if got := h.conn.String(); got != "" {
		h.s.endLine()
		t.Fatalf("a hop went out in the middle of a line: %q", got)
	}
	// The line's trigger: fly=0.
	h.s.vm.ProcessInputDetailed("#var {fly} {0}")
	h.s.endLine()
	if got := h.conn.String(); got != "" {
		t.Fatalf("the hop into the no-fly cell went out after the line set fly=0: %q", got)
	}
	if _, active := h.s.MapWalkSnapshot(); active {
		t.Fatal("the walk goes on after fly=0")
	}
	if !h.hasLog(t, "The safety condition fly = 1 no longer holds — route stopped before a death trap.") {
		t.Fatal("the stop notice is missing from the game output")
	}
}
