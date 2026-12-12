package walkfixture

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// committedFixtures are the fixtures the live E2E and the demo replay.
func committedFixtures(t *testing.T) []string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "e2e", "fixtures")
	var paths []string
	for _, dir := range []string{"walks", "demo"} {
		found, err := filepath.Glob(filepath.Join(root, dir, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, found...)
	}
	if len(paths) == 0 {
		t.Fatal("no committed walk fixtures found")
	}
	return paths
}

// update rewrites each committed fixture's stored expectation from the
// fixture alone (its rooms and steps), after an intended change to the mapper
// that Expect has been changed to follow:
//
//	go test ./internal/e2e/walkfixture -run TestCommittedFixturesMatchTheirExpectation -update
//
// Review the diff of e2e/fixtures before committing it.
var update = flag.Bool("update", false, "rewrite the committed fixtures' stored expectations from Expect")

// The stored expectation is what Expect computes from the fixture today: a
// change to either shows up here, not as a puzzling live E2E failure.
func TestCommittedFixturesMatchTheirExpectation(t *testing.T) {
	for _, path := range committedFixtures(t) {
		f, err := LoadFixture(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Expect(f)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if *update {
			f.Expect = got
			data, err := MarshalFixture(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if f.Expect == nil {
			t.Fatalf("%s: no expectation (run with -update)", path)
		}
		if !reflect.DeepEqual(got, f.Expect) {
			want, _ := json.Marshal(f.Expect)
			have, _ := json.Marshal(got)
			t.Fatalf("%s: stored expectation differs from Expect (after an intended change, rewrite it with -update)\nstored:   %.400s\ncomputed: %.400s", path, want, have)
		}
	}
}

// Every room of every fixture must reach the mapper exactly as stored, through
// the real rmud profile, with every exits variant the walk shows.
func TestCommittedFixtureRoomsParseWithTheRMUDProfile(t *testing.T) {
	for _, path := range committedFixtures(t) {
		f, err := LoadFixture(path)
		if err != nil {
			t.Fatal(err)
		}
		variants := map[int]map[string]bool{}
		for _, r := range f.Rooms {
			variants[r.ID] = map[string]bool{r.Exits: true}
		}
		for _, s := range f.Steps {
			if s.To != 0 && s.Exits != "" {
				variants[s.To][s.Exits] = true
			}
		}
		for _, r := range f.Rooms {
			for exits := range variants[r.ID] {
				ev, ok := feedBlock(t, RenderRoom(r, exits, false))
				if !ok || ev.Hint != r.Hint || ev.Desc != strings.Join(r.Desc, " ") {
					t.Fatalf("%s room %d (%s): parsed %+v", filepath.Base(path), r.ID, exits, ev)
				}
			}
		}
	}
}

// Every room the expectation records in the walk's main frame sits exactly
// where dead reckoning over the walk's real moves put it: autorecord keeps the
// walked geometry (rooms in a relocation frame have no fixed offset).
func TestCommittedFixtureExpectationKeepsTheWalkGeometry(t *testing.T) {
	for _, path := range committedFixtures(t) {
		f, err := LoadFixture(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range f.Expect.Rooms {
			room, ok := f.RoomByID(r.Room)
			if !ok {
				t.Fatalf("%s: expected room %d is not a fixture room", filepath.Base(path), r.Room)
			}
			if room.Frame == 0 && (room.X != r.X || room.Y != r.Y || room.L != r.L) {
				t.Errorf("%s room %d: expected at %d,%d,%d, walked at %d,%d,%d", filepath.Base(path), r.Room, r.X, r.Y, r.L, room.X, room.Y, room.L)
			}
		}
	}
}
