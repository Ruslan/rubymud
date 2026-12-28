package storage

// Readers that cover the main database and the log archives together (see
// log_archive.go). An archive that cannot be read is skipped and logged, and
// the result says so (Incomplete), so a reader never mistakes a gap for an
// empty period.

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

// ArchiveReadReport tells a reader whether some committed archive in its
// range could not be read.
type ArchiveReadReport struct {
	Incomplete bool
	Unreadable []string
}

func (set *logSourceSet) report() ArchiveReadReport {
	return ArchiveReadReport{Incomplete: set.incomplete(), Unreadable: append([]string(nil), set.unreadable...)}
}

// forEachLogSourceInRange calls fn for every archive whose window meets
// [from, to] (zero: unbounded), oldest first, then for the main database. fn
// reports whether its error came from reading the source; such an archive is
// skipped and reported, any other error ends the walk.
func (s *Store) forEachLogSourceInRange(from, to SQLiteTime, fn func(logSource) (fromSource bool, err error)) (ArchiveReadReport, error) {
	var f, t time.Time
	if !from.Time.IsZero() {
		f = from.Time
	}
	if !to.Time.IsZero() {
		t = to.Time.Add(time.Nanosecond) // to is inclusive, archive windows end exclusively
	}
	set, err := s.logSources(f, t)
	if err != nil {
		return ArchiveReadReport{}, err
	}
	defer set.release()
	for _, src := range set.archives() {
		if fromSource, err := fn(src); err != nil {
			if !fromSource {
				return set.report(), err
			}
			set.fail(src, err)
		}
	}
	_, err = fn(set.main())
	return set.report(), err
}

func dateRangeQuery(src logSource, sessionID int64, from, to SQLiteTime) *gorm.DB {
	q := src.db.Model(&LogRecord{}).Where("session_id = ?", sessionID).Where(visibleLogEntrySQL)
	if !from.Time.IsZero() {
		q = q.Where("created_at >= ?", from)
	}
	if !to.Time.IsZero() {
		q = q.Where("created_at <= ?", to)
	}
	if cond, args := src.mainFilter(""); cond != "" {
		q = q.Where(cond, args...)
	}
	return q
}

// LogRangeByDate returns one page of the visible lines between from and to
// (inclusive, zero: unbounded) in time order, and how many there are in all,
// archives included.
func (s *Store) LogRangeByDate(sessionID int64, from, to SQLiteTime, limit, offset int) ([]LogEntry, int64, error) {
	entries, total, _, err := s.LogRangeByDateReport(sessionID, from, to, limit, offset)
	return entries, total, err
}

// LogRangeByDateReport is LogRangeByDate that also reports whether an
// archive in the range could not be read (its lines are then missing from
// the page and the total).
func (s *Store) LogRangeByDateReport(sessionID int64, from, to SQLiteTime, limit, offset int) ([]LogEntry, int64, ArchiveReadReport, error) {
	var total int64
	entries := []LogEntry{}
	skip := int64(offset)
	report, err := s.forEachLogSourceInRange(from, to, func(src logSource) (bool, error) {
		var count int64
		if err := dateRangeQuery(src, sessionID, from, to).Count(&count).Error; err != nil {
			return true, err
		}
		total += count
		if len(entries) >= limit || count == 0 {
			return false, nil
		}
		if skip >= count {
			skip -= count
			return false, nil
		}
		var records []LogRecord
		if err := dateRangeQuery(src, sessionID, from, to).Order("created_at ASC, id ASC").
			Limit(limit - len(entries)).Offset(int(skip)).Find(&records).Error; err != nil {
			return true, err
		}
		skip = 0
		page := recordsToEntries(records)
		if err := loadOverlaysIn(src.db, page); err != nil {
			return true, err
		}
		entries = append(entries, page...)
		return false, nil
	})
	if err != nil {
		return nil, 0, report, err
	}
	return entries, total, report, nil
}

// StreamPlainLog calls fn for every visible line between from and to
// (inclusive, zero: unbounded) in time order, archives included, without
// holding the range in memory (the plain-text download). The report says
// whether an archive in the range could not be read.
func (s *Store) StreamPlainLog(sessionID int64, from, to SQLiteTime, fn func(LogRecord) error) (ArchiveReadReport, error) {
	return s.forEachLogSourceInRange(from, to, func(src logSource) (bool, error) {
		rows, err := dateRangeQuery(src, sessionID, from, to).Order("created_at ASC, id ASC").Rows()
		if err != nil {
			return true, err
		}
		defer rows.Close()
		for rows.Next() {
			var record LogRecord
			if err := src.db.ScanRows(rows, &record); err != nil {
				return true, err
			}
			if err := fn(record); err != nil {
				return false, err
			}
		}
		return true, rows.Err()
	})
}

