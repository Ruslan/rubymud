package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	var left int64
	f.s.db.Raw(`SELECT count(*) FROM log_entries WHERE id = 2`).Scan(&left)
	if left != 1 {
		t.Fatal("a rotation deleted a line it never archived")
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
