package logarchive

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	_ "github.com/glebarez/go-sqlite"
)

func TestNamesRoundTripWholeUTCDays(t *testing.T) {
	first := time.Date(2026, 4, 23, 0, 0, 0, 0, time.UTC)
	last := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	name := Name(first, last)
	if name != "logs-2026-04-23_2026-12-04.sqlite.zst" {
		t.Fatalf("name = %q", name)
	}
	from, to, ok := ParseName(name)
	if !ok || !from.Equal(first) || !to.Equal(last.AddDate(0, 0, 1)) {
		t.Fatalf("parse = %v %v %v", from, to, ok)
	}
	for _, bad := range []string{"logs-2026-04-23_2026-04-22.sqlite.zst", "logs-2026-13-01_2026-13-02.sqlite.zst", "logs-2026-04-23_2026-12-04.sqlite", "x/logs-2026-04-23_2026-12-04.sqlite.zst", "logs-2026-04-23_2026-12-04.sqlite.zst.tmp"} {
		if _, _, ok := ParseName(bad); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
}

func TestListOrdersArchivesAndIgnoresOtherFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"logs-2026-05-01_2026-05-31.sqlite.zst", "logs-2026-04-01_2026-04-30.sqlite.zst", "notes.txt", "logs-2026-06-01_2026-06-30.sqlite.zst.tmp"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	files, err := List(dir)
	if err != nil || len(files) != 2 || files[0].Name != "logs-2026-04-01_2026-04-30.sqlite.zst" {
		t.Fatalf("list = %+v %v", files, err)
	}
	if files, err := List(filepath.Join(dir, "missing")); err != nil || files != nil {
		t.Fatalf("missing dir = %v %v", files, err)
	}
}

// buildArchive writes a small SQLite database and compresses it into dir.
func buildArchive(t *testing.T, dir, name string, rows int) []byte {
	t.Helper()
	plain := filepath.Join(t.TempDir(), "plain.sqlite")
	db, err := sql.Open("sqlite", plain)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TABLE lines (id INTEGER PRIMARY KEY, text TEXT)`)
	tx, _ := db.Begin()
	for i := 1; i <= rows; i++ {
		tx.Exec(`INSERT INTO lines(text) VALUES (?)`, fmt.Sprintf("invented line %06d about a copper lantern on a quiet ridge", i))
	}
	tx.Commit()
	db.Exec(`CREATE INDEX lines_text ON lines(text)`)
	db.Close()
	raw, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := CompressFrames(context.Background(), out, bytes.NewReader(raw), 3, 8192); err != nil {
		t.Fatal(err)
	}
	out.Close()
	return raw
}

func TestFSServesTheDecompressedDatabase(t *testing.T) {
	dir := t.TempDir()
	name := "logs-2026-01-01_2026-01-31.sqlite.zst"
	raw := buildArchive(t, dir, name, 2000)
	f, err := NewFS(dir).Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	if info.Size() != int64(len(raw)) {
		t.Fatalf("size = %d, want %d", info.Size(), len(raw))
	}
	seeker := f.(io.Seeker)
	buf := make([]byte, 4096)
	for _, off := range []int64{0, 4096 * 7, int64(len(raw)) - 4096} {
		seeker.Seek(off, io.SeekStart)
		if n, err := io.ReadFull(f, buf); err != nil || !bytes.Equal(buf[:n], raw[off:off+4096]) {
			t.Fatalf("page at %d differs (n=%d err=%v)", off, n, err)
		}
	}
	for _, bad := range []string{"../" + name, "notes.txt", "logs-2026-02-01_2026-02-28.sqlite.zst"} {
		if _, err := NewFS(dir).Open(bad); err == nil {
			t.Fatalf("opened %q", bad)
		}
	}
	if _, err := NewFS(dir).Open("logs-2026-02-01_2026-02-28.sqlite.zst"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing archive: %v", err)
	}
}

func TestSQLiteQueriesAnArchiveThroughTheVFS(t *testing.T) {
	dir := t.TempDir()
	name := "logs-2026-01-01_2026-01-31.sqlite.zst"
	buildArchive(t, dir, name, 5000)
	v, err := RegisterVFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	db, err := sql.Open("sqlite", v.DSN(name))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	var text string
	if err := db.QueryRow(`SELECT count(*) FROM lines WHERE text GLOB '*lantern*'`).Scan(&n); err != nil || n != 5000 {
		t.Fatalf("count = %d err %v", n, err)
	}
	if err := db.QueryRow(`SELECT text FROM lines WHERE id = 4321`).Scan(&text); err != nil || text != "invented line 004321 about a copper lantern on a quiet ridge" {
		t.Fatalf("row = %q err %v", text, err)
	}
	// A sort needs a temporary b-tree, which must stay in memory.
	rows, err := db.Query(`SELECT text FROM lines ORDER BY length(text) DESC, text LIMIT 3`)
	if err != nil {
		t.Fatalf("sorted query: %v", err)
	}
	rows.Close()
	if _, err := db.Exec(`INSERT INTO lines(text) VALUES ('x')`); err == nil {
		t.Fatal("an archive accepted a write")
	}
	var check string
	db.QueryRow(`PRAGMA quick_check`).Scan(&check)
	if check != "ok" {
		t.Fatalf("quick_check = %q", check)
	}
	// The same file is an ordinary .zst for any decoder.
	compressed, _ := os.ReadFile(filepath.Join(dir, name))
	dec, _ := zstd.NewReader(bytes.NewReader(compressed))
	defer dec.Close()
	plain, err := io.ReadAll(dec)
	if err != nil || !bytes.HasPrefix(plain, []byte("SQLite format 3\x00")) {
		t.Fatalf("standard decode: %v", err)
	}
}

func TestAMissingArchiveFailsToOpenCleanly(t *testing.T) {
	dir := t.TempDir()
	v, err := RegisterVFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	db, _ := sql.Open("sqlite", v.DSN("logs-2026-01-01_2026-01-31.sqlite.zst"))
	defer db.Close()
	if err := db.Ping(); err == nil {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&n); err == nil {
			t.Fatal("a missing archive opened")
		}
	}
}

func TestTryLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".rotate.lock")
	release, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("first lock: %v %v", ok, err)
	}
	if _, ok, err := TryLock(path); err != nil || ok {
		t.Fatalf("second lock while held: ok=%v err=%v", ok, err)
	}
	release()
	release2, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("lock after release: %v %v", ok, err)
	}
	release2()
}

func TestRenameNoReplaceKeepsAnExistingTarget(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.WriteFile(a, []byte("new"), 0o644)
	os.WriteFile(b, []byte("committed"), 0o644)
	if err := RenameNoReplace(a, b); !errors.Is(err, os.ErrExist) {
		t.Fatalf("rename over an existing file: %v", err)
	}
	if got, _ := os.ReadFile(b); string(got) != "committed" {
		t.Fatalf("target overwritten: %q", got)
	}
	os.Remove(b)
	if err := RenameNoReplace(a, b); err != nil {
		t.Fatal(err)
	}
	if free, err := FreeSpace(dir); err != nil || free == 0 {
		t.Fatalf("free space %d %v", free, err)
	}
}

func TestCompressStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if err := Compress(ctx, &out, bytes.NewReader(make([]byte, 1<<20)), 3); !errors.Is(err, context.Canceled) {
		t.Fatalf("compress after cancel: %v", err)
	}
}
