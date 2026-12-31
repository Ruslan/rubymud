package session

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"

	"rubymud/go/internal/storage"
)

// TestShiftRoomsGuardFuzz: random small maps — rooms with random exits (any
// of the ten directions), sometimes a straight pipe run, a second floor,
// death-trap marks on empty cells (some conditional), notes — and a random
// set shifted N/S/E/W by 1..3. Whenever the shift is applied, no step of any
// room that entered a death trap before may enter none after: the death-trap
// guard (stepRiskLocked) is read for every room and direction on both sides.
//
// A fixed seed range and the seeds that once dropped a guard
// (shiftGuardFuzzRegressions) run in normal `go test`; SHIFT_GUARD_FUZZ_SEEDS=N runs
// seeds 0..N-1 (SHIFT_GUARD_FUZZ_START moves the start), and
// SHIFT_GUARD_FUZZ_SEED=S replays one seed with its map in the log.
// shiftGuardFuzzRegressions are seeds whose shift once dropped a guard: a
// step without an exit, a step across a pipe's side or diagonal.
var shiftGuardFuzzRegressions = []int64{196, 523, 772, 1006, 1014, 1214, 1237, 1601, 1907}

func TestShiftRoomsGuardFuzz(t *testing.T) {
	start, n := 0, 40
	if v := os.Getenv("SHIFT_GUARD_FUZZ_SEEDS"); v != "" {
		n, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("SHIFT_GUARD_FUZZ_START"); v != "" {
		start, _ = strconv.Atoi(v)
	}
	replay := os.Getenv("SHIFT_GUARD_FUZZ_SEED")
	if replay != "" {
		start, _ = strconv.Atoi(replay)
		n = 1
	}
	var mu sync.Mutex
	counts := map[string]int{}
	const chunk = 50
	t.Run("seeds", func(t *testing.T) {
		if os.Getenv("SHIFT_GUARD_FUZZ_SEEDS") == "" && replay == "" {
			t.Run("regressions", func(t *testing.T) {
				t.Parallel()
				local := map[string]int{}
				for _, seed := range shiftGuardFuzzRegressions {
					local[fuzzShiftGuard(t, seed, false)]++
				}
				mu.Lock()
				for k, v := range local {
					counts["regressions "+k] += v
				}
				mu.Unlock()
			})
		}
		for from := start; from < start+n; from += chunk {
			to := min(from+chunk, start+n)
			t.Run(fmt.Sprintf("%d-%d", from, to-1), func(t *testing.T) {
				t.Parallel()
				local := map[string]int{}
				for seed := from; seed < to; seed++ {
					local[fuzzShiftGuard(t, int64(seed), replay != "")]++
				}
				mu.Lock()
				for k, v := range local {
					counts[k] += v
				}
				mu.Unlock()
			})
		}
	})
	t.Logf("seeds %d..%d: %v", start, start+n-1, counts)
}

// fuzzShiftGuard runs one seed and returns its outcome: "applied", "skipped"
// or "refused: <reason>". A dropped guard fails the test.
func fuzzShiftGuard(t *testing.T, seed int64, verbose bool) string {
	t.Helper()
	dirs10 := []string{"N", "S", "E", "W", "U", "D", "NE", "NW", "SE", "SW"}
	rng := rand.New(rand.NewSource(seed))
	used := map[[3]int]bool{}
	var rooms []storage.Room
	if rng.Intn(2) == 0 {
		horiz := rng.Intn(2) == 0
		x0, y0, ln := rng.Intn(4), rng.Intn(4), 1+rng.Intn(3)
		for i := 0; i < ln; i++ {
			x, y, ch, ex := x0, y0+i, 12, "EW"
			if !horiz {
				x, y, ch, ex = x0+i, y0, 3, "NS"
			}
			used[[3]int{x, y, 0}] = true
			rooms = append(rooms, storage.Room{Zone: "Z", X: x, Y: y, Pipe: true, Ch: ch, Exits: ex, EDirs: "[]", Doors: "[]"})
		}
	}
	nr := 4 + rng.Intn(5)
	for i := 0; i < nr; i++ {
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
		r := editRoom(x, y, 100+i, fmt.Sprintf("Fuzz Room %d", i), ex...)
		r.L = l
		rooms = append(rooms, r)
	}
	s, _ := storedMapSession(t, rooms)
	set := activeSetID(t, s)
	yes := true
	for i := 0; i < 1+rng.Intn(3); i++ {
		x, y, l := rng.Intn(6)-1, rng.Intn(6)-1, 0
		if rng.Intn(5) == 0 {
			l = 1
		}
		if used[[3]int{x, y, l}] {
			continue
		}
		f := storage.AnnotationFields{DT: &yes}
		if rng.Intn(3) == 0 {
			f.DTCond = &storage.DTConditionPatch{Var: "fuzzvar" + strconv.Itoa(rng.Intn(2)), Value: "1"}
		}
		if rng.Intn(4) == 0 {
			note := "Fuzz note."
			f.Note = &note
			if rng.Intn(2) == 0 {
				f.DT = nil
			}
		}
		if _, err := s.store.UpsertRoomAnnotation(set, "Z", x, y, l, f); err != nil {
			t.Fatal(err)
		}
	}
	s.LoadActiveMapSet()
	var sel []storage.ZoneCoord
	for _, r := range rooms {
		if rng.Intn(2) == 0 {
			sel = append(sel, storage.ZoneCoord{X: r.X, Y: r.Y, L: r.L})
		}
	}
	if len(sel) == 0 {
		return "skipped"
	}
	dir := []string{"N", "S", "E", "W"}[rng.Intn(4)]
	in := storage.ShiftRoomsInput{Zone: "Z", Rooms: sel, Dir: dir, Distance: 1 + rng.Intn(3)}
	if verbose {
		for _, r := range rooms {
			t.Logf("room %q (%d,%d,%d) pipe=%v exits=%q", r.Hint, r.X, r.Y, r.L, r.Pipe, r.Exits)
		}
		annos, _ := s.store.ListRoomAnnotations(set, "Z")
		for _, a := range annos {
			t.Logf("annotation (%d,%d,%d) dt=%v cond=%v note=%q", a.X, a.Y, a.L, a.DT, a.DTSafeVar, a.Note)
		}
		t.Logf("shift %v %s by %d", sel, dir, in.Distance)
	}
	want := guardOfEveryStep(t, s)
	_, _, previewErr := s.PreviewShiftRooms(in)
	out, err := s.ShiftRooms(in)
	if (previewErr == nil) != (err == nil) {
		t.Errorf("seed %d: the preview said %v, the write %v", seed, previewErr, err)
	}
	if err != nil {
		var ref *storage.ShiftRefusal
		if errors.As(err, &ref) {
			return "refused: " + ref.Err.Error()
		}
		return "refused: " + err.Error()
	}
	if !out.Write.Applied {
		return "skipped"
	}
	got := guardOfEveryStep(t, s)
	dropped := false
	for k, v := range want {
		if v != trapNone && got[k] == trapNone {
			dropped = true
			t.Errorf("seed %d (%s by %d, set %v, copies %v): %s guard %v -> %v", seed, dir, in.Distance, sel, out.Plan.DTCopies, k, v, got[k])
		}
	}
	if dropped {
		return "guard dropped"
	}
	return "applied"
}
