package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"rubymud/go/internal/logarchive"
)

// Review repros: each test failed before its fix.

func TestDeletingTheSessionWithTheNewestLineNeverReusesArchivedIDs(t *testing.T) {
	f := newArchiveFixture(t, "")
	other, err := f.s.CreateSession("second test location", "127.0.0.1", 4001)
	if err != nil {
		t.Fatal(err)
	}
	f.line(day(2026, 3, 1, 10, 0), "willow first")
	f.line(day(2026, 3, 1, 11, 0), "willow second")
	// The newest line belongs to the other session.
	rec := LogRecord{SessionID: other.ID, Stream: "mud", WindowName: "main", RawText: "willow other", PlainText: "willow other", SourceType: "mud", CreatedAt: SQLiteTime{Time: day(2026, 3, 2, 10, 0)}, ReceivedAt: SQLiteTime{Time: day(2026, 3, 2, 10, 0)}}
	if err := f.s.db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.MinInterval = 0
	if _, err := f.s.RotateLogs(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	boundary, _ := f.s.logArchiveBoundary()
	if err := f.s.DeleteSession(other.ID); err != nil {
		t.Fatal(err)
	}
	id, err := f.s.AppendLogEntryWithOverlays(f.sid, "main", "willow fresh", "willow fresh", nil)
	if err != nil {
		t.Fatal(err)
	}
	if id <= boundary {
		t.Fatalf("new line got id %d, at or below the archived boundary %d", id, boundary)
	}
	if got := f.found("willow fresh"); len(got) != 1 {
		t.Fatalf("the new line is hidden: %v", got)
	}
	if _, err := f.s.RotateLogs(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if got := f.found("willow fresh"); len(got) != 1 {
		t.Fatalf("the next rotation lost the new line: %v", got)
	}
	if f.s.logIDsReused.Load() {
		t.Fatal("no id was reused, so readers should keep the bounded id filter")
	}
}

func TestARowNewerThanTheArchivedWindowIsNeverHiddenOrDeleted(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "aspen one")
	f.line(day(2026, 3, 1, 11, 0), "aspen two")
	f.line(day(2026, 3, 1, 12, 0), "aspen three")
	f.line(day(2026, 3, 19, 12, 0), "aspen recent")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.MinInterval = 0
	if _, err := f.s.RotateLogs(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	// A line that already got a reused id (written by an older build, then
	// this one starts).
	now := SQLiteTime{Time: day(2026, 3, 20, 6, 0)}
	reused := LogRecord{ID: 2, SessionID: f.sid, Stream: "mud", WindowName: "main", RawText: "aspen reused", PlainText: "aspen reused", SourceType: "mud", CreatedAt: now, ReceivedAt: now}
	if err := f.s.db.Create(&reused).Error; err != nil {
		t.Fatal(err)
	}
	f.reopen()
	if got := f.found("aspen reused"); len(got) != 1 {
		t.Fatalf("search hides it: %v", got)
	}
	n := 0
	for _, item := range f.exported() {
		if item == "output:aspen reused" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("export shows it %d times", n)
	}
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 21, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if got := f.found("aspen reused"); len(got) != 1 {
		t.Fatalf("after the next rotation search = %v: a line it never archived is gone", got)
	}
}

func TestAStrayUncommittedArchiveNeverHidesACommittedOne(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "birch one")
	f.line(day(2026, 3, 13, 10, 0), "birch two")
	f.line(day(2026, 3, 30, 10, 0), "birch recent")
	crash := errors.New("simulated crash")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.afterRename = func() error { return crash }
	if _, err := f.s.RotateLogs(context.Background(), cfg); !errors.Is(err, crash) {
		t.Fatalf("first run: %v", err)
	}
	// The record of the half-written archive is gone (say the database came
	// back from a backup); the file stays.
	f.s.db.Exec(`DELETE FROM app_settings WHERE key LIKE 'logs.archive.%'`)
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 22, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if got := f.found("birch"); len(got) != 3 {
		t.Fatalf("search = %v, want all three lines", got)
	}
	stray, _ := os.ReadDir(filepath.Join(f.s.LogArchiveDir(), "quarantine"))
	if len(stray) != 1 || stray[0].Name() != "logs-2026-03-01_2026-03-12.sqlite.zst" {
		t.Fatalf("quarantine holds %v", stray)
	}
}

func TestASecondRotationOnTheSameDataDirSkipsInsteadOfInterfering(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "cedar old")
	f.line(day(2026, 3, 19, 10, 0), "cedar new")
	second, err := Open(f.db)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	now := day(2026, 3, 20, 5, 0)
	cfg := testConfig(now)
	var inner LogRotationResult
	cfg.afterRename = func() error {
		done := make(chan error, 1)
		go func() {
			var err error
			inner, err = second.RotateLogs(context.Background(), testConfig(now))
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			return errors.New("the second rotation waited for the first instead of skipping")
		}
	}
	if _, err := f.s.RotateLogs(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if !inner.Locked || inner.Archived {
		t.Fatalf("second run = %+v, want a skip", inner)
	}
	if got := f.found("cedar"); len(got) != 2 {
		t.Fatalf("search = %v", got)
	}
}

func TestACommittedArchiveLeftAsTmpIsRecovered(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "elm old")
	f.line(day(2026, 3, 19, 10, 0), "elm new")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	// The rename did not reach the disk before a power loss.
	final := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
	if err := os.Rename(final, final+".tmp"); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 6, 0))); err != nil {
		t.Fatal(err)
	}
	if got := f.found("elm"); len(got) != 2 {
		t.Fatalf("search = %v: the committed archive was lost", got)
	}
}

