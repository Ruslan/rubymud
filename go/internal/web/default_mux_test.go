package web

import (
	"net/http"
	_ "net/http/pprof" // registers the profiler on http.DefaultServeMux, as mudhost --pprof's import does
	"strings"
	"testing"
)

// mudhost imports net/http/pprof for --pprof, whose init registers the
// profiler on http.DefaultServeMux. The game's web server must not serve
// that mux: its own router answers /debug/pprof/ like any unknown page.
func TestGameServerDoesNotServeDefaultServeMux(t *testing.T) {
	s, port := serveForHostGuard(t, WebListenerConfig{}, BasicAuth{}, MCPConfig{})
	for _, path := range []string{"/debug/pprof/", "/debug/pprof/goroutine?debug=1", "/debug/pprof/cmdline"} {
		_, body := hostRequest(t, s, port, "127.0.0.1:"+port, http.MethodGet, path, "", nil)
		if strings.Contains(body, "goroutine profile:") || strings.Contains(body, "/debug/pprof/") && strings.Contains(body, "Types of profiles available") {
			t.Fatalf("%s: the game server served the profiler: %.200q", path, body)
		}
	}
}
