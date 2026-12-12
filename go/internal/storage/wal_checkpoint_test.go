package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// A WAL checkpoint copies committed pages into the database file and fsyncs
// it. Left to SQLite's auto-checkpoint it runs inside whichever commit crosses
// the threshold: one game line in about seventy paid for it, and on a busy
// disk that one line waited hundreds of milliseconds. The store checkpoints
// from its own goroutine instead, so a log append never does.
func TestStoreCheckpointsTheWALInTheBackground(t *testing.T) {
	previous := walCheckpointInterval
	walCheckpointInterval = 20 * time.Millisecond
	t.Cleanup(func() { walCheckpointInterval = previous })

	st, err := Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	type result struct{ log, checkpointed int }
	results := make(chan result, 64)
	hook := func(busy, log, checkpointed int) {
		select {
		case results <- result{log, checkpointed}:
		default:
		}
	}
	st.walCheckpointHook.Store(&hook)
	rec, err := st.EnsureDefaultSession("127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("EnsureDefaultSession: %v", err)
	}
	for i := 0; i < 50; i++ {
		line := fmt.Sprintf("The lantern in the test location flickers %d", i)
		if _, err := st.AppendLogEntry(rec.ID, "main", line, line); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case r := <-results:
			done = r.log > 0 && r.checkpointed == r.log
		case <-deadline:
			t.Fatal("the background checkpointer never backfilled the WAL")
		}
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-st.walCheckpointDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close left the checkpointer running")
	}
}

func TestMemoryStoreHasNoCheckpointer(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if st.walCheckpointDone != nil {
		t.Fatal("an in-memory database has no WAL to checkpoint")
	}
}
