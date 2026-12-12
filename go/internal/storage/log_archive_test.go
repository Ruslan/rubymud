package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"rubymud/go/internal/logarchive"
)

// Every log line here is invented ("test location" text), never game output.

type archiveFixture struct {
	t   *testing.T
	s   *Store
	sid int64
	dir string
	db  string
}

func newArchiveFixture(t *testing.T, dir string) *archiveFixture {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	path := filepath.Join(dir, "mudhost.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	sess, err := s.CreateSession("test location", "127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return &archiveFixture{t: t, s: s, sid: sess.ID, dir: dir, db: path}
}

func (f *archiveFixture) reopen() {
	f.t.Helper()
	f.s.Close()
	s, err := Open(f.db)
	if err != nil {
		f.t.Fatalf("reopen: %v", err)
	}
	f.t.Cleanup(func() { s.Close() })
	f.s = s
}

// line inserts one MUD line at a chosen time and returns its id.
func (f *archiveFixture) line(at time.Time, text string, overlays ...LogOverlay) int64 {
	f.t.Helper()
	ts := SQLiteTime{Time: at}
	rec := LogRecord{SessionID: f.sid, Stream: "mud", WindowName: "main", RawText: text, PlainText: text, SourceType: "mud", CreatedAt: ts, ReceivedAt: ts}
	if err := f.s.db.Create(&rec).Error; err != nil {
		f.t.Fatalf("insert line: %v", err)
	}
	for _, o := range overlays {
		o.LogEntryID = rec.ID
		if o.CreatedAt.Time.IsZero() {
			o.CreatedAt = ts
		}
		if o.SourceType == "" {
			o.SourceType = "test"
		}
		if err := f.s.db.Create(&o).Error; err != nil {
			f.t.Fatalf("insert overlay: %v", err)
		}
	}
	return rec.ID
}

func (f *archiveFixture) search(query string, before int64) ([][]LogEntry, int64) {
	f.t.Helper()
	groups, cursor, err := f.s.SearchLogsDetailed(f.sid, query, 0, before)
	if err != nil {
		f.t.Fatalf("search %q: %v", query, err)
	}
	return groups, cursor
}

func (f *archiveFixture) found(query string) []string {
	f.t.Helper()
	var out []string
	var before int64
	for page := 0; page < 20; page++ {
		groups, cursor := f.search(query, before)
		if len(groups) == 0 {
			break
		}
		for _, g := range groups {
			for _, e := range g {
				out = append(out, e.PlainText)
			}
		}
		before = cursor
	}
	return out
}

func (f *archiveFixture) exported() []string {
	f.t.Helper()
	var out []string
	err := f.s.StreamExportLog(ExportStreamOptions{SessionID: f.sid, IncludeCommands: true}, func(item ExportStreamItem) error {
		out = append(out, item.Kind+":"+item.Ansi)
		return nil
	})
	if err != nil {
		f.t.Fatalf("export: %v", err)
	}
	return out
}

func (f *archiveFixture) mainCount() int64 {
	var n int64
	f.s.db.Raw(`SELECT count(*) FROM log_entries`).Scan(&n)
	return n
}

func testConfig(now time.Time) LogArchiveConfig {
	cfg := DefaultLogArchiveConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinBytes = 1
	cfg.DeletePause = 0
	cfg.Level = 3
	return cfg
}

func day(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

func TestRotationCutsAtTheLastUTCMidnightAtLeastSevenDaysAgo(t *testing.T) {
	f := newArchiveFixture(t, "")
	now := day(2026, 3, 20, 5, 0) // cutoff 2026-03-13T00:00Z
	early := f.line(day(2026, 3, 1, 12, 0), "lantern alpha")
	lastOld := f.line(time.Date(2026, 3, 12, 23, 59, 59, 900_000_000, time.UTC), "lantern before midnight")
	atCut := f.line(day(2026, 3, 13, 0, 0), "lantern at midnight")
	f.line(time.Date(2026, 3, 13, 0, 0, 0, 500_000_000, time.UTC), "lantern just after")

	plan, err := f.s.PlanLogRotation(testConfig(now))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Due || !plan.Cutoff.Equal(day(2026, 3, 13, 0, 0)) || plan.ThroughID != lastOld || plan.AfterID != 0 {
		t.Fatalf("plan = %+v, want cutoff 03-13 through id %d", plan, lastOld)
	}
	if plan.Name != "logs-2026-03-01_2026-03-12.sqlite.zst" || plan.Rows != lastOld-early+1 {
		t.Fatalf("name %q rows %d", plan.Name, plan.Rows)
	}

	res, err := f.s.RotateLogs(context.Background(), testConfig(now))
	if err != nil || !res.Archived || res.Entries != 2 {
		t.Fatalf("rotate: %+v %v", res, err)
	}
	var left []int64
	f.s.db.Raw(`SELECT id FROM log_entries ORDER BY id`).Scan(&left)
	if len(left) != 2 || left[0] != atCut {
		t.Fatalf("main keeps %v, want the two lines from midnight on", left)
	}
	if got := f.found("lantern"); len(got) != 4 {
		t.Fatalf("search over main + archive = %v, want all four lines once", got)
	}
}

func TestRotationConditions(t *testing.T) {
	now := day(2026, 3, 20, 5, 0)
	t.Run("nothing older than seven days", func(t *testing.T) {
		f := newArchiveFixture(t, "")
		f.line(day(2026, 3, 13, 0, 0), "copper fresh")
		plan, _ := f.s.PlanLogRotation(testConfig(now))
		if plan.Due {
			t.Fatalf("due with only recent lines: %+v", plan)
		}
	})
	t.Run("size threshold counts only the rotatable window", func(t *testing.T) {
		f := newArchiveFixture(t, "")
		f.line(day(2026, 3, 2, 0, 0), "copper small old line")
		big := strings.Repeat("meadow quiet ridge ", 40)
		for i := 0; i < 400; i++ { // a heavy last week
			f.line(day(2026, 3, 15, 0, 0).Add(time.Duration(i)*time.Minute), big)
		}
		cfg := testConfig(now)
		plan, _ := f.s.PlanLogRotation(cfg)
		if plan.Rows != 1 || plan.EstimatedBytes <= 0 {
			t.Fatalf("plan = %+v, want a one-line window", plan)
		}
		var ps, pc, fl int64
		f.s.db.Raw(`PRAGMA page_size`).Scan(&ps)
		f.s.db.Raw(`PRAGMA page_count`).Scan(&pc)
		f.s.db.Raw(`PRAGMA freelist_count`).Scan(&fl)
		if plan.EstimatedBytes*100 > (pc-fl)*ps {
			t.Fatalf("estimate %d is not a small share of the %d live bytes", plan.EstimatedBytes, (pc-fl)*ps)
		}
		cfg.MinBytes = plan.EstimatedBytes + 1
		if plan, _ := f.s.PlanLogRotation(cfg); plan.Due {
			t.Fatalf("due below the threshold although the database is large: %+v", plan)
		}
		cfg.MinBytes = plan.EstimatedBytes
		if plan, _ := f.s.PlanLogRotation(cfg); !plan.Due {
			t.Fatalf("not due at the threshold: %+v", plan)
		}
	})
	t.Run("more than 24 hours since the last rotation", func(t *testing.T) {
		f := newArchiveFixture(t, "")
		f.line(day(2026, 3, 1, 0, 0), "copper first")
		f.line(day(2026, 3, 13, 10, 0), "copper second")
		if _, err := f.s.RotateLogs(context.Background(), testConfig(now)); err != nil {
			t.Fatal(err)
		}
		f.line(day(2026, 3, 22, 10, 0), "copper newest")
		later := now.Add(24 * time.Hour)
		if plan, _ := f.s.PlanLogRotation(testConfig(later)); plan.Due {
			t.Fatalf("due exactly 24h after the last rotation: %+v", plan)
		}
		plan, _ := f.s.PlanLogRotation(testConfig(later.Add(time.Second)))
		if !plan.Due || plan.Name != "logs-2026-03-13_2026-03-13.sqlite.zst" {
			t.Fatalf("plan a day later = %+v, want the one-day window from the previous end", plan)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		cfg := DefaultLogArchiveConfig()
		if cfg.MinAge != 7*24*time.Hour || cfg.MinBytes != 300<<20 || cfg.MinInterval != 24*time.Hour {
			t.Fatalf("defaults = %+v", cfg)
		}
	})
}

func TestArchivedLinesStayFindableAndExportable(t *testing.T) {
	f := newArchiveFixture(t, "")
	now := day(2026, 3, 20, 5, 0)
	f.line(day(2026, 3, 1, 10, 0), "harbor bell rings")
	f.line(day(2026, 3, 1, 10, 1), "harbor hidden line", LogOverlay{OverlayType: "gag", PayloadJSON: `{}`})
	f.line(day(2026, 3, 2, 9, 0), "harbor gate opens", LogOverlay{OverlayType: "command_hint", PayloadJSON: `{"command":"open gate"}`, CreatedAt: SQLiteTime{Time: day(2026, 3, 2, 9, 1)}})
	f.line(day(2026, 3, 18, 9, 0), "harbor tide returns")

	if _, err := f.s.RotateLogs(context.Background(), testConfig(now)); err != nil {
		t.Fatal(err)
	}
	if f.mainCount() != 1 {
		t.Fatalf("main keeps %d lines, want 1", f.mainCount())
	}
	var orphans int64
	f.s.db.Raw(`SELECT count(*) FROM log_overlays WHERE log_entry_id NOT IN (SELECT id FROM log_entries)`).Scan(&orphans)
	if orphans != 0 {
		t.Fatalf("%d overlays outlived their lines", orphans)
	}
	got := f.found("harbor")
	if strings.Join(got, "|") != "harbor tide returns|harbor bell rings|harbor gate opens" {
		t.Fatalf("search = %v", got)
	}
	if got := f.found("OPEN GATE"); len(got) != 1 || got[0] != "harbor gate opens" {
		t.Fatalf("command search in the archive = %v", got)
	}
	want := "output:harbor bell rings|output:harbor hidden line|output:harbor gate opens|command:open gate|output:harbor tide returns"
	if got := strings.Join(f.exported(), "|"); got != want {
		t.Fatalf("export = %s\nwant      %s", got, want)
	}
	entries, total, err := f.s.LogRangeByDate(f.sid, SQLiteTime{Time: day(2026, 3, 1, 0, 0)}, SQLiteTime{Time: day(2026, 3, 31, 0, 0)}, 2, 1)
	if err != nil || total != 3 || len(entries) != 2 || entries[0].PlainText != "harbor gate opens" || entries[1].PlainText != "harbor tide returns" {
		t.Fatalf("date view page = %v total %d err %v", entries, total, err)
	}
	var plain []string
	f.s.StreamPlainLog(f.sid, SQLiteTime{}, SQLiteTime{}, func(r LogRecord) error { plain = append(plain, r.PlainText); return nil })
	if len(plain) != 3 {
		t.Fatalf("plain download = %v", plain)
	}
	// Context around the archive's last line runs on into the main database.
	ids := f.archivedIDs()
	ctx, err := f.s.LogContext(f.sid, ids[len(ids)-1], 5, 5)
	if err != nil || len(ctx) != 3 || ctx[2].PlainText != "harbor tide returns" {
		t.Fatalf("context = %v err %v", ctx, err)
	}
	older, _, err := f.s.LogRangeBeforeAcrossArchives(f.sid, "main", 0, 10)
	if err != nil || len(older) != 3 || older[0].PlainText != "harbor bell rings" {
		t.Fatalf("range across archives = %v err %v", older, err)
	}
	// Scrollback restore reads the main database only.
	recent, _ := f.s.RecentLogs(f.sid, 10)
	if len(recent) != 1 {
		t.Fatalf("restore saw %d lines, want only the main database's 1", len(recent))
	}
}

func (f *archiveFixture) archivedIDs() []int64 {
	f.t.Helper()
	infos, err := f.s.LogArchives()
	if err != nil || len(infos) == 0 {
		f.t.Fatalf("archives: %v %v", infos, err)
	}
	var ids []int64
	for id := infos[0].MinID; id <= infos[len(infos)-1].MaxID; id++ {
		ids = append(ids, id)
	}
	return ids
}

func TestDeletingAnArchiveMakesItsPeriodDisappear(t *testing.T) {
	f := newArchiveFixture(t, "")
	now := day(2026, 3, 20, 5, 0)
	f.line(day(2026, 3, 1, 10, 0), "orchard old")
	f.line(day(2026, 3, 19, 10, 0), "orchard new")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(now)); err != nil {
		t.Fatal(err)
	}
	if got := f.found("orchard"); len(got) != 2 {
		t.Fatalf("before delete: %v", got)
	}
	if err := os.Remove(filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst")); err != nil {
		t.Fatal(err)
	}
	if got := f.found("orchard"); len(got) != 1 || got[0] != "orchard new" {
		t.Fatalf("after delete: %v", got)
	}
	if got := f.exported(); len(got) != 1 {
		t.Fatalf("export after delete: %v", got)
	}
	if _, err := f.s.LogContext(f.sid, 1, 5, 5); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("context of a deleted period: %v", err)
	}
	// A later rotation carries on from where the deleted one ended.
	f.line(day(2026, 3, 25, 10, 0), "orchard newest")
	res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 30, 0, 0)))
	if err != nil || res.Plan.Name != "logs-2026-03-13_2026-03-22.sqlite.zst" {
		t.Fatalf("next rotation %+v %v", res.Plan, err)
	}
	if got := f.found("orchard"); len(got) != 2 {
		t.Fatalf("after next rotation: %v", got)
	}
}

