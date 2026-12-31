package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"sort"
	"strconv"
	"testing"
	"time"
)

// shiftStateRows renders a zone's state for comparison: every row as JSON,
// sorted, with what the write stamps on its own (ids, times, provenance)
// left out.
func shiftStateRows(st ShiftGuardState) []string {
	var out []string
	for _, r := range st.Rooms {
		r.ID, r.RecordedAt, r.RecordOrigin = 0, nil, ""
		b, _ := json.Marshal(r)
		out = append(out, "room "+string(b))
	}
	for _, e := range st.Edges {
		e.ID = 0
		b, _ := json.Marshal(e)
		out = append(out, "edge "+string(b))
	}
	for _, a := range st.Annotations {
		a.ID, a.UpdatedAt = 0, nil
		b, _ := json.Marshal(a)
		out = append(out, "annotation "+string(b))
	}
	sort.Strings(out)
	return out
}

// randomShiftCase builds a random small zone in a new map set of store —
// rooms with random exits (derived rows), sometimes a pipe run, a hand-drawn
// passage or wall, death-trap marks (some conditional) and notes on empty
// cells — and a random shift of it.
func randomShiftCase(t *testing.T, store *Store, seed int64) (int64, ShiftRoomsInput) {
	t.Helper()
	dirs10 := []string{"N", "S", "E", "W", "U", "D", "NE", "NW", "SE", "SW"}
	rng := rand.New(rand.NewSource(seed))
	used := map[[3]int]bool{}
	var rooms []Room
	if rng.Intn(2) == 0 {
		horiz := rng.Intn(2) == 0
		x0, y0, ln := rng.Intn(4), rng.Intn(4), 1+rng.Intn(3)
		for i := 0; i < ln; i++ {
			x, y, ch, ex := x0, y0+i, 12, "EW"
			if !horiz {
				x, y, ch, ex = x0+i, y0, 3, "NS"
			}
			used[[3]int{x, y, 0}] = true
			rooms = append(rooms, Room{Zone: "Z", X: x, Y: y, Pipe: true, Ch: ch, Exits: ex, EDirs: "[]", Doors: "[]"})
		}
	}
	for i := 0; i < 4+rng.Intn(5); i++ {
		x, y, l := rng.Intn(5), rng.Intn(5), 0
		if rng.Intn(6) == 0 {
			l = 1
		}
		if used[[3]int{x, y, l}] {
			continue
		}
		used[[3]int{x, y, l}] = true
		var ex []string
		for _, d := range dirs10 {
			if rng.Intn(4) == 0 {
				ex = append(ex, d)
			}
		}
		edirs, _ := json.Marshal(append([]string{}, ex...))
		tag := 100 + i
		rooms = append(rooms, Room{Zone: "Z", X: x, Y: y, L: l, Tag: &tag, Hint: fmt.Sprintf("Fuzz Room %d", i), EDirs: string(edirs), Doors: "[]"})
	}
	id, err := store.CreateMapSet(MapSetInput{Name: fmt.Sprintf("fuzz %d", seed), Rooms: rooms})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		if r.Pipe || rng.Intn(5) != 0 {
			continue
		}
		kind := TopoLink
		if rng.Intn(2) == 0 {
			kind = TopoBlockManualEdge
		}
		_, _, _ = store.ApplyTopologyOp(id, TopologyOp{Kind: kind, Zone: "Z", X: r.X, Y: r.Y, L: r.L, Dir: dirs10[rng.Intn(4)]})
	}
	yes := true
	for i := 0; i < 1+rng.Intn(3); i++ {
		x, y, l := rng.Intn(6)-1, rng.Intn(6)-1, 0
		if used[[3]int{x, y, l}] {
			continue
		}
		f := AnnotationFields{DT: &yes}
		if rng.Intn(3) == 0 {
			f.DTCond = &DTConditionPatch{Var: "fuzzvar" + strconv.Itoa(rng.Intn(2)), Value: "1"}
		}
		if rng.Intn(4) == 0 {
			note := "Fuzz note."
			f.Note = &note
		}
		if _, err := store.UpsertRoomAnnotation(id, "Z", x, y, l, f); err != nil {
			t.Fatal(err)
		}
	}
	var sel []ZoneCoord
	for _, r := range rooms {
		if rng.Intn(2) == 0 {
			sel = append(sel, ZoneCoord{X: r.X, Y: r.Y, L: r.L})
		}
	}
	return id, ShiftRoomsInput{Zone: "Z", Rooms: sel, Dir: []string{"N", "S", "E", "W"}[rng.Intn(4)], Distance: 1 + rng.Intn(3)}
}

