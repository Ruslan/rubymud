package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

func ruleJSON(t *testing.T, s *Server, ts *httptest.Server, method, path string, body any) *http.Response {
	t.Helper()
	var reader *bytes.Buffer
	if body != nil {
		payload, _ := json.Marshal(body)
		reader = bytes.NewBuffer(payload)
	} else {
		reader = bytes.NewBuffer(nil)
	}
	req, err := newAuthenticatedRequest(method, ts.URL+path, reader, s.apiToken)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func TestTriggersAPIKeepsPatternSyntaxAndPriority(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	// A client that knows nothing of syntaxes makes a regexp at priority 5.
	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/triggers", map[string]any{
		"pattern": `^(\w+) bows\.$`, "command": "bow %1", "enabled": true,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST legacy trigger = %d", resp.StatusCode)
	}
	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/triggers", map[string]any{
		"pattern": "%1 bows.", "pattern_syntax": "pattern", "priority": 2, "command": "bow %1", "enabled": true,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST pattern trigger = %d", resp.StatusCode)
	}
	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/triggers", map[string]any{
		"pattern": "%1 и %1", "pattern_syntax": "pattern", "command": "x", "enabled": true,
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST bad simple pattern = %d, want 400", resp.StatusCode)
	}
	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/triggers", map[string]any{
		"pattern": "x", "pattern_syntax": "glob", "command": "x", "enabled": true,
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST unknown syntax = %d, want 400", resp.StatusCode)
	}

	triggers, _ := s.store.ListTriggers(1)
	if len(triggers) != 2 {
		t.Fatalf("triggers = %+v", triggers)
	}
	// Listed in the order they are checked: priority 2 first.
	if triggers[0].Pattern != "%1 bows." || triggers[0].PatternSyntax != rulepattern.Pattern || triggers[0].Priority != 2 {
		t.Fatalf("pattern trigger = %+v", triggers[0])
	}
	if triggers[1].PatternSyntax != rulepattern.Regex || triggers[1].Priority != storage.DefaultTriggerPriority {
		t.Fatalf("legacy trigger = %+v", triggers[1])
	}

	// An update that leaves the new fields out keeps them.
	if resp := ruleJSON(t, s, ts, http.MethodPut, fmt.Sprintf("/api/profiles/1/triggers/%d", triggers[0].ID), map[string]any{
		"pattern": "%1 bows low.", "command": "bow %1", "enabled": true, "position": triggers[0].Position,
	}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT = %d", resp.StatusCode)
	}
	updated, _ := s.store.GetTrigger(triggers[0].ID)
	if updated.Pattern != "%1 bows low." || updated.PatternSyntax != rulepattern.Pattern || updated.Priority != 2 {
		t.Fatalf("updated = %+v", updated)
	}
	// Switching the syntax is explicit.
	if resp := ruleJSON(t, s, ts, http.MethodPut, fmt.Sprintf("/api/profiles/1/triggers/%d", triggers[0].ID), map[string]any{
		"pattern": `^(\w+) bows low\.$`, "pattern_syntax": "regex", "command": "bow %1", "enabled": true, "position": triggers[0].Position,
	}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT syntax switch = %d", resp.StatusCode)
	}
	updated, _ = s.store.GetTrigger(triggers[0].ID)
	if updated.PatternSyntax != rulepattern.Regex {
		t.Fatalf("after explicit switch = %+v", updated)
	}
}

func TestHighlightAndSubstituteAPIStorePatternSyntax(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/highlights", map[string]any{
		"pattern": "(%d)", "pattern_syntax": "pattern", "fg": "red", "enabled": true,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST highlight = %d", resp.StatusCode)
	}
	if resp := ruleJSON(t, s, ts, http.MethodPost, "/api/profiles/1/subs", map[string]any{
		"pattern": "old mill", "replacement": "new mill", "enabled": true,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST sub = %d", resp.StatusCode)
	}
	hls, _ := s.store.ListHighlights(1)
	subs, _ := s.store.ListSubstitutes(1)
	if hls[0].PatternSyntax != rulepattern.Pattern || subs[0].PatternSyntax != rulepattern.Regex {
		t.Fatalf("highlight %+v sub %+v", hls[0], subs[0])
	}
	if resp := ruleJSON(t, s, ts, http.MethodPut, fmt.Sprintf("/api/profiles/1/highlights/%d", hls[0].ID), map[string]any{
		"pattern": "[%d]", "fg": "red", "enabled": true, "position": hls[0].Position,
	}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT highlight = %d", resp.StatusCode)
	}
	if h, _ := s.store.GetHighlight(hls[0].ID); h.PatternSyntax != rulepattern.Pattern || h.Pattern != "[%d]" {
		t.Fatalf("updated highlight = %+v", h)
	}
}

