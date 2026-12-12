package storage

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/logarchive"
)

// Rotation rules. Lines move to an archive only once they are older than
// LogArchiveMinAge, in whole UTC days, and only when the lines that could move
// are estimated above LogArchiveMinBytes and the last rotation is more than
// LogArchiveMinInterval ago.
const (
	LogArchiveMinAge      = 7 * 24 * time.Hour
	LogArchiveMinBytes    = 300 << 20
	LogArchiveMinInterval = 24 * time.Hour

	// logArchivePendingKey names an archive being written and not committed
	// yet; the next rotation moves a leftover one to quarantine.
	logArchivePendingKey = "logs.archive.pending"
	// logArchiveVacuumMaxBytes: the one-time VACUUM that turns on incremental
	// auto-vacuum runs at startup only when the main database's live content
	// is at most this big (after a first rotation), so it takes seconds.
	logArchiveVacuumMaxBytes = 400 << 20
	logArchiveLevel          = 11
	// logArchiveWriteTarget is the longest a delete batch or an
	// incremental_vacuum step should hold the write lock; a game line arriving
	// meanwhile waits at most about this.
	logArchiveWriteTarget = 20 * time.Millisecond
	// After a failed rotation the next try waits logArchiveRetryBase, doubling
	// with each further failure up to logArchiveRetryMax.
	logArchiveRetryBase = time.Hour
	logArchiveRetryMax  = 24 * time.Hour
	// logArchiveLockName is the lock file in the archive directory that keeps
	// two processes sharing a data directory from rotating at once.
	logArchiveLockName = ".rotate.lock"
	// logArchiveQuarantine is the subdirectory that receives archive files
	// that are not part of the committed history. They are never deleted.
	logArchiveQuarantine = "quarantine"
	logArchiveMaxVacuum  = 8192
	// logArchiveMissingGrace is how long a committed archive must stay
	// missing (seen by two runs at least this far apart) before its entry
	// becomes redo.
	logArchiveMissingGrace = time.Hour
)

// LogArchiveConfig drives rotation. Tests and the loopback-only e2e hook
// inject the clock and the thresholds; production uses
// DefaultLogArchiveConfig.
type LogArchiveConfig struct {
	Now         func() time.Time
	MinAge      time.Duration
	MinBytes    int64
	MinInterval time.Duration
	// DeleteBatch rows go per delete transaction, DeletePause apart, so a game
	// line never waits long for the write lock. Measured on a 2.86M-line copy
	// with a line appended every 20 ms meanwhile: 100 rows / 20 ms kept every
	// batch under 20 ms and the worst append at 19 ms (10 ms with no delete
	// running); 300 rows / 5 ms let the page-cache writeback stall appends for
	// up to 330 ms.
	DeleteBatch int
	DeletePause time.Duration
	// VacuumPages is the first incremental_vacuum step; later steps double or
	// halve to stay near logArchiveWriteTarget.
	VacuumPages int
	// Level is the zstd level (1-22).
	Level int

	// afterCopy, afterRename and afterCommit simulate a crash at that step:
	// their error ends the run with nothing cleaned up and no failure counted.
	afterCopy   func() error
	afterRename func() error
	afterCommit func() error
	// tamperArchive changes the archive being built (verify tests).
	tamperArchive func(*gorm.DB) error
	// freeSpace reports the bytes available in a directory.
	freeSpace func(string) (uint64, error)
}

func DefaultLogArchiveConfig() LogArchiveConfig {
	return LogArchiveConfig{
		Now:         time.Now,
		MinAge:      LogArchiveMinAge,
		MinBytes:    LogArchiveMinBytes,
		MinInterval: LogArchiveMinInterval,
		DeleteBatch: 100,
		DeletePause: 20 * time.Millisecond,
		VacuumPages: 64,
		Level:       logArchiveLevel,
	}
}

func (c LogArchiveConfig) withDefaults() LogArchiveConfig {
	d := DefaultLogArchiveConfig()
	if c.Now == nil {
		c.Now = d.Now
	}
	if c.MinAge <= 0 {
		c.MinAge = d.MinAge
	}
	if c.MinInterval < 0 {
		c.MinInterval = 0
	}
	if c.DeleteBatch <= 0 {
		c.DeleteBatch = d.DeleteBatch
	}
	if c.VacuumPages <= 0 {
		c.VacuumPages = d.VacuumPages
	}
	if c.Level <= 0 {
		c.Level = d.Level
	}
	if c.freeSpace == nil {
		c.freeSpace = logarchive.FreeSpace
	}
	return c
}

// simulatedCrash marks the error of a crash seam.
type simulatedCrash struct{ err error }

func (c simulatedCrash) Error() string { return c.err.Error() }
func (c simulatedCrash) Unwrap() error { return c.err }

func crashSeam(f func() error) error {
	if f == nil {
		return nil
	}
	if err := f(); err != nil {
		return simulatedCrash{err}
	}
	return nil
}

// LogRotationPlan is what a rotation would do now and why it would or would
// not run.
type LogRotationPlan struct {
	Due    bool
	Reason string
	// Cutoff is the window end: the last UTC midnight at least MinAge ago.
	Cutoff time.Time
	// From is the window start: the previous window's end (or the day of an
	// older line left in the window, see ThroughID), or the UTC day of the
	// oldest line for the first rotation.
	From time.Time
	// The window is ids (AfterID, ThroughID]: every line up to ThroughID
	// predates Cutoff. The newest line never moves (ThroughID < max(id)):
	// SQLite gives a new row max(id)+1, so new lines keep getting ids above
	// the archives, and a command hint, which goes on the latest line, never
	// lands on a line that is archived already. That line moves with the
	// next window.
	AfterID, ThroughID int64
	Rows               int64
	EstimatedBytes     int64
	Name               string
	// Redo: the window is a lost archive's (committedArchive.Redo), archived
	// again under its name whatever its size.
	Redo bool
}

// utcDay is the UTC midnight starting t's UTC day.
func utcDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// sqliteTimeBound renders t for comparison with stored created_at text. The
// stored form is RFC3339Nano in UTC, which trims trailing zeros, so
// "...T00:00:00Z" sorts after "...T00:00:00.5Z"; a bound without the zone
// suffix compares correctly with both.
func sqliteTimeBound(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05")
}

