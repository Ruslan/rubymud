package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// An archive that cannot be read must not make search or exports look whole.
func TestUnreadableArchiveIsReportedBySearchAndExports(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mudhost.db")
	store, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record, err := store.CreateSession("test location", "127.0.0.1", 4099)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := store.AppendLogEntry(record.ID, "main", "quartz archived", "quartz archived")
	store.AppendLogEntry(record.ID, "main", "quartz current", "quartz current")
	long := time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339Nano)
	if err := store.DB().Exec(`UPDATE log_entries SET created_at = ?, received_at = ? WHERE id = ?`, long, long, old).Error; err != nil {
		t.Fatal(err)
	}
	cfg := storage.DefaultLogArchiveConfig()
	cfg.MinBytes, cfg.DeletePause, cfg.Level = 1, 0, 3
	if res, err := store.RotateLogs(context.Background(), cfg); err != nil || !res.Archived {
		t.Fatalf("rotate: %+v %v", res, err)
	}
	archives, _ := os.ReadDir(store.LogArchiveDir())
	var archive string
	for _, e := range archives {
		if strings.HasSuffix(e.Name(), ".sqlite.zst") {
			archive = filepath.Join(store.LogArchiveDir(), e.Name())
		}
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	for i := 200; i < len(data)/2; i += 97 {
		data[i] ^= 0x5a
	}
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := New(":0", session.NewManager(store), store, t.TempDir(), BasicAuth{}, MCPConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	base := fmt.Sprintf("/api/sessions/%d/logs", record.ID)

	var page struct {
		Cursor     int64 `json:"cursor"`
		Incomplete bool  `json:"incomplete"`
	}
	w := webAuthAdminRequest(t, s, http.MethodGet, base+"/search?q=quartz", "", "", "")
	json.Unmarshal(w.Body.Bytes(), &page)
	w = webAuthAdminRequest(t, s, http.MethodGet, fmt.Sprintf("%s/search?q=quartz&before_id=%d", base, page.Cursor), "", "", "")
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || !page.Incomplete {
		t.Fatalf("search into the broken archive: %d %s", w.Code, w.Body.String())
	}

	w = webAuthAdminRequest(t, s, http.MethodGet, base+"/download?tz=UTC", "", "", "")
	body := strings.TrimSpace(w.Body.String())
	if !strings.Contains(body, "quartz current") || !strings.HasSuffix(body, "]") || !strings.Contains(body[strings.LastIndex(body, "\n")+1:], "Export incomplete") {
		t.Fatalf("plain download does not end with the incomplete note:\n%s", body)
	}

	w = webAuthAdminRequest(t, s, http.MethodGet, base+"/export-html?tz=UTC", "", "", "")
	if !strings.Contains(w.Body.String(), `class="export-incomplete"`) {
		t.Fatalf("HTML export has no incomplete note (status %d)", w.Code)
	}
}
