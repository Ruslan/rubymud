package storage

// Log archives: old log lines move out of the main database into compressed,
// read-only SQLite files in <data dir>/logs (see logarchive and
// docs/agents/sqlite.md, "Log archives"). Only search, export, the date-range
// log view and the MCP log reads look into them; scrollback restore, paging
// and the game loop read the main database alone.
//
// Each archive holds one contiguous range of log ids, (previous boundary,
// boundary], whose lines all predate its window end ("through"). The
// committed state lives in app_settings: the boundary (largest archived id),
// through, and the list of committed archive files with their id ranges.
// Only listed files are read; anything else in the directory (a half-written
// archive, a file from another database) is ignored and moved to quarantine/
// by the next rotation. Main-database rows that are archived already (id at
// or below the boundary and older than through) are skipped by the readers
// that combine both, so a crash between committing an archive and deleting
// its rows never shows a line twice; and new lines always get ids above the
// boundary (appendLogEntry), so nothing new is ever mistaken for archived.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"gorm.io/gorm"
)

const (
	logArchiveBoundaryKey  = "logs.archive.boundary_id"
	logArchiveThroughKey   = "logs.archive.through"
	logArchiveLastRunKey   = "logs.archive.last_rotation_at"
	logArchiveCommittedKey = "logs.archive.committed"
	// Consecutive failed rotations and when the last one failed: the next
	// try waits 1 h, 2 h, 4 h ... up to a day.
	logArchiveFailuresKey    = "logs.archive.failures"
	logArchiveLastFailureKey = "logs.archive.last_failure_at"

	logArchiveFormatVersion = "1"
	// logArchiveOpenHandles bounds the archives kept open between requests,
	// so paging through search results does not reopen a file every page.
	logArchiveOpenHandles = 4
	// logArchiveIdleClose closes an archive nobody used for this long.
	logArchiveIdleClose = 2 * time.Minute
)