// retryWait is how long the next rotation waits after failures failed runs.
func retryWait(failures int) time.Duration {
	wait := logArchiveRetryBase
	for i := 1; i < failures && wait < logArchiveRetryMax; i++ {
		wait *= 2
	}
	return min(wait, logArchiveRetryMax)
}

// backoffReason is why a run waits after failed ones ("" when it need not).
func backoffReason(now time.Time, st logArchiveState) string {
	if st.failures > 0 && !st.lastFailure.IsZero() {
		if wait := retryWait(st.failures); now.Sub(st.lastFailure) < wait {
			return fmt.Sprintf("%d failed rotations; next try %s after the last", st.failures, wait)
		}
	}
	return ""
}

// liveBytesPerLogRow is the main database's live bytes over its log id span:
// a window's size estimate is its row count times this.
func (s *Store) liveBytesPerLogRow() (float64, error) {
	var bounds struct{ MinID, MaxID *int64 }
	if err := s.db.Raw(`SELECT (SELECT id FROM log_entries ORDER BY id ASC LIMIT 1) AS min_id, (SELECT id FROM log_entries ORDER BY id DESC LIMIT 1) AS max_id`).Scan(&bounds).Error; err != nil {
		return 0, err
	}
	if bounds.MinID == nil {
		return 0, nil
	}
	var pageSize, pageCount, freelist int64
	for _, q := range []struct {
		sql string
		dst *int64
	}{{`PRAGMA page_size`, &pageSize}, {`PRAGMA page_count`, &pageCount}, {`PRAGMA freelist_count`, &freelist}} {
		if err := s.db.Raw(q.sql).Scan(q.dst).Error; err != nil {
			return 0, err
		}
	}
	return float64((pageCount-freelist)*pageSize) / float64(*bounds.MaxID-*bounds.MinID+1), nil
}

// PlanLogRotation decides whether a rotation is due. It reads a handful of
// values: the window's id range comes from log_entries_session_created_idx,
// its size is estimated as its row count times the main database's live bytes
// per row (page_count - freelist_count pages over the id span), with no scan
// of the table or of dbstat.
func (s *Store) PlanLogRotation(cfg LogArchiveConfig) (LogRotationPlan, error) {
	cfg = cfg.withDefaults()
	var plan LogRotationPlan
	if s.LogArchiveDir() == "" {
		plan.Reason = "in-memory database"
		return plan, nil
	}
	st, err := s.logArchiveState()
	if err != nil {
		return plan, err
	}
	now := cfg.Now().UTC()
	plan.Cutoff = utcDay(now.Add(-cfg.MinAge))
	plan.AfterID = st.boundary
	if reason := backoffReason(now, st); reason != "" {
		plan.Reason = reason
		return plan, nil
	}
	for _, c := range st.committed {
		if !c.Redo {
			continue
		}
		from, _, ok := logarchive.ParseName(c.Name)
		if !ok {
			continue
		}
		perRow, err := s.liveBytesPerLogRow()
		if err != nil {
			return plan, err
		}
		plan.Redo, plan.Due = true, true
		plan.Reason = "archiving again the lines of a lost archive"
		plan.AfterID, plan.ThroughID, plan.Rows = c.AfterID, c.ThroughID, c.ThroughID-c.AfterID
		plan.From, plan.Cutoff, plan.Name = from, c.To, c.Name
		plan.EstimatedBytes = int64(float64(plan.Rows) * perRow)
		return plan, nil
	}
	if !st.lastRun.IsZero() && now.Sub(st.lastRun) <= cfg.MinInterval {
		plan.Reason = fmt.Sprintf("last rotation %s ago", now.Sub(st.lastRun).Round(time.Minute))
		return plan, nil
	}
	if !st.through.IsZero() && !plan.Cutoff.After(st.through) {
		plan.Reason = "no whole day since the previous window"
		return plan, nil
	}

	var bounds struct {
		MinID, MaxID *int64
	}
	if err := s.db.Raw(`SELECT (SELECT id FROM log_entries ORDER BY id ASC LIMIT 1) AS min_id, (SELECT id FROM log_entries ORDER BY id DESC LIMIT 1) AS max_id`).Scan(&bounds).Error; err != nil {
		return plan, err
	}
	if bounds.MinID == nil {
		plan.Reason = "no log lines"
		return plan, nil
	}
	minID, maxID := *bounds.MinID, *bounds.MaxID

	// ThroughID: the last id before the first line at or after the cutoff,
	// and never the newest line.
	var sessions []int64
	if err := s.db.Raw(`SELECT id FROM sessions`).Scan(&sessions).Error; err != nil {
		return plan, err
	}
	firstRecent := int64(0)
	for _, sid := range sessions {
		var id *int64
		if err := s.db.Raw(`SELECT min(id) FROM log_entries WHERE session_id = ? AND created_at >= ?`, sid, sqliteTimeBound(plan.Cutoff)).Scan(&id).Error; err != nil {
			return plan, err
		}
		if id != nil && (firstRecent == 0 || *id < firstRecent) {
			firstRecent = *id
		}
	}
	plan.ThroughID = maxID - 1
	if firstRecent > 0 && firstRecent-1 < plan.ThroughID {
		plan.ThroughID = firstRecent - 1
	}
	low := max(st.boundary, minID-1)
	if plan.ThroughID <= low {
		plan.Reason = "no lines older than the cutoff"
		return plan, nil
	}
	plan.Rows = plan.ThroughID - low

	perRow, err := s.liveBytesPerLogRow()
	if err != nil {
		return plan, err
	}
	plan.EstimatedBytes = int64(float64(plan.Rows) * perRow)

	var oldest SQLiteTime
	if err := s.db.Raw(`SELECT created_at FROM log_entries WHERE id > ? ORDER BY id LIMIT 1`, low).Scan(&oldest).Error; err != nil {
		return plan, err
	}
	plan.From = utcDay(oldest.Time)
	if !st.through.IsZero() && st.through.Before(plan.From) {
		plan.From = st.through
	}
	if !plan.From.Before(plan.Cutoff) {
		plan.From = plan.Cutoff.AddDate(0, 0, -1)
	}
	plan.Name = logarchive.Name(plan.From, plan.Cutoff.AddDate(0, 0, -1))
	if plan.EstimatedBytes < cfg.MinBytes {
		plan.Reason = fmt.Sprintf("window estimated at %d MB, below %d MB", plan.EstimatedBytes>>20, cfg.MinBytes>>20)
		return plan, nil
	}
	plan.Due = true
	return plan, nil
}