// The guard check judges the zone after a shift built in memory
// (shiftAfterState), outside any transaction. It must be exactly the zone
// the write leaves: rooms, map rows (derived ones re-derived) and
// annotations (death-trap copies included). SHIFT_AFTER_STATE_SEEDS=N runs
// more seeds.
func TestShiftAfterStateMatchesTheWrite(t *testing.T) {
	n := 150
	if v := os.Getenv("SHIFT_AFTER_STATE_SEEDS"); v != "" {
		n, _ = strconv.Atoi(v)
	}
	store := newMapperTestStore(t)
	applied := 0
	for seed := int64(0); seed < int64(n); seed++ {
		id, in := randomShiftCase(t, store, seed)
		if len(in.Rooms) == 0 {
			continue
		}
		in, _ = NormalizeShiftRoomsShape(in)
		prep, err := store.prepareShift(id, in, false)
		if err != nil {
			continue
		}
		want := shiftStateRows(shiftAfterState(prep.d, prep.p, in))
		if _, _, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoShiftRooms, Shift: &in}); err != nil {
			t.Fatalf("seed %d: the write refused what the plan allowed: %v", seed, err)
		}
		after, err := loadShiftDataTx(store.db, id, "Z")
		if err != nil {
			t.Fatal(err)
		}
		got := shiftStateRows(shiftGuardState(after))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: the zone in memory is not the zone written\nmemory:\n%v\nwritten:\n%v", seed, want, got)
		}
		applied++
	}
	if applied < n/10 {
		t.Fatalf("only %d of %d seeds applied a shift", applied, n)
	}
	t.Logf("%d of %d seeds compared", applied, n)
}

// guardZone is a zone with a death trap (a mark on an empty cell), so the
// guard check runs; shifting Flint Hut, far from it, keeps every guard.
func guardZone(t *testing.T, store *Store) int64 {
	t.Helper()
	id, err := store.CreateMapSet(MapSetInput{Name: "guard", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 2, Pipe: true, Ch: 3, Exits: "NS", EDirs: "[]", Doors: "[]"},
		{Zone: "Z", X: 0, Y: 3, Hint: "Slate Hut", EDirs: "[]", Doors: "[]"},
		{Zone: "Z", X: 3, Y: 3, Hint: "Flint Hut", EDirs: "[]", Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := store.UpsertRoomAnnotation(id, "Z", 0, 1, 0, AnnotationFields{DT: &yes}); err != nil {
		t.Fatal(err)
	}
	return id
}

// oneRowWriteDuring runs a one-row write (a log append's shape) from inside
// the guard check — the check itself is the barrier — and reports whether it
// finished while the check was still running. A check that holds the write
// lock makes it wait.
func oneRowWriteDuring(t *testing.T, store *Store, id int64) (func(string, ShiftGuardState, ShiftGuardState) []ZoneCoord, func() (bool, bool)) {
	t.Helper()
	ran, finished := false, false
	check := func(zone string, before, after ShiftGuardState) []ZoneCoord {
		ran = true
		done := make(chan error, 1)
		go func() { done <- store.db.Exec("UPDATE map_sets SET name=name WHERE id=?", id).Error }()
		select {
		case err := <-done:
			finished = err == nil
		case <-time.After(2 * time.Second):
		}
		return nil
	}
	return check, func() (bool, bool) { return ran, finished }
}

// Neither a preview nor the guard part of a write holds the SQLite write
// lock: a one-row write made while the check runs commits at once.
func TestShiftGuardCheckHoldsNoWriteLock(t *testing.T) {
	store := newMapperTestStore(t)
	id := guardZone(t, store)
	in := ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{X: 3, Y: 3}}, Dir: "E", Distance: 1}

	check, result := oneRowWriteDuring(t, store, id)
	in.GuardCheck = check
	if _, err := store.PreviewShiftRooms(id, in); err != nil {
		t.Fatalf("preview: %v", err)
	}
	if ran, finished := result(); !ran || !finished {
		t.Fatalf("preview: check ran %v, a concurrent one-row write finished during it %v", ran, finished)
	}

	check, result = oneRowWriteDuring(t, store, id)
	in.GuardCheck = check
	if _, found, err := store.ApplyTopologyOp(id, TopologyOp{Kind: TopoShiftRooms, Shift: &in}); err != nil || !found {
		t.Fatalf("write: found %v err %v", found, err)
	}
	if ran, finished := result(); !ran || !finished {
		t.Fatalf("write: check ran %v, a concurrent one-row write finished during it %v", ran, finished)
	}
}