// logArchiveSchema is created in a fresh archive. No foreign keys (there is no
// sessions table) and only the indexes the archive readers use: search and
// context walk session_id/id, the per-buffer forms session_id/window_name/id,
// export and the date view session_id/created_at, the visibility test and the
// command search log_overlays(log_entry_id) and (overlay_type).
var logArchiveSchema = []string{
	`CREATE TABLE %[1]s.log_entries (
  id INTEGER PRIMARY KEY,
  session_id INTEGER NOT NULL,
  stream TEXT NOT NULL,
  window_name TEXT,
  raw_text TEXT NOT NULL,
  plain_text TEXT NOT NULL,
  raw_bytes BLOB,
  encoding TEXT,
  source_type TEXT NOT NULL,
  source_id TEXT,
  received_at TEXT NOT NULL,
  created_at TEXT NOT NULL
)`,
	`CREATE TABLE %[1]s.log_overlays (
  id INTEGER PRIMARY KEY,
  log_entry_id INTEGER NOT NULL,
  overlay_type TEXT NOT NULL,
  layer INTEGER NOT NULL DEFAULT 0,
  start_offset INTEGER,
  end_offset INTEGER,
  payload_json TEXT NOT NULL,
  source_type TEXT NOT NULL,
  source_id TEXT,
  created_at TEXT NOT NULL
)`,
	`CREATE TABLE %[1]s.archive_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
}

var logArchiveIndexes = []string{
	`CREATE INDEX %[1]s.log_entries_session_id_idx ON log_entries(session_id)`,
	`CREATE INDEX %[1]s.log_entries_session_created_idx ON log_entries(session_id, created_at)`,
	`CREATE INDEX %[1]s.log_entries_session_window_id_idx ON log_entries(session_id, window_name, id)`,
	`CREATE INDEX %[1]s.log_overlays_log_entry_id_idx ON log_overlays(log_entry_id)`,
	`CREATE INDEX %[1]s.log_overlays_type_idx ON log_overlays(overlay_type)`,
}

// logArchiveMeta is the archive_meta table: the authority on what an archive
// holds once it is open (the file name only prunes before opening).
type logArchiveMeta struct {
	From, To     time.Time // window [From, To), UTC midnights
	MinID, MaxID int64     // id range of the rows
	Entries      int64
	Overlays     int64
	CreatedAt    time.Time
}

func (m logArchiveMeta) rows() map[string]string {
	return map[string]string{
		"format_version": logArchiveFormatVersion,
		"window_from":    m.From.UTC().Format(time.RFC3339),
		"window_to":      m.To.UTC().Format(time.RFC3339),
		"min_id":         strconv.FormatInt(m.MinID, 10),
		"max_id":         strconv.FormatInt(m.MaxID, 10),
		"entries":        strconv.FormatInt(m.Entries, 10),
		"overlays":       strconv.FormatInt(m.Overlays, 10),
		"created_at":     m.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func readLogArchiveMeta(db *gorm.DB) (logArchiveMeta, error) {
	var rows []struct{ Key, Value string }
	if err := db.Raw(`SELECT key, value FROM archive_meta`).Scan(&rows).Error; err != nil {
		return logArchiveMeta{}, err
	}
	values := map[string]string{}
	for _, r := range rows {
		values[r.Key] = r.Value
	}
	if values["format_version"] != logArchiveFormatVersion {
		return logArchiveMeta{}, fmt.Errorf("unknown archive format %q", values["format_version"])
	}
	var m logArchiveMeta
	var err error
	parseTime := func(key string) time.Time {
		t, e := time.Parse(time.RFC3339, values[key])
		if e != nil && err == nil {
			err = fmt.Errorf("archive_meta %s: %w", key, e)
		}
		return t.UTC()
	}
	parseInt := func(key string) int64 {
		v, e := strconv.ParseInt(values[key], 10, 64)
		if e != nil && err == nil {
			err = fmt.Errorf("archive_meta %s: %w", key, e)
		}
		return v
	}
	m.From, m.To, m.CreatedAt = parseTime("window_from"), parseTime("window_to"), parseTime("created_at")
	m.MinID, m.MaxID = parseInt("min_id"), parseInt("max_id")
	m.Entries, m.Overlays = parseInt("entries"), parseInt("overlays")
	return m, err
}

// LogArchiveDir is the directory of this store's log archives: logs/ next to
// the database file. Empty for an in-memory database.
func (s *Store) LogArchiveDir() string {
	if s == nil || s.dbPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.dbPath), "logs")
}

// committedArchive is one entry of the committed list.
type committedArchive struct {
	Name  string `json:"name"`
	MinID int64  `json:"min_id"`
	MaxID int64  `json:"max_id"`
}

// logArchiveState is the committed rotation state.
type logArchiveState struct {
	boundary    int64
	through     time.Time
	lastRun     time.Time
	committed   []committedArchive
	pending     string
	failures    int
	lastFailure time.Time
}

// throughBound is through in created_at comparison form ("" if unset).
func (st logArchiveState) throughBound() string {
	if st.through.IsZero() {
		return ""
	}
	return sqliteTimeBound(st.through)
}

func (st logArchiveState) committedByName() map[string]committedArchive {
	m := make(map[string]committedArchive, len(st.committed))
	for _, c := range st.committed {
		m[c.Name] = c
	}
	return m
}

func (s *Store) logArchiveState() (logArchiveState, error) {
	var st logArchiveState
	values := map[string]string{}
	var rows []AppSetting
	if err := s.db.Where("key IN ?", []string{logArchiveBoundaryKey, logArchiveThroughKey, logArchiveLastRunKey, logArchiveCommittedKey, logArchivePendingKey, logArchiveFailuresKey, logArchiveLastFailureKey}).Find(&rows).Error; err != nil {
		return st, err
	}
	for _, r := range rows {
		values[r.Key] = r.Value
	}
	var err error
	parseTime := func(key string) time.Time {
		raw := values[key]
		if raw == "" {
			return time.Time{}
		}
		t, e := time.Parse(time.RFC3339Nano, raw)
		if e != nil && err == nil {
			err = fmt.Errorf("%s: %w", key, e)
		}
		return t.UTC()
	}
	parseInt := func(key string) int64 {
		raw := values[key]
		if raw == "" {
			return 0
		}
		v, e := strconv.ParseInt(raw, 10, 64)
		if e != nil && err == nil {
			err = fmt.Errorf("%s: %w", key, e)
		}
		return v
	}
	st.boundary = parseInt(logArchiveBoundaryKey)
	st.through = parseTime(logArchiveThroughKey)
	st.lastRun = parseTime(logArchiveLastRunKey)
	st.pending = values[logArchivePendingKey]
	st.failures = int(parseInt(logArchiveFailuresKey))
	st.lastFailure = parseTime(logArchiveLastFailureKey)
	if raw := values[logArchiveCommittedKey]; raw != "" {
		if e := json.Unmarshal([]byte(raw), &st.committed); e != nil && err == nil {
			err = fmt.Errorf("%s: %w", logArchiveCommittedKey, e)
		}
	}
	return st, err
}

// logArchiveBoundary is the committed boundary alone.
func (s *Store) logArchiveBoundary() (int64, error) {
	st, err := s.logArchiveState()
	return st.boundary, err
}