// LogRotationResult reports one rotation.
type LogRotationResult struct {
	Plan LogRotationPlan
	// Locked: another rotation on the same data directory was running, so
	// this one did nothing.
	Locked   bool
	Archived bool
	Entries  int64
	Overlays int64
	// ArchiveBytes is the compressed file size.
	ArchiveBytes int64
	Deleted      int64
	// MaxDeleteLock is the longest single delete batch (write lock held).
	MaxDeleteLock time.Duration
	// DeleteBatches counts the delete writes, SlowDeleteBatches those over
	// logArchiveWriteTarget.
	DeleteBatches, SlowDeleteBatches int
	// VacuumSteps counts incremental_vacuum steps, VacuumFirstStep is the
	// first one's page budget and MaxVacuumStep the longest.
	VacuumSteps, VacuumFirstStep int
	MaxVacuumStep                time.Duration
	BuildTime                    time.Duration
	VerifyTime                   time.Duration
	DeleteTime                   time.Duration
	VacuumTime                   time.Duration
}

// RotateLogs finishes any interrupted rotation and runs a new one when it is
// due. It holds an exclusive lock file in the archive directory throughout,
// so a second process on the same data directory skips instead of
// interfering. Each step is safe to interrupt: an archive counts only once it
// is in the committed list (anything else is moved to quarantine by the next
// run), and the main-database rows it holds are skipped by the combined
// readers until the delete, which resumes on the next run, removes them.
func (s *Store) RotateLogs(ctx context.Context, cfg LogArchiveConfig) (LogRotationResult, error) {
	cfg = cfg.withDefaults()
	var res LogRotationResult
	dir := s.LogArchiveDir()
	if dir == "" {
		return res, errNoArchiveDir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	unlock, ok, err := logarchive.TryLock(filepath.Join(dir, logArchiveLockName))
	if err != nil {
		return res, fmt.Errorf("rotation lock: %w", err)
	}
	if !ok {
		res.Locked = true
		res.Plan.Reason = "another rotation is running on this data directory"
		return res, nil
	}
	defer unlock()

	st, err := s.logArchiveState()
	if err != nil {
		return res, err
	}
	if st, err = s.recoverArchiveDir(ctx, dir, st); err != nil {
		return res, err
	}
	if err := s.healReusedLogIDs(); err != nil {
		return res, err
	}
	if reason := backoffReason(cfg.Now().UTC(), st); reason != "" {
		res.Plan.Reason = reason
		return res, nil
	}
	if st, err = s.dropFinishedRedo(st); err != nil {
		return res, err
	}
	if err := s.deleteArchivedLines(ctx, cfg, dir, &st, nil, &res); err != nil {
		if errors.Is(err, errArchiveUnreadable) {
			s.recordRotationFailure(cfg, st)
		}
		return res, err
	}

	plan, err := s.PlanLogRotation(cfg)
	res.Plan = plan
	if err != nil || !plan.Due {
		if err == nil && res.Deleted > 0 {
			err = s.incrementalVacuum(ctx, cfg, &res)
		}
		return res, err
	}
	st, err = s.archiveWindow(ctx, cfg, dir, st, plan, &res)
	if err != nil {
		var crash simulatedCrash
		if !errors.As(err, &crash) && ctx.Err() == nil {
			s.recordRotationFailure(cfg, st)
		}
		return res, err
	}
	if err := crashSeam(cfg.afterCommit); err != nil {
		return res, err
	}
	// Lines of the window written meanwhile (newer than its end, so not
	// archived) get ids outside it before anything is deleted.
	if err := s.healReusedLogIDs(); err != nil {
		return res, err
	}
	if err := s.deleteArchivedLines(ctx, cfg, dir, &st, map[string]bool{plan.Name: true}, &res); err != nil {
		return res, err
	}
	err = s.incrementalVacuum(ctx, cfg, &res)
	return res, err
}

// dropFinishedRedo removes redo entries none of whose lines are left in the
// main database (all deleted before the file was lost): nothing to archive
// again.
func (s *Store) dropFinishedRedo(st logArchiveState) (logArchiveState, error) {
	var kept []committedArchive
	changed := false
	for _, c := range st.committed {
		if c.Redo {
			left, err := s.archivedLinesLeft(c)
			if err != nil {
				return st, err
			}
			if !left {
				log.Printf("log archives: none of the lines of the lost archive %s are left in the main database", c.Name)
				changed = true
				continue
			}
		}
		kept = append(kept, c)
	}
	if !changed {
		return st, nil
	}
	if err := s.saveCommitted(kept, nil); err != nil {
		return st, err
	}
	return s.logArchiveState()
}

// archivedLinesLeft reports whether a line c's archive took is still in the
// main database.
func (s *Store) archivedLinesLeft(c committedArchive) (bool, error) {
	var n int64
	err := s.db.Raw(`SELECT count(*) FROM (SELECT 1 FROM log_entries WHERE id > ? AND id <= ? AND created_at < ? LIMIT 1)`, c.AfterID, c.ThroughID, sqliteTimeBound(c.To)).Scan(&n).Error
	return n > 0, err
}

func (s *Store) recordRotationFailure(cfg LogArchiveConfig, st logArchiveState) {
	n := st.failures + 1
	log.Printf("log archives: rotation failed (%d in a row), next try in %s", n, retryWait(n))
	if err := s.SetSettings(map[string]string{
		logArchiveFailuresKey:    strconv.Itoa(n),
		logArchiveLastFailureKey: cfg.Now().UTC().Format(time.RFC3339Nano),
	}); err != nil {
		log.Printf("log archives: cannot record the failure: %v", err)
	}
}

// archiveWindow writes plan's window to an archive, verifies it and commits
// it, returning the new committed state. On failure it removes only the
// files this run created; the pending setting stays if that fails, so the
// next run moves the file to quarantine.
func (s *Store) archiveWindow(ctx context.Context, cfg LogArchiveConfig, dir string, st logArchiveState, plan LogRotationPlan, res *LogRotationResult) (logArchiveState, error) {
	// At its peak the build holds two uncompressed copies (the first and the
	// compact one); the estimate counts the window's share of the main
	// database.
	need := uint64(5 * max(plan.EstimatedBytes, 0) / 2)
	free, err := cfg.freeSpace(dir)
	if err != nil {
		return st, fmt.Errorf("free space in %s: %w", dir, err)
	}
	if free < need {
		return st, fmt.Errorf("not enough free space in %s: %d MB free, about %d MB needed", dir, free>>20, need>>20)
	}
	// Recorded before anything is copied: from here on appendLogEntry gives
	// new lines ids above the window, and no command hint lands in it.
	if err := s.SetSettings(map[string]string{
		logArchivePendingKey:        plan.Name,
		logArchivePendingThroughKey: strconv.FormatInt(plan.ThroughID, 10),
	}); err != nil {
		return st, err
	}
	finalPath := filepath.Join(dir, plan.Name)
	created := false
	fail := func(err error) error {
		var crash simulatedCrash
		if errors.As(err, &crash) {
			return err
		}
		if created {
			if rmErr := os.Remove(finalPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				log.Printf("log archives: cannot remove %s after a failed rotation (the next run moves it to quarantine): %v", plan.Name, rmErr)
				return err
			}
		}
		if setErr := s.SetSettings(map[string]string{logArchivePendingKey: "", logArchivePendingThroughKey: ""}); setErr != nil {
			log.Printf("log archives: cannot clear the pending archive: %v", setErr)
		}
		return err
	}

	start := time.Now()
	meta, err := s.buildLogArchive(ctx, cfg, dir, plan, &created)
	if err != nil {
		return st, fail(fmt.Errorf("build %s: %w", plan.Name, err))
	}
	res.BuildTime = time.Since(start)
	if err := crashSeam(cfg.afterRename); err != nil {
		return st, err
	}

	start = time.Now()
	if err := s.verifyLogArchive(ctx, dir, plan, meta); err != nil {
		return st, fail(fmt.Errorf("verify %s: %w", plan.Name, err))
	}
	res.VerifyTime = time.Since(start)
	if info, err := os.Stat(finalPath); err == nil {
		res.ArchiveBytes = info.Size()
	}

	entry := committedArchive{Name: plan.Name, MinID: meta.MinID, MaxID: meta.MaxID, AfterID: plan.AfterID, ThroughID: plan.ThroughID, To: plan.Cutoff}
	committed := append([]committedArchive(nil), st.committed...)
	replaced := false
	for i, c := range committed {
		if plan.Redo && c.Name == plan.Name {
			committed[i], replaced = entry, true
		}
	}
	if !replaced {
		committed = append(committed, entry)
	}
	extra := map[string]string{
		logArchivePendingKey:        "",
		logArchivePendingThroughKey: "",
		logArchiveFailuresKey:       "",
		logArchiveLastFailureKey:    "",
	}
	if !plan.Redo {
		extra[logArchiveLastRunKey] = cfg.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := s.saveCommitted(committed, extra); err != nil {
		// Not committed: the file stays pending and goes to quarantine.
		return st, fmt.Errorf("commit %s: %w", plan.Name, err)
	}
	res.Archived, res.Entries, res.Overlays = true, meta.Entries, meta.Overlays
	log.Printf("log archives: wrote %s (%d lines, %d overlays, %d KB) in %v", plan.Name, meta.Entries, meta.Overlays, res.ArchiveBytes>>10, (res.BuildTime + res.VerifyTime).Round(time.Millisecond))
	next, err := s.logArchiveState()
	return next, err
}

// recoverArchiveDir sorts out what earlier runs left in the archive
// directory, under the rotation lock: an uncompressed build copy is removed
// (its lines are still in the main database); a committed archive whose
// rename did not reach the disk is renamed into place and checked, and if it
// is damaged it goes to quarantine and its entry becomes redo (its lines left
// in the main database stay there and are archived again); any other archive
// file that is not in the committed list (a half-written one, one from a
// database restored from backup) is moved to quarantine/, never deleted. The
// pending setting is cleared only once all of that succeeded.
func (s *Store) recoverArchiveDir(ctx context.Context, dir string, st logArchiveState) (logArchiveState, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return st, err
	}
	active := map[string]committedArchive{}
	for _, c := range st.active() {
		active[c.Name] = c
	}
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
	}
	var lost []string
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(dir, name)
		switch {
		case e.IsDir():
		case strings.HasPrefix(name, ".building-"):
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return st, err
			}
		case strings.HasSuffix(name, logarchive.Suffix+".tmp"):
			final := strings.TrimSuffix(name, ".tmp")
			c, isCommitted := active[final]
			switch {
			case isCommitted && !present[final]:
				if err := logarchive.RenameNoReplace(path, filepath.Join(dir, final)); err != nil {
					return st, err
				}
				if err := logarchive.SyncDir(dir); err != nil {
					return st, err
				}
				if err := checkCommittedArchive(ctx, dir, c); err != nil {
					if err := quarantineArchive(dir, final, fmt.Sprintf("it was committed but its file is damaged (%v); its lines left in the main database stay there and go into the next archive", err)); err != nil {
						return st, err
					}
					lost = append(lost, final)
					continue
				}
				log.Printf("log archives: finished renaming the committed archive %s", final)
			case isCommitted:
				if err := quarantineArchive(dir, name, "a leftover copy of a committed archive"); err != nil {
					return st, err
				}
			default:
				// A compression that never finished: its lines are still in
				// the main database.
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return st, err
				}
			}
		default:
			if _, _, ok := logarchive.ParseName(name); !ok {
				continue
			}
			if _, ok := active[name]; ok {
				continue
			}
			if err := quarantineArchive(dir, name, "it is not part of the committed archives"); err != nil {
				return st, err
			}
		}
	}
	if len(lost) > 0 {
		if err := s.markRedo(&st, lost...); err != nil {
			return st, err
		}
	}
	if st.pending == "" && st.pendingThrough == 0 {
		return st, nil
	}
	if err := s.SetSettings(map[string]string{logArchivePendingKey: "", logArchivePendingThroughKey: ""}); err != nil {
		return st, err
	}
	st.pending, st.pendingThrough = "", 0
	return st, nil
}

