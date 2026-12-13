package mapper

import (
	"testing"

	"rubymud/go/internal/storage"
)

// Conditional death traps ("no fly"): the index stores the safety condition,
// the caller's variables decide. Invented rooms (N = x-1): the start (0,0),
// a ledge (1,0), the no-fly cell (2,0), the far bank (3,0); a detour east.

func varsOf(m map[string]string) VarLookup {
	return func(name string) (string, bool) {
		v, ok := m[name]
		return v, ok
	}
}

var fly = DTCondition{Var: "fly", Value: "1"}

func TestDTConditionHoldsOnlyOnAnExactStringMatch(t *testing.T) {
	for _, tc := range []struct {
		vars VarLookup
		want bool
	}{
		{nil, false},
		{varsOf(map[string]string{}), false},
		{varsOf(map[string]string{"fly": "1"}), true},
		{varsOf(map[string]string{"fly": "0"}), false},
		{varsOf(map[string]string{"fly": "1 "}), false},
		{varsOf(map[string]string{"fly": "01"}), false},
		{varsOf(map[string]string{"FLY": "1"}), false},
	} {
		if got := fly.Holds(tc.vars); got != tc.want {
			t.Fatalf("Holds = %v, want %v", got, tc.want)
		}
	}
	if (DTCondition{Var: "fly", Value: ""}).Holds(varsOf(map[string]string{})) {
		t.Fatal("an unset variable must not equal the empty string")
	}
}

func noFlyLine(withDetour bool, native bool) []storage.Room {
	startExits, bankExits := "S", "N"
	if withDetour {
		startExits, bankExits = "S E", "N E"
	}
	var trapOpts []func(*storage.Room)
	if native {
		trapOpts = append(trapOpts, withDT())
	}
	rooms := []storage.Room{
		mkRoom("Z", 0, 0, 0, 1, "Выступ над бездной", "a", startExits, 0),
		mkRoom("Z", 1, 0, 0, 2, "Край пустоты", "b", "N S", 0),
		mkRoom("Z", 2, 0, 0, 3, "Над бездной", "c", "N S", 0, trapOpts...),
		mkRoom("Z", 3, 0, 0, 4, "Дальний берег", "d", bankExits, 0),
	}
	if withDetour {
		rooms = append(rooms,
			mkRoom("Z", 0, 1, 0, 5, "Ивовый склон", "e", "W S", 0),
			mkRoom("Z", 1, 1, 0, 6, "Каменный брод", "f", "N S", 0),
			mkRoom("Z", 2, 1, 0, 7, "Галечная коса", "g", "N S", 0),
			mkRoom("Z", 3, 1, 0, 8, "Тихий плёс", "h", "N W", 0),
		)
	}
	return rooms
}

