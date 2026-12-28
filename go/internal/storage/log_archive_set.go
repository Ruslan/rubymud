package storage

import (
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/logarchive"
)

// archiveRetryAfter is how long an archive that failed to read is left alone
// before the next reader tries it again. A variable so a test can shorten it.
var archiveRetryAfter = 5 * time.Minute

// archiveSet keeps the open archives and what is known about every file.
type archiveSet struct {
	mu   sync.Mutex
	vfs  *logarchive.VFS
	open []*openArchive // least recently used first
	// bad remembers archives that failed, keyed by name and valid while size
	// and modification time are unchanged and for archiveRetryAfter.
	bad map[string]badArchive
}

type badArchive struct {
	size int64
	mod  time.Time
	at   time.Time
	err  error
}

type openArchive struct {
	name     string
	size     int64
	mod      time.Time
	meta     logArchiveMeta
	db       *gorm.DB
	refs     int
	lastUsed time.Time
	gone     bool // file removed, replaced or failed: close once released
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
// database without the rows that are archived already.
type logSource struct {
	db      *gorm.DB
	archive *openArchive
	meta    logArchiveMeta // archives only
	// Main database only: the rows to skip because an archive holds them.
	// hidden lists the active archives: a row inside one's id range and older
	// than its window end is skipped, any other row is shown. When the ranges
	// run gap-free from id 1 and no newer row sits inside a range
	// (Store.logIDsReused), that is just id > floor; floor is then set and
	// hidden is nil.
	floor  int64
	hidden []committedArchive
}

// mainFilter is the condition that skips archived rows of the main database
// (empty for an archive or before the first rotation). alias qualifies the
// columns when the query names its table.
//
// The floor is written `+id > ?` so that it never takes part in index
// selection. As a plain `id > ?` it is a rowid range the planner likes: a
// query ordered by time then ranged the session_id index over every line
// since the rotation and sorted them (a date-unbounded page or mud_lua_test
// replay: about 400 ms on 311k lines), and next to another lower bound on id
// SQLite ranged on the floor and filtered the other one (a search context
// step, LogContext: up to 100 ms). A query with an id bound of its own folds
// the floor into it with lowerIDBound instead, so its range starts above the
// floor and archived rows still waiting for deletion are never walked.
//
// A query that reads its rows in id order or in no order, and has no other
// bound on id, wants the floor as that range: it uses mainRangeFilter.
func (src logSource) mainFilter(alias string) (string, []any) {
	return src.mainCondition(alias, false)
}

// mainRangeFilter is mainFilter with the floor as a plain `id > ?`, a rowid
// range on the session_id index (or the session_window_id index under a
// buffer). For the search scans and the export, which read every line above
// the floor anyway: under `+id` they read the whole session index, archived
// rows still waiting for deletion included, and dropped them (search 0.4 s
// -> 1.7 s, the per-buffer export's commands 2 ms -> 54 ms on a real-size
// copy).
func (src logSource) mainRangeFilter(alias string) (string, []any) {
	return src.mainCondition(alias, true)
}

func (src logSource) mainCondition(alias string, asRange bool) (string, []any) {
	if src.archive != nil {
		return "", nil
	}
	id, created := "id", "created_at"
	if alias != "" {
		id, created = alias+".id", alias+".created_at"
	}
	if src.floor > 0 {
		if asRange {
			return id + " > ?", []any{src.floor}
		}
		return "+" + id + " > ?", []any{src.floor}
	}
	if len(src.hidden) == 0 {
		return "", nil
	}
	var b strings.Builder
	var args []any
	b.WriteString("NOT (")
	for i, c := range src.hidden {
		if i > 0 {
			b.WriteString(" OR ")
		}
		fmt.Fprintf(&b, "(%s > ? AND %s <= ? AND %s < ?)", id, id, created)
		args = append(args, c.AfterID, c.ThroughID, sqliteTimeBound(c.To))
	}
	b.WriteString(")")
	return b.String(), args
}

// lowerIDBound is after (0: none) raised to the main database's floor, so
// the floor is part of the query's own id range: "id > lowerIDBound(after)".
// It is after itself for an archive, before the first rotation, and while
// the archived rows are not a plain id prefix (hidden).
func (src logSource) lowerIDBound(after int64) int64 {
	if src.archive != nil {
		return after
	}
	return max(after, src.floor)
}

// mainLogSource is the main database seen through the committed state.
func (s *Store) mainLogSource(st logArchiveState) logSource {
	src := logSource{db: s.db}
	active := st.active()
	if len(active) == 0 {
		return src
	}
	gapFree := len(active) == len(st.committed) && active[0].AfterID == 0
	for i := 1; i < len(active) && gapFree; i++ {
		gapFree = active[i].AfterID == active[i-1].ThroughID
	}
	if gapFree && !s.logIDsReused.Load() {
		src.floor = active[len(active)-1].ThroughID
		return src
	}
	src.hidden = active
	return src
}

// upperID is the largest id src can hold (archives: their newest line).
func (src logSource) upperID() int64 {
	if src.archive != nil {
		return src.meta.MaxID
	}
	return math.MaxInt64
}

// logSourceSet is one reader's view: the committed state, the committed
// archive files in window order and the main database. Archives open on
// demand and stay referenced until release.
type logSourceSet struct {
	s          *Store
	state      logArchiveState
	candidates []logarchive.File
	held       []*openArchive
	opened     bool
	archived   []logSource
	// unreadable names the committed archives this reader could not read.
	unreadable []string
}

// logSources lists the committed archives whose names meet [from, to) (zero
// times mean unbounded). An archive never makes it fail: a missing directory
// is no archives.
func (s *Store) logSources(from, to time.Time) (*logSourceSet, error) {
	dir := s.LogArchiveDir()
	if dir == "" {
		return &logSourceSet{s: s}, nil // in-memory: no archives
	}
	st, err := s.logArchiveState()
	if err != nil {
		return nil, err
	}
	set := &logSourceSet{s: s, state: st}
	if len(st.committed) == 0 {
		return set, nil
	}
	files, err := logarchive.List(dir)
	if err != nil {
		log.Printf("log archives: cannot list %s: %v", dir, err)
		set.unreadable = append(set.unreadable, dir)
		return set, nil
	}
	s.archives.forget(files)
	committed := map[string]committedArchive{}
	for _, c := range st.active() {
		committed[c.Name] = c
	}
	for _, f := range files {
		if _, ok := committed[f.Name]; !ok {
			continue // not part of the committed history
		}
		if !to.IsZero() && !f.From.Before(to) {
			continue
		}
		if !from.IsZero() && !f.To.After(from) {
			continue
		}
		set.candidates = append(set.candidates, f)
	}
	// Committed id order (names sort the same way, but the ids are the truth).
	sort.SliceStable(set.candidates, func(i, j int) bool {
		return committed[set.candidates[i].Name].MinID < committed[set.candidates[j].Name].MinID
	})
	return set, nil
}

// archiveUpper is the largest id the candidate archives can hold, from the
// committed list (no file is opened); 0 without candidates.
func (set *logSourceSet) archiveUpper() int64 {
	committed := set.state.committedByName()
	var upper int64
	for _, f := range set.candidates {
		upper = max(upper, committed[f.Name].ThroughID)
	}
	return upper
}

// main is the main database as a source.
func (set *logSourceSet) main() logSource {
	return set.s.mainLogSource(set.state)
}

// archives opens the candidate archives, oldest window first. One that
// cannot be read, disagrees with its name or with the committed list, or
// overlaps an archive already accepted is left out and counted unreadable
// (logged once per file version).
func (set *logSourceSet) archives() []logSource {
	if set.opened {
		return set.archived
	}
	set.opened = true
	committed := set.state.committedByName()
	var lastMax int64
	for _, f := range set.candidates {
		a, err := set.s.archives.acquire(set.s, f, committed[f.Name])
		if err != nil {
			set.unreadable = append(set.unreadable, f.Name)
			continue
		}
		set.held = append(set.held, a)
		if a.meta.MinID <= lastMax {
			set.fail(logSource{archive: a}, fmt.Errorf("its ids %d..%d overlap an earlier archive", a.meta.MinID, a.meta.MaxID))
			continue
		}
		lastMax = a.meta.MaxID
		set.archived = append(set.archived, logSource{db: a.db, archive: a, meta: a.meta})
	}
	return set.archived
}

// fail records that src (an archive) could not be read.
func (set *logSourceSet) fail(src logSource, err error) {
	set.unreadable = append(set.unreadable, src.archive.name)
	set.s.archives.markBad(src.archive.file(), err)
}

// Incomplete reports whether a committed archive could not be read.
func (set *logSourceSet) incomplete() bool { return len(set.unreadable) > 0 }

// release returns the archives to the set.
func (set *logSourceSet) release() {
	set.s.archives.release(set.held)
	set.held = nil
}

// forget marks open handles of files that are gone or replaced for closing.
func (as *archiveSet) forget(files []logarchive.File) {
	as.mu.Lock()
	defer as.mu.Unlock()
	present := map[string]logarchive.File{}
	for _, f := range files {
		present[f.Name] = f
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
	if as.bad == nil {
		as.bad = map[string]badArchive{}
	}
	if b, ok := as.bad[f.Name]; !ok || b.size != f.Size || !b.mod.Equal(f.ModTime) || b.err.Error() != why.Error() {
		log.Printf("log archives: skipping %s: %v", f.Name, why)
	}
	as.bad[f.Name] = badArchive{size: f.Size, mod: f.ModTime, at: time.Now(), err: why}
	for _, a := range as.open {
		if a.name == f.Name {
			a.gone = true
		}
	}
}

// acquire returns an open, validated archive for f, or why it cannot.
func (as *archiveSet) acquire(s *Store, f logarchive.File, want committedArchive) (*openArchive, error) {
	as.mu.Lock()
	now := time.Now()
	if b, ok := as.bad[f.Name]; ok && b.size == f.Size && b.mod.Equal(f.ModTime) && now.Sub(b.at) < archiveRetryAfter {
		as.mu.Unlock()
		return nil, b.err
	}
	for i, a := range as.open {
		if a.name == f.Name && !a.gone && a.size == f.Size && a.mod.Equal(f.ModTime) {
			a.refs++
			a.lastUsed = now
			as.open = append(append(as.open[:i:i], as.open[i+1:]...), a)
			as.mu.Unlock()
			return a, nil
		}
	}
	a, err := as.openLocked(s, f, want)
	if err != nil {
		as.mu.Unlock()
		as.markBad(f, err)
		return nil, err
	}
	delete(as.bad, f.Name)
	a.refs = 1
	a.lastUsed = now
	as.open = append(as.open, a)
	as.trimLocked(now)
	as.mu.Unlock()
	return a, nil
}

func (as *archiveSet) openLocked(s *Store, f logarchive.File, want committedArchive) (*openArchive, error) {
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
	if meta.MinID != want.MinID || meta.MaxID != want.MaxID {
		a.close()
		return nil, fmt.Errorf("its ids %d..%d are not the committed %d..%d", meta.MinID, meta.MaxID, want.MinID, want.MaxID)
	}
	a.meta = meta
	return a, nil
}

// trimLocked closes unreferenced archives beyond the handle limit, failed or
// replaced ones, and those idle for too long.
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

// LogArchiveInfo describes one readable committed archive.
type LogArchiveInfo struct {
	Name         string
	From, To     time.Time
	MinID, MaxID int64
	Entries      int64
}

// LogArchives lists the readable committed archives with their metadata.
func (s *Store) LogArchives() ([]LogArchiveInfo, error) {
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	defer set.release()
	var out []LogArchiveInfo
	for _, src := range set.archives() {
		out = append(out, LogArchiveInfo{Name: src.archive.name, From: src.meta.From, To: src.meta.To, MinID: src.meta.MinID, MaxID: src.meta.MaxID, Entries: src.meta.Entries})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MinID < out[j].MinID })
	return out, nil
}

var errNoArchiveDir = errors.New("log archives need a database file")
