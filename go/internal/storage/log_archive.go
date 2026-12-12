package storage

// Log archives: old log lines move out of the main database into compressed,
// read-only SQLite files in <data dir>/logs (see logarchive and
// docs/agents/sqlite.md, "Log archives"). Only search, export, the date-range
// log view and the MCP log reads look into them; scrollback restore, paging
// and the game loop read the main database alone.
//
// Each archive holds the lines of one id range, (after, through], that
// predate its window end. The committed state lives in app_settings: the list
// of committed archives with their ranges and window ends, the boundary (the
// largest id any range covers) and the newest window end. Only listed files
// are read; anything else in the directory (a half-written archive, a file
// from another database) is ignored and moved to quarantine/ by the next
// rotation. A main-database row inside an archive's range and older than its
// window end is archived already and skipped by the readers that combine both,
// so a crash between committing an archive and deleting its rows never shows
// a line twice, while any other row stays visible. New lines get ids above
// the boundary and above the window being archived (appendLogEntry), so
// nothing new lands inside an archive's range.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"gorm.io/gorm"

	"rubymud/go/internal/logarchive"
)

const (
	logArchiveBoundaryKey  = "logs.archive.boundary_id"
	logArchiveThroughKey   = "logs.archive.through"
	logArchiveLastRunKey   = "logs.archive.last_rotation_at"
	logArchiveCommittedKey = "logs.archive.committed"
	// logArchivePendingThroughKey is the top id of the window being archived,
	// set before the build and cleared at the commit (appendLogEntry keeps
	// new ids above it).
	logArchivePendingThroughKey = "logs.archive.pending_through"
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

// committedArchive is one entry of the committed list: the file and the main
// database lines it took, ids (AfterID, ThroughID] that predate To.
type committedArchive struct {
	Name      string    `json:"name"`
	MinID     int64     `json:"min_id"`
	MaxID     int64     `json:"max_id"`
	AfterID   int64     `json:"after_id"`
	ThroughID int64     `json:"through_id"`
	To        time.Time `json:"window_to"`
	// Redo: the file was lost before all its lines left the main database
	// (it was damaged and went to quarantine, or it disappeared). Its lines
	// still in the main database stay visible, nothing deletes them, and the
	// next rotation archives them again under the same name.
	Redo bool `json:"redo,omitempty"`
	// MissingSince: the file was missing when a run wanted to delete its
	// lines. Only if it is still missing logArchiveMissingGrace later does
	// the entry become redo (a briefly unmounted or moved directory must not
	// turn a whole archive into a smaller one).
	MissingSince time.Time `json:"missing_since,omitempty"`
}

// covers reports whether id is in the archive's id range.
func (c committedArchive) covers(id int64) bool { return id > c.AfterID && id <= c.ThroughID }

// logArchiveState is the committed rotation state.
type logArchiveState struct {
	// boundary is the largest id any archive range covers; new lines get ids
	// above it and above pendingThrough (appendLogEntry).
	boundary int64
	// through is the newest window end.
	through   time.Time
	lastRun   time.Time
	committed []committedArchive
	// pending names the archive being written, pendingThrough the top of its
	// id range, from before the build until the commit.
	pending        string
	pendingThrough int64
	failures       int
	lastFailure    time.Time
}

// active lists the committed archives whose lines are archived (not redo),
// in id order.
func (st logArchiveState) active() []committedArchive {
	var out []committedArchive
	for _, c := range st.committed {
		if !c.Redo {
			out = append(out, c)
		}
	}
	return out
}

func (st logArchiveState) committedByName() map[string]committedArchive {
	m := make(map[string]committedArchive, len(st.committed))
	for _, c := range st.committed {
		m[c.Name] = c
	}
	return m
}

var logArchiveStateKeys = []string{logArchiveBoundaryKey, logArchiveThroughKey, logArchiveLastRunKey, logArchiveCommittedKey, logArchivePendingKey, logArchivePendingThroughKey, logArchiveFailuresKey, logArchiveLastFailureKey}

func (s *Store) logArchiveState() (logArchiveState, error) {
	return readLogArchiveState(s.db)
}

func readLogArchiveState(db *gorm.DB) (logArchiveState, error) {
	var st logArchiveState
	values := map[string]string{}
	var rows []AppSetting
	if err := db.Where("key IN ?", logArchiveStateKeys).Find(&rows).Error; err != nil {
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
	st.pendingThrough = parseInt(logArchivePendingThroughKey)
	st.failures = int(parseInt(logArchiveFailuresKey))
	st.lastFailure = parseTime(logArchiveLastFailureKey)
	if raw := values[logArchiveCommittedKey]; raw != "" {
		if e := json.Unmarshal([]byte(raw), &st.committed); e != nil && err == nil {
			err = fmt.Errorf("%s: %w", logArchiveCommittedKey, e)
		}
	}
	// Entries written before the ranges were recorded: the archives follow
	// each other, each window ends where its name says.
	prev := int64(0)
	for i := range st.committed {
		c := &st.committed[i]
		if c.ThroughID == 0 {
			c.AfterID, c.ThroughID = prev, c.MaxID
		}
		if c.To.IsZero() {
			if _, to, ok := logarchive.ParseName(c.Name); ok {
				c.To = to
			}
		}
		c.To = c.To.UTC()
		prev = c.ThroughID
	}
	return st, err
}

// saveCommitted stores the committed list with the boundary and window end
// it implies, plus extra settings, in one write.
func (s *Store) saveCommitted(committed []committedArchive, extra map[string]string) error {
	list, err := json.Marshal(committed)
	if err != nil {
		return err
	}
	values := map[string]string{logArchiveCommittedKey: string(list)}
	// The boundary never goes down: it is the floor for new ids.
	boundary, err := s.logArchiveBoundary()
	if err != nil {
		return err
	}
	var through time.Time
	for _, c := range committed {
		boundary = max(boundary, c.ThroughID)
		if c.To.After(through) {
			through = c.To
		}
	}
	values[logArchiveBoundaryKey] = strconv.FormatInt(boundary, 10)
	values[logArchiveThroughKey] = ""
	if !through.IsZero() {
		values[logArchiveThroughKey] = through.Format(time.RFC3339)
	}
	for k, v := range extra {
		values[k] = v
	}
	return s.SetSettings(values)
}

// logArchiveBoundary is the committed boundary alone.
func (s *Store) logArchiveBoundary() (int64, error) {
	st, err := s.logArchiveState()
	return st.boundary, err
}