func TestUnreadableArchivesAreSkipped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, path string)
	}{
		{"truncated", func(t *testing.T, path string) {
			if err := os.Truncate(path, 100); err != nil {
				t.Fatal(err)
			}
		}},
		{"not zstd", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("not an archive at all, just invented bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"frames damaged", func(t *testing.T, path string) {
			b, _ := os.ReadFile(path)
			for i := 200; i < len(b)/2; i += 97 {
				b[i] ^= 0x5a
			}
			if err := os.WriteFile(path, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"renamed to another window", func(t *testing.T, path string) {
			dir := filepath.Dir(path)
			if err := os.Rename(path, filepath.Join(dir, "logs-2026-02-01_2026-03-12.sqlite.zst")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newArchiveFixture(t, "")
			f.line(day(2026, 3, 1, 10, 0), "meadow archived")
			f.line(day(2026, 3, 19, 10, 0), "meadow current")
			if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
				t.Fatal(err)
			}
			tc.damage(t, filepath.Join(f.s.LogArchiveDir(), "logs-2026-03-01_2026-03-12.sqlite.zst"))
			f.reopen() // drop cached handles, as after a restart
			if got := f.found("meadow"); len(got) != 1 || got[0] != "meadow current" {
				t.Fatalf("search = %v", got)
			}
			if got := f.exported(); len(got) != 1 {
				t.Fatalf("export = %v", got)
			}
			if _, _, err := f.s.LogRangeByDate(f.sid, SQLiteTime{}, SQLiteTime{}, 10, 0); err != nil {
				t.Fatalf("date view: %v", err)
			}
		})
	}
}

func TestRotationSurvivesACrashAtEveryStep(t *testing.T) {
	crash := errors.New("simulated crash")
	now := day(2026, 3, 20, 5, 0)
	for _, step := range []string{"after copy", "after rename", "after commit"} {
		t.Run(step, func(t *testing.T) {
			f := newArchiveFixture(t, "")
			f.line(day(2026, 3, 1, 10, 0), "ridge one", LogOverlay{OverlayType: "button", PayloadJSON: `{"label":"x","command":"look"}`})
			f.line(day(2026, 3, 2, 10, 0), "ridge two")
			f.line(day(2026, 3, 19, 10, 0), "ridge three")
			cfg := testConfig(now)
			switch step {
			case "after copy":
				cfg.afterCopy = func() error { return crash }
			case "after rename":
				cfg.afterRename = func() error { return crash }
			case "after commit":
				cfg.afterCommit = func() error { return crash }
			}
			if _, err := f.s.RotateLogs(context.Background(), cfg); !errors.Is(err, crash) {
				t.Fatalf("rotate: %v", err)
			}
			f.reopen()
			if got := f.found("ridge"); len(got) != 3 {
				t.Fatalf("after a crash %s search = %v, want each line once", step, got)
			}
			if got := f.exported(); len(got) != 3 {
				t.Fatalf("after a crash %s export = %v", step, got)
			}
			// The next run finishes the job.
			res, err := f.s.RotateLogs(context.Background(), testConfig(now))
			if err != nil {
				t.Fatalf("recovery run: %v", err)
			}
			if f.mainCount() != 1 {
				t.Fatalf("after recovery main holds %d lines (res %+v)", f.mainCount(), res)
			}
			if got := f.found("ridge"); len(got) != 3 {
				t.Fatalf("after recovery search = %v", got)
			}
			files, _ := logarchive.List(f.s.LogArchiveDir())
			entries, _ := os.ReadDir(f.s.LogArchiveDir())
			// The archive, the lock file and, when the crash left a whole
			// uncommitted archive, quarantine/ holding it.
			want := 2
			if step == "after rename" {
				want = 3
				stray, _ := os.ReadDir(filepath.Join(f.s.LogArchiveDir(), "quarantine"))
				if len(stray) != 1 {
					t.Fatalf("quarantine holds %v", stray)
				}
			}
			if len(files) != 1 || len(entries) != want {
				t.Fatalf("archive directory holds %v", entries)
			}
			var overlays int64
			f.s.db.Raw(`SELECT count(*) FROM log_overlays`).Scan(&overlays)
			if overlays != 0 {
				t.Fatalf("%d overlays left in main after their lines moved", overlays)
			}
		})
	}
}

func TestTheNewestLineIsKeptSoIDsAreNeverReused(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.line(day(2026, 3, 1, 10, 0), "quiet one")
	last := f.line(day(2026, 3, 2, 10, 0), "quiet two")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if f.mainCount() != 1 {
		t.Fatalf("main holds %d lines, want the newest kept", f.mainCount())
	}
	next, err := f.s.AppendLogEntryWithOverlays(f.sid, "main", "quiet three", "quiet three", nil)
	if err != nil || next != last+1 {
		t.Fatalf("new line id %d (err %v), want %d", next, err, last+1)
	}
	if got := f.found("quiet"); len(got) != 3 {
		t.Fatalf("search = %v, want three distinct lines", got)
	}
}

func TestSearchPagesAcrossSeveralArchives(t *testing.T) {
	f := newArchiveFixture(t, "")
	for d := 1; d <= 20; d++ {
		for i := 0; i < 30; i++ {
			f.line(day(2026, 3, d, 10, i), fmt.Sprintf("copper %02d-%02d", d, i))
		}
	}
	for _, now := range []time.Time{day(2026, 3, 12, 1, 0), day(2026, 3, 19, 1, 0), day(2026, 3, 27, 1, 0)} {
		res, err := f.s.RotateLogs(context.Background(), testConfig(now))
		if err != nil || !res.Archived {
			t.Fatalf("rotate at %v: %+v %v", now, res.Plan, err)
		}
	}
	infos, _ := f.s.LogArchives()
	if len(infos) != 3 || infos[0].Name != "logs-2026-03-01_2026-03-04.sqlite.zst" || infos[2].Name != "logs-2026-03-12_2026-03-19.sqlite.zst" {
		t.Fatalf("archives = %+v", infos)
	}
	for i := 1; i < len(infos); i++ {
		if infos[i].MinID != infos[i-1].MaxID+1 {
			t.Fatalf("id ranges are not contiguous: %+v", infos)
		}
	}
	got := f.found("copper")
	// Groups come newest first; consecutive matches form one chronological group.
	if len(got) != 600 || !strings.HasPrefix(got[0], "copper 20-") || !strings.HasPrefix(got[599], "copper 01-") {
		t.Fatalf("paged search found %d lines, first %q last %q", len(got), got[0], got[len(got)-1])
	}
	seen := map[string]bool{}
	for _, g := range got {
		if seen[g] {
			t.Fatalf("%q found twice", g)
		}
		seen[g] = true
	}
	exp := f.exported()
	if len(exp) != 600 || exp[0] != "output:copper 01-00" || exp[599] != "output:copper 20-29" {
		t.Fatalf("export order: %d items, %v .. %v", len(exp), exp[0], exp[len(exp)-1])
	}
	// A time range opens only the archives that meet it.
	var mid []string
	f.s.StreamExportLog(ExportStreamOptions{SessionID: f.sid, From: SQLiteTime{Time: day(2026, 3, 6, 0, 0)}, To: SQLiteTime{Time: day(2026, 3, 6, 23, 59)}}, func(it ExportStreamItem) error {
		mid = append(mid, it.Ansi)
		return nil
	})
	if len(mid) != 30 || mid[0] != "copper 06-00" {
		t.Fatalf("one-day export = %d items", len(mid))
	}
}

func TestFirstRotationEnablesIncrementalVacuumOnTheNextStart(t *testing.T) {
	f := newArchiveFixture(t, "")
	text := strings.Repeat("lantern copper meadow ", 30)
	for i := 0; i < 3000; i++ {
		f.line(day(2026, 3, 1, 0, 0).Add(time.Duration(i)*time.Minute), text)
	}
	f.line(day(2026, 3, 19, 0, 0), "lantern recent")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(f.db)
	f.reopen()
	var mode int
	f.s.db.Raw(`PRAGMA auto_vacuum`).Scan(&mode)
	f.s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	after, _ := os.Stat(f.db)
	if mode != 2 || after.Size() >= before.Size()/2 {
		t.Fatalf("auto_vacuum=%d, file %d -> %d bytes", mode, before.Size(), after.Size())
	}
	// Later rotations free their pages with incremental_vacuum.
	for i := 0; i < 2000; i++ {
		f.line(day(2026, 3, 22, 0, 0).Add(time.Duration(i)*time.Second), text)
	}
	f.line(day(2026, 4, 5, 0, 0), "lantern later")
	res, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 4, 6, 0, 0)))
	if err != nil || !res.Archived {
		t.Fatalf("second rotation: %+v %v", res, err)
	}
	var free int64
	f.s.db.Raw(`PRAGMA freelist_count`).Scan(&free)
	if free != 0 {
		t.Fatalf("freelist after incremental vacuum = %d", free)
	}
}

