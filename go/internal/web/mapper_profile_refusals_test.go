package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The refusals field is tri-state on the wire (absent / [] / a list), and the
// write path re-marshals the compiled spec. These pin that it does not collapse
// absent into [] or the other way round, and that a bad pattern is rejected with
// Compile's message, which the settings form shows verbatim.
func TestMapperProfileRefusalsSurviveTheWritePath(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	create := func(name string, refusals any, setField bool) string {
		t.Helper()
		spec := englishSpecMap()
		if setField {
			spec["refusals"] = refusals
		}
		resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/mapper-profiles", s.apiToken,
			map[string]any{"name": name, "spec": spec})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("create %s: status %d: %s", name, resp.StatusCode, body)
		}
		var created struct {
			Spec json.RawMessage `json:"spec"`
		}
		if err := json.Unmarshal([]byte(body), &created); err != nil {
			t.Fatal(err)
		}
		return string(created.Spec)
	}

	if got := create("absent", nil, false); strings.Contains(got, `"refusals"`) {
		t.Errorf("an absent refusals field was invented on save: %s", got)
	}
	if got := create("empty", []string{}, true); !strings.Contains(got, `"refusals":[]`) {
		t.Errorf("an explicit empty list was dropped on save: %s", got)
	}
	if got := create("listed", []string{`^Alas, you cannot go that way`}, true); !strings.Contains(got, `"refusals":["^Alas, you cannot go that way"]`) {
		t.Errorf("an explicit list was not stored as given: %s", got)
	}

	bad := englishSpecMap()
	bad["refusals"] = []string{`^.*$`}
	resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/mapper-profiles", s.apiToken,
		map[string]any{"name": "bad-refusal", "spec": bad})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "matches an empty line") {
		t.Fatalf("a refusal matching blank lines: status %d body %s, want 400 with Compile's message", resp.StatusCode, body)
	}
}