func TestFailedRotationsBackOff(t *testing.T) {
	// A failure that is recorded (crash seams are not: a real crash records
	// nothing): too little free space.
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "fir old")
	f.line(day(2026, 3, 19, 10, 0), "fir new")
	now := day(2026, 3, 20, 5, 0)
	failing := testConfig(now)
	failing.freeSpace = func(string) (uint64, error) { return 0, nil }
	if _, err := f.s.RotateLogs(context.Background(), failing); err == nil {
		t.Fatal("expected a failure")
	}
	due := func(at time.Time) bool {
		plan, err := f.s.PlanLogRotation(testConfig(at))
		if err != nil {
			t.Fatal(err)
		}
		return plan.Due
	}
	if due(now.Add(59*time.Minute)) || !due(now.Add(61*time.Minute)) {
		t.Fatal("after one failure the next try should wait an hour")
	}
	failing.Now = func() time.Time { return now.Add(61 * time.Minute) }
	f.s.RotateLogs(context.Background(), failing)
	if due(now.Add(61*time.Minute+119*time.Minute)) || !due(now.Add(61*time.Minute+121*time.Minute)) {
		t.Fatal("after two failures the next try should wait two hours")
	}
	ok := testConfig(now.Add(5 * time.Hour))
	if res, err := f.s.RotateLogs(context.Background(), ok); err != nil || !res.Archived {
		t.Fatalf("recovery: %+v %v", res, err)
	}
	if raw, _ := f.s.GetSetting(logArchiveFailuresKey); raw != "" && raw != "0" {
		t.Fatalf("failures not reset: %q", raw)
	}
}

func TestRotationNeedsFreeSpace(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "gorse old")
	f.line(day(2026, 3, 19, 10, 0), "gorse new")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.freeSpace = func(string) (uint64, error) { return 10, nil }
	if _, err := f.s.RotateLogs(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "free space") {
		t.Fatalf("rotation with no free space: %v", err)
	}
	if f.mainCount() != 2 {
		t.Fatal("lines left the main database")
	}
	if files, _ := logarchive.List(f.s.LogArchiveDir()); len(files) != 0 {
		t.Fatalf("archives written: %v", files)
	}
}