// markRedo turns the named committed archives into redo entries.
// It logs the ids the lost file alone held: lines of its range already
// deleted from the main database, which no archive will hold again.
func (s *Store) markRedo(st *logArchiveState, names ...string) error {
	committed := append([]committedArchive(nil), st.committed...)
	for i := range committed {
		for _, n := range names {
			if committed[i].Name != n {
				continue
			}
			c := committed[i]
			committed[i].Redo, committed[i].MissingSince = true, time.Time{}
			var first *int64
			if err := s.db.Raw(`SELECT id FROM log_entries WHERE id > ? AND id <= ? AND created_at < ? ORDER BY id LIMIT 1`, c.AfterID, c.ThroughID, sqliteTimeBound(c.To)).Scan(&first).Error; err != nil {
				return err
			}
			switch {
			case first == nil:
				log.Printf("log archives: all lines of %s (ids %d..%d) were already deleted from the main database; they are only in the lost file", c.Name, c.MinID, c.MaxID)
			case *first > c.MinID:
				log.Printf("log archives: lines with ids %d..%d of %s were already deleted from the main database; they are only in the lost file", c.MinID, *first-1, c.Name)
			}
		}
	}
	if err := s.saveCommitted(committed, nil); err != nil {
		return err
	}
	next, err := s.logArchiveState()
	if err != nil {
		return err
	}
	*st = next
	return nil
}

