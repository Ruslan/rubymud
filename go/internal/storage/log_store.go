package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
)

func (r *LogRecord) TableName() string {
	return "log_entries"
}

func (o *LogOverlay) TableName() string {
	return "log_overlays"
}

// AppendLogEntry records a LOCAL client echo line (#showme/#wecho, command
// echo, local command output). It is tagged source_type="echo" so the export
// stream can exclude it — only genuine server output (source_type="mud", via
// AppendLogEntryWithOverlays) is exported.
func (s *Store) AppendLogEntry(sessionID int64, buffer, rawText, plainText string) (int64, error) {
	return s.appendLogEntry(sessionID, buffer, rawText, plainText, "echo", "", nil)
}

// AppendLogEntryWithOverlays records genuine server network output
// (source_type="mud"), optionally with overlays.
func (s *Store) AppendLogEntryWithOverlays(sessionID int64, buffer, rawText, plainText string, overlays []LogOverlay) (int64, error) {
	return s.appendLogEntry(sessionID, buffer, rawText, plainText, "mud", "", overlays)
}

// AppendCopiedMudLogEntryWithOverlays persists a second buffer presentation of
// one already-persisted network line. source_id keeps the copy tied to its
// canonical record without changing source_type, so existing export behaviour
// for per-buffer MUD output remains unchanged.
func (s *Store) AppendCopiedMudLogEntryWithOverlays(sessionID int64, buffer, rawText, plainText string, copiedFromID int64, overlays []LogOverlay) (int64, error) {
	if copiedFromID <= 0 {
		return 0, fmt.Errorf("copied MUD log entry needs a canonical source id")
	}
	return s.appendLogEntry(sessionID, buffer, rawText, plainText, "mud", fmt.Sprintf("copy:%d", copiedFromID), overlays)
}

