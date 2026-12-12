package web

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	appi18n "rubymud/go/internal/i18n"
)

// DesktopOpener is how the desktop app's server opens what a browser would
// open in a new tab: its WebView mishandles window.open and target=_blank
// (WebKit on macOS and Linux ignores them, WebView2 on Windows opens a bare
// popup window of its own).
// OpenWindow shows (or focuses, when a window of that name is already open)
// a native window on an absolute same-origin URL; an empty name means a new
// unnamed window. OpenBrowser hands an http(s) URL to the system browser.
type DesktopOpener interface {
	OpenWindow(name, title, url string) error
	OpenBrowser(url string) error
}

// SetDesktopOpener enables POST /api/desktop/open. It must be called before
// the server starts serving, and only takes effect in desktop mode.
func (s *Server) SetDesktopOpener(opener DesktopOpener) {
	s.desktopOpener = opener
}

type desktopOpenRequest struct {
	URL    string `json:"url"`
	Name   string `json:"name"`
	Target string `json:"target"` // "window" (an app page) or "browser"
}

const desktopOpenBodyLimit = 8192

func (s *Server) handleDesktopOpen(w http.ResponseWriter, r *http.Request) {
	if !s.webListener.DesktopMode || s.desktopOpener == nil {
		http.NotFound(w, r)
		return
	}
	if !validateMCPAdminOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, desktopOpenBodyLimit))
	decoder.DisallowUnknownFields()
	var req desktopOpenRequest
	if err := decoder.Decode(&req); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "invalid open request", http.StatusBadRequest)
		return
	}
	origin := "http://" + s.webListener.CurrentAddr
	target, sameOrigin, err := resolveDesktopOpenURL(req.URL, origin)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch req.Target {
	case "window":
		if !sameOrigin {
			http.Error(w, "only RubyMUD pages open in an app window", http.StatusBadRequest)
			return
		}
		err = s.desktopOpener.OpenWindow(req.Name, s.desktopWindowTitle(target), target.String())
	case "browser":
		if sameOrigin {
			// The token must not leave for the system browser; see download_links.go.
			if target, err = s.browserSafeURL(target); err != nil {
				http.Error(w, "could not open: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
		err = s.desktopOpener.OpenBrowser(target.String())
	default:
		http.Error(w, `target must be "window" or "browser"`, http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "could not open: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resolveDesktopOpenURL accepts a same-origin absolute path ("/settings",
// resolved against origin) or an absolute http(s) URL with a host, and
// reports whether the result is on this server's origin. Scheme-relative,
// relative and non-http URLs (javascript:, file:, data:, mailto:) are refused.
func resolveDesktopOpenURL(raw, origin string) (*url.URL, bool, error) {
	errInvalid := errors.New("only http(s) URLs and RubyMUD pages can be opened")
	if raw == "" || strings.ContainsRune(raw, '\\') || hasControlChar(raw) {
		return nil, false, errInvalid
	}
	base, err := url.Parse(origin)
	if err != nil {
		return nil, false, err
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		ref, err := url.Parse(raw)
		if err != nil || ref.Scheme != "" || ref.Host != "" {
			return nil, false, errInvalid
		}
		return base.ResolveReference(ref), true, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" || u.User != nil {
		return nil, false, errInvalid
	}
	return u, u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host), nil
}

func (s *Server) desktopWindowTitle(u *url.URL) string {
	if u.Path == "/settings" || strings.HasPrefix(u.Path, "/settings/") {
		return "RubyMUD — " + appi18n.Message(s.appLanguage(), appi18n.DesktopWindowSettings, nil)
	}
	return "RubyMUD"
}

// hasControlChar reports whether s holds an ASCII control character
// (\x00-\x1f or DEL): none belongs in a URL or path the server hands on.
func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
