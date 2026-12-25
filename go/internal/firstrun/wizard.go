package firstrun

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/mapref"
	"rubymud/go/internal/storage"
)

// Limits of the own-server form. The name names the session and its profile.
const (
	MaxNameRunes          = 64
	MaxHostBytes          = 253 // a DNS name
	MaxInitialCommandsLen = 4096
)

// Choice is what the first-run wizard sends: a preset name or Custom, the
// interface language (auto, en or ru: the wizard sends auto when the player
// keeps the system language), and for Custom the server.
type Choice struct {
	Preset   string  `json:"preset"`
	Language string  `json:"language"`
	Server   *Server `json:"server,omitempty"`
}

// Server is the wizard's own-server form.
type Server struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Port int    `json:"port"`
	// InitialCommands are sent after connecting, one per line. Stored as
	// typed, in plain text (the wizard says so).
	InitialCommands string `json:"initial_commands"`
	MCCP            bool   `json:"mccp"`
	// MapperFormat is "" (the default room format, or the host's own per
	// mapref.DefaultFormatForHost) or "builtin:<key>".
	MapperFormat string `json:"mapper_format"`
}

// ErrDone means first-run setup was already done (or skipped) for this
// database: nothing was written.
var ErrDone = errors.New("first-run setup is already done")

// InputError is a refused choice: Field names the form field, Code says why
// (a stable token the UI translates).
type InputError struct {
	Field string
	Code  string
}

func (e *InputError) Error() string { return fmt.Sprintf("first-run %s: %s", e.Field, e.Code) }

func inputError(field, code string) error { return &InputError{Field: field, Code: code} }

// Pending reports whether the first-run wizard should be offered: no marker
// yet and a fresh database (no sessions, no profiles).
func Pending(store *storage.Store) (bool, error) {
	return store.FirstRunPending(MarkerSetting)
}

// SkipIfUsed marks a database that is already in use (sessions or profiles,
// no marker) as done, so it never gets the wizard, even if emptied later.
func SkipIfUsed(store *storage.Store) (bool, error) {
	return store.SkipFirstRunIfUsed(MarkerSetting)
}

// Apply validates choice and applies it in one transaction. It returns an
// *InputError for a refused choice and ErrDone when setup was already done.
func Apply(store *storage.Store, choice Choice) error {
	setup, marker, err := choice.build()
	if err != nil {
		return err
	}
	applied, err := store.ApplyFirstRun(MarkerSetting, marker, setup)
	if err != nil {
		return fmt.Errorf("first-run %q: %w", marker, err)
	}
	if !applied {
		return ErrDone
	}
	return nil
}

// build turns a valid choice into the setup and the marker value.
func (c Choice) build() (storage.FirstRunSetup, string, error) {
	language, ok := appi18n.ParseLanguageSetting(c.Language)
	if !ok {
		return storage.FirstRunSetup{}, "", inputError("language", "invalid_language")
	}
	var setup storage.FirstRunSetup
	marker := c.Preset
	if c.Preset == Custom {
		if c.Server == nil {
			return setup, "", inputError("server", "server_required")
		}
		session, err := c.Server.session()
		if err != nil {
			return setup, "", err
		}
		setup = storage.FirstRunSetup{
			Settings: map[string]string{},
			// The session's own profile, as a session created in Settings gets.
			Profiles: []storage.FirstRunProfile{{Name: session.Name}},
			Sessions: []storage.FirstRunSession{session},
		}
	} else {
		known := false
		for _, name := range PresetNames() {
			known = known || name == c.Preset
		}
		if !known {
			return setup, "", inputError("preset", "unknown_preset")
		}
		p, err := LoadPreset(c.Preset)
		if err != nil {
			return setup, "", err
		}
		if setup, err = p.setup(); err != nil {
			return setup, "", err
		}
	}
	// The language picked at the top of the wizard wins over a preset's.
	setup.Settings[LanguageSetting] = language
	return setup, marker, nil
}

