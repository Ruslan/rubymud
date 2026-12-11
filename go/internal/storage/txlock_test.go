package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// holdWriteLock makes another connection (as another part of the app would)
// take the write lock and change a row, and returns the commit.
func holdWriteLock(t *testing.T, path string, sessionID int64) (commit func()) {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	ctx := context.Background()
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatalf("Conn: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sessions SET status = 'connected' WHERE id = ?", sessionID); err != nil {
		t.Fatalf("holder update: %v", err)
	}
	done := false
	commit = func() {
		if done {
			return
		}
		done = true
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			t.Errorf("holder COMMIT: %v", err)
		}
		_ = conn.Close()
		_ = raw.Close()
	}
	t.Cleanup(commit)
	return commit
}

func openFileStore(t *testing.T) (*Store, string, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mudhost.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rec, err := st.EnsureDefaultSession("127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("EnsureDefaultSession: %v", err)
	}
	return st, path, rec.ID
}

// A MUD's first line arrives while connect marks the session connected. The
// log write used a deferred transaction, whose upgrade to a writer failed with
// SQLITE_BUSY as soon as the other write committed (busy_timeout does not
// apply to that upgrade), and the line was lost. It must wait and succeed.
func TestAppendLogEntryWaitsForAConcurrentWriter(t *testing.T) {
	for round := 0; round < 3; round++ {
		st, path, sessionID := openFileStore(t)
		commit := holdWriteLock(t, path, sessionID)
		done := make(chan error, 1)
		go func() {
			_, err := st.AppendLogEntry(sessionID, "main", "Welcome to test location", "Welcome to test location")
			done <- err
		}()
		time.Sleep(150 * time.Millisecond)
		commit()
		if err := <-done; err != nil {
			t.Fatalf("round %d: append during a concurrent write: %v", round, err)
		}
		entries, err := st.LogEntriesForBuffer(sessionID, "main", 10)
		if err != nil || len(entries) != 1 || entries[0].PlainText != "Welcome to test location" {
			t.Fatalf("round %d: stored entries = %+v, err = %v", round, entries, err)
		}
	}
}

// Writers take the write lock up front now; read-only snapshots must not, or
// a preview would stall behind (and stall) the game's log writes.
func TestReadOnlyPreviewsDoNotTakeTheWriteLock(t *testing.T) {
	st, path, sessionID := openFileStore(t)
	setID, err := st.CreateMapSet(MapSetInput{Name: "test location"})
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	holdWriteLock(t, path, sessionID)
	for name, preview := range map[string]func() error{
		"PreviewZoneMove": func() error {
			_, err := st.PreviewZoneMove(setID, ZoneMoveInput{SourceZone: "test zone", TargetZone: "other zone", AllSource: true})
			return err
		},
		"ValidateReconciliationPreview": func() error {
			return st.ValidateReconciliationPreview(setID, EdgeCell{Zone: "test zone"}, nil)
		},
	} {
		done := make(chan error, 1)
		go func() { done <- preview() }()
		select {
		case err := <-done:
			// The empty set makes both refuse ("no rooms"); only a lock error counts.
			if err != nil && strings.Contains(err.Error(), "locked") {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s waited for the write lock another connection holds", name)
		}
	}
}

// readSnapshot's queries run on the connection that began the snapshot.
func TestReadSnapshotRunsInsideOneTransaction(t *testing.T) {
	st, _, _ := openFileStore(t)
	err := st.readSnapshot(func(tx *gorm.DB) error {
		if err := tx.Exec("BEGIN").Error; err == nil || !strings.Contains(err.Error(), "within a transaction") {
			t.Fatalf("nested BEGIN = %v, want a refusal inside the snapshot", err)
		}
		var n int64
		return tx.Model(&SessionRecord{}).Count(&n).Error
	})
	if err != nil {
		t.Fatalf("readSnapshot: %v", err)
	}
}