func recordsToEntries(records []LogRecord) []LogEntry {
	entries := make([]LogEntry, 0, len(records))
	for _, r := range records {
		entries = append(entries, LogEntry{ID: r.ID, Buffer: r.WindowName, RawText: r.RawText, PlainText: r.PlainText, CreatedAt: r.CreatedAt})
	}
	return entries
}

// visibleIDRangeIn returns up to limit visible lines of src with ids in
// (after, before) (0: unbounded), the newest ones when newest is set, in
// chronological order.
func visibleIDRangeIn(src logSource, sessionID int64, buffer string, after, before int64, newest bool, limit int) ([]LogEntry, error) {
	q := src.db.Where("session_id = ?", sessionID).Where(visibleLogEntrySQL)
	if buffer != "" {
		q = q.Where("window_name = ?", buffer)
	}
	if cond, args := src.mainFilter(""); cond != "" {
		q = q.Where(cond, args...)
	}
	// The floor joins after as one lower bound: with two, SQLite ranged on
	// the floor and filtered after, walking every line between them.
	if lower := src.lowerIDBound(after); lower > 0 {
		q = q.Where("id > ?", lower)
	}
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	order := "id ASC"
	if newest {
		order = "id DESC"
	}
	var records []LogRecord
	if err := q.Order(order).Limit(limit).Find(&records).Error; err != nil {
		return nil, err
	}
	if newest {
		for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
			records[i], records[j] = records[j], records[i]
		}
	}
	entries := recordsToEntries(records)
	if err := loadOverlaysIn(src.db, entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// LogContext returns up to before visible lines before entryID, the entry and
// up to after lines following it, crossing from an archive into its
// neighbours (or the main database) when the entry sits near the edge. It
// returns gorm.ErrRecordNotFound when no source holds the visible entry.
func (s *Store) LogContext(sessionID, entryID int64, before, after int) ([]LogEntry, error) {
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	defer set.release()
	main := set.main()
	sources := append(append([]logSource(nil), set.archives()...), main)
	at := -1
	anchor, err := visibleIDRangeIn(main, sessionID, "", entryID-1, entryID+1, false, 1)
	if err != nil {
		return nil, err
	}
	if len(anchor) == 1 {
		at = len(sources) - 1
	} else {
		for i, src := range sources[:len(sources)-1] {
			if entryID < src.meta.MinID || entryID > src.meta.MaxID {
				continue
			}
			anchor, err = visibleIDRangeIn(src, sessionID, "", entryID-1, entryID+1, false, 1)
			if err != nil {
				set.fail(src, err)
				return nil, gorm.ErrRecordNotFound
			}
			if len(anchor) == 1 {
				at = i
			}
			break
		}
	}
	if at < 0 {
		return nil, gorm.ErrRecordNotFound
	}

	var older []LogEntry
	for i := at; i >= 0 && len(older) < before; i-- {
		page, err := visibleIDRangeIn(sources[i], sessionID, "", 0, entryID, true, before-len(older))
		if err != nil {
			if sources[i].archive == nil {
				return nil, err
			}
			set.fail(sources[i], err)
			break
		}
		older = append(page, older...)
	}
	var newer []LogEntry
	for i := at; i < len(sources) && len(newer) < after; i++ {
		page, err := visibleIDRangeIn(sources[i], sessionID, "", entryID, 0, false, after-len(newer))
		if err != nil {
			if sources[i].archive == nil {
				return nil, err
			}
			set.fail(sources[i], err)
			break
		}
		newer = append(newer, page...)
	}
	out := append(older, anchor[0])
	return append(out, newer...), nil
}

// LogRangeBeforeAcrossArchives returns up to limit visible lines of one
// buffer ("" for all) older than beforeID (0: newest), continuing into the
// archives when the main database runs out (the MCP output range), in
// chronological order, and whether an archive it needed was unreadable.
func (s *Store) LogRangeBeforeAcrossArchives(sessionID int64, buffer string, beforeID int64, limit int) ([]LogEntry, ArchiveReadReport, error) {
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return nil, ArchiveReadReport{}, err
	}
	defer set.release()
	out, err := visibleIDRangeIn(set.main(), sessionID, buffer, 0, beforeID, true, limit)
	if err != nil {
		return nil, ArchiveReadReport{}, err
	}
	if len(out) >= limit {
		return out, ArchiveReadReport{}, nil
	}
	archives := set.archives()
	for i := len(archives) - 1; i >= 0 && len(out) < limit; i-- {
		src := archives[i]
		if beforeID > 0 && src.meta.MinID >= beforeID {
			continue
		}
		page, err := visibleIDRangeIn(src, sessionID, buffer, 0, beforeID, true, limit-len(out))
		if err != nil {
			set.fail(src, err)
			continue
		}
		out = append(page, out...)
	}
	return out, set.report(), nil
}

