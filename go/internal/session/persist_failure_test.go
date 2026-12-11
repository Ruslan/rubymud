package session

import (
	"strings"
	"testing"
)

// A failed log write (a locked or full database) must not hide game output:
// the line still reaches the attached clients, it just has no stored id.
func TestLineIsShownWhenItCannotBeStored(t *testing.T) {
	store, sess, _, messages := newSubTestSession(t)
	if err := store.DB().Exec(`CREATE TRIGGER test_log_hiccup BEFORE INSERT ON log_entries
		BEGIN SELECT RAISE(ABORT, 'test hiccup'); END`).Error; err != nil {
		t.Fatalf("create failing trigger: %v", err)
	}

	sess.processLine("Welcome to test location")

	var shown []string
	for _, msg := range *messages {
		for _, entry := range msg.Entries {
			shown = append(shown, entry.Text)
		}
	}
	if len(shown) != 1 || !strings.Contains(shown[0], "Welcome to test location") {
		t.Fatalf("broadcast entries = %q, want the unstored line", shown)
	}
	if logs, err := store.RecentLogs(1, 10); err != nil || len(logs) != 0 {
		t.Fatalf("stored logs = %+v, err = %v; the failing insert must not store", logs, err)
	}
}
