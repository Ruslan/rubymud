package perfgen

// Benchmarks of the storage and mapper hot paths on a generated database.
//
//   cd go && go test ./internal/perfgen -run '^$' -bench . -benchtime 2s
//
// PERF_LOG_LINES sizes the log (default 300000; a large real log is ~3M and
// takes about ten times as long to generate). Two map sets of the real shape
// (82 zones, ~8.2k rooms) are always generated. The database is built once
// per process in a temporary directory.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

var (
	sharedOnce sync.Once
	sharedDB   *Database
	sharedErr  error
	sharedDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedDB != nil {
		sharedDB.Store.Close()
	}
	if sharedDir != "" {
		os.RemoveAll(sharedDir)
	}
	os.Exit(code)
}

func shared(b *testing.B) *Database {
	b.Helper()
	sharedOnce.Do(func() {
		lines := 300000
		if v, err := strconv.Atoi(os.Getenv("PERF_LOG_LINES")); err == nil && v > 0 {
			lines = v
		}
		sharedDir, sharedErr = os.MkdirTemp("", "rubymud-perf-")
		if sharedErr != nil {
			return
		}
		sharedDB, sharedErr = BuildDatabase(filepath.Join(sharedDir, "perf.db"), lines, 2)
	})
	if sharedErr != nil {
		b.Fatalf("build database: %v", sharedErr)
	}
	return sharedDB
}

// One game line through the store, as processLine writes it (FTS trigger
// included), on a log that already holds PERF_LOG_LINES rows.
func BenchmarkAppendLogLine(b *testing.B) {
	db := shared(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		text := fmt.Sprintf("A quill of willow light drifts past the cairn %d.", i)
		if _, err := db.Store.AppendLogEntryWithOverlays(db.SessionID, "main", text, text, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// The same while two readers keep the pool busy, as the web server and MCP do
// during play: the writer then lands on whichever pooled connection is free.
func BenchmarkAppendLogLineWithReaders(b *testing.B) {
	db := shared(b)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, _ = db.Store.LatestVisibleLogID(db.SessionID)
				_, _ = db.Store.ListZones(db.MapSetIDs[0])
			}
		}()
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		text := fmt.Sprintf("A quill of willow light drifts past the cairn %d.", i)
		if _, err := db.Store.AppendLogEntryWithOverlays(db.SessionID, "main", text, text, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	close(stop)
	wg.Wait()
}

// The command-hint anchor every typed and MCP command looks up before it is
// written to the MUD, once a log rotation has archived the oldest lines (an
// archive boundary below every generated line: all of them are the session's
// lines since that rotation). The anchor must be a walk to the newest line,
// whatever the log's size: a sort of every line since the rotation took
// about 600 ms per command on a 311k-line session.
func BenchmarkCommandHintAnchorAfterRotation(b *testing.B) {
	db := shared(b)
	const boundaryKey = "logs.archive.boundary_id"
	old, err := db.Store.GetSetting(boundaryKey)
	if err != nil {
		b.Fatal(err)
	}
	if err := db.Store.SetSetting(boundaryKey, "1"); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = db.Store.SetSetting(boundaryKey, old) })
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		anchor, err := db.Store.LatestCommandHintAnchor(db.SessionID)
		if err != nil {
			b.Fatal(err)
		}
		if anchor.EntryID == 0 {
			b.Fatal("no anchor")
		}
	}
}

// Page open / reconnect: the newest 500 visible lines of every buffer.
func BenchmarkRestoreRecentLogsPerBuffer(b *testing.B) {
	db := shared(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Store.RecentLogsPerBuffer(db.SessionID, 500); err != nil {
			b.Fatal(err)
		}
	}
}

// Scrolling back: 200 lines before a point in the middle of the log.
func BenchmarkLogPageBefore(b *testing.B) {
	db := shared(b)
	latest, err := db.Store.LatestLogID(db.SessionID)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Store.LogRangeDetailed(db.SessionID, latest/2, 200); err != nil {
			b.Fatal(err)
		}
	}
}

// Log search for a phrase that is nowhere: the whole log is scanned.
func BenchmarkSearchLogsNoMatch(b *testing.B) {
	db := shared(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := db.Store.SearchLogsDetailed(db.SessionID, "qwzx", 5, 0); err != nil {
			b.Fatal(err)
		}
	}
}

// The tracker index rebuild that follows every topology write (an
// autorecorded step, a cell patch, undo), as Session.buildActiveIndex does it.
func BenchmarkRebuildActiveIndex(b *testing.B) {
	db := shared(b)
	setID := db.MapSetIDs[len(db.MapSetIDs)-1]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		set, err := db.Store.GetMapSet(setID)
		if err != nil {
			b.Fatal(err)
		}
		rooms, err := db.Store.ListRooms(setID)
		if err != nil {
			b.Fatal(err)
		}
		edges, err := db.Store.ListMapEdges(setID)
		if err != nil {
			b.Fatal(err)
		}
		idx := mapper.BuildIndexWithEdges(setID, rooms, edges)
		idx.TopologyRevision = set.TopologyRevision
		if _, err := db.Store.ListRoomAnnotations(setID, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func largestZone(b *testing.B, st *storage.Store, setID int64) string {
	zones, err := st.ListZones(setID)
	if err != nil {
		b.Fatal(err)
	}
	best, n := "", 0
	for _, z := range zones {
		if z.RoomCount > n {
			best, n = z.Zone, z.RoomCount
		}
	}
	return best
}

// The map pane's zone load (/api/rooms) for the largest zone.
func BenchmarkListSlimRoomsLargestZone(b *testing.B) {
	db := shared(b)
	setID := db.MapSetIDs[len(db.MapSetIDs)-1]
	zone := largestZone(b, db.Store, setID)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Store.ListSlimRooms(setID, zone); err != nil {
			b.Fatal(err)
		}
	}
}

// The map pane's zone list, fetched on every pane reload.
func BenchmarkListZones(b *testing.B) {
	db := shared(b)
	setID := db.MapSetIDs[len(db.MapSetIDs)-1]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Store.ListZones(setID); err != nil {
			b.Fatal(err)
		}
	}
}

// Cross-zone room search with no hit: every room of the set is compared.
func BenchmarkSearchMapRoomsNoMatch(b *testing.B) {
	db := shared(b)
	setID := db.MapSetIDs[len(db.MapSetIDs)-1]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.Store.SearchMapRooms(setID, "qwzx", "", 20); err != nil {
			b.Fatal(err)
		}
	}
}

// A route across the largest zone on the in-memory index.
func BenchmarkFindPathAcrossZone(b *testing.B) {
	db := shared(b)
	setID := db.MapSetIDs[len(db.MapSetIDs)-1]
	rooms, err := db.Store.ListRooms(setID)
	if err != nil {
		b.Fatal(err)
	}
	edges, err := db.Store.ListMapEdges(setID)
	if err != nil {
		b.Fatal(err)
	}
	idx := mapper.BuildIndexWithEdges(setID, rooms, edges)
	zone := largestZone(b, db.Store, setID)
	var first, last *mapper.IndexRoom
	for _, r := range idx.Rooms() {
		if r.Zone != zone {
			continue
		}
		if first == nil {
			first = r
		}
		last = r
	}
	goal := last.Coord
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx.FindPath(first.Coord, func(r *mapper.IndexRoom) bool { return r.Coord == goal })
	}
}
