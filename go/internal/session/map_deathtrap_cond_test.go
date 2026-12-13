package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// Conditional death traps ("no fly"): a mark whose safety condition is "safe
// while $fly is 1". The guard, the hold's re-judge and the walk read the live
// session variables at the moment they decide.

// markCond writes the mark and its condition as the REST endpoint does and
// applies the stored row to the live index, as Manager.ApplyAnnotationDTShared.
func (h dtGuardHarness) markCond(t *testing.T, x, y int, dt *bool, name, value string) {
	t.Helper()
	anno, err := h.store.UpsertRoomAnnotation(h.setID, "Z", x, y, 0, storage.AnnotationFields{DT: dt, DTCond: &storage.DTConditionPatch{Var: name, Value: value}})
	if err != nil {
		t.Fatalf("UpsertRoomAnnotation: %v", err)
	}
	var cond *mapper.DTCondition
	if n, v, ok := anno.DTCondition(); ok {
		cond = &mapper.DTCondition{Var: n, Value: v}
	}
	h.s.ApplyDTMark("Z", x, y, 0, anno.DT, cond)
}

func yes() *bool { v := true; return &v }

// The grate (1,0) is a no-fly trap; the player stands in the cellar (0,0).
func TestDTConditionGuardBlocksUntilTheConditionHolds(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markCond(t, 1, 0, yes(), "fly", "1")
	h.anchor(0, 0)
	h.conn.Reset()

	h.send(t, "s", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("unset: a step into the no-fly cell was sent: %q", got)
	}
	h.send(t, "#var {fly} {0}", "input")
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("fly=0: a step into the no-fly cell was sent: %q", got)
	}
	if n := len(h.notices(t)); n != 2 {
		t.Fatalf("want two refusal notices, got %d", n)
	}

	// A trigger sets the variable, as the affects reply does: the next step goes
	// with no permission. The step in the same action reads the new value.
	h.send(t, "#action {^Вы парите над землёй$} {#var {fly} {1};s}", "input")
	h.conn.Reset()
	h.s.processLine("Вы парите над землёй")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("fly=1: the step was not sent: %q", got)
	}
	if n := len(h.notices(t)); n != 2 {
		t.Fatalf("no new refusal once the condition holds, got %d notices", n)
	}
}

// While the condition holds the step needs no permission and leaves an armed
// one for the step that does; an ordinary step afterwards still spends it.
func TestDTConditionStepDoesNotSpendAnArmedPermission(t *testing.T) {
	h := newDTGuardHarness(t)
	h.markCond(t, 1, 0, yes(), "fly", "1")
	h.anchor(0, 0)
	h.send(t, "#var {fly} {1}", "input")
	h.s.SetDeathTrapStepAllowed(true)
	h.conn.Reset()
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("the step was not sent: %q", got)
	}
	if !h.s.DeathTrapStepAllowed() {
		t.Fatal("a step into a trap that is safe now spent the permission")
	}
	h.anchor(1, 0)
	h.send(t, "e", "input")
	if h.s.DeathTrapStepAllowed() {
		t.Fatal("an ordinary step must still spend the permission")
	}
}

// A native is_dt room is made conditional by an annotation that carries only
// the condition (dt stays false).
func TestDTConditionOnANativeDeathTrap(t *testing.T) {
	h := newDTGuardHarnessWithRooms(t, []storage.Room{
		{Zone: "Z", X: 0, Y: 0, L: 0, Tag: intPtr(1), Hint: "Сырой погреб", Desc: "a", Exits: "S", EDirs: `["S"]`, Doors: "[]"},
		{Zone: "Z", X: 1, Y: 0, L: 0, Tag: intPtr(2), Hint: "Ржавая решётка", Desc: "b", Exits: "N", EDirs: `["N"]`, Doors: "[]", IsDT: true},
	})
	h.anchor(0, 0)
	h.conn.Reset()
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "" {
		t.Fatalf("native trap: %q sent", got)
	}
	h.markCond(t, 1, 0, nil, "fly", "1")
	h.send(t, "#var {fly} {1}", "input")
	h.send(t, "s", "input")
	if got := h.conn.String(); got != "s\n" {
		t.Fatalf("native trap with its condition met: %q", got)
	}
	// The condition survives an index rebuild from storage.
	h.s.reloadPreservingPosition()
	h.s.WithMapTracker(func(tr *mapper.Tracker) {
		if cond, ok := tr.Index().DTConditionAt(mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0}); !ok || cond.Var != "fly" || cond.Value != "1" {
			t.Fatalf("rebuilt index lost the condition: %+v %v", cond, ok)
		}
	})
}

// The hold's re-judge uses the variables at re-judge time. From the cellar,
// "s;e" holds e (deadly into the no-fly cell (0,1) only if s failed). The MUD
// refuses s; e is judged again from the cellar.
func TestDTConditionHeldStepIsJudgedWithTheVariablesAtRelease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flyThen string
		want    string
	}{{"condition met meanwhile", "1", "s\ne\n"}, {"still unmet", "0", "s\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDTGuardHarness(t)
			h.markCond(t, 0, 1, yes(), "fly", "1")
			h.anchor(0, 0)
			h.conn.Reset()
			h.send(t, "s;e", "input")
			if got := h.conn.String(); got != "s\n" {
				t.Fatalf("before the reply: %q, want e held", got)
			}
			// Not a movement: it goes at once, while e waits.
			h.send(t, "#var {fly} {"+tc.flyThen+"}", "input")
			h.s.mapMu.Lock()
			h.s.mapDetector = &refusingDetector{refusal: "Решётка заперта."}
			h.s.mapMu.Unlock()
			h.s.processLine("Решётка заперта.")
			if got := h.conn.String(); got != tc.want {
				t.Fatalf("after the refusal: sent %q, want %q", got, tc.want)
			}
		})
	}
}