func TestACancelledRotationStopsAndLeavesNothingHalfDone(t *testing.T) {
	f := newArchiveFixture(t, "")
	text := strings.Repeat("hazel line ", 50)
	for i := 0; i < 3000; i++ {
		f.line(day(2026, 3, 1, 0, 0).Add(time.Duration(i)*time.Minute), text)
	}
	f.line(day(2026, 3, 19, 10, 0), "hazel new")
	ctx, cancel := context.WithCancel(context.Background())
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.afterCopy = func() error { cancel(); return nil }
	if _, err := f.s.RotateLogs(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rotation: %v", err)
	}
	if files, _ := logarchive.List(f.s.LogArchiveDir()); len(files) != 0 {
		t.Fatalf("a cancelled run left %v", files)
	}
	if f.mainCount() != 3001 {
		t.Fatalf("main holds %d lines", f.mainCount())
	}
	if res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil || !res.Archived {
		t.Fatalf("next run: %+v %v", res, err)
	}
}

func TestAnArchiveThatDiffersFromTheMainRowsIsNotCommitted(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "juniper old")
	f.line(day(2026, 3, 19, 10, 0), "juniper new")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.tamperArchive = func(conn *gorm.DB) error {
		return conn.Exec(`UPDATE logarch.log_entries SET plain_text = plain_text || 'x'`).Error
	}
	if _, err := f.s.RotateLogs(context.Background(), cfg); err == nil {
		t.Fatal("a tampered archive was committed")
	}
	if f.mainCount() != 2 {
		t.Fatal("lines left the main database")
	}
	if b, _ := f.s.logArchiveBoundary(); b != 0 {
		t.Fatalf("boundary committed: %d", b)
	}
}

func TestIncrementalVacuumStepsStartSmall(t *testing.T) {
	f := newArchiveFixture(t, "")
	text := strings.Repeat("ivy copper ", 40)
	for i := 0; i < 3000; i++ {
		f.line(day(2026, 3, 1, 0, 0).Add(time.Duration(i)*time.Minute), text)
	}
	f.line(day(2026, 3, 19, 10, 0), "ivy new")
	f.s.db.Exec(`PRAGMA auto_vacuum=INCREMENTAL`)
	f.s.db.Exec(`VACUUM`)
	res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0)))
	if err != nil {
		t.Fatal(err)
	}
	var free int64
	f.s.db.Raw(`PRAGMA freelist_count`).Scan(&free)
	if free != 0 || res.VacuumSteps < 2 || res.VacuumFirstStep > 64 {
		t.Fatalf("free=%d steps=%d first=%d, want small first step and an empty freelist", free, res.VacuumSteps, res.VacuumFirstStep)
	}
}

func TestUnreadableArchivesAreReportedAndRetried(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "laurel archived")
	f.line(day(2026, 3, 19, 10, 0), "laurel current")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
	good, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	bad := append([]byte(nil), good...)
	for i := 200; i < len(bad)/2; i += 97 {
		bad[i] ^= 0x5a
	}
	os.WriteFile(path, bad, 0o644)
	os.Chtimes(path, info.ModTime(), info.ModTime())
	f.reopen()

	res, err := f.s.SearchLogsPage(f.sid, "", "laurel", 0, 0)
	if err != nil || res.Incomplete {
		t.Fatalf("first page comes from the main database: %+v %v", res, err)
	}
	res, err = f.s.SearchLogsPage(f.sid, "", "laurel", 0, res.Cursor)
	if err != nil || !res.Incomplete {
		t.Fatalf("search into a broken archive must say so: %+v %v", res, err)
	}
	report, err := f.s.StreamExportLogReport(ExportStreamOptions{SessionID: f.sid}, func(ExportStreamItem) error { return nil })
	if err != nil || !report.Incomplete {
		t.Fatalf("export must report the unreadable archive: %+v %v", report, err)
	}

	if _, report, err := f.s.LogRangeBeforeAcrossArchives(f.sid, "", 0, 10); err != nil || !report.Incomplete {
		t.Fatalf("the MCP range must report the unreadable archive: %+v %v", report, err)
	}

	// Repaired in place (same size and time): read again after the retry delay.
	os.WriteFile(path, good, 0o644)
	os.Chtimes(path, info.ModTime(), info.ModTime())
	defer func(d time.Duration) { archiveRetryAfter = d }(archiveRetryAfter)
	archiveRetryAfter = 0
	if got := f.found("laurel"); len(got) != 2 {
		t.Fatalf("after repair search = %v", got)
	}
}

