package updatecheck

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memStore struct {
	mu     sync.Mutex
	values map[string]string
}

func newMemStore() *memStore { return &memStore{values: map[string]string{}} }

func (s *memStore) GetSetting(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[key], nil
}

func (s *memStore) SetSettings(values map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range values {
		s.values[k] = v
	}
	return nil
}

// fakeGitHub answers /repos/Ruslan/rubymud/releases/latest like the API.
type fakeGitHub struct {
	*httptest.Server
	requests atomic.Int32
	mu       sync.Mutex
	status   int
	body     string
	delay    time.Duration
	headers  []http.Header
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{status: http.StatusOK}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		f.mu.Lock()
		status, body, delay := f.status, f.body, f.delay
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		if r.URL.Path != latestPath || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGitHub) release(tag string) {
	f.set(http.StatusOK, releaseBody(tag, "https://github.com/Ruslan/rubymud/releases/tag/"+tag, false, false))
}

func (f *fakeGitHub) set(status int, body string) {
	f.mu.Lock()
	f.status, f.body = status, body
	f.mu.Unlock()
}

func releaseBody(tag, htmlURL string, draft, prerelease bool) string {
	return fmt.Sprintf(`{"tag_name":%q,"name":"RubyMUD","html_url":%q,"draft":%t,"prerelease":%t,"assets":[]}`, tag, htmlURL, draft, prerelease)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type harness struct {
	store   *memStore
	gh      *fakeGitHub
	clock   *clock
	logs    []string
	logsMu  sync.Mutex
	checker *Checker
}

func newHarness(t *testing.T, current string, enabled bool) *harness {
	h := &harness{store: newMemStore(), gh: newFakeGitHub(t), clock: &clock{now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}}
	h.gh.release("v0.3.1")
	h.checker = h.newChecker(current, enabled)
	return h
}

func (h *harness) newChecker(current string, defaultOn bool) *Checker {
	return New(Config{
		Store:          h.store,
		CurrentVersion: current,
		DefaultEnabled: defaultOn,
		BaseURL:        h.gh.URL,
		Client:         &http.Client{Timeout: 200 * time.Millisecond},
		Now:            h.clock.Now,
		StartupDelay:   time.Millisecond,
		Logf: func(format string, args ...any) {
			h.logsMu.Lock()
			h.logs = append(h.logs, fmt.Sprintf(format, args...))
			h.logsMu.Unlock()
		},
	})
}

func TestIsNewer(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v0.3.0", "v0.3.1", true},
		{"v0.3.0", "v0.4.0", true},
		{"v0.3.0", "v1.0.0", true},
		{"v0.3.0", "v0.3.0", false},
		{"v0.3.1", "v0.3.0", false},
		{"v0.10.0", "v0.9.9", false}, // numeric, not lexical
		{"v0.9.9", "v0.10.0", true},
		{"0.3.0", "0.3.1", true},
		// git describe builds count as their tag.
		{"v0.3.0-12-gabc1234", "v0.3.1", true},
		{"v0.3.0-12-gabc1234", "v0.3.0", false},
		{"v0.3.0-12-gabc1234-dirty", "v0.3.1", true},
		{"v0.3.0-dirty", "v0.3.1", true},
		{"v0.3.0-dirty", "v0.3.0", false},
		{"v0.3.1-2-g0123abcd", "v0.3.0", false},
		// A pre-release is older than its release.
		{"v0.4.0-rc.1", "v0.4.0", true},
		{"v0.4.0-rc.1", "v0.3.9", false},
		{"v0.4.0-beta-3-gabcdef0", "v0.4.0", true},
		// Untagged builds have nothing to compare with.
		{"dev", "v9.9.9", false},
		{"", "v9.9.9", false},
		{"abc1234", "v9.9.9", false},
		{"v0.3", "v9.9.9", false},
		{"v0.3.0+meta", "v9.9.9", false},
		// Only a stable tag counts as the latest release.
		{"v0.3.0", "v0.4.0-rc.1", false},
		{"v0.3.0", "0.4", false},
		{"v0.3.0", "", false},
		{"v0.3.0", "latest", false},
		{"v0.3.0", "v0.4.0 ", false},
		{"v0.3.0", "v1234567890.0.0", false},
	}
	for _, tc := range cases {
		if got := IsNewer(tc.current, tc.latest); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %t, want %t", tc.current, tc.latest, got, tc.want)
		}
	}
}

