package perfgen

import (
	"path/filepath"
	"testing"
)

func TestBuildDatabaseHasTheExpectedShape(t *testing.T) {
	db, err := BuildDatabase(filepath.Join(t.TempDir(), "perf.db"), 5000, 1)
	if err != nil {
		t.Fatalf("BuildDatabase: %v", err)
	}
	defer db.Store.Close()
	gdb := db.Store.DB()

	var lines, indexed, overlays int64
	gdb.Raw("SELECT count(*) FROM log_entries WHERE session_id = ?", db.SessionID).Scan(&lines)
	gdb.Raw("SELECT count(*) FROM log_entries_fts").Scan(&indexed)
	gdb.Raw("SELECT count(*) FROM log_overlays").Scan(&overlays)
	if lines != 5000 || indexed != 5000 {
		t.Fatalf("lines=%d fts=%d, want 5000 each", lines, indexed)
	}
	if overlays < 150 || overlays > 500 {
		t.Fatalf("overlays=%d, want roughly 6.5%% of the lines", overlays)
	}
	var buffers int64
	gdb.Raw("SELECT count(DISTINCT window_name) FROM log_entries").Scan(&buffers)
	if buffers < 3 {
		t.Fatalf("buffers=%d, want main plus side buffers", buffers)
	}

	setID := db.MapSetIDs[0]
	var rooms, zones, edges, largest int64
	gdb.Raw("SELECT count(*), count(DISTINCT zone) FROM rooms WHERE map_set_id = ?", setID).Row().Scan(&rooms, &zones)
	gdb.Raw("SELECT count(*) FROM map_edges WHERE map_set_id = ?", setID).Scan(&edges)
	gdb.Raw("SELECT max(c) FROM (SELECT count(*) c FROM rooms WHERE map_set_id = ? GROUP BY zone)", setID).Scan(&largest)
	if zones != 82 || rooms < 7000 || rooms > 9000 || largest != 440 {
		t.Fatalf("rooms=%d zones=%d largest=%d", rooms, zones, largest)
	}
	if edges < rooms {
		t.Fatalf("edges=%d for %d rooms: the grid should be mostly connected", edges, rooms)
	}
	active, ok, err := db.Store.GetActiveMapSetID(db.SessionID)
	if err != nil || !ok || active != setID {
		t.Fatalf("active set = %d %v %v, want %d", active, ok, err, setID)
	}
}