// A death-trap mark written between a shift's plan (and its guard check) and
// its write transaction cannot slip through: the write sees the zone is not
// the one judged, plans and judges again, and refuses the shift that would
// now drop the new mark's guard.
func TestShiftRoomsRejudgesAZoneThatChangedBeforeTheWrite(t *testing.T) {
	store := newMapperTestStore(t)
	id, err := store.CreateMapSet(MapSetInput{Name: "race", Rooms: []Room{
		{Zone: "Z", X: 0, Y: 2, Pipe: true, Ch: 3, Exits: "NS", EDirs: "[]", Doors: "[]"},
		{Zone: "Z", X: 0, Y: 3, Hint: "Slate Hut", EDirs: "[]", Doors: "[]"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	judged := 0
	in := ShiftRoomsInput{Zone: "Z", Rooms: []ZoneCoord{{Y: 2}}, Dir: "W", Distance: 2,
		GuardCheck: func(zone string, before, after ShiftGuardState) []ZoneCoord {
			judged++
			// Slate Hut's step west crossed the pipe into the mark; the pipe is gone.
			return []ZoneCoord{{X: 0, Y: 1}}
		}}
	yes := true
	store.shiftPreparedHook = func() {
		store.shiftPreparedHook = nil
		if _, err := store.UpsertRoomAnnotation(id, "Z", 0, 1, 0, AnnotationFields{DT: &yes}); err != nil {
			t.Error(err)
		}
	}
	_, _, err = store.ApplyTopologyOp(id, TopologyOp{Kind: TopoShiftRooms, Shift: &in})
	if !errors.Is(err, ErrShiftDTGuard) || judged != 1 {
		t.Fatalf("err = %v after %d guard check(s), want the guard refusal from the second plan", err, judged)
	}
	if rooms, _ := store.ListRooms(id); len(rooms) != 2 || rooms[0].Y != 2 {
		t.Fatalf("rooms after the refusal = %+v", rooms)
	}

	// A zone that keeps changing under the shift: stale after the retries.
	note, n := "", 0
	store.shiftPreparedHook = func() {
		n++
		note = fmt.Sprintf("Changed %d.", n)
		if _, err := store.UpsertRoomAnnotation(id, "Z", 5, 5, 0, AnnotationFields{Note: &note}); err != nil {
			t.Error(err)
		}
	}
	in.GuardCheck = nil
	in.Dir = "S"
	in.Rooms = []ZoneCoord{{Y: 3}}
	if _, _, err = store.ApplyTopologyOp(id, TopologyOp{Kind: TopoShiftRooms, Shift: &in}); !errors.Is(err, ErrShiftStaleRevision) || n != shiftRaceRetries {
		t.Fatalf("err = %v after %d plans, want stale after %d", err, n, shiftRaceRetries)
	}
}
