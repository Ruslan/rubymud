package storage

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Every log line here is invented, never game output.

// explainPlan is the EXPLAIN QUERY PLAN detail of query, one step a line.
func explainPlan(t *testing.T, db *gorm.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.Raw("EXPLAIN QUERY PLAN "+query, args...).Rows()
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

// floorSource is the main database after a rotation that archived ids up to
// floor, with every query it runs captured.
func floorSource(t *testing.T, floor int64) (*Store, int64, logSource, *queryCaptureLogger) {
	t.Helper()
	st, _, sessionID := openFileStore(t)
	for i := 0; i < 40; i++ {
		text := fmt.Sprintf("a quiet test line %d", i)
		if _, err := st.AppendLogEntryWithOverlays(sessionID, "main", text, text, nil); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	capture := &queryCaptureLogger{Interface: logger.Default.LogMode(logger.Silent)}
	src := logSource{db: st.db.Session(&gorm.Session{Logger: capture}), floor: floor}
	return st, sessionID, src, capture
}

// A time-ordered read with no time bounds (a date-unbounded page, the
// mud_lua_test replay) must walk the (session_id, created_at) index. With
// the floor as a plain `id > ?` SQLite ranged the session_id index over
// every line since the rotation and sorted them: about 400 ms on 311k lines.
func TestTimeOrderedReadsAfterARotationNeedNoSort(t *testing.T) {
	st, sessionID, src, capture := floorSource(t, 10)

	var page []LogRecord
	if err := dateRangeQuery(src, sessionID, SQLiteTime{}, SQLiteTime{}).Order("created_at ASC, id ASC").Limit(100).Find(&page).Error; err != nil {
		t.Fatalf("date range: %v", err)
	}
	if len(page) != 30 {
		t.Fatalf("date range read %d lines, want the 30 above the floor", len(page))
	}
	var lines []LogRecord
	if err := mudLinesQuery(src, sessionID, SQLiteTime{}, SQLiteTime{}, 0, 0).Find(&lines).Error; err != nil {
		t.Fatalf("mud lines: %v", err)
	}
	if len(lines) != 30 {
		t.Fatalf("mud lines read %d, want the 30 above the floor", len(lines))
	}

	checked := 0
	for _, q := range capture.queries {
		if !strings.Contains(q, "ORDER BY created_at ASC") {
			continue
		}
		checked++
		if !strings.Contains(q, "id > 10") {
			t.Fatalf("query does not skip archived ids: %s", q)
		}
		plan := explainPlan(t, st.db, q)
		if strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, "log_entries_session_created_idx") {
			t.Errorf("time-ordered read must walk log_entries_session_created_idx without a sort; plan:\n%s\nquery: %s", plan, q)
		}
	}
	if checked != 2 {
		t.Fatalf("checked %d time-ordered queries, want 2: %q", checked, capture.queries)
	}
}

// An id-bounded read whose own lower bound is below the floor takes the
// floor as its one lower bound. With both bounds SQLite ranged on one and
// filtered the other, and the plan text does not show which: LogContext
// near the floor walked every line between them (about 100 ms a call on
// 311k lines). The plan cannot tell, so the bound itself is checked.
func TestIDBoundedReadsFoldTheFloorIntoTheirLowerBound(t *testing.T) {
	const floor = 25
	_, sessionID, src, capture := floorSource(t, floor)

	entries, err := visibleIDRangeIn(src, sessionID, "", 5, 30, false, 100)
	if err != nil {
		t.Fatalf("visibleIDRangeIn: %v", err)
	}
	if len(entries) != 4 || entries[0].ID != 26 || entries[3].ID != 29 {
		t.Fatalf("visibleIDRangeIn(5, 30) = %d lines from %v, want 26..29", len(entries), entries)
	}
	var lines []LogRecord
	if err := mudLinesQuery(src, sessionID, SQLiteTime{}, SQLiteTime{}, 3, 28).Find(&lines).Error; err != nil {
		t.Fatalf("mud lines: %v", err)
	}
	if len(lines) != 3 || lines[0].ID != 26 {
		t.Fatalf("mud lines [3, 28] = %d from %v, want 26..28", len(lines), lines)
	}
	page, err := searchLogsIn(src, sessionID, "", "*quiet test line 2[78]*", 3, 0)
	if err != nil {
		t.Fatalf("searchLogsIn: %v", err)
	}
	if len(page.matches) != 2 {
		t.Fatalf("search matched %v, want lines 27 and 28", page.matches)
	}

	var rangeQ, mudQ, contextQ string
	for _, q := range capture.queries {
		switch {
		case strings.Contains(q, "WITH RECURSIVE matches"):
			contextQ = q
		case strings.Contains(q, "id < 30"):
			rangeQ = q
		case strings.Contains(q, "id <= 28"):
			mudQ = q
		}
	}
	folded := regexp.MustCompile(`(^|[^+.\w])id > 25\b`)
	below := regexp.MustCompile(`(^|[^+.\w])id >=? [0-9]\b`)
	for name, q := range map[string]string{"visibleIDRangeIn": rangeQ, "mud lines": mudQ} {
		if q == "" {
			t.Fatalf("%s query not captured: %q", name, capture.queries)
		}
		if !folded.MatchString(q) || below.MatchString(q) {
			t.Errorf("%s: the floor must be its one lower bound on id: %s", name, q)
		}
	}
	if contextQ == "" {
		t.Fatalf("search context query not captured: %q", capture.queries)
	}
	for _, bound := range []string{"le_next.id > max(walk.id, 25)", "le_previous.id < walk.id AND le_previous.id > 25", "le_prior.id < log_entries.id AND le_prior.id > 25"} {
		if !strings.Contains(contextQ, bound) {
			t.Errorf("search context walk lacks %q: %s", bound, contextQ)
		}
	}
}
