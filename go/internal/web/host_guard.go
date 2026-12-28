package web

import (
	"net"
	"net/http"
	"strconv"
	"strings"
)

// DNS rebinding: a page on evil.example can make its own name resolve to
// 127.0.0.1. The browser then treats this server as same-origin with that
// page and sends the page's Host and Origin, both chosen by the attacker, so
// an Origin == Host check cannot tell them apart. The Host header is the one
// thing that still carries the name the browser was pointed at.
//
// So, while the bound listener is loopback-only (the desktop app always; a
// mudhost without Web Access) and the Basic Auth gate is off, the server
// answers only to its own loopback names on its own port: 127.0.0.1 (any
// loopback IP literal), localhost and [::1]. Everything else gets 421 before
// any handler, the boot page (which carries API_TOKEN) included.
//
// The guard stands aside when a credential the rebinding page cannot have
// already protects the request:
//   - the Basic Auth gate is on: browsers keep Basic Auth credentials per
//     origin, so evil.example has none. This is also every non-loopback
//     listener (one cannot start without Web Access) and the documented TLS
//     reverse proxy in front of a loopback listener, which forwards its public
//     Host name;
//   - /mcp with a configured bearer token: the token is not in any page, and
//     MCP still refuses Origin-bearing requests on its own. A tokenless /mcp
//     is covered by the guard as well as by that Origin check.

// setHostGuard is called by Serve with the address actually bound, before
// any request is handled. Servers which are never served (handler-level
// tests) have no guard.
func (s *Server) setHostGuard(addr net.Addr) {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		s.hostGuardPort.Store(nil)
		return
	}
	port := strconv.Itoa(tcpAddr.Port)
	s.hostGuardPort.Store(&port)
}

func (s *Server) hostGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		port := s.hostGuardPort.Load()
		if port == nil || loopbackHostName(r.Host, *port) || s.webAuthRuntime.gateEnabled() {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/mcp" && s.mcpRuntime.snapshotValue().hasToken {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "Misdirected Request: this local server answers only to 127.0.0.1, localhost or [::1] on port "+*port, http.StatusMisdirectedRequest)
	})
}

// LoopbackHostName is loopbackHostName for the other loopback-only listeners
// of the process (mudhost --pprof), which apply the same DNS rebinding rule.
func LoopbackHostName(hostHeader, port string) bool {
	return loopbackHostName(hostHeader, port)
}

// loopbackHostName reports whether a Host header names this loopback
// listener: a loopback IP literal or localhost, on exactly port. A Host
// without a port means the scheme default, 80.
func loopbackHostName(hostHeader, port string) bool {
	host, hostPort, err := net.SplitHostPort(hostHeader)
	if err != nil {
		host, hostPort = hostHeader, "80"
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	if host == "" || hostPort != port {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
