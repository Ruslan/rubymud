package mapper

import (
	"sort"

	"rubymud/go/internal/storage"
)

// guardDirs are the steps the death-trap guard judges from a room: every
// direction word, whether or not the map has an exit for it.
var guardDirs = []string{"N", "S", "E", "W", "U", "D", "NE", "NW", "SE", "SW"}

// ShiftStepGuardsLost is the shift's death-trap guard check
// (storage.ShiftRoomsInput.GuardCheck): one zone before and after a shift, as
// storage holds it. For every room and every direction it computes what the
// guard computes (StepTargetsOn — the same code, exit or no exit, through any
// pipe run on the step's way) and returns the death-trap cells of the before
// state whose guard the after state no longer gives: a step that entered a
// trap must still enter one at least as strong — an unconditional trap, or
// one with the same safety condition. Rooms are matched by id (a shift keeps
// it). Nil means every guard holds.
func ShiftStepGuardsLost(zone string, before, after storage.ShiftGuardState) []storage.ZoneCoord {
	bi := shiftGuardIndex(before)
	if !bi.HasDeathTraps() {
		return nil
	}
	ai := shiftGuardIndex(after)
	at := make(map[int64]Coord, len(after.Rooms))
	for _, r := range after.Rooms {
		if !r.Pipe && r.Zone == zone {
			at[r.ID] = Coord{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L}
		}
	}
	lost := map[Coord]bool{}
	for _, r := range before.Rooms {
		if r.Pipe || r.Zone != zone {
			continue
		}
		cb := Coord{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L}
		ca, ok := at[r.ID]
		if !ok {
			continue // not a room the shift keeps (it never removes one)
		}
		for _, dir := range guardDirs {
			had := StepTargetsOn(bi, []Coord{cb}, dir)
			var traps []Coord
			for _, c := range had {
				if bi.DeathTrapAt(c) {
					traps = append(traps, c)
				}
			}
			if len(traps) == 0 {
				continue
			}
			has := StepTargetsOn(ai, []Coord{ca}, dir)
			for _, c := range traps {
				if !trapCovered(bi, c, ai, has) {
					lost[c] = true
				}
			}
		}
	}
	if len(lost) == 0 {
		return nil
	}
	out := make([]storage.ZoneCoord, 0, len(lost))
	for c := range lost {
		out = append(out, storage.ZoneCoord{X: c.X, Y: c.Y, L: c.L})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.L != b.L {
			return a.L < b.L
		}
		if a.X != b.X {
			return a.X < b.X
		}
		return a.Y < b.Y
	})
	return out
}

// trapCovered: does one of cells hold a trap in ai that is deadly whenever
// the trap at c in bi is — an unconditional one, or the same condition?
func trapCovered(bi *Index, c Coord, ai *Index, cells []Coord) bool {
	cond, conditional := bi.DTConditionAt(c)
	for _, n := range cells {
		if !ai.DeathTrapAt(n) {
			continue
		}
		nc, nConditional := ai.DTConditionAt(n)
		if !nConditional || (conditional && nc == cond) {
			return true
		}
	}
	return false
}

// shiftGuardIndex builds one zone's index with its death-trap overlay, as
// the session builds the live one (buildActiveIndexFromStorage).
func shiftGuardIndex(st storage.ShiftGuardState) *Index {
	idx := BuildIndexWithEdges(0, st.Rooms, st.Edges)
	var dt []Coord
	conds := map[Coord]DTCondition{}
	for _, a := range st.Annotations {
		c := Coord{Zone: a.Zone, X: a.X, Y: a.Y, L: a.L}
		if a.DT {
			dt = append(dt, c)
		}
		if name, value, ok := a.DTCondition(); ok {
			conds[c] = DTCondition{Var: name, Value: value}
		}
	}
	idx.ApplyAnnotationDT(dt)
	idx.ApplyDTConditions(conds)
	return idx
}
