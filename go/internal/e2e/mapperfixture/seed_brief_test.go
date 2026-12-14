package mapperfixture

import (
	"path/filepath"
	"testing"

	"rubymud/go/internal/e2e/fiveroom"
	"rubymud/go/internal/storage"
)

// The brief gallery is seeded whole, with the full descriptions a full-mode map
// holds, so the twins differ only by description.
func TestSeedBriefGalleryHoldsEveryRoomWithItsDescription(t *testing.T) {
	runDir := t.TempDir()
	result, err := Seed(Options{RunDir: runDir, DBPath: filepath.Join(runDir, "mudhost.db"), MUDHost: "127.0.0.1", MUDPort: 40123, Brief: true})
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(runDir, "mudhost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rooms, err := store.ListRooms(result.MapSetID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != len(fiveroom.BriefRoomIDs()) {
		t.Fatalf("brief gallery seeded %d rooms", len(rooms))
	}
	for _, id := range fiveroom.BriefRoomIDs() {
		want, x, y, l, _ := fiveroom.BriefRoom(id)
		cell := result.Rooms[id]
		if cell != (storage.EdgeCell{Zone: fiveroom.BriefZone, X: x, Y: y, L: l}) {
			t.Fatalf("room %d cell = %+v", id, cell)
		}
		found := false
		for _, r := range rooms {
			if r.Zone == cell.Zone && r.X == x && r.Y == y && r.L == l {
				found = r.Hint == want.Hint && r.Desc == want.Desc && r.Desc != ""
			}
		}
		if !found {
			t.Fatalf("room %d is not stored with its name and description", id)
		}
	}
}
