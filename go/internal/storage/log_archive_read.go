package storage

// Readers that cover the main database and the log archives together (see
// log_archive.go). An archive that fails while being read is skipped with one
// log line, never reported to the caller.

import (
	"time"

	"gorm.io/gorm"
)

// forEachLogSourceInRange calls fn for every archive whose window meets
// [from, to] (zero: unbounded), oldest first, then for the main database. fn
// reports whether its error came from reading the source; such an archive is
// skipped, any other error ends the walk.
func (s *Store) forEachLogSourceInRange(from, to SQLiteTime, fn func(logSource) (fromSource bool, err error)) error {
	var f, t time.Time
	if !from.Time.IsZero() {
		f = from.Time
	}
	if !to.Time.IsZero() {
		t = to.Time.Add(time.Nanosecond) // to is inclusive, archive windows end exclusively
	}
	set, err := s.logSources(f, t)
	if err != nil {
		return err
	}
	defer set.release()
	for _, src := range set.archives() {
		if fromSource, err := fn(src); err != nil {
			if !fromSource {
				return err
			}
			s.archives.markBad(src.archive.file(), err)
		}
	}
	_, err = fn(set.main())
	return err
}

func dateRangeQuery(src logSource, sessionID int64, from, to SQLiteTime) *gorm.DB {
	q := src.db.Model(&LogRecord{}).Where("session_id = ?", sessionID).Where(visibleLogEntrySQL)
	if !from.Time.IsZero() {
		q = q.Where("created_at >= ?", from)
	}
	if !to.Time.IsZero() {
		q = q.Where("created_at <= ?", to)
	}
	if src.floor > 0 {
		q = q.Where("id > ?", src.floor)
	}
	return q
}

// LogRangeByDate returns one page of the visible lines between from and to
// (inclusive, zero: unbounded) in time order, and how many there are in all,
// archives included.
func (s *Store) LogRangeByDate(sessionID int64, from, to SQLiteTime, limit, offset int) ([]LogEntry, int64, error) {
	var total int64
	entries := []LogEntry{}
	skip := int64(offset)
	err := s.forEachLogSourceInRange(from, to, func(src logSource) (bool, error) {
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
		return nil, 0, err
	}
	return entries, total, nil
}

// StreamPlainLog calls fn for every visible line between from and to
// (inclusive, zero: unbounded) in time order, archives included, without
// holding the range in memory (the plain-text download).
func (s *Store) StreamPlainLog(sessionID int64, from, to SQLiteTime, fn func(LogRecord) error) error {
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
	if after < src.floor {
		after = src.floor
	}
	if after > 0 {
		q = q.Where("id > ?", after)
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

// holds reports whether id belongs to src's id range.
func (src logSource) holds(id int64) bool {
	if src.archive != nil {
		return id >= src.meta.MinID && id <= src.meta.MaxID
	}
	return id > src.floor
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
	sources := append(set.archives(), set.main())
	at := -1
	for i, src := range sources {
		if src.holds(entryID) {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	anchor, err := visibleIDRangeIn(sources[at], sessionID, "", entryID-1, entryID+1, false, 1)
	if err != nil {
		if sources[at].archive != nil {
			s.archives.markBad(sources[at].archive.file(), err)
			return nil, gorm.ErrRecordNotFound
		}
		return nil, err
	}
	if len(anchor) == 0 {
		return nil, gorm.ErrRecordNotFound
	}

	var older []LogEntry
	for i := at; i >= 0 && len(older) < before; i-- {
		page, err := visibleIDRangeIn(sources[i], sessionID, "", 0, entryID, true, before-len(older))
		if err != nil {
			if sources[i].archive == nil {
				return nil, err
			}
			s.archives.markBad(sources[i].archive.file(), err)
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
			s.archives.markBad(sources[i].archive.file(), err)
			break
		}
		newer = append(newer, page...)
	}
	out := append(older, anchor[0])
	return append(out, newer...), nil
}

// LogRangeBeforeAcrossArchives returns up to limit visible lines of one
// buffer ("" for all) older than beforeID, continuing into the archives when
// the main database runs out (the MCP output range). Chronological order.
func (s *Store) LogRangeBeforeAcrossArchives(sessionID int64, buffer string, beforeID int64, limit int) ([]LogEntry, error) {
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	defer set.release()
	main := set.main()
	var out []LogEntry
	if beforeID <= 0 || beforeID > main.floor+1 {
		page, err := visibleIDRangeIn(main, sessionID, buffer, 0, beforeID, true, limit)
		if err != nil {
			return nil, err
		}
		out = page
	}
	archives := set.archives()
	for i := len(archives) - 1; i >= 0 && len(out) < limit; i-- {
		src := archives[i]
		if beforeID > 0 && src.meta.MinID >= beforeID {
			continue
		}
		page, err := visibleIDRangeIn(src, sessionID, buffer, 0, beforeID, true, limit-len(out))
		if err != nil {
			s.archives.markBad(src.archive.file(), err)
			continue
		}
		out = append(page, out...)
	}
	return out, nil
}
