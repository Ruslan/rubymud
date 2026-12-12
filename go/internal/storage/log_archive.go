package storage

// Log archives: old log lines move out of the main database into compressed,
// read-only SQLite files in <data dir>/logs (see logarchive and
// docs/agents/sqlite.md, "Log archives"). Only search, export, the date-range
// log view and the MCP log reads look into them; scrollback restore, paging
// and the game loop read the main database alone.
//
// Each archive holds one contiguous range of log ids, (previous boundary,
// boundary], whose lines all predate its window end. The committed boundary
// (app setting logArchiveBoundaryKey) is the largest archived id: an archive
// whose rows go past it is not committed yet and is ignored, and main-database
// rows at or below it are already archived and are skipped by the readers that
// combine both, so a crash between writing an archive and deleting its rows
// from the main database never shows a line twice.

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/logarchive"
)

const (
	logArchiveBoundaryKey = "logs.archive.boundary_id"
	logArchiveThroughKey  = "logs.archive.through"
	logArchiveLastRunKey  = "logs.archive.last_rotation_at"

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

// archiveSet keeps the open archives and what is known about every file.
type archiveSet struct {
	mu   sync.Mutex
	vfs  *logarchive.VFS
	open []*openArchive // least recently used first
	// known caches each file's metadata (or why it was skipped), keyed by name
	// and valid while size and modification time are unchanged.
	known map[string]archiveFileState
}

type archiveFileState struct {
	size int64
	mod  time.Time
	meta logArchiveMeta
	bad  error
}

type openArchive struct {
	name     string
	size     int64
	mod      time.Time
	meta     logArchiveMeta
	db       *gorm.DB
	refs     int
	lastUsed time.Time
	gone     bool // file removed or replaced: close once released
}

func (a *openArchive) file() logarchive.File {
	return logarchive.File{Name: a.name, Size: a.size, ModTime: a.mod, From: a.meta.From, To: a.meta.To}
}

func (a *openArchive) close() {
	if sqlDB, err := a.db.DB(); err == nil {
		sqlDB.Close()
	}
}

// logSource is one database that holds log rows: an archive, or the main
// database restricted to ids above the committed boundary (floor).
type logSource struct {
	db      *gorm.DB
	floor   int64
	archive *openArchive
	meta    logArchiveMeta // archives only
}

// logSourceSet is one reader's view: the committed boundary, the archive
// files in window order and the main database. Archives open on demand and
// stay referenced until release.
type logSourceSet struct {
	s          *Store
	boundary   int64
	candidates []logarchive.File
	held       []*openArchive
}

// logSources lists the archives whose names intersect [from, to) (zero times
// mean unbounded). It never fails because of an archive: a missing directory
// is no archives.
func (s *Store) logSources(from, to time.Time) (*logSourceSet, error) {
	dir := s.LogArchiveDir()
	if dir == "" {
		return &logSourceSet{s: s}, nil // in-memory: no archives
	}
	boundary, err := s.logArchiveBoundary()
	if err != nil {
		return nil, err
	}
	set := &logSourceSet{s: s, boundary: boundary}
	if boundary == 0 {
		return set, nil
	}
	files, err := logarchive.List(dir)
	if err != nil {
		log.Printf("log archives: cannot list %s: %v", dir, err)
		return set, nil
	}
	s.archives.forget(files)
	for _, f := range files {
		if !to.IsZero() && !f.From.Before(to) {
			continue
		}
		if !from.IsZero() && !f.To.After(from) {
			continue
		}
		set.candidates = append(set.candidates, f)
	}
	return set, nil
}

func (s *Store) logArchiveBoundary() (int64, error) {
	raw, err := s.GetSetting(logArchiveBoundaryKey)
	if err != nil || raw == "" {
		return 0, err
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", logArchiveBoundaryKey, err)
	}
	return v, nil
}

// main is the main database as a source.
func (set *logSourceSet) main() logSource {
	return logSource{db: set.s.db, floor: set.boundary}
}

// archives opens the candidate archives, oldest window first, skipping (with
// one log line per file version) any that cannot be read, disagree with their
// name, are not committed yet, or overlap an archive already accepted.
func (set *logSourceSet) archives() []logSource {
	var out []logSource
	var lastMax int64
	for _, f := range set.candidates {
		a := set.s.archives.acquire(set.s, f, set.boundary)
		if a == nil {
			continue
		}
		set.held = append(set.held, a)
		if a.meta.MinID <= lastMax {
			set.s.archives.markBad(f, fmt.Errorf("its ids %d..%d overlap an earlier archive", a.meta.MinID, a.meta.MaxID))
			continue
		}
		lastMax = a.meta.MaxID
		out = append(out, logSource{db: a.db, archive: a, meta: a.meta})
	}
	return out
}

// release returns the archives to the set.
func (set *logSourceSet) release() {
	set.s.archives.release(set.held)
	set.held = nil
}

func (as *archiveSet) init() {
	if as.known == nil {
		as.known = map[string]archiveFileState{}
	}
}

// forget drops what is known about files no longer present (deleted or
// replaced) and marks their open handles for closing.
func (as *archiveSet) forget(files []logarchive.File) {
	as.mu.Lock()
	defer as.mu.Unlock()
	as.init()
	present := map[string]logarchive.File{}
	for _, f := range files {
		present[f.Name] = f
	}
	for name, st := range as.known {
		if f, ok := present[name]; !ok || f.Size != st.size || !f.ModTime.Equal(st.mod) {
			delete(as.known, name)
		}
	}
	kept := as.open[:0]
	for _, a := range as.open {
		f, ok := present[a.name]
		if !ok || f.Size != a.size || !f.ModTime.Equal(a.mod) {
			a.gone = true
		}
		if a.gone && a.refs == 0 {
			a.close()
			continue
		}
		kept = append(kept, a)
	}
	as.open = kept
}

func (as *archiveSet) markBad(f logarchive.File, why error) {
	as.mu.Lock()
	defer as.mu.Unlock()
	as.init()
	if st, ok := as.known[f.Name]; ok && st.bad != nil {
		return
	}
	log.Printf("log archives: skipping %s: %v", f.Name, why)
	as.known[f.Name] = archiveFileState{size: f.Size, mod: f.ModTime, bad: why}
	for _, a := range as.open {
		if a.name == f.Name {
			a.gone = true
		}
	}
}

// acquire returns an open, validated, committed archive for f, or nil.
func (as *archiveSet) acquire(s *Store, f logarchive.File, boundary int64) *openArchive {
	as.mu.Lock()
	defer as.mu.Unlock()
	as.init()
	now := time.Now()
	if st, ok := as.known[f.Name]; ok && st.bad != nil && st.size == f.Size && st.mod.Equal(f.ModTime) {
		return nil
	}
	for i, a := range as.open {
		if a.name == f.Name && !a.gone && a.size == f.Size && a.mod.Equal(f.ModTime) {
			if a.meta.MaxID > boundary {
				return nil
			}
			a.refs++
			a.lastUsed = now
			as.open = append(append(as.open[:i:i], as.open[i+1:]...), a)
			return a
		}
	}
	if st, ok := as.known[f.Name]; ok && st.bad == nil && st.meta.MaxID > boundary {
		return nil // not committed: no need to open it again
	}
	a, err := as.openLocked(s, f)
	if err != nil {
		log.Printf("log archives: skipping %s: %v", f.Name, err)
		as.known[f.Name] = archiveFileState{size: f.Size, mod: f.ModTime, bad: err}
		return nil
	}
	as.known[f.Name] = archiveFileState{size: f.Size, mod: f.ModTime, meta: a.meta}
	if a.meta.MaxID > boundary {
		a.close()
		return nil
	}
	a.refs = 1
	a.lastUsed = now
	as.open = append(as.open, a)
	as.trimLocked(now)
	return a
}

func (as *archiveSet) openLocked(s *Store, f logarchive.File) (*openArchive, error) {
	if as.vfs == nil {
		v, err := logarchive.RegisterVFS(s.LogArchiveDir())
		if err != nil {
			return nil, fmt.Errorf("register VFS: %w", err)
		}
		as.vfs = v
	}
	db, err := gorm.Open(sqlite.Open(as.vfs.DSN(f.Name)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	a := &openArchive{name: f.Name, size: f.Size, mod: f.ModTime, db: db}
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(2)
		sqlDB.SetMaxIdleConns(2)
	}
	meta, err := readLogArchiveMeta(db)
	if err != nil {
		a.close()
		return nil, err
	}
	if !meta.From.Equal(f.From) || !meta.To.Equal(f.To) {
		a.close()
		return nil, fmt.Errorf("its metadata window %s..%s disagrees with its name", meta.From.Format(time.DateOnly), meta.To.Format(time.DateOnly))
	}
	if meta.MinID <= 0 || meta.MaxID < meta.MinID {
		a.close()
		return nil, fmt.Errorf("bad id range %d..%d in its metadata", meta.MinID, meta.MaxID)
	}
	a.meta = meta
	return a, nil
}

// trimLocked closes unreferenced archives beyond the handle limit or idle for
// too long.
func (as *archiveSet) trimLocked(now time.Time) {
	excess := len(as.open) - logArchiveOpenHandles
	kept := as.open[:0]
	for _, a := range as.open {
		if a.refs == 0 && (excess > 0 || a.gone || now.Sub(a.lastUsed) > logArchiveIdleClose) {
			a.close()
			excess--
			continue
		}
		kept = append(kept, a)
	}
	as.open = kept
}

func (as *archiveSet) release(held []*openArchive) {
	if len(held) == 0 {
		return
	}
	as.mu.Lock()
	defer as.mu.Unlock()
	now := time.Now()
	for _, a := range held {
		a.refs--
		a.lastUsed = now
	}
	as.trimLocked(now)
}

// closeAll closes every archive and unregisters the VFS (Store.Close).
func (as *archiveSet) closeAll() {
	as.mu.Lock()
	defer as.mu.Unlock()
	for _, a := range as.open {
		a.close()
	}
	as.open = nil
	if as.vfs != nil {
		as.vfs.Close()
		as.vfs = nil
	}
}

// LogArchiveInfo describes one archive file for diagnostics and tests.
type LogArchiveInfo struct {
	Name         string
	From, To     time.Time
	MinID, MaxID int64
	Entries      int64
	Committed    bool
}

// LogArchives lists the readable archives with their metadata.
func (s *Store) LogArchives() ([]LogArchiveInfo, error) {
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	defer set.release()
	var out []LogArchiveInfo
	for _, src := range set.archives() {
		out = append(out, LogArchiveInfo{Name: src.archive.name, From: src.meta.From, To: src.meta.To, MinID: src.meta.MinID, MaxID: src.meta.MaxID, Entries: src.meta.Entries, Committed: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MinID < out[j].MinID })
	return out, nil
}

var errNoArchiveDir = errors.New("log archives need a database file")
