package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/mapref"
	"rubymud/go/internal/storage"
)

// A new session starts with the room format mapref's host table names for its
// server; every other host keeps the default (NULL, RMUD's format).
func TestCreateSessionDefaultsRoomFormatByHost(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	for _, tc := range []struct {
		host, want string
	}{
		{"alteraeon.com", "builtin:alter-aeon"},
		{"WWW.AlterAeon.com", "builtin:alter-aeon"},
		{"rmud.org", ""},
		{"example.invalid", ""},
	} {
		resp, body := doJSON(t, http.MethodPost, ts.URL+"/api/sessions", s.apiToken,
			map[string]any{"name": "test location", "mud_host": tc.host, "mud_port": 3000})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s: %d %s", tc.host, resp.StatusCode, body)
		}
		var rec storage.SessionRecord
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			t.Fatalf("decode: %v (%s)", err, body)
		}
		if got, err := s.store.GetSessionMapperFormat(rec.ID); err != nil || got != tc.want {
			t.Errorf("host %q: mapper_format = %q (err %v), want %q", tc.host, got, err, tc.want)
		}
	}
}

// Editing a session onto such a server picks its format, live, unless the
// session already stores one: an explicit choice is never overwritten, and a
// save that does not move the host leaves a re-picked default alone.
func TestUpdateSessionDefaultsRoomFormatOnlyWhenUnset(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	rec, err := s.store.EnsureDefaultSession("localhost", 1234)
	if err != nil {
		t.Fatalf("EnsureDefaultSession: %v", err)
	}
	sess.LoadMapperProfile()
	sessionURL := ts.URL + "/api/sessions/" + itoa(rec.ID)
	put := func(host string) {
		t.Helper()
		rec.MudHost = host
		if resp, body := doJSON(t, http.MethodPut, sessionURL, s.apiToken, rec); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("PUT host %s: %d %s", host, resp.StatusCode, body)
		}
	}
	stored := func() string {
		t.Helper()
		got, err := s.store.GetSessionMapperFormat(rec.ID)
		if err != nil {
			t.Fatalf("GetSessionMapperFormat: %v", err)
		}
		return got
	}

	// An unknown host and RMUD's keep the default.
	put("example.invalid")
	put("rmud.org")
	if got := stored(); got != "" {
		t.Fatalf("after rmud.org: %q, want the default", got)
	}

	// Moving to Alter Aeon picks its format and the running session uses it.
	put("alteraeon.com")
	if got := stored(); got != "builtin:alter-aeon" {
		t.Fatalf("after alteraeon.com: %q", got)
	}
	if ref, _, warn := sess.MapperProfileStatus(); ref != "builtin:alter-aeon" || warn != "" {
		t.Fatalf("live session format = %q (%q), want builtin:alter-aeon", ref, warn)
	}

	// The player re-picks the default; a later save on the same host keeps it.
	if err := s.store.SetSessionMapperFormat(rec.ID, ""); err != nil {
		t.Fatal(err)
	}
	put("www.alteraeon.com")
	if got := stored(); got != "" {
		t.Fatalf("save without a host move overwrote the default: %q", got)
	}

	// An explicit format survives a move onto Alter Aeon.
	put("example.invalid")
	if err := s.store.SetSessionMapperFormat(rec.ID, "builtin:diku-en"); err != nil {
		t.Fatal(err)
	}
	put("alteraeon.com")
	if got := stored(); got != "builtin:diku-en" {
		t.Fatalf("explicit format overwritten: %q", got)
	}
}

// The wizard reads the host table from the format list, so the table lives in
// one place; each entry must name a detector this build carries.
func TestMapperProfilesListCarriesDefaultHosts(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	_, body := doJSON(t, http.MethodGet, ts.URL+"/api/mapper-profiles", s.apiToken, nil)
	var list []struct {
		Ref   string   `json:"ref"`
		Hosts []string `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	hosts := map[string][]string{}
	for _, entry := range list {
		hosts[entry.Ref] = entry.Hosts
	}
	if got := hosts["builtin:alter-aeon"]; !reflect.DeepEqual(got, []string{"alteraeon.com"}) {
		t.Errorf("alter-aeon hosts = %v", got)
	}
	if got := hosts["builtin:rmud"]; got != nil {
		t.Errorf("rmud hosts = %v, want none", got)
	}

	for _, ref := range mapref.HostFormatRefs() {
		kind, key, _, ok := mapref.ParseFormatRef(ref)
		if !ok || kind != mapref.RefBuiltin {
			t.Errorf("host table names %q, want a builtin reference", ref)
			continue
		}
		if _, found := mapper.LookupDetectorInfo(key); !found {
			t.Errorf("host table names %q, which is not compiled in", ref)
		}
	}
}