// setMissingSince records (or, with a zero time, clears) when a committed
// archive's file was first found missing.
func (s *Store) setMissingSince(st *logArchiveState, name string, since time.Time) error {
	committed := append([]committedArchive(nil), st.committed...)
	for i := range committed {
		if committed[i].Name == name {
			committed[i].MissingSince = since
		}
	}
	if err := s.saveCommitted(committed, nil); err != nil {
		return err
	}
	next, err := s.logArchiveState()
	if err != nil {
		return err
	}
	*st = next
	return nil
}

// quarantineArchive moves dir/name into dir/quarantine without replacing
// anything there, logging why.
func quarantineArchive(dir, name, why string) error {
	qdir := filepath.Join(dir, logArchiveQuarantine)
	if err := os.MkdirAll(qdir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(qdir, name)
	for i := 1; ; i++ {
		err := logarchive.RenameNoReplace(filepath.Join(dir, name), target)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) || i > 100 {
			return fmt.Errorf("quarantine %s: %w", name, err)
		}
		target = filepath.Join(qdir, fmt.Sprintf("%s.%d", name, i))
	}
	if err := logarchive.SyncDir(dir); err != nil {
		return err
	}
	log.Printf("log archives: moved %s to %s: %s", name, target, why)
	return nil
}

// logQuarantine logs what quarantine/ holds, if anything. Nothing there is
// ever deleted automatically.
func logQuarantine(dir string) {
	entries, err := os.ReadDir(filepath.Join(dir, logArchiveQuarantine))
	if err != nil || len(entries) == 0 {
		return
	}
	var size int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			size += info.Size()
		}
	}
	log.Printf("log archives: %s holds %d files (%d MB) that are not part of the archives; delete them by hand once you no longer need them", filepath.Join(dir, logArchiveQuarantine), len(entries), size>>20)
}

// buildLogArchive writes the window into dir/plan.Name: a plain SQLite file
// built through ATTACH on a connection of its own (autocommit inserts write
// only the attached file, so the game's writes never wait), compressed to a
// .tmp file, synced and renamed into place without replacing anything.
// *created reports whether dir/plan.Name is this run's file.
func (s *Store) buildLogArchive(ctx context.Context, cfg LogArchiveConfig, dir string, plan LogRotationPlan, created *bool) (logArchiveMeta, error) {
	meta := logArchiveMeta{From: plan.From, To: plan.Cutoff, CreatedAt: cfg.Now().UTC()}
	base := strings.TrimSuffix(plan.Name, ".zst")
	building := filepath.Join(dir, ".building-"+base)
	compact := filepath.Join(dir, ".building-compact-"+base)
	for _, path := range []string{building, compact} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return meta, err
		}
		defer os.Remove(path)
	}
	if err := s.copyLogWindow(ctx, cfg, building, compact, plan, &meta); err != nil {
		return meta, err
	}
	os.Remove(building)
	if err := crashSeam(cfg.afterCopy); err != nil {
		return meta, err
	}

	finalPath := filepath.Join(dir, plan.Name)
	tmpPath := finalPath + ".tmp"
	if err := compressFile(ctx, compact, tmpPath, cfg.Level); err != nil {
		os.Remove(tmpPath)
		return meta, err
	}
	if err := logarchive.RenameNoReplace(tmpPath, finalPath); err != nil {
		os.Remove(tmpPath)
		return meta, err
	}
	*created = true
	return meta, logarchive.SyncDir(dir)
}