// The map walk: S0 (0,0) south to A (1,0), the no-fly cell T (2,0), the far
// bank B (3,0); a detour from A east and round, D1 (1,1), D2 (2,1), D3 (3,1).
func noFlyWalkHarness(t *testing.T) dtGuardHarness {
	t.Helper()
	room := func(x, y, tag int, hint, exits string) storage.Room {
		dirs := strings.Fields(exits)
		return storage.Room{Zone: "Z", X: x, Y: y, L: 0, Tag: intPtr(tag), Hint: hint, Desc: hint, Exits: exits, EDirs: `["` + strings.Join(dirs, `","`) + `"]`, Doors: "[]"}
	}
	h := newDTGuardHarnessWithRooms(t, []storage.Room{
		room(0, 0, 1, "Площадка", "S"),
		room(1, 0, 2, "Край пустоты", "N S E"),
		room(2, 0, 3, "Над бездной", "N S"),
		room(3, 0, 4, "Дальний берег", "N E"),
		room(1, 1, 5, "Ивовый склон", "W S"),
		room(2, 1, 6, "Каменный брод", "N S"),
		room(3, 1, 7, "Тихий плёс", "N W"),
	})
	h.markCond(t, 2, 0, yes(), "fly", "1")
	h.anchor(0, 0)
	h.conn.Reset()
	return h
}

func TestDTConditionRoutesFollowTheVariable(t *testing.T) {
	h := noFlyWalkHarness(t)
	bank := mapper.Coord{Zone: "Z", X: 3, Y: 0, L: 0}
	plan := func() mapper.PathResult {
		var res mapper.PathResult
		h.s.WithMapTracker(func(tr *mapper.Tracker) {
			res = tr.Index().FindPathWith(tr.Position().Coord, func(r *mapper.IndexRoom) bool { return r.Coord == bank }, h.s.trapVars())
		})
		return res
	}
	if res := plan(); !res.Reachable || len(res.Steps) != 5 {
		t.Fatalf("unset: want the 5-hop detour, got %+v", res)
	}
	h.send(t, "#var {fly} {1}", "input")
	if res := plan(); !res.Reachable || len(res.Steps) != 3 || len(res.ConditionalTraps()) != 1 {
		t.Fatalf("fly=1: want the 3-hop short way through the cell, got %+v", res)
	}
	h.send(t, "#var {fly} {0}", "input")
	if res := plan(); len(res.Steps) != 5 {
		t.Fatalf("fly=0: want the detour again, got %+v", res)
	}
	// The walk plans the same way: the detour starts east after the first hop.
	st := h.s.StartMapWalk(bank)
	if !st.Active || st.Total != 5 {
		t.Fatalf("walk with fly=0 = %+v, want the 5-hop detour", st)
	}
}

// A walk planned while the condition held re-checks each hop when it sends it:
// the condition fails mid-walk, and the walk stops before the hop into the
// cell, with a notice. With the condition still met, the hop goes.
func TestDTConditionWalkStopsBeforeTheTrapWhenTheConditionFailsMidWalk(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flyTo string
	}{{"condition fails", "0"}, {"condition holds", "1"}} {
		t.Run(tc.name, func(t *testing.T) {
			h := noFlyWalkHarness(t)
			h.send(t, "#var {fly} {1}", "input")
			st := h.s.StartMapWalk(mapper.Coord{Zone: "Z", X: 3, Y: 0, L: 0})
			if !st.Active || st.Total != 3 || len(st.Conditions) != 1 || st.Conditions[0] != "fly = 1" {
				t.Fatalf("walk with fly=1 = %+v, want the 3-hop short way through fly = 1", st)
			}
			if got := h.conn.String(); got != "s\n" {
				t.Fatalf("first hop: %q", got)
			}
			// Flight ends while the first hop is on its way.
			h.send(t, "#var {fly} {"+tc.flyTo+"}", "input")
			confirmWalkAt(h.s, mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0})
			snap, active := h.s.MapWalkSnapshot()
			if tc.flyTo == "1" {
				if got := h.conn.String(); got != "s\ns\n" || !active {
					t.Fatalf("condition still met: sent %q active %v, want the hop into the cell", got, active)
				}
				return
			}
			if got := h.conn.String(); got != "s\n" {
				t.Fatalf("the walk stepped into the no-fly cell after the condition failed: %q", got)
			}
			if active {
				t.Fatalf("the walk goes on: %+v", snap)
			}
			if !h.hasLog(t, "The safety condition fly = 1 no longer holds — route stopped before a death trap.") {
				t.Fatal("the stop notice is missing from the game output")
			}
			var last MapWalkState
			h.mu.Lock()
			for _, m := range *h.msgs {
				if m.Type == "map_walk" {
					last = MapWalkState{State: m.WalkState, Reason: m.WalkReason}
				}
			}
			h.mu.Unlock()
			if cond, ok := MapWalkDTConditionFromReason(last.Reason); last.State != "stopped" || !ok || cond != "fly = 1" {
				t.Fatalf("last walk broadcast = %+v", last)
			}
		})
	}
}