// Second review round.

// The reviewer's probe: a line inside the first archive's id range, newer
// than its window, must survive later rotations (it was deleted once the next
// cutoff passed its time, because the delete used the newest window end for
// every range).
func TestALineInsideAnOlderArchiveRangeSurvivesLaterRotations(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "basalt one")
	f.line(day(2026, 3, 19, 10, 0), "basalt two")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	at := SQLiteTime{Time: day(2026, 3, 20, 6, 0)}
	stray := LogRecord{ID: 1, SessionID: f.sid, Stream: "mud", WindowName: "main", RawText: "basalt stray", PlainText: "basalt stray", SourceType: "mud", CreatedAt: at, ReceivedAt: at}
	if err := f.s.db.Create(&stray).Error; err != nil {
		t.Fatal(err)
	}
	f.line(day(2026, 4, 11, 10, 0), "basalt newest")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 4, 12, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if got := f.found("basalt"); len(got) != 4 {
		t.Fatalf("search = %v, want all four lines", got)
	}
	n := 0
	for _, item := range f.exported() {
		if strings.Contains(item, "basalt stray") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("export shows the stray line %d times", n)
	}
}

// A session deleted during a rotation must not let new lines take ids inside
// the window being archived.
func TestLinesWrittenDuringARotationNeverLandInsideItsWindow(t *testing.T) {
	f := newArchiveFixture(t, "")
	other, err := f.s.CreateSession("second test location", "127.0.0.1", 4001)
	if err != nil {
		t.Fatal(err)
	}
	f.line(day(2026, 3, 1, 10, 0), "gneiss one")
	f.line(day(2026, 3, 1, 11, 0), "gneiss two")
	rec := LogRecord{SessionID: other.ID, Stream: "mud", WindowName: "main", RawText: "gneiss other", PlainText: "gneiss other", SourceType: "mud", CreatedAt: SQLiteTime{Time: day(2026, 3, 2, 10, 0)}, ReceivedAt: SQLiteTime{Time: day(2026, 3, 2, 10, 0)}}
	f.s.db.Create(&rec)
	f.line(day(2026, 3, 2, 11, 0), "gneiss newest")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	var during int64
	cfg.afterRename = func() error {
		// The window is ids 1..3; the newest line (4) stays. Deleting the
		// other session and then the newest line leaves max(id) = 2.
		if err := f.s.DeleteSession(other.ID); err != nil {
			return err
		}
		f.s.db.Exec(`DELETE FROM log_entries WHERE plain_text = 'gneiss newest'`)
		id, err := f.s.AppendLogEntryWithOverlays(f.sid, "main", "gneiss during", "gneiss during", nil)
		during = id
		return err
	}
	// The archive no longer matches the main database (a line of its window
	// went with the session), so this run fails verification; what matters
	// is where the new line went.
	f.s.RotateLogs(context.Background(), cfg)
	if during <= 3 {
		t.Fatalf("a line written during the rotation got id %d, inside its window 1..3", during)
	}
	if got := f.found("gneiss during"); len(got) != 1 {
		t.Fatalf("search = %v", got)
	}
}