// A route to the far bank: the detour while the condition fails, the short way
// through the cell while it holds, and back. Marked by annotation and native
// is_dt alike. No rebuild in between: the variables are read per search.
func TestFindPathWithTakesTheShortWayOnlyWhileTheConditionHolds(t *testing.T) {
	start, trap, bank := Coord{"Z", 0, 0, 0}, Coord{"Z", 2, 0, 0}, Coord{"Z", 3, 0, 0}
	toBank := func(r *IndexRoom) bool { return r.Coord == bank }
	for _, native := range []bool{false, true} {
		rooms := noFlyLine(true, native)
		idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
		if !native {
			idx.ApplyAnnotationDT([]Coord{trap})
		}
		idx.ApplyDTConditions(map[Coord]DTCondition{trap: fly})
		if !idx.HasDeathTraps() {
			t.Fatal("a conditional trap is a trap for the guard's short-circuit")
		}
		vars := map[string]string{}
		lookup := varsOf(vars)

		res := idx.FindPathWith(start, toBank, lookup)
		if !res.Reachable || len(res.Steps) != 5 || len(res.ConditionalTraps()) != 0 {
			t.Fatalf("native=%v unset: want the 5-step detour, got %+v", native, res)
		}
		if !idx.DeadlyAt(trap, lookup) || idx.SafeTrapAt(trap, lookup) {
			t.Fatal("unset: the cell is deadly")
		}

		vars["fly"] = "1"
		res = idx.FindPathWith(start, toBank, lookup)
		if !res.Reachable || len(res.Steps) != 3 {
			t.Fatalf("native=%v fly=1: want the 3-step short way, got %+v", native, res)
		}
		if res.Steps[1].To != trap || res.Steps[1].IsDT || len(res.Steps[1].CondTraps) != 1 || res.Steps[1].CondTraps[0] != trap {
			t.Fatalf("native=%v: the hop into the cell must name it as conditional: %+v", native, res.Steps[1])
		}
		if got := res.ConditionalTraps(); len(got) != 1 || got[0] != trap {
			t.Fatalf("ConditionalTraps = %v", got)
		}
		if idx.DeadlyAt(trap, lookup) || !idx.SafeTrapAt(trap, lookup) || !idx.DeathTrapAt(trap) {
			t.Fatal("fly=1: safe now, still a trap")
		}
		// FindPath has no variables: every condition fails.
		if res := idx.FindPath(start, toBank); len(res.Steps) != 5 {
			t.Fatalf("FindPath without variables must avoid the cell: %+v", res)
		}

		vars["fly"] = "0"
		if res := idx.FindPathWith(start, toBank, lookup); !res.Reachable || len(res.Steps) != 5 {
			t.Fatalf("native=%v fly=0: want the detour again, got %+v", native, res)
		}
		// A route that ends in the cell: refused while deadly, planned while safe.
		toTrap := func(r *IndexRoom) bool { return r.Coord == trap }
		if res := idx.FindPathWith(start, toTrap, lookup); !res.DTTarget {
			t.Fatalf("a deadly target must be refused: %+v", res)
		}
		vars["fly"] = "1"
		if res := idx.FindPathWith(start, toTrap, lookup); !res.Reachable || len(res.Steps) != 2 {
			t.Fatalf("a safe conditional target is an ordinary room: %+v", res)
		}
	}
}

// With no detour, the trap-only reason stands while the condition fails and is
// gone while it holds: the route goes through.
func TestTrapOnlyReasonFollowsTheCondition(t *testing.T) {
	start, trap, bank := Coord{"Z", 0, 0, 0}, Coord{"Z", 2, 0, 0}, Coord{"Z", 3, 0, 0}
	toBank := func(r *IndexRoom) bool { return r.Coord == bank }
	rooms := noFlyLine(false, false)
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	idx.ApplyAnnotationDT([]Coord{trap})
	idx.SetDTCondition(trap, &fly)
	vars := map[string]string{"fly": "0"}
	res := idx.FindPathWith(start, toBank, varsOf(vars))
	if res.Reachable || !res.TrapOnly {
		t.Fatalf("fly=0: want trap-only, got %+v", res)
	}
	vars["fly"] = "1"
	res = idx.FindPathWith(start, toBank, varsOf(vars))
	if !res.Reachable || res.TrapOnly || len(res.Steps) != 3 {
		t.Fatalf("fly=1: want the route through, got %+v", res)
	}
	// Clearing the condition makes the trap unconditional again.
	idx.SetDTCondition(trap, nil)
	if res := idx.FindPathWith(start, toBank, varsOf(vars)); res.Reachable || !res.TrapOnly {
		t.Fatalf("condition cleared: want trap-only, got %+v", res)
	}
	if _, ok := idx.DTConditionAt(trap); ok {
		t.Fatal("cleared condition still reported")
	}
}

// A condition stored for a cell that is not (or no longer) a trap means nothing.
func TestDTConditionOnACellThatIsNotATrapIsIgnored(t *testing.T) {
	rooms := noFlyLine(false, false)
	idx := BuildIndexWithEdges(1, rooms, deriveFixtureEdges(1, rooms, nil))
	trap := Coord{"Z", 2, 0, 0}
	idx.SetDTCondition(trap, &fly)
	if _, ok := idx.DTConditionAt(trap); ok || idx.DeadlyAt(trap, nil) || idx.SafeTrapAt(trap, nil) {
		t.Fatal("not a trap: no condition, not deadly, not a safe trap")
	}
	idx.SetAnnotationDT(trap, true)
	if cond, ok := idx.DTConditionAt(trap); !ok || cond != fly {
		t.Fatalf("marked: condition %v %v", cond, ok)
	}
}
