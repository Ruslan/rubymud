package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
)

// A conflict-dialog placement onto an occupied screen cell is the player's own
// choice being refused, so it must come back as an authored, localized message
// with its own reason code, not as the raw storage diagnostic inside the generic
// "reconciliation failed" wrapper.
func TestReconciliationDisplayCollisionIsLocalized(t *testing.T) {
	collision := &storage.DisplayCollisionError{
		Display:      storage.EdgeCell{Zone: "Test Hamlet", X: 0, Y: 1, L: 0},
		Room:         storage.EdgeCell{Zone: "Test Hamlet", X: 0, Y: 0, L: 0},
		Occupant:     storage.EdgeCell{Zone: "Test Hamlet", X: 0, Y: 1, L: 0},
		OccupantHint: "Quiet Mill",
	}
	for _, tc := range []struct {
		locale appi18n.Locale
		want   string
	}{
		{appi18n.English, "screen cell (0, 1, 0) is already occupied by Quiet Mill — choose a free cell"},
		{appi18n.Russian, "экранная клетка (0, 1, 0) уже занята комнатой Quiet Mill — выберите свободную клетку"},
	} {
		w := httptest.NewRecorder()
		writeMapReconciliationError(w, tc.locale, fmt.Errorf("apply: %w", collision))
		if w.Code != http.StatusConflict {
			t.Fatalf("%s status=%d", tc.locale, w.Code)
		}
		if got := w.Header().Get("X-RubyMUD-Reason-Code"); got != string(appi18n.MapperLayoutDisplayCollision) {
			t.Fatalf("%s reason code=%q", tc.locale, got)
		}
		if got := strings.TrimSpace(w.Body.String()); got != tc.want {
			t.Fatalf("%s body=%q, want %q", tc.locale, got, tc.want)
		}
	}

	// A nameless occupant (a corridor cell) is named by its logical cell.
	collision.OccupantHint = ""
	collision.Occupant = storage.EdgeCell{Zone: "Test Hamlet", X: 3, Y: 4, L: 0}
	w := httptest.NewRecorder()
	writeMapReconciliationError(w, appi18n.English, collision)
	if got := strings.TrimSpace(w.Body.String()); !strings.Contains(got, "occupied by (3, 4, 0)") {
		t.Fatalf("nameless occupant body=%q", got)
	}

	// Every other failure keeps the generic reconciliation wrapper.
	w = httptest.NewRecorder()
	writeMapReconciliationError(w, appi18n.Russian, fmt.Errorf("stale topology revision: expected 1, current 2"))
	if got := w.Header().Get("X-RubyMUD-Reason-Code"); got != string(appi18n.MapperReconciliationFailed) {
		t.Fatalf("generic reason code=%q", got)
	}
	if got := w.Body.String(); !strings.HasPrefix(got, "не удалось выполнить сверку карты") {
		t.Fatalf("generic body=%q", got)
	}
}