func TestArchivesLiveInAnAwkwardlyNamedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Data #1 %20 ?x", "логи")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f := newArchiveFixture(t, dir)
	f.line(day(2026, 3, 1, 10, 0), "pathway old")
	f.line(day(2026, 3, 19, 10, 0), "pathway new")
	if _, err := f.s.RotateLogs(context.Background(), testConfig(day(2026, 3, 20, 5, 0))); err != nil {
		t.Fatal(err)
	}
	if got := f.found("pathway"); len(got) != 2 {
		t.Fatalf("search = %v", got)
	}
}

func TestOneIncrementalVacuumStepFreesItsWholeBudget(t *testing.T) {
	f := newArchiveFixture(t, "")
	f.s.db.Exec(`PRAGMA auto_vacuum=INCREMENTAL`)
	f.s.db.Exec(`VACUUM`)
	text := strings.Repeat("ridge lantern ", 40)
	for i := 0; i < 2000; i++ {
		f.line(day(2026, 3, 1, 0, 0).Add(time.Duration(i)*time.Second), text)
	}
	f.s.db.Exec(`DELETE FROM log_entries`)
	var free int64
	f.s.db.Raw(`PRAGMA freelist_count`).Scan(&free)
	if free < 50 || free > 1024 {
		t.Fatalf("freelist = %d pages, want a few hundred", free)
	}
	if err := f.s.incrementalVacuumStep(context.Background(), 1024); err != nil {
		t.Fatal(err)
	}
	f.s.db.Raw(`PRAGMA freelist_count`).Scan(&free)
	if free != 0 {
		t.Fatalf("one step left %d free pages", free)
	}
}