func (s Server) session() (storage.FirstRunSession, error) {
	name := strings.TrimSpace(s.Name)
	switch {
	case name == "":
		return storage.FirstRunSession{}, inputError("name", "name_required")
	case utf8.RuneCountInString(name) > MaxNameRunes:
		return storage.FirstRunSession{}, inputError("name", "name_too_long")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return storage.FirstRunSession{}, inputError("name", "name_invalid")
	}
	host := strings.TrimSpace(s.Host)
	if host == "" {
		return storage.FirstRunSession{}, inputError("host", "host_required")
	}
	host, problem := checkHost(host)
	if problem != "" {
		return storage.FirstRunSession{}, inputError("host", problem)
	}
	if s.Port < 1 || s.Port > 65535 {
		return storage.FirstRunSession{}, inputError("port", "port_range")
	}
	commands := normalizeCommands(s.InitialCommands)
	if len(commands) > MaxInitialCommandsLen {
		return storage.FirstRunSession{}, inputError("initial_commands", "commands_too_long")
	}
	format := strings.TrimSpace(s.MapperFormat)
	if format == "" {
		// No pick sent: a server with a known room format gets it, any other
		// host the default (stored NULL).
		format = mapref.DefaultFormatForHost(host)
	}
	if format != "" {
		kind, key, _, ok := mapref.ParseFormatRef(format)
		if !ok || kind != mapref.RefBuiltin || !registeredDetector(key) {
			return storage.FirstRunSession{}, inputError("mapper_format", "format_unknown")
		}
		format = mapref.BuiltinRef(key)
	}
	return storage.FirstRunSession{
		Name: name, Host: host, Port: s.Port, MCCP: s.MCCP,
		InitialCommands: commands, MapperFormat: format,
		Profiles: []string{name},
	}, nil
}

// checkHost accepts a host name, an IPv4 address or an IPv6 address (bare
// or in brackets, with an optional zone) without a port or scheme. It returns
// the host to store, an IPv6 address in brackets because the session dials
// "host:port", or the error code: host_has_port for "name:4000" (the port has
// a field of its own), host_invalid for anything else it refuses.
func checkHost(host string) (string, string) {
	if len(host) > MaxHostBytes {
		return "", "host_invalid"
	}
	if strings.ContainsAny(host, ":[]") {
		if addr, ok := ipv6Host(host); ok {
			if stored := "[" + addr.String() + "]"; len(stored) <= MaxHostBytes {
				return stored, ""
			}
			return "", "host_invalid"
		}
		if i := strings.LastIndexByte(host, ':'); i > 0 && allDigits(host[i+1:]) {
			if before := host[:i]; validHostName(before) || isBracketedIPv6(before) {
				return "", "host_has_port"
			}
		}
		return "", "host_invalid"
	}
	if !validHostName(host) {
		return "", "host_invalid"
	}
	return host, ""
}

// validHostName accepts a host name or an IPv4 address: letters, digits,
// dots and hyphens, not starting with a dot or a hyphen.
func validHostName(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
		default:
			return false
		}
	}
	return !strings.HasPrefix(host, ".") && !strings.HasPrefix(host, "-")
}

// ipv6Host parses an IPv6 address, bare or in brackets.
func ipv6Host(host string) (netip.Addr, bool) {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is6() {
		return netip.Addr{}, false
	}
	return addr, true
}

func isBracketedIPv6(host string) bool {
	_, ok := ipv6Host(host)
	return ok && strings.HasPrefix(host, "[")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// normalizeCommands keeps one command per line with \n line ends and drops
// trailing blank lines.
func normalizeCommands(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	return strings.TrimRight(raw, "\n \t")
}

func registeredDetector(key string) bool {
	for _, info := range mapper.DetectorInfos() {
		if info.Key == key {
			return true
		}
	}
	return false
}