func TestPatternPreviewUsesTheVMTranslation(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	cases := []struct {
		syntax, pattern string
		want            patternPreviewResponse
	}{
		{"pattern", "^%1 ударил %2.", patternPreviewResponse{Syntax: "pattern", Regex: `^(.*?) ударил (.*?)\.`, Valid: true}},
		{"pattern", "$foe бьёт %1", patternPreviewResponse{Syntax: "pattern", Regex: `$foe бьёт (.*)`, Valid: true}},
		{"regex", `(?i)$target1`, patternPreviewResponse{Syntax: "regex", Regex: `(?i)$target1`, Valid: true}},
		{"regex", `a(b`, patternPreviewResponse{Syntax: "regex", Regex: `a(b`, Error: "error parsing regexp: missing closing ): `a(b`"}},
		{"pattern", "%1 и %1", patternPreviewResponse{Syntax: "pattern", Error: "%1 is used twice"}},
	}
	for _, tc := range cases {
		resp := ruleJSON(t, s, ts, http.MethodPost, "/api/patterns/preview", map[string]string{"syntax": tc.syntax, "pattern": tc.pattern})
		var got patternPreviewResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("preview %s %q = %+v, want %+v", tc.syntax, tc.pattern, got, tc.want)
		}
	}
}

func TestMCPGetTriggersShowsPatternSyntax(t *testing.T) {
	s, sess := setupTestServer(t)
	for _, line := range []string{
		`#action {/^(\w+) waves$/} {wave %1}`,
		`#action {%1 ударил %2} {помочь %1} {2} {бой}`,
	} {
		sess.SendCommand(line, "input")
	}
	res, err := s.mcpCallTool(context.Background(), json.RawMessage(fmt.Sprintf(`{"name":"mud_get_triggers","arguments":{"session_id":%d}}`, sess.SessionID())), "")
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprint(res)
	for _, want := range []string{`/^(\w+) waves$/ [default] → wave %1`, `%1 ударил %2 [бой] [priority 2] → помочь %1`} {
		if !strings.Contains(text, want) {
			t.Fatalf("mud_get_triggers = %s\nwant a line %q", text, want)
		}
	}
	if strings.Index(text, "ударил") > strings.Index(text, "waves") {
		t.Fatalf("priority 2 is not listed first: %s", text)
	}
}

// The substitution preview runs the live matcher: simple patterns with their
// capture numbers, Go inline flags the browser's RegExp rejects, and the
// session's $vars.
func TestPatternPreviewRunsASubstitutionOnASample(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	if err := s.store.SetVariable(sess.SessionID(), "target", "Хрумзис"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		body map[string]any
		want patternPreviewResponse
	}{
		{map[string]any{"syntax": "pattern", "pattern": "%2 arrives from the %1.", "replacement": "%1: %2", "sample": "Bram arrives from the north."},
			patternPreviewResponse{Syntax: "pattern", Regex: `(.*?) arrives from the (.*?)\.`, Valid: true, Matched: true, Result: "north: Bram"}},
		{map[string]any{"syntax": "regex", "pattern": "(?i)$target", "replacement": "<цель>", "sample": "ХРУМЗИС стоит здесь.", "session_id": sess.SessionID()},
			patternPreviewResponse{Syntax: "regex", Regex: "(?i)$target", Valid: true, Matched: true, Result: "<цель> стоит здесь."}},
		{map[string]any{"syntax": "pattern", "pattern": "^A rat", "is_gag": true, "sample": "A rat squeaks."},
			patternPreviewResponse{Syntax: "pattern", Regex: "^A rat", Valid: true, Matched: true, Gagged: true}},
		{map[string]any{"syntax": "pattern", "pattern": "^A rat", "is_gag": true, "sample": "The rat squeaks."},
			patternPreviewResponse{Syntax: "pattern", Regex: "^A rat", Valid: true, Result: "The rat squeaks."}},
	}
	for _, tc := range cases {
		resp := ruleJSON(t, s, ts, http.MethodPost, "/api/patterns/preview", tc.body)
		var got patternPreviewResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("preview %v = %+v, want %+v", tc.body, got, tc.want)
		}
	}
}