// The command hint must not go on a line that is archived (it would be lost
// with the line).
func TestACommandHintNeverAnchorsOnAnArchivedLine(t *testing.T) {
	f := newArchiveFixture(t, "")
	other, _ := f.s.CreateSession("second test location", "127.0.0.1", 4001)
	f.line(day(2026, 3, 1, 10, 0), "marble one")
	f.line(day(2026, 3, 1, 11, 0), "marble two")
	rec := LogRecord{SessionID: other.ID, Stream: "mud", WindowName: "main", RawText: "marble other", PlainText: "marble other", SourceType: "mud", CreatedAt: SQLiteTime{Time: day(2026, 3, 19, 10, 0)}, ReceivedAt: SQLiteTime{Time: day(2026, 3, 19, 10, 0)}}
	f.s.db.Create(&rec)
	// Committed, its lines not deleted yet: the session's newest line is in
	// the archive and still in the main database.
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.afterCommit = func() error { return errors.New("simulated crash") }
	f.s.RotateLogs(context.Background(), cfg)
	id, _, err := f.s.AppendCommandHintToLatestLogEntryWithAnchor(f.sid, "look")
	if err != nil {
		t.Fatal(err)
	}
	if id != 0 {
		t.Fatalf("the hint went on archived line %d", id)
	}
	// Once the session has a line above the archives, the hint goes there.
	next, _ := f.s.AppendLogEntryWithOverlays(f.sid, "main", "marble three", "marble three", nil)
	if id, _, _ := f.s.AppendCommandHintToLatestLogEntryWithAnchor(f.sid, "look"); id != next {
		t.Fatalf("hint anchor %d, want %d", id, next)
	}
}

// A damaged committed archive found as .tmp goes to quarantine; its lines must
// stay in the main database (they were deleted by the same run) and go into
// the next archive.
func TestLinesOfAQuarantinedCommittedArchiveAreKeptAndArchivedAgain(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "slate one")
	f.line(day(2026, 3, 2, 10, 0), "slate two")
	f.line(day(2026, 3, 19, 10, 0), "slate new")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.afterCommit = func() error { return errors.New("simulated crash") }
	if _, err := f.s.RotateLogs(context.Background(), cfg); err == nil {
		t.Fatal("expected the crash")
	}
	// The committed file never got its final name, and it is damaged.
	final := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
	data, _ := os.ReadFile(final)
	for i := 200; i < len(data)/2; i += 97 {
		data[i] ^= 0x5a
	}
	os.WriteFile(final+".tmp", data, 0o644)
	os.Remove(final)
	f.reopen()
	// Recovery quarantines the damaged file; its lines are archived again
	// (a redo needs no interval or size) before any of them is deleted.
	res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 6, 0)))
	if err != nil || !res.Archived || !res.Plan.Redo {
		t.Fatalf("recovery run: %+v %v", res, err)
	}
	if got := f.found("slate"); len(got) != 3 {
		t.Fatalf("search = %v: the lines of the damaged archive were lost", got)
	}
	if f.mainCount() != 1 {
		t.Fatalf("after the redo main holds %d lines", f.mainCount())
	}
	stray, _ := os.ReadDir(filepath.Join(f.s.LogArchiveDir(), "quarantine"))
	if len(stray) != 1 {
		t.Fatalf("quarantine holds %v", stray)
	}
}

// Before deleting a committed archive's lines the file is checked: an
// unreadable one keeps them (and the run backs off).
func TestLinesOfAnUnreadableArchiveAreNotDeleted(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "shale one")
	f.line(day(2026, 3, 2, 10, 0), "shale two")
	f.line(day(2026, 3, 19, 10, 0), "shale new")
	cfg := testConfig(day(2026, 3, 20, 5, 0))
	cfg.afterCommit = func() error { return errors.New("simulated crash") }
	f.s.RotateLogs(context.Background(), cfg)
	final := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
	good, _ := os.ReadFile(final)
	bad := append([]byte(nil), good...)
	for i := 200; i < len(bad)/2; i += 97 {
		bad[i] ^= 0x5a
	}
	os.WriteFile(final, bad, 0o644)
	f.reopen()
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 6, 0))); !errors.Is(err, errArchiveUnreadable) {
		t.Fatalf("resume over an unreadable archive: %v", err)
	}
	if f.mainCount() != 3 {
		t.Fatalf("main holds %d lines", f.mainCount())
	}
	// Readable again (after the backoff): the delete finishes.
	os.WriteFile(final, good, 0o644)
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 8, 0))); err != nil {
		t.Fatal(err)
	}
	if f.mainCount() != 1 {
		t.Fatalf("main holds %d lines after the file came back", f.mainCount())
	}
}