// ErrLogIDsReused refuses an id-range read while some log ids are shared by
// an archived line and a newer main-database line.
var ErrLogIDsReused = errors.New("log ids are being renumbered after a log archive rotation; use a date range or try again later")

// MudLine is one line of server output, for replaying a stretch of a session
// through a script (mud_lua_test).
type MudLine struct {
	ID   int64
	Text string // plain text
	At   time.Time
}

// mudReplaySQL selects genuine server output in its canonical buffer (no
// local echoes, sent-command rows or second-buffer copies) that a script saw
// live: a line hidden by a #gag rule never reached Lua, a line a script hid
// with gag() did.
const mudReplaySQL = "source_type = 'mud' AND (source_id IS NULL OR source_id NOT LIKE 'copy:%') AND raw_text <> '' AND " +
	"NOT EXISTS (SELECT 1 FROM log_overlays gag WHERE gag.log_entry_id = log_entries.id AND gag.overlay_type = 'gag' AND gag.source_type <> 'lua_script')"

// mudLinesQuery selects src's server output lines between from and to and
// with ids in [fromID, toID] (zero: unbounded), in time order.
func mudLinesQuery(src logSource, sessionID int64, from, to SQLiteTime, fromID, toID int64) *gorm.DB {
	q := src.db.Model(&LogRecord{}).Select("id, plain_text, created_at").
		Where("session_id = ?", sessionID).Where(mudReplaySQL)
	if !from.Time.IsZero() {
		q = q.Where("created_at >= ?", from)
	}
	if !to.Time.IsZero() {
		q = q.Where("created_at <= ?", to)
	}
	if fromID > 0 {
		// The floor folded in: one lower bound on id (see mainFilter).
		q = q.Where("id > ?", src.lowerIDBound(fromID-1))
	}
	if toID > 0 {
		q = q.Where("id <= ?", toID)
	}
	if cond, args := src.mainFilter(""); cond != "" {
		q = q.Where(cond, args...)
	}
	return q.Order("created_at ASC, id ASC")
}

// StreamMudLines calls fn for the server output lines between from and to
// (inclusive, zero: unbounded) and with ids in [fromID, toID] (0: unbounded),
// in time order, archives included, at most limit lines (0: no limit).
// truncated reports that the limit cut the range.
func (s *Store) StreamMudLines(sessionID int64, from, to SQLiteTime, fromID, toID int64, limit int, fn func(MudLine) error) (report ArchiveReadReport, truncated bool, err error) {
	if (fromID > 0 || toID > 0) && s.logIDsReused.Load() {
		// Until healReusedLogIDs has renumbered them, some main-database
		// lines share ids with archived ones: an id range could mix two
		// different stretches of the log.
		return report, false, ErrLogIDsReused
	}
	n := 0
	report, err = s.forEachLogSourceInRange(from, to, func(src logSource) (bool, error) {
		if limit > 0 && n >= limit {
			return false, nil
		}
		q := mudLinesQuery(src, sessionID, from, to, fromID, toID)
		if limit > 0 {
			q = q.Limit(limit - n + 1)
		}
		rows, err := q.Rows()
		if err != nil {
			return true, err
		}
		defer rows.Close()
		for rows.Next() {
			var record LogRecord
			if err := src.db.ScanRows(rows, &record); err != nil {
				return true, err
			}
			if limit > 0 && n >= limit {
				truncated = true
				return false, nil
			}
			n++
			if err := fn(MudLine{ID: record.ID, Text: record.PlainText, At: record.CreatedAt.Time}); err != nil {
				return false, err
			}
		}
		return true, rows.Err()
	})
	return report, truncated, err
}