func TestValidReleaseURL(t *testing.T) {
	cases := map[string]bool{
		"https://github.com/Ruslan/rubymud/releases/tag/v0.3.1":          true,
		"https://github.com/Ruslan/rubymud/releases/latest":              true,
		"https://github.com/Ruslan/rubymud/releases/":                    false,
		"http://github.com/Ruslan/rubymud/releases/tag/v0.3.1":           false,
		"https://evil.example/Ruslan/rubymud/releases/tag/v1":            false,
		"https://github.com.evil.example/Ruslan/rubymud/releases/tag/v1": false,
		"https://github.com:8443/Ruslan/rubymud/releases/tag/v1":         false,
		"https://user@github.com/Ruslan/rubymud/releases/tag/v1":         false,
		"https://github.com/Other/rubymud/releases/tag/v1":               false,
		"https://github.com/Ruslan/rubymud/releases/../../Other/x":       false,
		"https://github.com/Ruslan/rubymud/releases/tag/v1?x=1":          false,
		"javascript:alert(1)": false,
		"":                    false,
	}
	for raw, want := range cases {
		if got := ValidReleaseURL(raw); got != want {
			t.Errorf("ValidReleaseURL(%q) = %t, want %t", raw, got, want)
		}
	}
}

func TestTestFeedURLAcceptsOnlyLoopback(t *testing.T) {
	lookup := func(v string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			if key != TestFeedEnv {
				return "", false
			}
			return v, v != ""
		}
	}
	for raw, want := range map[string]string{
		"":                       "",
		"http://127.0.0.1:4567":  "http://127.0.0.1:4567",
		"http://127.0.0.1:4567/": "http://127.0.0.1:4567",
		"http://localhost:1":     "http://localhost:1",
		"http://[::1]:9":         "http://[::1]:9",
	} {
		got, err := TestFeedURL(lookup(raw))
		if err != nil || got != want {
			t.Errorf("TestFeedURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"https://api.github.com", "http://10.0.0.1:80", "http://example.com", "ftp://127.0.0.1",
		"http://127.0.0.1:1/path", "http://u:p@127.0.0.1:1", "http://127.0.0.1:1?x=1",
	} {
		if got, err := TestFeedURL(lookup(raw)); err == nil {
			t.Errorf("TestFeedURL(%q) = %q, want an error", raw, got)
		}
	}
}

func TestCheckFindsNewerReleaseAndSendsOnlyTheVersion(t *testing.T) {
	h := newHarness(t, "v0.3.0-4-gabcdef0", true)
	var notices []*Notice
	h.checker.OnNotice(func(n *Notice) { notices = append(notices, n) })

	if err := h.checker.Check(context.Background(), false); err != nil {
		t.Fatalf("Check: %v", err)
	}
	want := &Notice{Version: "v0.3.1", URL: "https://github.com/Ruslan/rubymud/releases/tag/v0.3.1"}
	if got := h.checker.Notice(); got == nil || *got != *want {
		t.Fatalf("Notice = %+v, want %+v", got, want)
	}
	if len(notices) != 1 || notices[0] == nil || *notices[0] != *want {
		t.Fatalf("listeners got %+v, want one %+v", notices, want)
	}
	status := h.checker.Status()
	if !status.UpdateAvailable || status.LatestVersion != "v0.3.1" || status.CheckedAt == nil || status.LastCheckFailed || status.DevelopmentBuild {
		t.Fatalf("Status = %+v", status)
	}

	if len(h.gh.headers) != 1 {
		t.Fatalf("requests = %d", len(h.gh.headers))
	}
	header := h.gh.headers[0]
	if ua := header.Get("User-Agent"); ua != "RubyMUD/v0.3.0-4-gabcdef0" {
		t.Errorf("User-Agent = %q", ua)
	}
	for name := range header {
		switch name {
		case "User-Agent", "Accept", "Accept-Encoding":
		default:
			t.Errorf("unexpected request header %s: %q", name, header.Get(name))
		}
	}
}

func TestCheckResults(t *testing.T) {
	tag := func(v string) string { return "https://github.com/Ruslan/rubymud/releases/tag/" + v }
	cases := []struct {
		name       string
		status     int
		body       string
		delay      time.Duration
		wantErr    bool
		wantNotice string
	}{
		{name: "newer", status: 200, body: releaseBody("v0.4.0", tag("v0.4.0"), false, false), wantNotice: "v0.4.0"},
		{name: "same", status: 200, body: releaseBody("v0.3.0", tag("v0.3.0"), false, false)},
		{name: "older", status: 200, body: releaseBody("v0.2.0", tag("v0.2.0"), false, false)},
		{name: "prerelease", status: 200, body: releaseBody("v0.4.0", tag("v0.4.0"), false, true), wantErr: true},
		{name: "draft", status: 200, body: releaseBody("v0.4.0", tag("v0.4.0"), true, false), wantErr: true},
		{name: "prerelease tag", status: 200, body: releaseBody("v0.4.0-rc.1", tag("v0.4.0-rc.1"), false, false), wantErr: true},
		{name: "malformed JSON", status: 200, body: `{"tag_name": "v0.4.0", `, wantErr: true},
		{name: "not JSON", status: 200, body: `<html>`, wantErr: true},
		{name: "rate limited", status: 403, body: `{"message":"API rate limit exceeded"}`, wantErr: true},
		{name: "not found", status: 404, body: `{"message":"Not Found"}`, wantErr: true},
		{name: "server error", status: 502, body: ``, wantErr: true},
		{name: "timeout", status: 200, body: releaseBody("v0.4.0", tag("v0.4.0"), false, false), delay: time.Second, wantErr: true},
		{name: "foreign html_url host", status: 200, body: releaseBody("v0.4.0", "https://evil.example/Ruslan/rubymud/releases/tag/v0.4.0", false, false), wantErr: true},
		{name: "http html_url", status: 200, body: releaseBody("v0.4.0", "http://github.com/Ruslan/rubymud/releases/tag/v0.4.0", false, false), wantErr: true},
		{name: "other repo html_url", status: 200, body: releaseBody("v0.4.0", "https://github.com/someone/else/releases/tag/v0.4.0", false, false), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "v0.3.0", true)
			h.gh.set(tc.status, tc.body)
			h.gh.delay = tc.delay
			err := h.checker.Check(context.Background(), false)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Check error = %v, wantErr %t", err, tc.wantErr)
			}
			notice := h.checker.Notice()
			if tc.wantNotice == "" && notice != nil {
				t.Fatalf("Notice = %+v, want none", notice)
			}
			if tc.wantNotice != "" && (notice == nil || notice.Version != tc.wantNotice) {
				t.Fatalf("Notice = %+v, want %s", notice, tc.wantNotice)
			}
			if status := h.checker.Status(); status.LastCheckFailed != tc.wantErr {
				t.Fatalf("Status.LastCheckFailed = %t, want %t", status.LastCheckFailed, tc.wantErr)
			}
		})
	}
}

