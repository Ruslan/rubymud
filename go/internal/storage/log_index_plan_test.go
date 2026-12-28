package storage

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func mustParseTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("parse %q: %v", value, err)
	}
	return parsed
}

// The log queries must keep using the indexes that migration 036 left in
// place; a plan that falls back to a scan of the whole session would turn
// scrollback restore of a small buffer into a read of every line.
func TestLogQueriesUseTheRetainedIndexes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	var dropped int64
	s.db.Raw(`SELECT count(*) FROM sqlite_master WHERE name IN ('log_entries_session_window_created_idx', 'log_entries_source_idx')`).Scan(&dropped)
	if dropped != 0 {
		t.Fatalf("redundant log indexes still exist: %d", dropped)
	}
	var fts int64
	s.db.Raw(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'log_entries_fts%' OR name IN ('log_entries_ai', 'log_entries_ad', 'log_entries_au')`).Scan(&fts)
	if fts != 0 {
		t.Fatalf("the unused log FTS index or its triggers still exist: %d objects", fts)
	}

	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := s.db.Raw("EXPLAIN QUERY PLAN "+query, args...).Rows()
		if err != nil {
			t.Fatalf("explain %s: %v", query, err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan plan: %v", err)
			}
			lines = append(lines, detail)
		}
		return strings.Join(lines, "\n")
	}

	var from, to SQLiteTime
	from.Time = mustParseTime(t, "2026-01-01T00:00:00Z")
	to.Time = mustParseTime(t, "2026-01-02T00:00:00Z")
	exportSQL, exportArgs := buildExportUnion(ExportStreamOptions{SessionID: 1, From: from, To: to})

	// The restore query exactly as the store issues it.
	capture := &queryCaptureLogger{Interface: logger.Default.LogMode(logger.Silent)}
	captured := &Store{db: s.db.Session(&gorm.Session{Logger: capture})}
	if _, err := captured.LogEntriesForBuffer(1, "chat", 500); err != nil {
		t.Fatalf("LogEntriesForBuffer: %v", err)
	}
	if len(capture.queries) == 0 {
		t.Fatal("no restore query captured")
	}

	cases := []struct {
		name, query, want string
		args              []any
	}{
		{"restore one buffer", capture.queries[0], "log_entries_session_window_id_idx", nil},
		{"html export range", exportSQL, "log_entries_session_created_idx", exportArgs},
		{"date range", `SELECT * FROM log_entries WHERE session_id = ? AND created_at >= ? AND created_at <= ? ORDER BY created_at, id LIMIT 100`, "log_entries_session_created_idx", []any{1, "2026-01-01", "2026-01-02"}},
		{"paging", `SELECT * FROM log_entries WHERE session_id = ? AND id < ? ORDER BY id DESC LIMIT 100`, "log_entries_session_id_idx", []any{1, 1000}},
	}
	for _, c := range cases {
		got := plan(c.query, c.args...)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: plan does not use %s:\n%s", c.name, c.want, got)
		}
	}
}

// Every typed and MCP command looks up its command-hint anchor before it is
// written to the MUD. After a log rotation the lookup also excludes archived
// ids; written as a plain `id > floor` that range made SQLite pick the
// session_id index and sort every line of the session since the rotation,
// about 600 ms per command on a 311k-line session. The lookup must walk the
// (session_id, created_at) index from the newest line and stop at the first
// visible one, with no sort.
func TestCommandHintAnchorAfterARotationNeedsNoSort(t *testing.T) {
	st, _, sessionID := openFileStore(t)
	var newest int64
	for i := 0; i < 50; i++ {
		id, err := st.AppendLogEntryWithOverlays(sessionID, "main", "a line", "a line", nil)
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		if i == 9 {
			// As a committed rotation leaves it: ids up to here are archived.
			if err := st.SetSetting(logArchiveBoundaryKey, strconv.FormatInt(id, 10)); err != nil {
				t.Fatalf("set boundary: %v", err)
			}
		}
		newest = id
	}

	capture := &queryCaptureLogger{Interface: logger.Default.LogMode(logger.Silent)}
	captured := &Store{db: st.db.Session(&gorm.Session{Logger: capture}), dbPath: st.dbPath}
	anchor, err := captured.LatestCommandHintAnchor(sessionID)
	if err != nil {
		t.Fatalf("LatestCommandHintAnchor: %v", err)
	}
	if anchor.EntryID != newest {
		t.Fatalf("anchor = %d, want the newest line %d", anchor.EntryID, newest)
	}
	var query string
	for _, q := range capture.queries {
		if strings.Contains(q, "ORDER BY created_at DESC") {
			query = q
		}
	}
	if query == "" {
		t.Fatalf("anchor query not captured: %q", capture.queries)
	}
	if !strings.Contains(query, "id >") {
		t.Fatalf("anchor query does not exclude archived ids: %s", query)
	}

	rows, err := st.db.Raw("EXPLAIN QUERY PLAN " + query).Rows()
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, detail)
	}
	plan := strings.Join(lines, "\n")
	if strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, "log_entries_session_created_idx") {
		t.Fatalf("anchor lookup must walk log_entries_session_created_idx without a sort; plan:\n%s\nquery: %s", plan, query)
	}
}
