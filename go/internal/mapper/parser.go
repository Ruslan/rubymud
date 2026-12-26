// Package mapper implements the read-only auto-mapper's room-event parser and
// backend position tracker. Everything here is pure logic with no DB or network
// access: the parser runs off the hot path in the session line pipeline, and the
// tracker holds an in-memory index of the active map set.
//
// The room format itself is NOT hardcoded: the exits grammar, the block
// boundaries, the left-column strip and the header rule live in a Profile
// value (profile.go) that the Accumulator takes as a parameter. BuiltinRMUD()
// is the profile matching the RMUD server this mapper was written against.
package mapper

// RoomEvent is the parsed result of one completed room block. It carries the
// header (hint), best-effort description prose (left ASCII-minimap columns
// stripped), and the exits with door markers preserved (e.g. "(N) E S W").
type RoomEvent struct {
	Hint     string `json:"hint"`
	Desc     string `json:"desc"`
	Exits    string `json:"exits"` // canonical "[ Exits: ... ]" inner tokens, e.g. "(N) E S W" or "none"
	Obscured bool   `json:"obscured,omitempty"`
	// Brief marks a room printed with no description at all (RMUD's brief mode,
	// краткий режим): Desc is then UNKNOWN, not empty. The tracker matches such a
	// block by name and exits plus the movement context, and nothing may write
	// its empty Desc over a stored description.
	Brief bool `json:"brief,omitempty"`
	// NoColumn marks a block read without the left column its format always
	// draws in full mode (last_before_stripped; on RMUD, the minimap). Its name
	// and description were found by heuristics (a brief block, or a prompt or
	// chatter the heuristics did not recognise), so the tracker follows it as
	// usual but nothing records it into the map.
	NoColumn bool `json:"no_column,omitempty"`
	// Kxwt is the server's kxwt frame for this room (vnum, area,
	// coordinates), attached by the session when the format reads kxwt and the
	// frame arrived before the block. Detectors never set it.
	Kxwt *KxwtRoom `json:"kxwt,omitempty"`
}

// Recordable reports whether the block may be written into the map as a
// room's text: it shows a description (not Brief) read by the format's own
// column (not NoColumn).
func (ev RoomEvent) Recordable() bool { return !ev.Brief && !ev.NoColumn }

// ParseExits normalizes a raw exits line (already ANSI/CR-stripped) into the
// inner token string, or returns ok=false if the line is not an exits line.
// Returns "none" verbatim for a dead-end, else the space-joined tokens.
//
// This is a package-level convenience wrapper pinned to the builtin RMUD
// profile. It has no production callers — the session drives the accumulator,
// which uses its own profile — and exists so the RMUD exits grammar can be
// exercised directly from tests and a REPL. Anything format-aware should call
// Profile.ParseExits instead.
func ParseExits(stripped string) (inner string, ok bool) {
	return builtinRMUD.ParseExits(stripped)
}