func TestFailureKeepsPreviousResultAndIsLoggedOnce(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	if err := h.checker.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	h.gh.set(http.StatusForbidden, `{"message":"API rate limit exceeded"}`)
	for i := 0; i < 3; i++ {
		if err := h.checker.Check(context.Background(), false); err == nil {
			t.Fatal("Check succeeded on 403")
		}
	}
	if len(h.logs) != 1 || !strings.Contains(h.logs[0], "HTTP 403") {
		t.Fatalf("logs = %q, want one 403 line", h.logs)
	}
	if n := h.checker.Notice(); n == nil || n.Version != "v0.3.1" {
		t.Fatalf("a failure must keep the last good result; Notice = %+v", n)
	}
	h.gh.release("v0.3.2")
	if err := h.checker.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	h.gh.set(http.StatusBadGateway, "")
	_ = h.checker.Check(context.Background(), false)
	if len(h.logs) != 2 {
		t.Fatalf("a failure after a success is logged again; logs = %q", h.logs)
	}
}

func TestCadenceAndCacheAcrossRestarts(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	ctx := context.Background()
	due := func(c *Checker) { _ = c.Check(ctx, true) }

	due(h.checker)
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("first due check: requests = %d, want 1", got)
	}
	due(h.checker)
	h.clock.advance(23 * time.Hour)
	due(h.checker)
	// A restart within the day reads the cache and does not ask again.
	restarted := h.newChecker("v0.3.0", true)
	due(restarted)
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("within 24h: requests = %d, want 1", got)
	}
	if n := restarted.Notice(); n == nil || n.Version != "v0.3.1" {
		t.Fatalf("restarted Notice from cache = %+v", n)
	}
	h.clock.advance(time.Hour)
	due(restarted)
	if got := h.gh.requests.Load(); got != 2 {
		t.Fatalf("after 24h: requests = %d, want 2", got)
	}

	// A failure is retried after an hour, not sooner, and not a day later.
	h.gh.set(http.StatusForbidden, `{}`)
	h.clock.advance(CheckInterval)
	due(restarted)
	if got := h.gh.requests.Load(); got != 3 {
		t.Fatalf("failed check: requests = %d, want 3", got)
	}
	h.clock.advance(59 * time.Minute)
	due(restarted)
	if got := h.gh.requests.Load(); got != 3 {
		t.Fatalf("retry before an hour: requests = %d, want 3", got)
	}
	h.clock.advance(time.Minute)
	due(restarted)
	if got := h.gh.requests.Load(); got != 4 {
		t.Fatalf("retry after an hour: requests = %d, want 4", got)
	}

	// Check now ignores the cadence.
	h.gh.release("v0.3.2")
	if err := restarted.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if got := h.gh.requests.Load(); got != 5 {
		t.Fatalf("Check now: requests = %d, want 5", got)
	}
}

