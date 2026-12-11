package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// A download the desktop app hands to the system browser (log export) must
// not carry the long-lived API token: the URL ends up in the `open`/xdg-open
// command line, the browser's history and its sync. The server instead mints
// a one-time link: ?dl=<nonce>, valid for downloadLinkTTL, for exactly one
// GET of exactly that path and query.

const (
	downloadLinkParam = "dl"
	downloadLinkTTL   = 60 * time.Second
)

type downloadLink struct {
	request string // canonical path?query the link authorizes
	expires time.Time
}

// downloadLinkStore is usable as a zero value.
type downloadLinkStore struct {
	mu    sync.Mutex
	links map[string]downloadLink
	now   func() time.Time // test seam; nil means time.Now
}

func (d *downloadLinkStore) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// canonicalDownloadRequest is the request a link is bound to: the path and
// the query without the credentials (token, dl), in sorted encoding.
func canonicalDownloadRequest(u *url.URL) string {
	query := u.Query()
	query.Del("token")
	query.Del(downloadLinkParam)
	return u.EscapedPath() + "?" + query.Encode()
}

// mint returns a fresh nonce for the request u names.
func (d *downloadLinkStore) mint(u *url.URL) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(raw)
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clock()
	if d.links == nil {
		d.links = make(map[string]downloadLink)
	}
	for key, link := range d.links {
		if !now.Before(link.expires) {
			delete(d.links, key)
		}
	}
	d.links[nonce] = downloadLink{request: canonicalDownloadRequest(u), expires: now.Add(downloadLinkTTL)}
	return nonce, nil
}

// consume reports whether r is a GET carrying a live link for exactly this
// request. A presented nonce is spent whether or not it matches, so a link
// cannot be probed or replayed.
func (d *downloadLinkStore) consume(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	nonce := r.URL.Query().Get(downloadLinkParam)
	if nonce == "" {
		return false
	}
	d.mu.Lock()
	link, ok := d.links[nonce]
	delete(d.links, nonce)
	now := d.clock()
	d.mu.Unlock()
	if !ok || !now.Before(link.expires) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(link.request), []byte(canonicalDownloadRequest(r.URL))) == 1
}

// browserSafeURL rewrites a same-origin URL before it leaves for the system
// browser: the API token is removed, and an API request gets a one-time link
// in its place.
func (s *Server) browserSafeURL(u *url.URL) (*url.URL, error) {
	out := *u
	query := out.Query()
	query.Del("token")
	query.Del(downloadLinkParam)
	if strings.HasPrefix(out.Path, "/api/") {
		nonce, err := s.downloadLinks.mint(&out)
		if err != nil {
			return nil, err
		}
		query.Set(downloadLinkParam, nonce)
	}
	out.RawQuery = query.Encode()
	return &out, nil
}