func (s *Store) appendLogEntry(sessionID int64, buffer, rawText, plainText, sourceType, sourceID string, overlays []LogOverlay) (int64, error) {
	if buffer == "" {
		buffer = "main"
	}
	entry := LogRecord{
		SessionID:  sessionID,
		WindowName: buffer,
		Stream:     "mud",
		RawText:    rawText,
		PlainText:  plainText,
		SourceType: sourceType,
		SourceID:   sourceID,
		CreatedAt:  nowSQLiteTime(),
		ReceivedAt: nowSQLiteTime(),
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if s.LogArchiveDir() != "" {
			// One statement inside the write transaction, so no rotation or
			// delete moves the numbers meanwhile: never an id inside an
			// archive's range or the window being archived (max(id)+1 would
			// be one after the newest lines were deleted with their session).
			if err := tx.Raw(insertLogEntryAboveArchivesSQL, logArchiveBoundaryKey, logArchivePendingThroughKey,
				entry.SessionID, entry.Stream, entry.WindowName, entry.RawText, entry.PlainText, entry.Encoding,
				entry.SourceType, entry.SourceID, entry.ReceivedAt, entry.CreatedAt).Row().Scan(&entry.ID); err != nil {
				return err
			}
		} else if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		for _, overlay := range overlays {
			overlay.ID = 0
			overlay.LogEntryID = entry.ID
			if overlay.CreatedAt.Time.IsZero() {
				overlay.CreatedAt = nowSQLiteTime()
			}
			if err := tx.Create(&overlay).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return entry.ID, err
}

// logIDFloorSQL reads, in one statement, the largest id an archive range or
// the window being archived covers and the largest id in log_entries: two
// point lookups.
const logIDFloorSQL = `SELECT max(coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ?), 0),
	coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ?), 0)) AS floor,
	(SELECT id FROM log_entries ORDER BY id DESC LIMIT 1) AS max_id`

// logIDFloor is the largest id archived or being archived and the largest
// id in use (0 when the table is empty).
func logIDFloor(db *gorm.DB) (floor, maxID int64, err error) {
	var top sql.NullInt64
	if err := db.Raw(logIDFloorSQL, logArchiveBoundaryKey, logArchivePendingThroughKey).Row().Scan(&floor, &top); err != nil {
		return 0, 0, err
	}
	return floor, top.Int64, nil
}

// insertLogEntryAboveArchivesSQL inserts a line whose id is SQLite's usual
// max(id)+1 (a NULL id) unless that would fall at or below the largest id an
// archive range or the window being archived covers; then it is that id + 1.
// Folding the check into the INSERT keeps it to one statement per line.
const insertLogEntryAboveArchivesSQL = `INSERT INTO log_entries
	(id, session_id, stream, window_name, raw_text, plain_text, encoding, source_type, source_id, received_at, created_at)
VALUES (
	(SELECT CASE WHEN coalesce((SELECT id FROM log_entries ORDER BY id DESC LIMIT 1), 0) < f THEN f + 1 END
	 FROM (SELECT max(coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ?), 0),
	                  coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key = ?), 0)) AS f)),
	?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id`

const visibleLogEntrySQL = "NOT EXISTS (SELECT 1 FROM log_overlays gag WHERE gag.log_entry_id = log_entries.id AND gag.overlay_type = 'gag')"

const recentLogBufferNamesSQL = `WITH RECURSIVE buffers(window_name) AS (
	SELECT MIN(window_name)
	FROM log_entries
	WHERE session_id = ?
	UNION ALL
	SELECT (
		SELECT le.window_name
		FROM log_entries AS le
		WHERE le.session_id = ? AND le.window_name > buffers.window_name
		ORDER BY le.window_name
		LIMIT 1
	)
	FROM buffers
	WHERE buffers.window_name IS NOT NULL
)
SELECT window_name FROM buffers WHERE window_name IS NOT NULL`

func (s *Store) LogEntriesForBuffer(sessionID int64, buffer string, limit int) ([]LogEntry, error) {
	if buffer == "" {
		buffer = "main"
	}
	var records []LogRecord
	// Insertion order (id), the order the lines were shown; it goes through
	// log_entries_session_window_id_idx (migration 036).
	err := s.db.Where("session_id = ? AND window_name = ?", sessionID, buffer).
		Where(visibleLogEntrySQL).
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}

	entries := make([]LogEntry, 0, len(records))
	for _, r := range records {
		entries = append(entries, LogEntry{
			ID:        r.ID,
			Buffer:    r.WindowName,
			RawText:   r.RawText,
			PlainText: r.PlainText,
		})
	}

	// Reverse to get chronological order (oldest first)
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}

	if err := s.loadOverlays(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (s *Store) RecentLogs(sessionID int64, limit int) ([]LogEntry, error) {
	return s.LogRangeDetailed(sessionID, 9223372036854775807, limit)
}

// RecentMudLogs returns canonical server output in chronological order. Unlike
// RecentLogs it excludes local echoes and copied-buffer rows, because neither is
// an additional input to the live mapper detector. It deliberately includes
// gagged lines: processLine invokes the mapper before VM gag handling, so replay
// must see them too. Legacy copied rows have no provenance marker and remain in
// the feed: removing them by matching text would also remove legitimate repeated
// MUD output.
func (s *Store) RecentMudLogs(sessionID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND source_type = ? AND (source_id = '' OR source_id IS NULL)", sessionID, "mud").
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return s.logEntriesFromRecords(records)
}

// RecentLogsForBuffer returns the newest visible entries for one exact window
// name. It is intentionally separate from RecentLogs so existing session-wide
// callers keep their current semantics.
func (s *Store) RecentLogsForBuffer(sessionID int64, buffer string, limit int) ([]LogEntry, error) {
	return s.LogRangeDetailedForBuffer(sessionID, buffer, 9223372036854775807, limit)
}

func (s *Store) RecentLogsPerBuffer(sessionID int64, limit int) (map[string][]LogEntry, error) {
	var distinctBuffers []string
	if err := s.db.Raw(recentLogBufferNamesSQL, sessionID, sessionID).Scan(&distinctBuffers).Error; err != nil {
		return nil, err
	}

	result := make(map[string][]LogEntry)
	for _, b := range distinctBuffers {
		entries, err := s.LogEntriesForBuffer(sessionID, b, limit)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			result[b] = entries
		}
	}
	return result, nil
}

// LatestLogID returns the highest log entry ID for the session, or 0 if none.
func (s *Store) LatestLogID(sessionID int64) (int64, error) {
	var id int64
	err := s.db.Model(&LogRecord{}).Where("session_id = ?", sessionID).Order("id DESC").Limit(1).Pluck("id", &id).Error
	return id, err
}

// LatestVisibleLogID returns the highest visible log entry ID for the session, or 0 if none.
func (s *Store) LatestVisibleLogID(sessionID int64) (int64, error) {
	var id int64
	err := s.db.Model(&LogRecord{}).Where("session_id = ?", sessionID).Where(visibleLogEntrySQL).Order("id DESC").Limit(1).Pluck("id", &id).Error
	return id, err
}

// LatestVisibleLogIDForBuffer returns the highest visible entry ID in one
// exact window name, or 0 if that window has no visible output.
func (s *Store) LatestVisibleLogIDForBuffer(sessionID int64, buffer string) (int64, error) {
	var id int64
	err := s.db.Model(&LogRecord{}).Where("session_id = ? AND window_name = ?", sessionID, buffer).Where(visibleLogEntrySQL).Order("id DESC").Limit(1).Pluck("id", &id).Error
	return id, err
}

// LogsSinceID returns log entries with id > afterID in chronological order, up to limit.
func (s *Store) LogsSinceID(sessionID, afterID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND id > ?", sessionID, afterID).
		Where(visibleLogEntrySQL).
		Order("id ASC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	entries := make([]LogEntry, 0, len(records))
	for _, r := range records {
		entries = append(entries, LogEntry{
			ID:        r.ID,
			Buffer:    r.WindowName,
			RawText:   r.RawText,
			PlainText: r.PlainText,
			CreatedAt: r.CreatedAt,
		})
	}
	if err := s.loadOverlays(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// VisibleLogsBetweenIDs returns visible entries in (afterID, throughID], ordered
// chronologically. throughID is captured by MCP before a command so output that
// arrives after the command cannot be misattributed to earlier continuity.
func (s *Store) VisibleLogsBetweenIDs(sessionID, afterID, throughID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND id > ? AND id <= ?", sessionID, afterID, throughID).
		Where(visibleLogEntrySQL).
		Order("id ASC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	return s.logEntriesFromRecords(records)
}

// VisibleLogsBetweenIDsForBuffer is the buffer-scoped form of
// VisibleLogsBetweenIDs. IDs remain global primary keys; only returned rows are
// restricted to the requested window.
func (s *Store) VisibleLogsBetweenIDsForBuffer(sessionID int64, buffer string, afterID, throughID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND window_name = ? AND id > ? AND id <= ?", sessionID, buffer, afterID, throughID).
		Where(visibleLogEntrySQL).
		Order("id ASC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	return s.logEntriesFromRecords(records)
}

// CountVisibleLogsBetweenIDs counts the same range without materializing it.
func (s *Store) CountVisibleLogsBetweenIDs(sessionID, afterID, throughID int64) (int64, error) {
	var count int64
	err := s.db.Model(&LogRecord{}).
		Where("session_id = ? AND id > ? AND id <= ?", sessionID, afterID, throughID).
		Where(visibleLogEntrySQL).
		Count(&count).Error
	return count, err
}

// CountVisibleLogsBetweenIDsForBuffer counts visible rows in one window.
func (s *Store) CountVisibleLogsBetweenIDsForBuffer(sessionID int64, buffer string, afterID, throughID int64) (int64, error) {
	var count int64
	err := s.db.Model(&LogRecord{}).
		Where("session_id = ? AND window_name = ? AND id > ? AND id <= ?", sessionID, buffer, afterID, throughID).
		Where(visibleLogEntrySQL).
		Count(&count).Error
	return count, err
}

// RecentVisibleLogsBetweenIDs returns the newest entries in the bounded range,
// but renders them in chronological order.
func (s *Store) RecentVisibleLogsBetweenIDs(sessionID, afterID, throughID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND id > ? AND id <= ?", sessionID, afterID, throughID).
		Where(visibleLogEntrySQL).
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return s.logEntriesFromRecords(records)
}

// RecentVisibleLogsBetweenIDsForBuffer returns the newest visible rows in one
// window while preserving chronological rendering order.
func (s *Store) RecentVisibleLogsBetweenIDsForBuffer(sessionID int64, buffer string, afterID, throughID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND window_name = ? AND id > ? AND id <= ?", sessionID, buffer, afterID, throughID).
		Where(visibleLogEntrySQL).
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return s.logEntriesFromRecords(records)
}

// ValidateVisibleLogCursor confirms that a cursor is usable for this MUD
// session. Zero is deliberately the "start of retained visible history"
// cursor; non-zero cursors must be a visible entry in the same session.
func (s *Store) ValidateVisibleLogCursor(sessionID, cursor int64) error {
	return s.validateVisibleLogCursor(sessionID, "", cursor)
}

// ValidateVisibleLogCursorForBuffer validates a cursor against one exact
// window. A non-zero cursor from another window is rejected rather than being
// interpreted as a position in this window's global-ID gaps.
func (s *Store) ValidateVisibleLogCursorForBuffer(sessionID int64, buffer string, cursor int64) error {
	return s.validateVisibleLogCursor(sessionID, buffer, cursor)
}

func (s *Store) validateVisibleLogCursor(sessionID int64, buffer string, cursor int64) error {
	if _, err := s.GetSession(sessionID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("MUD session %d not found", sessionID)
		}
		return err
	}
	if cursor < 0 {
		return fmt.Errorf("last_seen_log_id must be nonnegative")
	}
	if cursor == 0 {
		return nil
	}

	var record LogRecord
	err := s.db.Select("id", "session_id", "window_name").Where("id = ?", cursor).First(&record).Error
	if err == nil && record.SessionID != sessionID {
		return fmt.Errorf("last_seen_log_id belongs to a different MUD session")
	}
	if err == nil && buffer != "" && record.WindowName != buffer {
		return fmt.Errorf("last_seen_log_id belongs to a different buffer")
	}

	visibleRows := func() *gorm.DB {
		base := s.db.Model(&LogRecord{}).Where("session_id = ?", sessionID).Where(visibleLogEntrySQL)
		if buffer != "" {
			base = base.Where("window_name = ?", buffer)
		}
		return base
	}
	var first, last int64
	if err := visibleRows().Order("id ASC").Limit(1).Pluck("id", &first).Error; err != nil {
		return err
	}
	if err := visibleRows().Order("id DESC").Limit(1).Pluck("id", &last).Error; err != nil {
		return err
	}
	if last == 0 || cursor > last {
		return fmt.Errorf("last_seen_log_id is ahead of the latest visible output")
	}
	if cursor < first {
		return fmt.Errorf("last_seen_log_id is no longer retained")
	}
	entry, err := s.LogEntryByID(sessionID, cursor)
	if err != nil || (buffer != "" && entry.Buffer != buffer) {
		return fmt.Errorf("last_seen_log_id does not identify visible output for this MUD session")
	}
	return nil
}

func (s *Store) logEntriesFromRecords(records []LogRecord) ([]LogEntry, error) {
	entries := make([]LogEntry, 0, len(records))
	for _, r := range records {
		entries = append(entries, LogEntry{
			ID:        r.ID,
			Buffer:    r.WindowName,
			RawText:   r.RawText,
			PlainText: r.PlainText,
			CreatedAt: r.CreatedAt,
		})
	}
	if err := s.loadOverlays(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (s *Store) LogRangeDetailed(sessionID, beforeID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND id < ?", sessionID, beforeID).
		Where(visibleLogEntrySQL).
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}

	entries := make([]LogEntry, 0, len(records))
	for _, r := range records {
		entries = append(entries, LogEntry{
			ID:        r.ID,
			Buffer:    r.WindowName,
			RawText:   r.RawText,
			PlainText: r.PlainText,
			CreatedAt: r.CreatedAt,
		})
	}

	// Reverse to get chronological order (oldest first)
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}

	if err := s.loadOverlays(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// LogRangeDetailedForBuffer is the buffer-scoped form of LogRangeDetailed.
// beforeID is still a global ID boundary.
func (s *Store) LogRangeDetailedForBuffer(sessionID int64, buffer string, beforeID int64, limit int) ([]LogEntry, error) {
	var records []LogRecord
	err := s.db.Where("session_id = ? AND window_name = ? AND id < ?", sessionID, buffer, beforeID).
		Where(visibleLogEntrySQL).
		Order("id DESC").
		Limit(limit).
		Find(&records).Error
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return s.logEntriesFromRecords(records)
}

func (s *Store) LogEntryByID(sessionID, entryID int64) (LogEntry, error) {
	var record LogRecord
	err := s.db.Where("id = ? AND session_id = ?", entryID, sessionID).Where(visibleLogEntrySQL).First(&record).Error
	if err != nil {
		return LogEntry{}, err
	}
	entry := LogEntry{
		ID:        record.ID,
		Buffer:    record.WindowName,
		RawText:   record.RawText,
		PlainText: record.PlainText,
		CreatedAt: record.CreatedAt,
	}
	entries := []LogEntry{entry}
	if err := s.loadOverlays(entries); err != nil {
		return LogEntry{}, err
	}
	return entries[0], nil
}

func (s *Store) AppendCommandOverlay(entryID int64, command string) error {
	command = strings.TrimSpace(command)
	if command == "" || entryID == 0 {
		return nil
	}

	payload, _ := json.Marshal(commandOverlayPayload{Command: command})

	return s.db.Create(&LogOverlay{
		LogEntryID:  entryID,
		OverlayType: "command",
		PayloadJSON: string(payload),
	}).Error
}

func (s *Store) AppendCommandHintToLatestLogEntry(sessionID int64, command string) error {
	_, _, err := s.AppendCommandHintToLatestLogEntryWithAnchor(sessionID, command)
	return err
}

// CommandHintAnchor identifies the already-visible row updated by a legacy
// command hint. The buffer is carried with the id so the live browser update
// lands in the same pane as the durable overlay.
type CommandHintAnchor struct {
	EntryID int64
	Buffer  string
}

// LatestCommandHintAnchor captures the pre-command presentation boundary
// without writing an overlay. MCP uses this so a failed transport write cannot
// leave a durable false "sent" hint behind.
//
// The anchor is never a line inside an archived range or the window being
// archived: such a line is (or soon is) deleted from the main database, and
// a hint added to it after its archive was written would go with it. A
// session whose newest line is that old has no anchor (no hint), the same
// as a session with no output yet.
//
// Every command but a trigger's or a map walk's (typed, MCP, hotkey,
// button, timer, Lua send) runs this before it is written to the MUD, so it
// must stay a walk down log_entries_session_created_idx that stops at the
// newest visible line. The floor is written `+id > ?` to keep it out of index
// selection: as a plain `id > ?` it is a rowid range, for which SQLite picked
// the session_id index and sorted every line above the floor, all of a
// session's lines since the last rotation, on each command: about 600 ms
// before each command reached the MUD on a 311k-line session. ANALYZE data
// does not change that choice.
func (s *Store) LatestCommandHintAnchor(sessionID int64) (CommandHintAnchor, error) {
	q := s.db.Where("session_id = ?", sessionID).Where(visibleLogEntrySQL)
	if s.LogArchiveDir() != "" {
		floor, maxID, err := logIDFloor(s.db)
		if err != nil {
			return CommandHintAnchor{}, err
		}
		if floor > 0 && maxID <= floor {
			// No line above the floor in any session: nothing to anchor.
			return CommandHintAnchor{}, nil
		}
		if floor > 0 {
			q = q.Where("+id > ?", floor)
		}
	}
	var lastEntry LogRecord
	err := q.Order("created_at DESC, id DESC").First(&lastEntry).Error
	if err == gorm.ErrRecordNotFound {
		return CommandHintAnchor{}, nil
	}
	if err != nil {
		return CommandHintAnchor{}, err
	}
	buffer := lastEntry.WindowName
	if buffer == "" {
		buffer = "main"
	}
	return CommandHintAnchor{EntryID: lastEntry.ID, Buffer: buffer}, nil
}

// AppendCommandHintAtAnchor persists a canonical command on a boundary captured
// before its transport write. It deliberately does not search for "latest"
// again: fast MUD output may already have arrived after the command. written
// is false when nothing was stored (no command, no anchor, or the anchor is
// being archived): callers must then not show a live hint either, it would
// vanish on reload.
func (s *Store) AppendCommandHintAtAnchor(anchor CommandHintAnchor, command string) (written bool, err error) {
	command = strings.TrimSpace(command)
	if command == "" || anchor.EntryID <= 0 {
		return false, nil
	}
	payload, err := json.Marshal(commandOverlayPayload{Command: command})
	if err != nil {
		return false, err
	}
	if s.beforeHintWrite != nil {
		s.beforeHintWrite()
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if s.LogArchiveDir() != "" {
			// A rotation may have started archiving the anchor since it was
			// captured; checked under the write lock, which the rotation
			// takes to record its window before copying anything.
			floor, _, err := logIDFloor(tx)
			if err != nil {
				return err
			}
			if anchor.EntryID <= floor {
				return nil
			}
		}
		if err := tx.Create(&LogOverlay{
			LogEntryID:  anchor.EntryID,
			OverlayType: "command_hint",
			PayloadJSON: string(payload),
			SourceType:  "client",
			CreatedAt:   nowSQLiteTime(),
		}).Error; err != nil {
			return err
		}
		written = true
		return nil
	})
	return written, err
}

// AppendCommandHintToLatestLogEntryWithAnchor persists the legacy command-hint
// overlay and returns the exact visible row/buffer a live client must update.
// A zero entry id is the established no-output-yet case: there is no durable
// anchor, so callers must not invent a transient hint that disappears on reload.
func (s *Store) AppendCommandHintToLatestLogEntryWithAnchor(sessionID int64, command string) (entryID int64, buffer string, err error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return 0, "", nil
	}
	anchor, err := s.LatestCommandHintAnchor(sessionID)
	if err != nil {
		return 0, "", err
	}
	if anchor.EntryID == 0 {
		return 0, "", nil
	}
	written, err := s.AppendCommandHintAtAnchor(anchor, command)
	if err != nil || !written {
		return 0, "", err
	}
	return anchor.EntryID, anchor.Buffer, nil
}

func (s *Store) AppendButtonOverlay(logEntryID int64, label, command string) error {
	payload, err := json.Marshal(map[string]string{"label": label, "command": command})
	if err != nil {
		return err
	}
	overlay := LogOverlay{
		LogEntryID:  logEntryID,
		OverlayType: "button",
		PayloadJSON: string(payload),
		SourceType:  "trigger",
		CreatedAt:   nowSQLiteTime(),
	}
	return s.db.Create(&overlay).Error
}

// exportSortKeyExpr normalizes created_at into a fixed-width, lexicographically
// sortable key: the 19-char "YYYY-MM-DDTHH:MM:SS" prefix followed by 9-digit,
// right-padded nanoseconds. This makes ordering strictly chronological even
// though RFC3339Nano trims trailing zeros in the fractional part (which would
// otherwise make a raw TEXT compare non-monotonic). Timestamps are always stored
// as UTC RFC3339Nano ("...Z" / "....fffZ") by nowSQLiteTime / SQLiteTime.Value.
const exportSortKeyExpr = "(substr(created_at,1,19) || (CASE WHEN substr(created_at,20,1)='.' THEN substr(replace(substr(created_at,21),'Z','')||'000000000',1,9) ELSE '000000000' END))"

// ExportStreamItem is one row of the merged, time-ordered export stream: either
// a received MUD output line or a sent player command.
type ExportStreamItem struct {
	Kind      string     `json:"kind"`   // "output" | "command"
	Ansi      string     `json:"ansi"`   // output: raw_text (pre-overlay); command: canonical outgoing text
	Buffer    string     `json:"buffer"` // window_name; commands inherit their anchor entry's buffer
	CreatedAt SQLiteTime `json:"created_at"`
	RowID     int64      `json:"row_id"` // PK within the item's source table; unique per (Kind, RowID)
}

// ExportStreamOptions selects and filters the merged export stream.
type ExportStreamOptions struct {
	SessionID       int64
	Buffer          string // optional; filters window_name
	From            SQLiteTime
	To              SQLiteTime
	IncludeCommands bool
	// source is the database being read; for the main database its filter
	// skips the rows that are archived already (see logSource).
	source logSource
	// chunkFrom/chunkTo ("" for open) cut an archive export into days:
	// created_at >= chunkFrom AND created_at < chunkTo.
	chunkFrom, chunkTo string
}

// buildExportUnion builds the inner UNION query (server "mud" output + optional
// command_hint commands) with its filter args, used by the streaming
// StreamExportLog.
//
// Only genuine server output (source_type="mud") is exported; local client echo
// (source_type="echo") is excluded. The time range goes through
// log_entries_session_created_idx (session_id, created_at). Caveat: rows written before echo
// tagging landed are all "mud" and can't be retroactively distinguished, so very
// old ranges may still include some echo.
func buildExportUnion(opts ExportStreamOptions) (string, []any) {
	var args []any
	buffer := strings.TrimSpace(opts.Buffer)

	outputSQL := "SELECT 'output' AS kind, raw_text AS ansi, window_name AS buffer, created_at AS created_at, id AS row_id FROM log_entries WHERE session_id = ? AND source_type = 'mud'"
	args = append(args, opts.SessionID)
	if buffer != "" {
		outputSQL += " AND window_name = ?"
		args = append(args, buffer)
	}
	if !opts.From.Time.IsZero() {
		outputSQL += " AND created_at >= ?"
		args = append(args, opts.From)
	}
	if !opts.To.Time.IsZero() {
		outputSQL += " AND created_at <= ?"
		args = append(args, opts.To)
	}
	if cond, condArgs := opts.source.mainRangeFilter(""); cond != "" {
		outputSQL += " AND " + cond
		args = append(args, condArgs...)
	}
	if opts.chunkFrom != "" {
		outputSQL += " AND created_at >= ?"
		args = append(args, opts.chunkFrom)
	}
	if opts.chunkTo != "" {
		outputSQL += " AND created_at < ?"
		args = append(args, opts.chunkTo)
	}

	if !opts.IncludeCommands {
		return outputSQL, args
	}

	// payload_json is decoded in Go (decodeCommandItem) so we avoid depending on
	// the SQLite JSON1 extension.
	cmdSQL := "SELECT 'command' AS kind, o.payload_json AS ansi, le.window_name AS buffer, o.created_at AS created_at, o.id AS row_id FROM log_overlays o JOIN log_entries le ON le.id = o.log_entry_id WHERE o.overlay_type = 'command_hint' AND le.session_id = ?"
	args = append(args, opts.SessionID)
	if buffer != "" {
		cmdSQL += " AND le.window_name = ?"
		args = append(args, buffer)
	}
	if !opts.From.Time.IsZero() {
		cmdSQL += " AND o.created_at >= ?"
		args = append(args, opts.From)
	}
	if !opts.To.Time.IsZero() {
		cmdSQL += " AND o.created_at <= ?"
		args = append(args, opts.To)
	}
	if cond, condArgs := opts.source.mainRangeFilter("le"); cond != "" {
		cmdSQL += " AND " + cond
		args = append(args, condArgs...)
	}
	if opts.chunkFrom != "" {
		cmdSQL += " AND o.created_at >= ?"
		args = append(args, opts.chunkFrom)
	}
	if opts.chunkTo != "" {
		cmdSQL += " AND o.created_at < ?"
		args = append(args, opts.chunkTo)
	}
	return outputSQL + " UNION ALL " + cmdSQL, args
}

// decodeCommandItem replaces a command item's raw payload_json with its
// canonical command text. Output items are left untouched.
func decodeCommandItem(item *ExportStreamItem) error {
	if item.Kind != "command" {
		return nil
	}
	var payload commandOverlayPayload
	if err := json.Unmarshal([]byte(item.Ansi), &payload); err != nil {
		return err
	}
	item.Ansi = payload.Command
	return nil
}

// StreamExportLog runs the merged export query as a SINGLE ordered cursor and
// invokes fn once per row, ordered by the normalized sort key then (kind,
// row_id) — WITHOUT buffering the whole result set (used by the streaming HTML
// export so arbitrarily large ranges never sit in memory).
//
// Output items carry raw_text — the ORIGINAL server ANSI, BEFORE any
// substitution/highlight/gag overlay. Gagged lines are intentionally INCLUDED
// (the export hides nothing).
//
// Command items are canonical outgoing commands sourced from command_hint
// overlays. We deliberately do NOT use history_entries(kind='expanded'): that
// table is deduplicated by (session_id, line) via an upsert, so repeated
// commands collapse into a single row keeping only the latest timestamp, which
// is unusable for a time-ordered replay. command_hint overlays are appended
// once per send, each with its own created_at, giving a faithful stream.
//
// The stream covers the archives whose window meets the range, oldest first,
// then the main database; their id ranges and windows do not overlap, so the
// concatenation stays in time order.
func (s *Store) StreamExportLog(opts ExportStreamOptions, fn func(ExportStreamItem) error) error {
	_, err := s.StreamExportLogReport(opts, fn)
	return err
}

// StreamExportLogReport is StreamExportLog that also reports whether an
// archive in the range could not be read (the stream then lacks its lines).
func (s *Store) StreamExportLogReport(opts ExportStreamOptions, fn func(ExportStreamItem) error) (ArchiveReadReport, error) {
	return s.forEachLogSourceInRange(opts.From, opts.To, func(src logSource) (bool, error) {
		sourceOpts := opts
		sourceOpts.source = src
		if src.archive == nil {
			return streamExportFrom(src.db, sourceOpts, fn)
		}
		// An archive sorts in memory (no temporary files through its VFS), so
		// it is exported one UTC day at a time: before the window, each day of
		// it, after it (the outer two are normally empty).
		bounds := []time.Time{{}} // zero: open end
		for day := src.meta.From; !day.After(src.meta.To); day = day.AddDate(0, 0, 1) {
			bounds = append(bounds, day)
		}
		bounds = append(bounds, time.Time{})
		for i := 0; i+1 < len(bounds); i++ {
			lo, hi := bounds[i], bounds[i+1]
			if !opts.To.Time.IsZero() && !lo.IsZero() && lo.After(opts.To.Time) {
				break
			}
			if !opts.From.Time.IsZero() && !hi.IsZero() && !hi.After(opts.From.Time) {
				continue
			}
			dayOpts := sourceOpts
			if !lo.IsZero() {
				dayOpts.chunkFrom = sqliteTimeBound(lo)
			}
			if !hi.IsZero() {
				dayOpts.chunkTo = sqliteTimeBound(hi)
			}
			if fromSource, err := streamExportFrom(src.db, dayOpts, fn); err != nil {
				return fromSource, err
			}
		}
		return false, nil
	})
}

// streamExportFrom streams one source. fromSource reports whether an error
// came from reading the source (an archive is then skipped) rather than from fn.
func streamExportFrom(db *gorm.DB, opts ExportStreamOptions, fn func(ExportStreamItem) error) (fromSource bool, err error) {
	union, args := buildExportUnion(opts)
	query := "SELECT kind, ansi, buffer, created_at, row_id FROM (SELECT kind, ansi, buffer, created_at, row_id, " + exportSortKeyExpr + " AS sort_key FROM (" + union + ") AS merged) AS keyed ORDER BY sort_key ASC, kind ASC, row_id ASC"

	rows, err := db.Raw(query, args...).Rows()
	if err != nil {
		return true, err
	}
	defer rows.Close()

	for rows.Next() {
		var item ExportStreamItem
		if err := db.ScanRows(rows, &item); err != nil {
			return true, err
		}
		if err := decodeCommandItem(&item); err != nil {
			return true, err
		}
		if err := fn(item); err != nil {
			return false, err
		}
	}
	return true, rows.Err()
}

// displayOverlaysSQL loads the overlays that change how a batch of lines is
// shown. The unary + keeps overlay_type out of index selection: without ANALYZE
// statistics SQLite otherwise walks log_overlays_type_idx, i.e. every command
// hint, button and substitution ever stored, to find the few that belong to
// this batch. Probing log_entry_id once per line is bounded by the batch.
const displayOverlaysSQL = `SELECT * FROM log_overlays
WHERE log_entry_id IN ? AND +overlay_type IN ('command_hint', 'button', 'substitution', 'gag', 'bell')
ORDER BY id ASC`

func (s *Store) loadOverlays(entries []LogEntry) error {
	return loadOverlaysIn(s.db, entries)
}

// loadOverlaysIn loads the display overlays of entries from db, the main
// database or the archive that holds them.
func loadOverlaysIn(db *gorm.DB, entries []LogEntry) error {
	if len(entries) == 0 {
		return nil
	}

	ids := make([]int64, len(entries))
	idIndex := make(map[int64]int, len(entries))
	for i, entry := range entries {
		ids[i] = entry.ID
		idIndex[entry.ID] = i
	}

	var overlays []LogOverlay
	err := db.Raw(displayOverlaysSQL, ids).Scan(&overlays).Error
	if err != nil {
		return err
	}

	for _, o := range overlays {
		index, ok := idIndex[o.LogEntryID]
		if !ok {
			continue
		}
		entries[index].Overlays = append(entries[index].Overlays, o)

		switch o.OverlayType {
		case "command_hint":
			var payload commandOverlayPayload
			if err := json.Unmarshal([]byte(o.PayloadJSON), &payload); err != nil {
				return err
			}
			if payload.Command != "" {
				entries[index].Commands = append(entries[index].Commands, payload.Command)
			}
		case "button":
			var payload ButtonOverlay
			if err := json.Unmarshal([]byte(o.PayloadJSON), &payload); err != nil {
				return err
			}
			if payload.Command != "" {
				entries[index].Buttons = append(entries[index].Buttons, payload)
			}
		}
	}

	for i := range entries {
		displayRaw, displayPlain, hidden := ReplayAppliedOverlays(entries[i].RawText, entries[i].PlainText, entries[i].Overlays)
		entries[i].DisplayRaw = displayRaw
		entries[i].DisplayPlain = displayPlain
		entries[i].Hidden = hidden
	}

	return nil
}

func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*':
			b.WriteString("[*]")
		case '?':
			b.WriteString("[?]")
		case '[':
			b.WriteString("[[]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *Store) SearchLogsDetailed(sessionID int64, query string, contextLines int, beforeID int64) ([][]LogEntry, int64, error) {
	page, err := s.SearchLogsPage(sessionID, "", query, contextLines, beforeID)
	return page.Groups, page.Cursor, err
}

// SearchLogsDetailedForBuffer searches only one exact window, including the
// surrounding context and command hints anchored in that window.
func (s *Store) SearchLogsDetailedForBuffer(sessionID int64, buffer, query string, contextLines int, beforeID int64) ([][]LogEntry, int64, error) {
	page, err := s.SearchLogsPage(sessionID, buffer, query, contextLines, beforeID)
	return page.Groups, page.Cursor, err
}

// LogSearchPage is one page of search results. Incomplete means an archive
// the page needed could not be read, so older matches may be missing.
type LogSearchPage struct {
	Groups [][]LogEntry
	Cursor int64
	ArchiveReadReport
}

// SearchLogsPage returns the newest page of matches older than beforeID (0:
// no bound) in one buffer ("" for all), across the main database and the
// archives. Sources are read newest first (the main database, then the
// archives by their newest id) and their pages merged by id: a source page
// that was cut short (searchSourcePage.floor) keeps every match at or above
// its floor, so the merged page holds every match from its cursor (the
// oldest match id) up, and the next page carries on below it. Reading stops
// once no unread source can hold an id at or above the cursor, which is
// after the first source with matches when the sources hold disjoint ranges.
func (s *Store) SearchLogsPage(sessionID int64, buffer, query string, contextLines int, beforeID int64) (LogSearchPage, error) {
	pattern := searchGlobPattern(query)
	set, err := s.logSources(time.Time{}, time.Time{})
	if err != nil {
		return LogSearchPage{}, err
	}
	defer set.release()

	var pages []searchSourcePage
	var floor int64
	kept := func() []int64 {
		var ids []int64
		for _, p := range pages {
			for _, id := range p.matches {
				if id >= floor {
					ids = append(ids, id)
				}
			}
		}
		return ids
	}
	// done: nothing at or above the cursor can come from a source whose ids
	// stay at or below upper.
	done := func(upper int64) bool {
		ids := kept()
		return len(ids) > 0 && upper < slices.Min(ids)
	}
	page, err := searchLogsIn(set.main(), sessionID, buffer, pattern, contextLines, beforeID)
	if err != nil {
		return LogSearchPage{}, err
	}
	pages, floor = append(pages, page), page.floor
	// The archives open only when the main database's page leaves room for
	// them (their committed ranges say how high their ids go).
	if !done(set.archiveUpper()) {
		var sources []logSource
		for _, src := range set.archives() {
			if beforeID <= 0 || src.meta.MinID < beforeID {
				sources = append(sources, src)
			}
		}
		sort.SliceStable(sources, func(i, j int) bool { return sources[i].upperID() > sources[j].upperID() })
		for i, src := range sources {
			page, err := searchLogsIn(src, sessionID, buffer, pattern, contextLines, beforeID)
			if err != nil {
				set.fail(src, err)
				continue
			}
			pages = append(pages, page)
			floor = max(floor, page.floor)
			if i+1 < len(sources) && done(sources[i+1].upperID()) {
				break
			}
		}
	}

	out := LogSearchPage{ArchiveReadReport: set.report()}
	type ranked struct {
		group  []LogEntry
		newest int64
	}
	var groups []ranked
	for _, p := range pages {
		for i, g := range p.groups {
			if p.groupNewest[i] >= floor {
				groups = append(groups, ranked{g, p.groupNewest[i]})
			}
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].newest > groups[j].newest })
	for _, g := range groups {
		out.Groups = append(out.Groups, g.group)
	}
	if ids := kept(); len(ids) > 0 {
		out.Cursor = slices.Min(ids)
	}
	return out, nil
}

// searchSourcePage is one source's page of matches.
type searchSourcePage struct {
	groups [][]LogEntry
	// groupNewest is each group's newest match id.
	groupNewest []int64
	matches     []int64
	// floor > 0: the page was cut at the match limit, and matches below
	// floor were left for the next page.
	floor int64
}

// searchGlobPattern builds a case-insensitive Unicode GLOB pattern: GLOB is
// case-sensitive, so every cased letter becomes a [xX] class.
func searchGlobPattern(query string) string {
	escaped := escapeGlob(query)
	var globPattern strings.Builder
	globPattern.WriteByte('*')
	for _, r := range escaped {
		lower := unicode.ToLower(r)
		upper := unicode.ToUpper(r)
		if lower == upper {
			globPattern.WriteRune(lower)
		} else {
			globPattern.WriteByte('[')
			globPattern.WriteRune(lower)
			globPattern.WriteRune(upper)
			globPattern.WriteByte(']')
		}
	}
	globPattern.WriteByte('*')
	return globPattern.String()
}

// searchLogsIn is one source's page of searchLogsDetailed.
func searchLogsIn(src logSource, sessionID int64, buffer, pattern string, contextLines int, beforeID int64) (searchSourcePage, error) {
	// Match log entries by MUD output text.
	var textMatchIDs []int64
	db := src.db.Model(&LogRecord{}).Where("session_id = ? AND plain_text GLOB ?", sessionID, pattern).Where(visibleLogEntrySQL)
	if buffer != "" {
		db = db.Where("window_name = ?", buffer)
	}

	if beforeID > 0 {
		db = db.Where("id < ?", beforeID)
	}
	if cond, args := src.mainRangeFilter(""); cond != "" {
		db = db.Where(cond, args...)
	}
	// Limit results per page to 50 matches to avoid overwhelming the UI
	if err := db.Order("id DESC").Limit(searchMatchLimit).Pluck("id", &textMatchIDs).Error; err != nil {
		return searchSourcePage{}, err
	}

	// Also match log entries where a sent command (command_hint overlay) contains the query.
	var cmdMatchIDs []int64
	commandScopeSQL := "log_entry_id IN (SELECT id FROM log_entries WHERE session_id = ?"
	commandScopeArgs := []any{sessionID}
	if buffer != "" {
		commandScopeSQL += " AND window_name = ?"
		commandScopeArgs = append(commandScopeArgs, buffer)
	}
	commandScopeSQL += " AND " + visibleLogEntrySQL
	if cond, args := src.mainRangeFilter(""); cond != "" {
		commandScopeSQL += " AND " + cond
		commandScopeArgs = append(commandScopeArgs, args...)
	}
	commandScopeSQL += ")"
	cmdDB := src.db.Model(&LogOverlay{}).
		Where("overlay_type = 'command_hint' AND payload_json GLOB ?", pattern).
		Where(commandScopeSQL, commandScopeArgs...)

	if beforeID > 0 {
		cmdDB = cmdDB.Where("log_entry_id < ?", beforeID)
	}
	if err := cmdDB.Order("log_entry_id DESC").Limit(searchMatchLimit).Pluck("log_entry_id", &cmdMatchIDs).Error; err != nil {
		return searchSourcePage{}, err
	}

	// A list that reached its limit may have older matches left: keep only
	// the matches at or above its oldest, so the page is whole from its
	// cursor up (the other list's older matches come on the next page).
	var page searchSourcePage
	for _, list := range [][]int64{textMatchIDs, cmdMatchIDs} {
		if len(list) >= searchMatchLimit {
			page.floor = max(page.floor, slices.Min(list))
		}
	}
	// Merge and deduplicate match IDs.
	seenMatch := make(map[int64]bool)
	var matchingIDs []int64
	for _, id := range append(textMatchIDs, cmdMatchIDs...) {
		if !seenMatch[id] && id >= page.floor {
			seenMatch[id] = true
			matchingIDs = append(matchingIDs, id)
		}
	}
	if len(matchingIDs) == 0 {
		return page, nil
	}
	page.matches = matchingIDs

	type contextualLogRecord struct {
		LogRecord
		PreviousVisibleID *int64 `gorm:"column:previous_visible_id"`
	}
	aliasedVisibleScope := func(alias string) (string, []any) {
		scope := alias + ".session_id = ?"
		args := []any{sessionID}
		if buffer != "" {
			scope += " AND " + alias + ".window_name = ?"
			args = append(args, buffer)
		}
		scope += " AND NOT EXISTS (SELECT 1 FROM log_overlays gag WHERE gag.log_entry_id = " + alias + ".id AND gag.overlay_type = 'gag')"
		if cond, condArgs := src.mainFilter(alias); cond != "" {
			scope += " AND " + cond
			args = append(args, condArgs...)
		}
		return scope, args
	}
	// Each walk step's id bound carries the floor as well (mainFilter keeps
	// it out of index selection): the step then ranges between the floor and
	// the walk's id. le_next has two lower bounds, folded into one max():
	// with both, SQLite ranged on the floor and filtered on walk.id, walking
	// every line since the rotation up to the match (7-39 ms per step on
	// 311k lines).
	floorID := src.lowerIDBound(0)
	previousScope, previousArgs := aliasedVisibleScope("le_previous")
	nextScope, nextArgs := aliasedVisibleScope("le_next")
	priorScope, priorArgs := aliasedVisibleScope("le_prior")
	contextSQL := `
		WITH RECURSIVE matches(id) AS (
			SELECT id FROM log_entries WHERE id IN ?
		), walk(match_id, id, remaining, direction) AS (
			SELECT id, id, ?, -1 FROM matches
			UNION ALL
			SELECT id, id, ?, 1 FROM matches
			UNION ALL
			SELECT match_id,
				CASE WHEN direction < 0 THEN (
					SELECT le_previous.id FROM log_entries AS le_previous
					WHERE ` + previousScope + ` AND le_previous.id < walk.id AND le_previous.id > ?
					ORDER BY le_previous.id DESC LIMIT 1
				) ELSE (
					SELECT le_next.id FROM log_entries AS le_next
					WHERE ` + nextScope + ` AND le_next.id > max(walk.id, ?)
					ORDER BY le_next.id ASC LIMIT 1
				) END,
				remaining - 1, direction
			FROM walk
			WHERE remaining > 0 AND id IS NOT NULL
		), context_ids AS (
			SELECT DISTINCT id FROM walk WHERE id IS NOT NULL
		)
		SELECT log_entries.*,
			(SELECT le_prior.id FROM log_entries AS le_prior
			 WHERE ` + priorScope + ` AND le_prior.id < log_entries.id AND le_prior.id > ?
			 ORDER BY le_prior.id DESC LIMIT 1) AS previous_visible_id
		FROM log_entries
		JOIN context_ids ON context_ids.id = log_entries.id
		ORDER BY log_entries.id ASC`
	queryArgs := []any{matchingIDs, contextLines, contextLines}
	queryArgs = append(queryArgs, previousArgs...)
	queryArgs = append(queryArgs, floorID)
	queryArgs = append(queryArgs, nextArgs...)
	queryArgs = append(queryArgs, floorID)
	queryArgs = append(queryArgs, priorArgs...)
	queryArgs = append(queryArgs, floorID)
	var records []contextualLogRecord
	if err := src.db.Raw(contextSQL, queryArgs...).Scan(&records).Error; err != nil {
		return searchSourcePage{}, err
	}

	var allEntries []LogEntry
	for _, r := range records {
		allEntries = append(allEntries, LogEntry{
			ID:        r.ID,
			Buffer:    r.WindowName,
			RawText:   r.RawText,
			PlainText: r.PlainText,
			CreatedAt: r.CreatedAt,
		})
	}
	if err := loadOverlaysIn(src.db, allEntries); err != nil {
		return searchSourcePage{}, err
	}

	entryMap := make(map[int64]LogEntry)
	for _, e := range allEntries {
		entryMap[e.ID] = e
	}

	var groups [][]LogEntry
	if len(records) == 0 {
		return page, nil
	}

	currentGroup := []LogEntry{entryMap[records[0].ID]}
	for i := 1; i < len(records); i++ {
		if records[i].PreviousVisibleID == nil || *records[i].PreviousVisibleID != records[i-1].ID {
			groups = append(groups, currentGroup)
			currentGroup = []LogEntry{entryMap[records[i].ID]}
			continue
		}
		currentGroup = append(currentGroup, entryMap[records[i].ID])
	}
	groups = append(groups, currentGroup)

	// Newest first, each with its newest match.
	for i, j := 0, len(groups)-1; i < j; i, j = i+1, j-1 {
		groups[i], groups[j] = groups[j], groups[i]
	}
	page.groups = groups
	for _, g := range groups {
		newest := int64(0)
		for _, e := range g {
			if seenMatch[e.ID] && e.ID > newest {
				newest = e.ID
			}
		}
		page.groupNewest = append(page.groupNewest, newest)
	}
	return page, nil
}

// searchMatchLimit bounds the text and the command matches of one page.
const searchMatchLimit = 50

type substitutionOverlayPayload struct {
	ReplacementRaw   string `json:"replacement_raw"`
	ReplacementPlain string `json:"replacement_plain"`
	RuleID           int64  `json:"rule_id"`
	PatternTemplate  string `json:"pattern_template"`
	EffectivePattern string `json:"effective_pattern"`
}

func ReplayAppliedOverlays(rawText, plainText string, overlays []LogOverlay) (string, string, bool) {
	for _, overlay := range overlays {
		if overlay.OverlayType == "gag" {
			return rawText, plainText, true
		}
	}

	displayRaw := rawText
	displayPlain := plainText
	subs := make([]LogOverlay, 0, len(overlays))
	for _, overlay := range overlays {
		if overlay.OverlayType == "substitution" {
			subs = append(subs, overlay)
		}
	}
	sort.SliceStable(subs, func(i, j int) bool {
		if subs[i].Layer == subs[j].Layer {
			return subs[i].ID < subs[j].ID
		}
		return subs[i].Layer < subs[j].Layer
	})

	for _, overlay := range subs {
		if overlay.StartOffset == nil || overlay.EndOffset == nil || *overlay.StartOffset == *overlay.EndOffset {
			continue
		}
		if *overlay.StartOffset < 0 || *overlay.EndOffset > len(displayPlain) || *overlay.StartOffset > *overlay.EndOffset {
			continue
		}
		var payload substitutionOverlayPayload
		if err := json.Unmarshal([]byte(overlay.PayloadJSON), &payload); err != nil {
			continue
		}
		rawStart, rawEnd, ok := plainRangeToRawRange(displayRaw, *overlay.StartOffset, *overlay.EndOffset)
		if !ok || rawStart < 0 || rawEnd > len(displayRaw) || rawStart > rawEnd {
			continue
		}
		displayRaw = displayRaw[:rawStart] + payload.ReplacementRaw + displayRaw[rawEnd:]
		displayPlain = displayPlain[:*overlay.StartOffset] + payload.ReplacementPlain + displayPlain[*overlay.EndOffset:]
	}

	return displayRaw, displayPlain, false
}
func plainRangeToRawRange(raw string, startPlain, endPlain int) (int, int, bool) {
	plainOffset := 0
	rawStart := -1
	rawEnd := -1
	inEscape := false

	for i := 0; i < len(raw); {
		if !inEscape && raw[i] == 0x1b {
			inEscape = true
			i++
			continue
		}
		if inEscape {
			if (raw[i] >= 'a' && raw[i] <= 'z') || (raw[i] >= 'A' && raw[i] <= 'Z') {
				inEscape = false
			}
			i++
			continue
		}
		if plainOffset == startPlain && rawStart == -1 {
			rawStart = i
		}
		_, size := utf8.DecodeRuneInString(raw[i:])
		if size <= 0 {
			return 0, 0, false
		}
		i += size
		plainOffset += size
		if plainOffset == endPlain {
			rawEnd = i
			break
		}
	}

	if startPlain == endPlain || rawStart == -1 || rawEnd == -1 {
		return 0, 0, false
	}
	return rawStart, rawEnd, true
}
