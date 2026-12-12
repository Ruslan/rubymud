package mapper

import (
	"fmt"
	"testing"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/storage"
)

// The memo must answer exactly what mapimport.Fingerprint answers, keyed on
// the full raw text: a rebuilt index that reuses a remembered value for a room
// whose description changed would keep matching the old room.
func TestIndexFingerprintsMatchRecomputation(t *testing.T) {
	rooms := []storage.Room{
		{Zone: "Test Vale", X: 0, Y: 0, Hint: "Quiet Glade", Desc: "Ferns lean over a mossy stone.", Exits: "north east"},
		{Zone: "Test Vale", X: 1, Y: 0, Hint: "Quiet Glade", Desc: "Ferns lean over a mossy stone.", Exits: "north"},
		{Zone: "Test Vale", X: 2, Y: 0, Hint: "Тихая  поляна", Desc: "Папоротник.Камень", Exits: "(север) восток"},
	}
	for round := 0; round < 3; round++ {
		if round == 2 {
			rooms[0].Desc = "Ferns lean over a mossy stone, now cracked."
		}
		idx := BuildIndexWithEdges(1, rooms, nil)
		for _, r := range rooms {
			ir := idx.byCoord[Coord{Zone: r.Zone, X: r.X, Y: r.Y, L: r.L}]
			if want := mapimport.Fingerprint(r.Hint, r.Desc, r.Exits); ir.Fingerprint != want {
				t.Fatalf("round %d room %s: fingerprint %s, recomputed %s", round, r.Hint, ir.Fingerprint, want)
			}
		}
	}
}

func TestFingerprintMemoStartsOverWhenFull(t *testing.T) {
	var memo fingerprintMemo
	for i := 0; i <= fingerprintMemoMax; i++ {
		desc := fmt.Sprintf("Room number %d of the test location.", i)
		if got, want := memo.fingerprint("Hall", desc, "north"), mapimport.Fingerprint("Hall", desc, "north"); got != want {
			t.Fatalf("entry %d: %s != %s", i, got, want)
		}
	}
	if n := len(memo.m); n > fingerprintMemoMax || n == 0 {
		t.Fatalf("memo holds %d entries, want 1..%d", n, fingerprintMemoMax)
	}
}