// A check saved while the clock ran ahead (then corrected backwards) must not
// hold off the next one until the clock catches up with it.
func TestCheckTimesInTheFutureMakeTheCheckDue(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "v0.3.0", true)
	h.clock.advance(30 * 24 * time.Hour) // a clock a month fast
	_ = h.checker.Check(ctx, true)
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	h.clock.advance(-30 * 24 * time.Hour) // corrected
	restarted := h.newChecker("v0.3.0", true)
	restarted.tick(ctx) // the periodic loop's look
	if got := h.gh.requests.Load(); got != 2 {
		t.Fatalf("after the correction: requests = %d, want 2 (checked_at in the future)", got)
	}
	_ = restarted.Check(ctx, true)
	if got := h.gh.requests.Load(); got != 2 {
		t.Fatalf("then the daily cadence again: requests = %d, want 2", got)
	}

	// The same for a failed attempt saved in the future (hourly retry).
	h.gh.set(http.StatusForbidden, `{}`)
	h.clock.advance(CheckInterval + 30*24*time.Hour)
	_ = restarted.Check(ctx, true)
	if got := h.gh.requests.Load(); got != 3 {
		t.Fatalf("failed check: requests = %d, want 3", got)
	}
	h.clock.advance(-30 * 24 * time.Hour)
	_ = restarted.Check(ctx, true)
	if got := h.gh.requests.Load(); got != 4 {
		t.Fatalf("after the correction: requests = %d, want 4 (attempted_at in the future)", got)
	}
}

func TestTickPlansTheNextLook(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	if wait := h.checker.tick(context.Background()); wait != maxWait {
		t.Fatalf("after a success the loop looks again within maxWait; got %v", wait)
	}
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	h.clock.advance(CheckInterval - 10*time.Minute)
	if wait := h.checker.tick(context.Background()); wait != 10*time.Minute {
		t.Fatalf("wait = %v, want 10m", wait)
	}
	h.clock.advance(10*time.Minute - 30*time.Second)
	if wait := h.checker.tick(context.Background()); wait != time.Minute {
		t.Fatalf("wait = %v, want the 1m floor", wait)
	}
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
}

func TestOptOutMakesNoRequests(t *testing.T) {
	h := newHarness(t, "v0.3.0", false) // mudhost default: off
	if h.checker.Enabled() {
		t.Fatal("mudhost default must be off")
	}
	if err := h.checker.Check(context.Background(), false); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Check = %v, want ErrDisabled", err)
	}
	_ = h.checker.tick(context.Background())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.checker.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	h.checker.EnabledChanged() // a wake while still off
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	// Desktop default on, but the user turned it off.
	desktop := h.newChecker("v0.3.0", true)
	_ = h.store.SetSettings(map[string]string{SettingEnabled: "false"})
	if desktop.Enabled() {
		t.Fatal("explicit false must override the desktop default")
	}
	if err := desktop.Check(context.Background(), true); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Check = %v, want ErrDisabled", err)
	}
	if got := h.gh.requests.Load(); got != 0 {
		t.Fatalf("opted-out checker made %d requests", got)
	}
}

func TestDefaultsPerMode(t *testing.T) {
	store := newMemStore()
	if !EnabledSetting(store, true) || EnabledSetting(store, false) {
		t.Fatal("unset setting must follow the mode default (desktop on, mudhost off)")
	}
	_ = store.SetSettings(map[string]string{SettingEnabled: "true"})
	if !EnabledSetting(store, false) {
		t.Fatal("explicit true must override the mudhost default")
	}
	_ = store.SetSettings(map[string]string{SettingEnabled: "false"})
	if EnabledSetting(store, true) {
		t.Fatal("explicit false must override the desktop default")
	}
}

