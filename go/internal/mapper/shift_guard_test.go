package mapper

import (
	"reflect"
	"testing"

	"rubymud/go/internal/storage"
)

// A step into a trap keeps its guard only through a trap at least as strong:
// unconditional, or the same safety condition.
func TestShiftStepGuardsLostComparesTrapStrength(t *testing.T) {
	hall := storage.Room{ID: 7, Zone: "Quiet Moor", X: 0, Y: 0, Hint: "Peat Hall", EDirs: "[]", Doors: "[]"}
	mark := func(v string) []storage.RoomAnnotation {
		a := storage.RoomAnnotation{Zone: "Quiet Moor", X: 0, Y: 1, DT: true}
		if v != "" {
			value := "1"
			a.DTSafeVar, a.DTSafeValue = &v, &value
		}
		return []storage.RoomAnnotation{a}
	}
	state := func(annos []storage.RoomAnnotation) storage.ShiftGuardState {
		return storage.ShiftGuardState{Rooms: []storage.Room{hall}, Annotations: annos}
	}
	lost := []storage.ZoneCoord{{X: 0, Y: 1}}
	for _, tc := range []struct {
		name          string
		before, after []storage.RoomAnnotation
		want          []storage.ZoneCoord
	}{
		{"no mark after", mark(""), nil, lost},
		{"the same unconditional mark", mark(""), mark(""), nil},
		{"a conditional mark for an unconditional one", mark(""), mark("rope"), lost},
		{"the same condition", mark("rope"), mark("rope"), nil},
		{"another condition", mark("rope"), mark("wings"), lost},
		{"an unconditional mark for a conditional one", mark("rope"), mark(""), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShiftStepGuardsLost("Quiet Moor", state(tc.before), state(tc.after)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("lost = %v, want %v", got, tc.want)
			}
		})
	}
}
