// Package updatecheck tells the user that a newer RubyMUD release is out.
//
// It asks the public GitHub API for the repository's latest release
// (GET /repos/Ruslan/rubymud/releases/latest) once shortly after start and
// then once a day while running. The request carries nothing but a
// User-Agent naming the app version: no cookies, no identifiers. The last
// result is kept in app_settings, so restarts within a day do not ask again.
// Failures (offline, rate limit, a malformed answer) are never shown to the
// user; the first one is logged and the check is retried an hour later.
//
// The check is a user setting (Settings → App, "Check for updates"): on by
// default in the desktop app, off by default for mudhost, whose operators may
// not want outbound requests. While it is off no request is made at all.
package updatecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// DefaultBaseURL is the public GitHub API.
	DefaultBaseURL = "https://api.github.com"
	// latestPath is the repository's latest stable release; GitHub never
	// returns drafts or pre-releases there.
	latestPath = "/repos/Ruslan/rubymud/releases/latest"
	// releasePagePrefix is the only kind of link the notice may open.
	releasePagePrefix = "/Ruslan/rubymud/releases/"

	// CheckInterval separates successful checks, across restarts too.
	CheckInterval = 24 * time.Hour
	// RetryInterval separates a failed check from the next attempt.
	RetryInterval = time.Hour
	// StartupDelay keeps the first check off the start-up path.
	StartupDelay = 15 * time.Second
	// RequestTimeout bounds one request, including reading the answer.
	RequestTimeout = 5 * time.Second
	// maxWait makes the loop re-read the wall clock at least hourly, so a
	// machine that slept through a deadline still checks soon after waking.
	maxWait = time.Hour

	// SettingEnabled is the "Check for updates" app setting ("true"/"false";
	// absent means the mode's default).
	SettingEnabled = "check_updates"
	// settingState holds the last result and attempt times as JSON.
	settingState = "update_check.state"
	// SettingDismissed is the release tag the user hid with ×.
	SettingDismissed = "update_check.dismissed"

	// TestFeedEnv points the check at a fake release feed. For tests only:
	// it accepts nothing but a loopback http(s) address.
	TestFeedEnv = "MUDHOST_TEST_UPDATE_CHECK_URL"
)

// ErrDisabled is returned by Check while the user has the check turned off.
var ErrDisabled = errors.New("update check is turned off")

// Store is the app_settings access the checker needs (storage.Store).
type Store interface {
	GetSetting(key string) (string, error)
	SetSettings(values map[string]string) error
}

// Release is a stable release newer or not than the running version.
type Release struct {
	Version string // tag, e.g. v0.3.1
	URL     string // its page on github.com
}

// Notice is what the main window shows; nil means nothing to show.
type Notice = Release

// Status is the Settings → App view of the check.
type Status struct {
	Enabled          bool       `json:"enabled"`
	CurrentVersion   string     `json:"current_version"`
	DevelopmentBuild bool       `json:"development_build"`
	LatestVersion    string     `json:"latest_version,omitempty"`
	ReleaseURL       string     `json:"release_url,omitempty"`
	CheckedAt        *time.Time `json:"checked_at,omitempty"`
	UpdateAvailable  bool       `json:"update_available"`
	Dismissed        bool       `json:"dismissed"`
	LastCheckFailed  bool       `json:"last_check_failed"`
}

// state is the persisted cache (settingState).
type state struct {
	CheckedAt   time.Time `json:"checked_at"`   // last successful check
	AttemptedAt time.Time `json:"attempted_at"` // last attempt, successful or not
	Latest      string    `json:"latest,omitempty"`
	URL         string    `json:"url,omitempty"`
	Failed      bool      `json:"failed,omitempty"` // the last attempt failed
}

// Config wires a Checker. Only Store and CurrentVersion are required.
type Config struct {
	Store          Store
	CurrentVersion string
	// DefaultEnabled is the setting's value until the user changes it: true
	// in the desktop app, false for mudhost.
	DefaultEnabled bool
	// BaseURL replaces DefaultBaseURL; tests only (see TestFeedURL).
	BaseURL string
	// Client, Now, StartupDelay and Logf default to an http.Client with
	// RequestTimeout and no cookie jar, time.Now, StartupDelay and log.Printf.
	Client       *http.Client
	Now          func() time.Time
	StartupDelay time.Duration
	Logf         func(format string, args ...any)
}

// Checker runs the periodic check and answers Settings and the boot data.
type Checker struct {
	store        Store
	current      string
	defaultOn    bool
	baseURL      string
	client       *http.Client
	now          func() time.Time
	startupDelay time.Duration
	logf         func(format string, args ...any)

	checkMu       sync.Mutex // one check at a time; guards failureLogged
	failureLogged bool

	listenersMu sync.Mutex
	listeners   []func(*Notice)

	wake chan struct{}
}

