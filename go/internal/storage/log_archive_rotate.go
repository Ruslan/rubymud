package storage

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	// yet; a crash leaves it behind and the next rotation removes it.
	logArchivePendingKey = "logs.archive.pending"
	// logArchiveVacuumMaxBytes: the one-time VACUUM that turns on incremental
	// auto-vacuum runs at startup only when the main database's live content
	// is at most this big (after a first rotation), so it takes seconds.
	logArchiveVacuumMaxBytes = 400 << 20
	logArchiveLevel          = 11
	// logArchiveDeleteTarget is the longest a delete batch should hold the
	// write lock; a game line arriving meanwhile waits at most about this.
	logArchiveDeleteTarget = 20 * time.Millisecond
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
	// VacuumPages are freed per incremental_vacuum step.
	VacuumPages int
	// Level is the zstd level (1-22).
	Level int
	// afterCopy, afterRename and afterCommit are crash-test seams.
	afterCopy   func() error
	afterRename func() error
	afterCommit func() error
}

func DefaultLogArchiveConfig() LogArchiveConfig {
	return LogArchiveConfig{
		Now:         time.Now,
		MinAge:      LogArchiveMinAge,
		MinBytes:    LogArchiveMinBytes,
		MinInterval: LogArchiveMinInterval,
		DeleteBatch: 100,
		DeletePause: 20 * time.Millisecond,
		VacuumPages: 1024,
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
	return c
}

// LogRotationPlan is what a rotation would do now and why it would or would
// not run.
type LogRotationPlan struct {
	Due    bool
	Reason string
	// Cutoff is the window end: the last UTC midnight at least MinAge ago.
	Cutoff time.Time
	// From is the window start: the previous window's end, or the UTC day of
	// the oldest line for the first rotation.
	From time.Time
	// The window is ids (AfterID, ThroughID]: every line up to ThroughID
	// predates Cutoff.
	AfterID, ThroughID int64
	Rows               int64
	EstimatedBytes     int64
	Name               string
}

type logArchiveState struct {
	boundary int64
	through  time.Time
	lastRun  time.Time
	pending  string
}

func (s *Store) logArchiveState() (logArchiveState, error) {
	var st logArchiveState
	var err error
	if st.boundary, err = s.logArchiveBoundary(); err != nil {
		return st, err
	}
	parse := func(key string) (time.Time, error) {
		raw, err := s.GetSetting(key)
		if err != nil || raw == "" {
			return time.Time{}, err
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return time.Time{}, fmt.Errorf("%s: %w", key, err)
		}
		return t.UTC(), nil
	}
	if st.through, err = parse(logArchiveThroughKey); err != nil {
		return st, err
	}
	if st.lastRun, err = parse(logArchiveLastRunKey); err != nil {
		return st, err
	}
	st.pending, err = s.GetSetting(logArchivePendingKey)
	return st, err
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

	// ThroughID: the last id before the first line at or after the cutoff.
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
	plan.ThroughID = maxID
	if firstRecent > 0 {
		plan.ThroughID = firstRecent - 1
	}
	low := max(st.boundary, minID-1)
	if plan.ThroughID <= low {
		plan.Reason = "no lines older than the cutoff"
		return plan, nil
	}
	plan.Rows = plan.ThroughID - low

	var pageSize, pageCount, freelist int64
	if err := s.db.Raw(`PRAGMA page_size`).Scan(&pageSize).Error; err != nil {
		return plan, err
	}
	if err := s.db.Raw(`PRAGMA page_count`).Scan(&pageCount).Error; err != nil {
		return plan, err
	}
	if err := s.db.Raw(`PRAGMA freelist_count`).Scan(&freelist).Error; err != nil {
		return plan, err
	}
	span := maxID - minID + 1
	plan.EstimatedBytes = int64(float64(plan.Rows) * float64((pageCount-freelist)*pageSize) / float64(span))

	if st.through.IsZero() {
		var oldest SQLiteTime
		if err := s.db.Raw(`SELECT created_at FROM log_entries WHERE id > ? ORDER BY id LIMIT 1`, low).Scan(&oldest).Error; err != nil {
			return plan, err
		}
		plan.From = utcDay(oldest.Time)
	} else {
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
	Plan     LogRotationPlan
	Archived bool
	Entries  int64
	Overlays int64
	// ArchiveBytes is the compressed file size.
	ArchiveBytes int64
	Deleted      int64
	// MaxDeleteLock is the longest single delete batch (write lock held).
	MaxDeleteLock time.Duration
	// DeleteBatches counts the delete writes, SlowDeleteBatches those over
	// logArchiveDeleteTarget.
	DeleteBatches, SlowDeleteBatches int
	BuildTime                        time.Duration
	VerifyTime                       time.Duration
	DeleteTime                       time.Duration
	VacuumTime                       time.Duration
}

var rotateMu sync.Map // per database path: one rotation at a time

// RotateLogs finishes any interrupted rotation and runs a new one when it is
// due. Each step is safe to interrupt: until the commit the archive is
// ignored (and removed by the next run); after it, the main-database rows at
// or below the boundary are hidden from the combined readers and the delete
// resumes on the next run.
func (s *Store) RotateLogs(ctx context.Context, cfg LogArchiveConfig) (LogRotationResult, error) {
	cfg = cfg.withDefaults()
	var res LogRotationResult
	dir := s.LogArchiveDir()
	if dir == "" {
		return res, errNoArchiveDir
	}
	lock, _ := rotateMu.LoadOrStore(s.dbPath, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	st, err := s.logArchiveState()
	if err != nil {
		return res, err
	}
	if err := s.cleanUncommittedArchive(dir, st.pending); err != nil {
		return res, err
	}
	if st.boundary > 0 {
		if err := s.deleteArchivedLines(ctx, cfg, st.boundary, &res); err != nil {
			return res, err
		}
	}

	plan, err := s.PlanLogRotation(cfg)
	res.Plan = plan
	if err != nil || !plan.Due {
		if err == nil && res.Deleted > 0 {
			err = s.incrementalVacuum(ctx, cfg, &res)
		}
		return res, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	if err := s.SetSetting(logArchivePendingKey, plan.Name); err != nil {
		return res, err
	}

	start := time.Now()
	finalPath := filepath.Join(dir, plan.Name)
	meta, err := s.buildLogArchive(ctx, cfg, dir, plan)
	if err != nil {
		os.Remove(finalPath)
		return res, fmt.Errorf("build %s: %w", plan.Name, err)
	}
	res.BuildTime = time.Since(start)
	if cfg.afterRename != nil {
		if err := cfg.afterRename(); err != nil {
			return res, err
		}
	}

	start = time.Now()
	if err := s.verifyLogArchive(dir, plan, meta); err != nil {
		os.Remove(finalPath)
		s.SetSetting(logArchivePendingKey, "")
		return res, fmt.Errorf("verify %s: %w", plan.Name, err)
	}
	res.VerifyTime = time.Since(start)
	if info, err := os.Stat(finalPath); err == nil {
		res.ArchiveBytes = info.Size()
	}

	if err := s.SetSettings(map[string]string{
		logArchiveBoundaryKey: strconv.FormatInt(plan.ThroughID, 10),
		logArchiveThroughKey:  plan.Cutoff.Format(time.RFC3339),
		logArchiveLastRunKey:  cfg.Now().UTC().Format(time.RFC3339Nano),
		logArchivePendingKey:  "",
	}); err != nil {
		return res, fmt.Errorf("commit %s: %w", plan.Name, err)
	}
	res.Archived, res.Entries, res.Overlays = true, meta.Entries, meta.Overlays
	log.Printf("log archives: wrote %s (%d lines, %d overlays, %d KB) in %v", plan.Name, meta.Entries, meta.Overlays, res.ArchiveBytes>>10, (res.BuildTime + res.VerifyTime).Round(time.Millisecond))
	if cfg.afterCommit != nil {
		if err := cfg.afterCommit(); err != nil {
			return res, err
		}
	}

	if err := s.deleteArchivedLines(ctx, cfg, plan.ThroughID, &res); err != nil {
		return res, err
	}
	err = s.incrementalVacuum(ctx, cfg, &res)
	return res, err
}

// cleanUncommittedArchive removes what an interrupted rotation left: the
// archive it was writing (named in the pending setting) and temporary files.
func (s *Store) cleanUncommittedArchive(dir, pending string) error {
	if pending != "" {
		if _, _, ok := logarchive.ParseName(pending); ok {
			if err := os.Remove(filepath.Join(dir, pending)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			log.Printf("log archives: removed %s, left by an interrupted rotation", pending)
		}
		if err := s.SetSetting(logArchivePendingKey, ""); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".building-") || strings.HasSuffix(name, logarchive.Suffix+".tmp") {
			os.Remove(filepath.Join(dir, name))
		}
	}
	return nil
}

// buildLogArchive writes the window into dir/plan.Name: a plain SQLite file
// built through ATTACH on one main-database connection (autocommit inserts
// write only the attached file, so the game's writes never wait), vacuumed,
// compressed to a .tmp file, synced and renamed into place.
func (s *Store) buildLogArchive(ctx context.Context, cfg LogArchiveConfig, dir string, plan LogRotationPlan) (logArchiveMeta, error) {
	meta := logArchiveMeta{From: plan.From, To: plan.Cutoff, CreatedAt: cfg.Now().UTC()}
	building := filepath.Join(dir, ".building-"+strings.TrimSuffix(plan.Name, ".zst"))
	os.Remove(building)
	defer os.Remove(building)

	err := s.db.Connection(func(conn *gorm.DB) error {
		if err := conn.Exec(`ATTACH DATABASE ? AS logarch`, building).Error; err != nil {
			return err
		}
		defer conn.Exec(`DETACH DATABASE logarch`)
		for _, stmt := range []string{`PRAGMA logarch.journal_mode=OFF`, `PRAGMA logarch.synchronous=OFF`} {
			if err := conn.Exec(stmt).Error; err != nil {
				return err
			}
		}
		for _, stmt := range logArchiveSchema {
			if err := conn.Exec(fmt.Sprintf(stmt, "logarch")).Error; err != nil {
				return err
			}
		}
		insert := conn.Exec(`INSERT INTO logarch.log_entries SELECT id, session_id, stream, window_name, raw_text, plain_text, raw_bytes, encoding, source_type, source_id, received_at, created_at FROM main.log_entries WHERE id > ? AND id <= ? ORDER BY id`, plan.AfterID, plan.ThroughID)
		if insert.Error != nil {
			return insert.Error
		}
		meta.Entries = insert.RowsAffected
		if ctx.Err() != nil {
			return ctx.Err()
		}
		insert = conn.Exec(`INSERT INTO logarch.log_overlays SELECT o.id, o.log_entry_id, o.overlay_type, o.layer, o.start_offset, o.end_offset, o.payload_json, o.source_type, o.source_id, o.created_at FROM main.log_overlays o WHERE o.log_entry_id > ? AND o.log_entry_id <= ? ORDER BY o.id`, plan.AfterID, plan.ThroughID)
		if insert.Error != nil {
			return insert.Error
		}
		meta.Overlays = insert.RowsAffected
		var ids struct{ MinID, MaxID *int64 }
		if err := conn.Raw(`SELECT min(id) AS min_id, max(id) AS max_id FROM logarch.log_entries`).Scan(&ids).Error; err != nil {
			return err
		}
		if ids.MinID == nil {
			return errors.New("the window has no lines")
		}
		meta.MinID, meta.MaxID = *ids.MinID, *ids.MaxID
		for _, stmt := range logArchiveIndexes {
			if err := conn.Exec(fmt.Sprintf(stmt, "logarch")).Error; err != nil {
				return err
			}
		}
		for k, v := range meta.rows() {
			if err := conn.Exec(`INSERT INTO logarch.archive_meta(key, value) VALUES (?, ?)`, k, v).Error; err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return conn.Exec(`VACUUM logarch`).Error
	})
	if err != nil {
		return meta, err
	}
	if cfg.afterCopy != nil {
		if err := cfg.afterCopy(); err != nil {
			return meta, err
		}
	}

	finalPath := filepath.Join(dir, plan.Name)
	tmpPath := finalPath + ".tmp"
	if err := compressFile(building, tmpPath, cfg.Level); err != nil {
		os.Remove(tmpPath)
		return meta, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		os.Remove(tmpPath)
		return meta, err
	}
	syncDir(dir)
	return meta, nil
}

func compressFile(src, dst string, level int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := logarchive.Compress(out, in, level); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// syncDir makes a rename durable where the platform allows it (not Windows).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// verifyLogArchive opens the new archive the way readers do and checks its
// metadata and row counts against the main database and its pages with
// quick_check, before anything is deleted.
func (s *Store) verifyLogArchive(dir string, plan LogRotationPlan, built logArchiveMeta) error {
	v, err := logarchive.RegisterVFS(dir)
	if err != nil {
		return err
	}
	defer v.Close()
	db, err := gorm.Open(sqlite.Open(v.DSN(plan.Name)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	meta, err := readLogArchiveMeta(db)
	if err != nil {
		return err
	}
	from, to, _ := logarchive.ParseName(plan.Name)
	if !meta.From.Equal(from) || !meta.To.Equal(to) || meta.MinID != built.MinID || meta.MaxID != built.MaxID {
		return fmt.Errorf("metadata %+v does not match the window", meta)
	}
	var check string
	if err := db.Raw(`PRAGMA quick_check`).Scan(&check).Error; err != nil {
		return err
	}
	if check != "ok" {
		return fmt.Errorf("quick_check: %s", check)
	}
	var entries, overlays, mainEntries, mainOverlays int64
	if err := db.Raw(`SELECT count(*) FROM log_entries`).Scan(&entries).Error; err != nil {
		return err
	}
	if err := db.Raw(`SELECT count(*) FROM log_overlays`).Scan(&overlays).Error; err != nil {
		return err
	}
	if err := s.db.Raw(`SELECT count(*) FROM log_entries WHERE id > ? AND id <= ?`, plan.AfterID, plan.ThroughID).Scan(&mainEntries).Error; err != nil {
		return err
	}
	if err := s.db.Raw(`SELECT count(*) FROM log_overlays WHERE log_entry_id > ? AND log_entry_id <= ?`, plan.AfterID, plan.ThroughID).Scan(&mainOverlays).Error; err != nil {
		return err
	}
	if entries != meta.Entries || overlays != meta.Overlays || entries != mainEntries || overlays != mainOverlays {
		return fmt.Errorf("counts differ: archive %d/%d, metadata %d/%d, main database %d/%d", entries, overlays, meta.Entries, meta.Overlays, mainEntries, mainOverlays)
	}
	return nil
}

// deleteArchivedLines removes archived lines (ids up to boundary) from the
// main database in small batches, each its own short write, pausing between
// them. Overlays go with their line (ON DELETE CASCADE). The newest line is
// never deleted: SQLite gives a new row max(id)+1, so with the table emptied
// the next line would reuse an archived id.
func (s *Store) deleteArchivedLines(ctx context.Context, cfg LogArchiveConfig, boundary int64, res *LogRotationResult) error {
	var maxID *int64
	if err := s.db.Raw(`SELECT id FROM log_entries ORDER BY id DESC LIMIT 1`).Scan(&maxID).Error; err != nil {
		return err
	}
	if maxID == nil {
		return nil
	}
	if *maxID < boundary {
		log.Printf("log archives: newest line id %d is below the archived boundary %d; new lines could reuse archived ids", *maxID, boundary)
	}
	upper := min(boundary, *maxID-1)
	start := time.Now()
	defer func() { res.DeleteTime += time.Since(start) }()
	// The batch adapts to keep each write short: a batch over the target
	// halves the next one, a quick one grows it back up to DeleteBatch.
	batch := cfg.DeleteBatch
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t := time.Now()
		del := s.db.Exec(`DELETE FROM log_entries WHERE id IN (SELECT id FROM log_entries WHERE id <= ? ORDER BY id LIMIT ?)`, upper, batch)
		if del.Error != nil {
			return del.Error
		}
		took := time.Since(t)
		if took > res.MaxDeleteLock {
			res.MaxDeleteLock = took
		}
		res.DeleteBatches++
		if took > logArchiveDeleteTarget {
			res.SlowDeleteBatches++
		}
		res.Deleted += del.RowsAffected
		if del.RowsAffected < int64(batch) {
			return nil
		}
		switch {
		case took > logArchiveDeleteTarget && batch > 10:
			batch /= 2
		case took < logArchiveDeleteTarget/4 && batch < cfg.DeleteBatch:
			batch = min(cfg.DeleteBatch, batch*2)
		}
		if cfg.DeletePause > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(cfg.DeletePause):
			}
		}
	}
}

// incrementalVacuum returns free pages to the file system in small steps when
// the database uses incremental auto-vacuum (see convertToIncrementalVacuum).
func (s *Store) incrementalVacuum(ctx context.Context, cfg LogArchiveConfig, res *LogRotationResult) error {
	var mode int
	if err := s.db.Raw(`PRAGMA auto_vacuum`).Scan(&mode).Error; err != nil || mode != 2 {
		return err
	}
	start := time.Now()
	defer func() { res.VacuumTime += time.Since(start) }()
	for {
		var free int64
		if err := s.db.Raw(`PRAGMA freelist_count`).Scan(&free).Error; err != nil {
			return err
		}
		if free == 0 {
			return nil
		}
		if err := s.incrementalVacuumStep(cfg.VacuumPages); err != nil {
			return err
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
func (s *Store) incrementalVacuumStep(pages int) error {
	rows, err := s.db.Raw(fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// convertToIncrementalVacuum runs once, at startup, after the first rotation
// has emptied most of the file: a full VACUUM is the only way to turn on
// PRAGMA auto_vacuum=INCREMENTAL, and it is quick only once the live content
// is small. Afterwards every rotation shrinks the file with incremental_vacuum.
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
	var minID, maxID *int64
	s.db.Raw(`SELECT id FROM log_entries ORDER BY id LIMIT 1`).Scan(&minID)
	s.db.Raw(`SELECT id FROM log_entries ORDER BY id DESC LIMIT 1`).Scan(&maxID)
	if minID != nil && *minID <= boundary && *minID != *maxID {
		return nil // archived lines still being deleted; next start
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
	if err := s.db.Exec(`PRAGMA auto_vacuum=INCREMENTAL`).Error; err != nil {
		return err
	}
	if err := s.db.Exec(`VACUUM`).Error; err != nil {
		return err
	}
	s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	s.db.Raw(`PRAGMA page_count`).Scan(&pageCount)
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
func (s *Store) StartLogArchiver(cfg LogArchiveConfig, startDelay, interval time.Duration) {
	if s.LogArchiveDir() == "" || s.archiver != nil {
		return
	}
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
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("log archives: rotation failed: %v", err)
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
