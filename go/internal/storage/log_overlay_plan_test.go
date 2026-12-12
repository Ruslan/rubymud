package storage

import (
	"fmt"
	"strings"
	"testing"
)

// Restoring a page loads the overlays of the newest 500 lines of each buffer.
// Without ANALYZE statistics SQLite preferred the overlay_type index for that
// query, so every restore walked every command hint, button and substitution
// ever stored (about 145k rows on a 2.86M-line log, some 300 ms per page
// open) to keep the few that belong to 500 lines. The query must probe the
// log_entry_id index once per line instead.
func TestLoadOverlaysProbesByLogEntry(t *testing.T) {
	st, _, sessionID := openFileStore(t)
	var ids []int64
	for i := 0; i < 600; i++ {
		id, err := st.AppendLogEntryWithOverlays(sessionID, "main", fmt.Sprintf("line %d", i), fmt.Sprintf("line %d", i), nil)
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		ids = append(ids, id)
		if i%3 == 0 {
			if err := st.AppendCommandHintToLatestLogEntry(sessionID, "look"); err != nil {
				t.Fatalf("command overlay: %v", err)
			}
		}
	}
	type planRow struct {
		Detail string `gorm:"column:detail"`
	}
	var plan []planRow
	if err := st.db.Raw("EXPLAIN QUERY PLAN "+displayOverlaysSQL, ids[100:]).Scan(&plan).Error; err != nil {
		t.Fatalf("explain: %v", err)
	}
	var details []string
	for _, row := range plan {
		details = append(details, row.Detail)
	}
	joined := strings.Join(details, "\n")
	if !strings.Contains(joined, "log_overlays_log_entry_id_idx") {
		t.Fatalf("overlay load must search by log_entry_id; plan:\n%s", joined)
	}

	entries := make([]LogEntry, 0, 500)
	for _, id := range ids[100:] {
		entries = append(entries, LogEntry{ID: id, RawText: "x", PlainText: "x"})
	}
	if err := st.loadOverlays(entries); err != nil {
		t.Fatalf("loadOverlays: %v", err)
	}
	withCommands := 0
	for _, e := range entries {
		if len(e.Commands) > 0 {
			withCommands++
		}
	}
	if withCommands == 0 {
		t.Fatalf("expected command hints on the loaded entries")
	}
}