// New returns a Checker; call Run to start the periodic check.
func New(cfg Config) *Checker {
	c := &Checker{
		store:        cfg.Store,
		current:      strings.TrimSpace(cfg.CurrentVersion),
		defaultOn:    cfg.DefaultEnabled,
		baseURL:      strings.TrimRight(cfg.BaseURL, "/"),
		client:       cfg.Client,
		now:          cfg.Now,
		startupDelay: cfg.StartupDelay,
		logf:         cfg.Logf,
		wake:         make(chan struct{}, 1),
	}
	if c.baseURL == "" {
		c.baseURL = DefaultBaseURL
	}
	if c.client == nil {
		c.client = &http.Client{Timeout: RequestTimeout}
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.startupDelay <= 0 {
		c.startupDelay = StartupDelay
	}
	if c.logf == nil {
		c.logf = log.Printf
	}
	return c
}

// OnNotice registers fn to receive the main window's notice whenever it may
// have changed (a check finished, the setting changed, a version was hidden).
// fn gets nil when there is nothing to show.
func (c *Checker) OnNotice(fn func(*Notice)) {
	c.listenersMu.Lock()
	c.listeners = append(c.listeners, fn)
	c.listenersMu.Unlock()
}

func (c *Checker) notify() {
	notice := c.Notice()
	c.listenersMu.Lock()
	listeners := append([]func(*Notice){}, c.listeners...)
	c.listenersMu.Unlock()
	for _, fn := range listeners {
		fn(notice)
	}
}

// EnabledSetting reads the "Check for updates" setting with its default.
func EnabledSetting(store Store, defaultOn bool) bool {
	raw, err := store.GetSetting(SettingEnabled)
	if err != nil {
		return false // unreadable settings never cause a request
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return defaultOn
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Enabled reports whether the user wants update checks.
func (c *Checker) Enabled() bool {
	return EnabledSetting(c.store, c.defaultOn)
}

// EnabledChanged is called after the setting was saved: the notice appears
// or goes away, and the periodic loop re-plans (a check that is due runs).
func (c *Checker) EnabledChanged() {
	c.notify()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Checker) loadState() state {
	raw, err := c.store.GetSetting(settingState)
	if err != nil || raw == "" {
		return state{}
	}
	var st state
	if json.Unmarshal([]byte(raw), &st) != nil {
		return state{}
	}
	return st
}

func (c *Checker) saveState(st state) error {
	encoded, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return c.store.SetSettings(map[string]string{settingState: string(encoded)})
}

// nextDue is when the next check may run: a day after the last success and
// an hour after the last attempt. A saved time later than now means the
// clock was ahead then and has been corrected: the check is due now rather
// than when the clock catches up with it.
func nextDue(st state, now time.Time) time.Time {
	if st.CheckedAt.After(now) || st.AttemptedAt.After(now) {
		return now
	}
	due := st.CheckedAt.Add(CheckInterval)
	if retry := st.AttemptedAt.Add(RetryInterval); retry.After(due) {
		due = retry
	}
	return due
}

// Notice is the release to show in the main window, or nil: the check is on,
// the last known release is newer than this build, and the user has not
// hidden that version.
func (c *Checker) Notice() *Notice {
	if !c.Enabled() {
		return nil
	}
	st := c.loadState()
	if !IsNewer(c.current, st.Latest) || !ValidReleaseURL(st.URL) {
		return nil
	}
	if dismissed, _ := c.store.GetSetting(SettingDismissed); dismissed == st.Latest {
		return nil
	}
	return &Notice{Version: st.Latest, URL: st.URL}
}

// Status describes the check for Settings → App.
func (c *Checker) Status() Status {
	st := c.loadState()
	status := Status{
		Enabled:          c.Enabled(),
		CurrentVersion:   c.current,
		DevelopmentBuild: !Comparable(c.current),
		LastCheckFailed:  st.Failed,
	}
	if st.Latest != "" && ValidReleaseURL(st.URL) {
		status.LatestVersion = st.Latest
		status.ReleaseURL = st.URL
		status.UpdateAvailable = IsNewer(c.current, st.Latest)
		dismissed, _ := c.store.GetSetting(SettingDismissed)
		status.Dismissed = status.UpdateAvailable && dismissed == st.Latest
	}
	if !st.CheckedAt.IsZero() {
		checked := st.CheckedAt.UTC()
		status.CheckedAt = &checked
	}
	return status
}

// Dismiss hides version's notice (the × in the main window) until a newer
// release comes out.
func (c *Checker) Dismiss(version string) error {
	if _, ok := ParseRelease(version); !ok {
		return fmt.Errorf("not a release version: %q", version)
	}
	if err := c.store.SetSettings(map[string]string{SettingDismissed: version}); err != nil {
		return err
	}
	c.notify()
	return nil
}

// Check asks for the latest release now ("Check now"), or, when onlyIfDue is
// set, only if the daily check is due. It returns ErrDisabled while the check
// is off; a development build makes no request and returns nil.
func (c *Checker) Check(ctx context.Context, onlyIfDue bool) error {
	c.checkMu.Lock()
	defer c.checkMu.Unlock()
	if !c.Enabled() {
		return ErrDisabled
	}
	if !Comparable(c.current) {
		return nil // nothing to compare a release with
	}
	st := c.loadState()
	if now := c.now(); onlyIfDue && now.Before(nextDue(st, now)) {
		return nil
	}
	release, err := c.fetch(ctx)
	st = c.loadState()
	st.AttemptedAt = c.now().UTC()
	if err != nil {
		st.Failed = true
		_ = c.saveState(st)
		if !c.failureLogged {
			c.failureLogged = true
			c.logf("update check: %v (not logged again until a check succeeds)", err)
		}
		return err
	}
	c.failureLogged = false
	st.Failed = false
	st.CheckedAt = st.AttemptedAt
	st.Latest = release.Version
	st.URL = release.URL
	if err := c.saveState(st); err != nil {
		return fmt.Errorf("save update check result: %w", err)
	}
	c.notify()
	return nil
}

// Run checks after the start-up delay and then whenever a check is due,
// until ctx ends. It sleeps while the check is off and wakes on
// EnabledChanged.
func (c *Checker) Run(ctx context.Context) {
	wait := c.startupDelay
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-c.wake:
			timer.Stop()
		}
		wait = c.tick(ctx)
	}
}

// tick runs a due check and returns how long to sleep before the next look.
func (c *Checker) tick(ctx context.Context) time.Duration {
	if !c.Enabled() || !Comparable(c.current) {
		return maxWait
	}
	_ = c.Check(ctx, true)
	now := c.now()
	wait := nextDue(c.loadState(), now).Sub(now)
	if wait < time.Minute {
		wait = time.Minute
	}
	if wait > maxWait {
		wait = maxWait
	}
	return wait
}

var errRealAPIInTest = errors.New("refusing to contact the real GitHub API from a test binary")

type releaseJSON struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func (c *Checker) fetch(ctx context.Context) (Release, error) {
	if c.baseURL == DefaultBaseURL && testing.Testing() {
		return Release{}, errRealAPIInTest
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+latestPath, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("User-Agent", "RubyMUD/"+c.current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("request latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Release{}, fmt.Errorf("latest release: HTTP %d", resp.StatusCode)
	}
	var body releaseJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return Release{}, fmt.Errorf("decode latest release: %w", err)
	}
	if body.Draft || body.Prerelease {
		return Release{}, fmt.Errorf("latest release %q is a draft or pre-release", body.TagName)
	}
	if _, ok := ParseRelease(body.TagName); !ok {
		return Release{}, fmt.Errorf("latest release tag %q is not a version", body.TagName)
	}
	if !ValidReleaseURL(body.HTMLURL) {
		return Release{}, fmt.Errorf("latest release page %q is not a RubyMUD release on github.com", body.HTMLURL)
	}
	return Release{Version: body.TagName, URL: body.HTMLURL}, nil
}

// ValidReleaseURL accepts only a RubyMUD release page on github.com over
// https: the notice must never become a link to anywhere else.
func ValidReleaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.Opaque != "" {
		return false
	}
	if u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "..") || u.RawPath != "" {
		return false
	}
	return strings.HasPrefix(u.Path, releasePagePrefix) && len(u.Path) > len(releasePagePrefix)
}

// TestFeedURL reads TestFeedEnv for a test's fake release feed. It returns ""
// when unset and refuses anything but an http(s) loopback address, so the
// variable cannot redirect a real installation's check elsewhere.
func TestFeedURL(lookup func(string) (string, bool)) (string, error) {
	raw, ok := lookup(TestFeedEnv)
	raw = strings.TrimSpace(raw)
	if !ok || raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %w", TestFeedEnv, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("%s must be a bare http(s) origin", TestFeedEnv)
	}
	host := u.Hostname()
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("%s must be a loopback address", TestFeedEnv)
		}
	}
	return strings.TrimRight(raw, "/"), nil
}