// A deleted session's id is never given to a new session: its archived lines
// would show up as the new session's.
func TestANewSessionNeverReusesADeletedSessionsID(t *testing.T) {
	f := newArchiveFixture(t, "")
	other, err := f.s.CreateSession("second test location", "127.0.0.1", 4001)
	if err != nil {
		t.Fatal(err)
	}
	rec := LogRecord{SessionID: other.ID, Stream: "mud", WindowName: "main", RawText: "quartzite old", PlainText: "quartzite old", SourceType: "mud", CreatedAt: SQLiteTime{Time: day(2026, 3, 1, 10, 0)}, ReceivedAt: SQLiteTime{Time: day(2026, 3, 1, 10, 0)}}
	f.s.db.Create(&rec)
	f.line(day(2026, 3, 19, 10, 0), "quartzite new")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteSession(other.ID); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	fresh, err := f.s.CreateSession("third test location", "127.0.0.1", 4002)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == other.ID {
		t.Fatalf("the new session got the deleted session's id %d", fresh.ID)
	}
	page, err := f.s.SearchLogsPage(fresh.ID, "", "quartzite", 0, 0)
	if err != nil || len(page.Groups) != 0 {
		t.Fatalf("the new session sees %v (%v)", page.Groups, err)
	}
}

// The date view says when an archived period could not be read.
func TestTheDateViewReportsUnreadableArchives(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "flint old")
	f.line(day(2026, 3, 19, 10, 0), "flint new")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
	data, _ := os.ReadFile(path)
	for i := 200; i < len(data)/2; i += 97 {
		data[i] ^= 0x5a
	}
	os.WriteFile(path, data, 0o644)
	f.reopen()
	_, _, report, err := f.s.LogRangeByDateReport(f.sid, SQLiteTime{}, SQLiteTime{}, 100, 0)
	if err != nil || !report.Incomplete {
		t.Fatalf("date view report %+v %v", report, err)
	}
}

// Search pages stay whole when a main-database line sits inside an archive's
// id range (before the repair renumbers it): the cursor never skips the
// archive's matches above it.
func TestSearchPagingIsWholeWithALineInsideAnArchiveRange(t *testing.T) {
	f := newArchiveFixture(t, "")
	for i := 0; i < 60; i++ {
		f.line(day(2026, 3, 1, 0, 0).Add(time.Duration(i)*time.Minute), fmt.Sprintf("granite %02d", i))
	}
	f.line(day(2026, 3, 19, 10, 0), "granite newest")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	at := SQLiteTime{Time: day(2026, 3, 20, 6, 0)}
	stray := LogRecord{ID: 30, SessionID: f.sid, Stream: "mud", WindowName: "main", RawText: "granite stray", PlainText: "granite stray", SourceType: "mud", CreatedAt: at, ReceivedAt: at}
	if err := f.s.db.Create(&stray).Error; err != nil {
		t.Fatal(err)
	}
	f.s.logIDsReused.Store(true) // as Open finds it when the repair cannot run
	got := f.found("granite")
	seen := map[string]bool{}
	for _, text := range got {
		if seen[text] {
			t.Fatalf("%q shown twice", text)
		}
		seen[text] = true
	}
	if len(seen) != 62 {
		t.Fatalf("search found %d distinct lines, want 62", len(seen))
	}
}