// copyLogWindow copies the window's lines and overlays into a new SQLite file
// (building) and writes a compact copy of it to compact. Nothing goes to the
// system temp directory: the indexes exist before the rows arrive, so no
// index build sorts, and VACUUM INTO writes its copy straight to compact
// (each table and index is copied in order, with full pages, where the first
// file's index pages are left about half full).
func (s *Store) copyLogWindow(ctx context.Context, cfg LogArchiveConfig, building, compact string, plan LogRotationPlan, meta *logArchiveMeta) error {
	db, err := gorm.Open(sqlite.Open(withConnectionPragmas(s.dsn)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	conn := db.WithContext(ctx)

	if err := conn.Exec(`ATTACH DATABASE ? AS logarch`, building).Error; err != nil {
		return err
	}
	defer db.Exec(`DETACH DATABASE logarch`)
	stmts := []string{`PRAGMA logarch.journal_mode=OFF`, `PRAGMA logarch.synchronous=OFF`}
	for _, stmt := range logArchiveSchema {
		stmts = append(stmts, fmt.Sprintf(stmt, "logarch"))
	}
	for _, stmt := range logArchiveIndexes {
		stmts = append(stmts, fmt.Sprintf(stmt, "logarch"))
	}
	for _, stmt := range stmts {
		if err := conn.Exec(stmt).Error; err != nil {
			return err
		}
	}
	insert := conn.Exec(`INSERT INTO logarch.log_entries SELECT id, session_id, stream, window_name, raw_text, plain_text, raw_bytes, encoding, source_type, source_id, received_at, created_at FROM main.log_entries WHERE id > ? AND id <= ? AND created_at < ? ORDER BY id`, plan.AfterID, plan.ThroughID, sqliteTimeBound(plan.Cutoff))
	if insert.Error != nil {
		return insert.Error
	}
	meta.Entries = insert.RowsAffected
	insert = conn.Exec(`INSERT INTO logarch.log_overlays SELECT o.id, o.log_entry_id, o.overlay_type, o.layer, o.start_offset, o.end_offset, o.payload_json, o.source_type, o.source_id, o.created_at FROM main.log_overlays o WHERE o.log_entry_id > ? AND o.log_entry_id <= ? AND o.log_entry_id IN (SELECT id FROM logarch.log_entries) ORDER BY o.id`, plan.AfterID, plan.ThroughID)
	if insert.Error != nil {
		return insert.Error
	}
	meta.Overlays = insert.RowsAffected
	if cfg.tamperArchive != nil {
		if err := cfg.tamperArchive(conn); err != nil {
			return err
		}
	}
	var ids struct{ MinID, MaxID *int64 }
	if err := conn.Raw(`SELECT min(id) AS min_id, max(id) AS max_id FROM logarch.log_entries`).Scan(&ids).Error; err != nil {
		return err
	}
	if ids.MinID == nil {
		return errors.New("the window has no lines")
	}
	meta.MinID, meta.MaxID = *ids.MinID, *ids.MaxID
	for k, v := range meta.rows() {
		if err := conn.Exec(`INSERT INTO logarch.archive_meta(key, value) VALUES (?, ?)`, k, v).Error; err != nil {
			return err
		}
	}
	return conn.Exec(`VACUUM logarch INTO ?`, compact).Error
}

func compressFile(ctx context.Context, src, dst string, level int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := logarchive.Compress(ctx, out, in, level); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// openArchiveFile opens dir/name through its own read-only VFS; close
// releases both.
func openArchiveFile(ctx context.Context, dir, name string) (db *gorm.DB, close func(), err error) {
	v, err := logarchive.RegisterVFS(dir)
	if err != nil {
		return nil, nil, err
	}
	db, err = gorm.Open(sqlite.Open(v.DSN(name)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		v.Close()
		return nil, nil, err
	}
	sqlDB, _ := db.DB()
	return db.WithContext(ctx), func() { sqlDB.Close(); v.Close() }, nil
}

func quickCheck(db *gorm.DB) error {
	var check string
	if err := db.Raw(`PRAGMA quick_check`).Scan(&check).Error; err != nil {
		return err
	}
	if check != "ok" {
		return fmt.Errorf("quick_check: %s", check)
	}
	return nil
}

// checkCommittedArchive checks a committed archive found under its temporary
// name: its metadata must match the committed entry and its pages must pass
// quick_check.
func checkCommittedArchive(ctx context.Context, dir string, c committedArchive) error {
	db, closeDB, err := openArchiveFile(ctx, dir, c.Name)
	if err != nil {
		return err
	}
	defer closeDB()
	meta, err := readLogArchiveMeta(db)
	if err != nil {
		return err
	}
	if meta.MinID != c.MinID || meta.MaxID != c.MaxID {
		return fmt.Errorf("ids %d..%d, committed %d..%d", meta.MinID, meta.MaxID, c.MinID, c.MaxID)
	}
	return quickCheck(db)
}

// logWindowAggregate is a cheap fingerprint of a window's rows.
type logWindowAggregate struct {
	Entries, IDSum, RawLen, PlainLen int64
	Overlays                         int64
}

// windowAggregate fingerprints the lines with ids in (afterID, throughID]
// older than cutoff, the ones an archive of that window takes.
func windowAggregate(db *gorm.DB, afterID, throughID int64, cutoff time.Time) (logWindowAggregate, error) {
	var agg logWindowAggregate
	bound := sqliteTimeBound(cutoff)
	if err := db.Raw(`SELECT count(*) AS entries, coalesce(sum(id), 0) AS id_sum, coalesce(sum(length(raw_text)), 0) AS raw_len, coalesce(sum(length(plain_text)), 0) AS plain_len FROM log_entries WHERE id > ? AND id <= ? AND created_at < ?`, afterID, throughID, bound).Scan(&agg).Error; err != nil {
		return agg, err
	}
	err := db.Raw(`SELECT count(*) FROM log_overlays o JOIN log_entries e ON e.id = o.log_entry_id WHERE e.id > ? AND e.id <= ? AND e.created_at < ?`, afterID, throughID, bound).Scan(&agg.Overlays).Error
	return agg, err
}

// verifyLogArchive opens the new archive the way readers do and checks its
// metadata, its pages (quick_check) and a content fingerprint of its rows
// (count, id sum, text lengths, overlay count) against the main database,
// before anything is committed or deleted.
func (s *Store) verifyLogArchive(ctx context.Context, dir string, plan LogRotationPlan, built logArchiveMeta) error {
	db, closeDB, err := openArchiveFile(ctx, dir, plan.Name)
	if err != nil {
		return err
	}
	defer closeDB()
	meta, err := readLogArchiveMeta(db)
	if err != nil {
		return err
	}
	from, to, _ := logarchive.ParseName(plan.Name)
	if !meta.From.Equal(from) || !meta.To.Equal(to) || meta.MinID != built.MinID || meta.MaxID != built.MaxID {
		return fmt.Errorf("metadata %+v does not match the window", meta)
	}
	if err := quickCheck(db); err != nil {
		return err
	}
	archived, err := windowAggregate(db, plan.AfterID, plan.ThroughID, plan.Cutoff)
	if err != nil {
		return err
	}
	main, err := windowAggregate(s.db.WithContext(ctx), plan.AfterID, plan.ThroughID, plan.Cutoff)
	if err != nil {
		return err
	}
	if archived != main || archived.Entries != meta.Entries || archived.Overlays != meta.Overlays {
		return fmt.Errorf("content differs: archive %+v, main database %+v, metadata %d/%d", archived, main, meta.Entries, meta.Overlays)
	}
	return nil
}

// errArchiveUnreadable: a committed archive whose lines are still in the main
// database could not be read, so they were not deleted.
var errArchiveUnreadable = errors.New("archive unreadable")

// deleteArchivedLines removes archived lines from the main database in small
// batches, each its own short write, pausing between them. Each active
// archive's lines go only after its file was checked (metadata and
// quick_check; verified holds the names checked already this run), and only
// rows inside its own id range that predate its own window end; overlays go
// with their line (ON DELETE CASCADE). An archive whose file is missing
// becomes redo: its lines stay and go into the next archive. One that cannot
// be read stops the deletes with errArchiveUnreadable (the run backs off).
// The newest line is never deleted, so the table never empties.
func (s *Store) deleteArchivedLines(ctx context.Context, cfg LogArchiveConfig, dir string, st *logArchiveState, verified map[string]bool, res *LogRotationResult) error {
	var maxID *int64
	if err := s.db.Raw(`SELECT id FROM log_entries ORDER BY id DESC LIMIT 1`).Scan(&maxID).Error; err != nil {
		return err
	}
	if maxID == nil {
		return nil
	}
	start := time.Now()
	defer func() { res.DeleteTime += time.Since(start) }()
	for _, c := range st.active() {
		upper := min(c.ThroughID, *maxID-1)
		cut := sqliteTimeBound(c.To)
		var first *int64
		if err := s.db.Raw(`SELECT id FROM log_entries WHERE id > ? AND id <= ? AND created_at < ? ORDER BY id LIMIT 1`, c.AfterID, upper, cut).Scan(&first).Error; err != nil {
			return err
		}
		if first == nil {
			continue
		}
		if !verified[c.Name] {
			if _, err := os.Stat(filepath.Join(dir, c.Name)); errors.Is(err, os.ErrNotExist) {
				now := cfg.Now().UTC()
				if c.MissingSince.IsZero() || now.Sub(c.MissingSince) < logArchiveMissingGrace {
					if c.MissingSince.IsZero() {
						log.Printf("log archives: %s is missing while some of its lines are still in the main database; they are kept, and if it is still missing in %s they go into the next archive", c.Name, logArchiveMissingGrace)
						if err := s.setMissingSince(st, c.Name, now); err != nil {
							return err
						}
					}
					continue
				}
				log.Printf("log archives: %s has been missing since %s; its lines still in the main database stay there and go into the next archive", c.Name, c.MissingSince.Format(time.RFC3339))
				if err := s.markRedo(st, c.Name); err != nil {
					return err
				}
				continue
			}
			if !c.MissingSince.IsZero() {
				if err := s.setMissingSince(st, c.Name, time.Time{}); err != nil {
					return err
				}
			}
			if err := checkCommittedArchive(ctx, dir, c); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				log.Printf("log archives: not deleting the lines of %s, its file cannot be read: %v", c.Name, err)
				return fmt.Errorf("%w: %s: %v", errArchiveUnreadable, c.Name, err)
			}
		}
		if err := s.deleteLineRange(ctx, cfg, *first-1, upper, cut, res); err != nil {
			return err
		}
	}
	return nil
}

// deleteLineRange deletes the lines with ids in (cursor, upper] older than
// cut. The batch adapts to keep each write short: a batch over the target
// halves the next one, a quick one grows it back up to DeleteBatch.
func (s *Store) deleteLineRange(ctx context.Context, cfg LogArchiveConfig, cursor, upper int64, cut string, res *LogRotationResult) error {
	batch := cfg.DeleteBatch
	for cursor < upper {
		if err := ctx.Err(); err != nil {
			return err
		}
		var last *int64
		if err := s.db.Raw(`SELECT max(id) FROM (SELECT id FROM log_entries WHERE id > ? AND id <= ? ORDER BY id LIMIT ?)`, cursor, upper, batch).Scan(&last).Error; err != nil {
			return err
		}
		if last == nil {
			return nil
		}
		t := time.Now()
		del := s.db.Exec(`DELETE FROM log_entries WHERE id > ? AND id <= ? AND created_at < ?`, cursor, *last, cut)
		if del.Error != nil {
			return del.Error
		}
		took := time.Since(t)
		cursor = *last
		res.MaxDeleteLock = max(res.MaxDeleteLock, took)
		res.DeleteBatches++
		if took > logArchiveWriteTarget {
			res.SlowDeleteBatches++
		}
		res.Deleted += del.RowsAffected
		switch {
		case took > logArchiveWriteTarget && batch > 10:
			batch /= 2
		case took < logArchiveWriteTarget/4 && batch < cfg.DeleteBatch:
			batch = min(cfg.DeleteBatch, batch*2)
		}
		if cfg.DeletePause > 0 && cursor < upper {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(cfg.DeletePause):
			}
		}
	}
	return nil
}

// incrementalVacuum returns free pages to the file system when the database
// uses incremental auto-vacuum (see convertToIncrementalVacuum), in steps
// that each hold the write lock about logArchiveWriteTarget at most: the
// first step frees cfg.VacuumPages pages, a quick step doubles the next one
// and a slow one halves it.
func (s *Store) incrementalVacuum(ctx context.Context, cfg LogArchiveConfig, res *LogRotationResult) error {
	var mode int
	if err := s.db.Raw(`PRAGMA auto_vacuum`).Scan(&mode).Error; err != nil || mode != 2 {
		return err
	}
	start := time.Now()
	defer func() { res.VacuumTime += time.Since(start) }()
	pages := cfg.VacuumPages
	res.VacuumFirstStep = pages
	for {
		var free int64
		if err := s.db.Raw(`PRAGMA freelist_count`).Scan(&free).Error; err != nil {
			return err
		}
		if free == 0 {
			return nil
		}
		t := time.Now()
		if err := s.incrementalVacuumStep(ctx, pages); err != nil {
			return err
		}
		took := time.Since(t)
		res.VacuumSteps++
		res.MaxVacuumStep = max(res.MaxVacuumStep, took)
		switch {
		case took > logArchiveWriteTarget && pages > 8:
			pages /= 2
		case took < logArchiveWriteTarget/4 && pages < logArchiveMaxVacuum:
			pages *= 2
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cfg.DeletePause):
		}
	}
}

// incrementalVacuumStep frees up to pages free pages. The pragma frees one
// page per sqlite3_step, and the driver's Exec steps a statement only once, so
// the step is run as a query and drained.
func (s *Store) incrementalVacuumStep(ctx context.Context, pages int) error {
	rows, err := s.db.WithContext(ctx).Raw(fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// reusedLogIDs lists main-database lines inside an active archive's id range
// that the archive does not hold (newer than its window end): lines written
// by an older build, which could take such ids. Each session's probe walks
// log_entries_session_created_idx over the lines newer than the window only.
func reusedLogIDs(db *gorm.DB, st logArchiveState) ([]int64, error) {
	active := st.active()
	if len(active) == 0 {
		return nil, nil
	}
	var sessions []int64
	if err := db.Raw(`SELECT id FROM sessions`).Scan(&sessions).Error; err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var ids []int64
	for _, c := range active {
		for _, sid := range sessions {
			var found []int64
			if err := db.Raw(`SELECT id FROM log_entries WHERE session_id = ? AND created_at >= ? AND id > ? AND id <= ?`, sid, sqliteTimeBound(c.To), c.AfterID, c.ThroughID).Scan(&found).Error; err != nil {
				return nil, err
			}
			for _, id := range found {
				if !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// healReusedLogIDs gives every line that sits inside an archive's id range
// without being archived (reusedLogIDs) a new id above all archived and used
// ids, in one write: a copy under the new id, its overlays and events moved
// to it, the old row deleted. Until that succeeds, readers use the slower
// per-archive filter that keeps such lines visible (Store.logIDsReused).
func (s *Store) healReusedLogIDs() error {
	if s.LogArchiveDir() == "" {
		return nil
	}
	st, err := s.logArchiveState()
	if err != nil {
		return err
	}
	ids, err := reusedLogIDs(s.db, st)
	if err != nil || len(ids) == 0 {
		if err == nil {
			s.logIDsReused.Store(false)
		}
		return err
	}
	s.logIDsReused.Store(true)
	moved := 0
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Again under the write lock: the list cannot change meanwhile.
		st, err := readLogArchiveState(tx)
		if err != nil {
			return err
		}
		if ids, err = reusedLogIDs(tx, st); err != nil {
			return err
		}
		floor, maxID, err := logIDFloor(tx)
		if err != nil {
			return err
		}
		next := max(floor, maxID)
		for _, old := range ids {
			next++
			for _, stmt := range []string{
				`INSERT INTO log_entries (id, session_id, stream, window_name, raw_text, plain_text, raw_bytes, encoding, source_type, source_id, received_at, created_at) SELECT ?, session_id, stream, window_name, raw_text, plain_text, raw_bytes, encoding, source_type, source_id, received_at, created_at FROM log_entries WHERE id = ?`,
				`UPDATE log_overlays SET log_entry_id = ? WHERE log_entry_id = ?`,
				`UPDATE events SET related_log_entry_id = ? WHERE related_log_entry_id = ?`,
			} {
				if err := tx.Exec(stmt, next, old).Error; err != nil {
					return err
				}
			}
			if err := tx.Exec(`DELETE FROM log_entries WHERE id = ?`, old).Error; err != nil {
				return err
			}
			moved++
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("renumber lines inside archived id ranges: %w", err)
	}
	log.Printf("log archives: gave %d lines that sat inside archived id ranges new ids above the archives", moved)
	s.logIDsReused.Store(false)
	return nil
}

// convertToIncrementalVacuum runs once, at startup, after the first rotation
// has emptied most of the file: a full VACUUM is the only way to turn on
// PRAGMA auto_vacuum=INCREMENTAL, and it is quick only once the live content
// is small. Afterwards every rotation shrinks the file with incremental_vacuum.
// The pragma and the VACUUM must run on the same connection: the new mode is
// a setting of that connection until its VACUUM applies it.
func (s *Store) convertToIncrementalVacuum() error {
	if s.dbPath == "" {
		return nil
	}
	var mode int
	if err := s.db.Raw(`PRAGMA auto_vacuum`).Scan(&mode).Error; err != nil || mode == 2 {
		return err
	}
	boundary, err := s.logArchiveBoundary()
	if err != nil || boundary == 0 {
		return err
	}
	st, err := s.logArchiveState()
	if err != nil {
		return err
	}
	for _, c := range st.active() {
		left, err := s.archivedLinesLeft(c)
		if err != nil {
			return err
		}
		if left {
			return nil // archived lines still being deleted; next start
		}
	}
	var pageSize, pageCount, freelist int64
	s.db.Raw(`PRAGMA page_size`).Scan(&pageSize)
	s.db.Raw(`PRAGMA page_count`).Scan(&pageCount)
	s.db.Raw(`PRAGMA freelist_count`).Scan(&freelist)
	live := (pageCount - freelist) * pageSize
	if live > logArchiveVacuumMaxBytes {
		log.Printf("log archives: main database still holds %d MB; incremental vacuum stays off", live>>20)
		return nil
	}
	start := time.Now()
	log.Printf("log archives: compacting the main database once (%d MB live of %d MB) to enable incremental vacuum", live>>20, (pageCount*pageSize)>>20)
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for _, stmt := range []string{`PRAGMA auto_vacuum=INCREMENTAL`, `VACUUM`, `PRAGMA wal_checkpoint(TRUNCATE)`} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		return err
	}
	if mode != 2 {
		return fmt.Errorf("auto_vacuum is %d after VACUUM", mode)
	}
	conn.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pageCount)
	log.Printf("log archives: main database compacted to %d MB in %v", (pageCount*pageSize)>>20, time.Since(start).Round(time.Millisecond))
	return nil
}

// logArchiver runs RotateLogs in the background.
type logArchiver struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// StartLogArchiver checks for a due rotation after startDelay and then every
// interval, until the store closes. Rotation never blocks the game: it runs
// on its own goroutine and writes the main database only in short batches.
// Closing the store cancels a running rotation; the next start finishes it.
func (s *Store) StartLogArchiver(cfg LogArchiveConfig, startDelay, interval time.Duration) {
	if s.LogArchiveDir() == "" || s.archiver != nil {
		return
	}
	logQuarantine(s.LogArchiveDir())
	ctx, cancel := context.WithCancel(context.Background())
	a := &logArchiver{cancel: cancel, done: make(chan struct{})}
	s.archiver = a
	go func() {
		defer close(a.done)
		timer := time.NewTimer(startDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			res, err := s.RotateLogs(ctx, cfg)
			if err != nil && ctx.Err() == nil {
				log.Printf("log archives: %v", err)
			} else if res.Deleted > 0 {
				log.Printf("log archives: removed %d archived lines from the main database (longest batch %v)", res.Deleted, res.MaxDeleteLock.Round(time.Microsecond))
			}
			timer.Reset(interval)
		}
	}()
}

func (s *Store) stopLogArchiver() {
	if s.archiver == nil {
		return
	}
	s.archiver.cancel()
	<-s.archiver.done
}
