package web

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
)

// A stale zone move/rename apply must carry a dedicated machine-readable reason
// code: in Russian the human reason no longer contains the English diagnostic,
// so the browser cannot (and must not) detect staleness from text.
func TestZoneApplyStaleRevisionHasDedicatedReasonCode(t *testing.T) {
	for _, tc := range []struct {
		locale     appi18n.Locale
		wantReason func(string) bool
	}{
		{appi18n.English, func(r string) bool { return strings.HasPrefix(r, "stale topology revision: expected") }},
		{appi18n.Russian, func(r string) bool { return r != "" && !strings.Contains(r, "stale") }},
	} {
		t.Run(string(tc.locale), func(t *testing.T) {
			s, sess := setupMcpTestServer(t)
			s.setMapperLanguage(tc.locale)
			ts := httptest.NewServer(s.httpServer.Handler)
			defer ts.Close()
			setID, err := s.store.CreateMapSet(storage.MapSetInput{Name: "zones", Rooms: []storage.Room{{Zone: "A", X: 0, Y: 0, L: 0, EDirs: "[]", Doors: "[]"}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.store.SetActiveMapSetID(sess.SessionID(), setID); err != nil {
				t.Fatal(err)
			}
			sess.LoadActiveMapSet()
			preview := postJSON(t, ts, s.apiToken, sess.SessionID(), "map-zones/rename/preview", `{"source_zone":"A","target_zone":"B"}`)
			if preview["ok"] != true {
				t.Fatalf("preview = %#v", preview)
			}
			rev := preview["preview"].(map[string]any)["revision"].(float64)
			for _, path := range []string{"map-zones/rename/apply", "map-zones/apply"} {
				body := fmt.Sprintf(`{"source_zone":"A","target_zone":"B","expected_revision":%.0f}`, rev+5)
				if path == "map-zones/apply" {
					body = fmt.Sprintf(`{"source_zone":"A","target_zone":"B","rooms":[{"x":0,"y":0,"l":0}],"expected_revision":%.0f}`, rev+5)
				}
				out := postJSON(t, ts, s.apiToken, sess.SessionID(), path, body)
				if out["ok"] != false || out["reason_code"] != "mapper.zone.stale_revision" {
					t.Fatalf("%s stale refusal = %#v, want reason_code mapper.zone.stale_revision", path, out)
				}
				reason, _ := out["reason"].(string)
				if !tc.wantReason(reason) {
					t.Fatalf("%s reason = %q", path, reason)
				}
				if detail, _ := out["reason_detail"].(string); !strings.Contains(detail, "stale topology revision") {
					t.Fatalf("%s reason_detail = %q, want raw diagnostic", path, detail)
				}
			}
		})
	}
}