// The id floor lookup appendLogEntry runs in its write transaction, and a
// whole append, on a disk store with an archive committed.
func benchmarkArchivedStore(b *testing.B) *Store {
	b.Helper()
	s, err := Open(filepath.Join(b.TempDir(), "mudhost.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	rec, err := s.CreateSession("test location", "127.0.0.1", 4099)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		at := SQLiteTime{Time: day(2026, 3, 1, 0, 0).Add(time.Duration(i) * time.Minute)}
		s.db.Create(&LogRecord{SessionID: rec.ID, Stream: "mud", WindowName: "main", RawText: "bench line", PlainText: "bench line", SourceType: "mud", CreatedAt: at, ReceivedAt: at})
	}
	cfg := DefaultLogArchiveConfig()
	cfg.Now = func() time.Time { return day(2026, 3, 20, 5, 0) }
	cfg.MinBytes, cfg.DeletePause, cfg.Level = 1, 0, 3
	if res, err := s.RotateLogs(context.Background(), cfg); err != nil || !res.Archived {
		b.Fatalf("rotate: %+v %v", res, err)
	}
	return s
}

func BenchmarkLogIDFloorLookup(b *testing.B) {
	s := benchmarkArchivedStore(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := logIDFloor(s.db); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAppendLogEntryWithArchives(b *testing.B) {
	s := benchmarkArchivedStore(b)
	var sid int64
	s.db.Raw(`SELECT id FROM sessions LIMIT 1`).Scan(&sid)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.AppendLogEntry(sid, "main", "bench append", "bench append"); err != nil {
			b.Fatal(err)
		}
	}
}

// Third review round.

// A committed archive that is missing once (an unmounted or moved directory)
// keeps its lines and its entry; only if it is still missing an hour later
// do its remaining lines go into a new archive.
func TestABrieflyMissingArchiveIsNotReplaced(t *testing.T) {
	for _, comesBack := range []bool{true, false} {
		t.Run(fmt.Sprintf("comes back %v", comesBack), func(t *testing.T) {
			f := newArchiveFixture(t, "")
			f.line(day(2026, 3, 1, 10, 0), "loam one")
			f.line(day(2026, 3, 2, 10, 0), "loam two")
			f.line(day(2026, 3, 19, 10, 0), "loam new")
			cfg := testConfig(day(2026, 3, 20, 5, 0))
			cfg.afterCommit = func() error { return errors.New("simulated crash") }
			f.s.RotateLogs(context.Background(), cfg)
			final := filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")
			aside := filepath.Join(t.TempDir(), "aside.zst")
			if err := os.Rename(final, aside); err != nil {
				t.Fatal(err)
			}
			f.reopen()
			for _, at := range []time.Time{day(2026, 3, 20, 6, 0), day(2026, 3, 20, 6, 30)} {
				res, err := f.s.RotateLogs(context.Background(), testConfig(at))
				if err != nil || res.Archived || f.mainCount() != 3 {
					t.Fatalf("run at %s: %+v %v, main holds %d", at.Format(time.Kitchen), res, err, f.mainCount())
				}
			}
			if comesBack {
				os.Rename(aside, final)
				if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 7, 30))); err != nil {
					t.Fatal(err)
				}
				st, _ := f.s.logArchiveState()
				if f.mainCount() != 1 || st.committed[0].Redo || !st.committed[0].MissingSince.IsZero() {
					t.Fatalf("after the file came back: main %d, entry %+v", f.mainCount(), st.committed[0])
				}
			} else {
				res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 7, 30)))
				if err != nil || !res.Plan.Redo || !res.Archived {
					t.Fatalf("still missing an hour later: %+v %v", res, err)
				}
			}
			if got := f.found("loam"); len(got) != 3 {
				t.Fatalf("search = %v", got)
			}
		})
	}
}

// A hint whose write was declined (its line started being archived after the
// anchor was taken) returns no anchor, so no live hint shows.
func TestADeclinedCommandHintReturnsNoAnchor(t *testing.T) {
	f := newArchiveFixture(t, "")
	line := f.line(day(2026, 3, 19, 10, 0), "clay line")
	f.s.beforeHintWrite = func() {
		f.s.SetSetting(logArchivePendingThroughKey, strconv.FormatInt(line+10, 10))
	}
	id, _, err := f.s.AppendCommandHintToLatestLogEntryWithAnchor(f.sid, "look")
	if err != nil || id != 0 {
		t.Fatalf("declined hint returned anchor %d (%v)", id, err)
	}
	var hints int64
	f.s.db.Raw(`SELECT count(*) FROM log_overlays WHERE overlay_type = 'command_hint'`).Scan(&hints)
	if hints != 0 {
		t.Fatalf("%d hints stored", hints)
	}
}