func TestRunChecksAfterStartupDelayAndWhenEnabled(t *testing.T) {
	h := newHarness(t, "v0.3.0", false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.checker.Run(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if got := h.gh.requests.Load(); got != 0 {
		t.Fatalf("off: requests = %d", got)
	}
	_ = h.store.SetSettings(map[string]string{SettingEnabled: "true"})
	h.checker.EnabledChanged()
	deadline := time.Now().Add(2 * time.Second)
	for h.gh.requests.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.gh.requests.Load(); got != 1 {
		t.Fatalf("after enabling: requests = %d, want 1", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop with its context")
	}
}

func TestDismissHidesOnlyThatVersion(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	var last *Notice
	h.checker.OnNotice(func(n *Notice) { last = n })
	if err := h.checker.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := h.checker.Dismiss("v0.3.1"); err != nil {
		t.Fatal(err)
	}
	if h.checker.Notice() != nil || last != nil {
		t.Fatalf("dismissed version still shown: %+v / %+v", h.checker.Notice(), last)
	}
	if s := h.checker.Status(); !s.Dismissed || !s.UpdateAvailable {
		t.Fatalf("Status = %+v", s)
	}
	if err := h.checker.Dismiss("not-a-version"); err == nil {
		t.Fatal("Dismiss accepted a non-version")
	}
	h.gh.release("v0.3.2")
	if err := h.checker.Check(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if n := h.checker.Notice(); n == nil || n.Version != "v0.3.2" || last == nil {
		t.Fatalf("a newer release must show again: %+v", n)
	}
}

func TestDisablingHidesTheNotice(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	var last *Notice
	h.checker.OnNotice(func(n *Notice) { last = n })
	_ = h.checker.Check(context.Background(), false)
	if last == nil {
		t.Fatal("no notice after check")
	}
	_ = h.store.SetSettings(map[string]string{SettingEnabled: "false"})
	h.checker.EnabledChanged()
	if last != nil || h.checker.Notice() != nil {
		t.Fatal("notice must go away when the check is turned off")
	}
}

func TestUpgradedBuildDropsTheCachedNotice(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	_ = h.checker.Check(context.Background(), false)
	upgraded := h.newChecker("v0.3.1", true)
	if n := upgraded.Notice(); n != nil {
		t.Fatalf("the release now running must not be offered: %+v", n)
	}
}

func TestDevelopmentBuildMakesNoRequest(t *testing.T) {
	for _, version := range []string{"dev", "abc1234", ""} {
		h := newHarness(t, version, true)
		if err := h.checker.Check(context.Background(), false); err != nil {
			t.Fatalf("%q: Check = %v", version, err)
		}
		_ = h.checker.tick(context.Background())
		if got := h.gh.requests.Load(); got != 0 {
			t.Fatalf("%q: requests = %d, want 0", version, got)
		}
		if !h.checker.Status().DevelopmentBuild {
			t.Fatalf("%q: Status must say development build", version)
		}
	}
}

func TestTamperedCacheIsNotShown(t *testing.T) {
	h := newHarness(t, "v0.3.0", true)
	_ = h.store.SetSettings(map[string]string{settingState: `{"latest":"v9.0.0","url":"https://evil.example/x"}`})
	if n := h.checker.Notice(); n != nil {
		t.Fatalf("Notice = %+v, want none for a foreign link", n)
	}
	if s := h.checker.Status(); s.LatestVersion != "" || s.ReleaseURL != "" {
		t.Fatalf("Status = %+v", s)
	}
	_ = h.store.SetSettings(map[string]string{settingState: `not json`})
	if n := h.checker.Notice(); n != nil {
		t.Fatalf("Notice = %+v, want none for a broken cache", n)
	}
}

func TestRealAPIIsRefusedInTests(t *testing.T) {
	c := New(Config{Store: newMemStore(), CurrentVersion: "v0.3.0", DefaultEnabled: true, Logf: func(string, ...any) {}})
	if err := c.Check(context.Background(), false); !errors.Is(err, errRealAPIInTest) {
		t.Fatalf("Check against the default GitHub URL in a test = %v, want errRealAPIInTest", err)
	}
}
