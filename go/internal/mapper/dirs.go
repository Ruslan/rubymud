package mapper

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Direction letters (canonical). This is the map coordinate contract:
//   X axis = North/South: N = x-1, S = x+1
//   Y axis = West/East:   W = y-1, E = y+1
//   L (level):            U = l+1, D = l-1
//   Diagonals:            NE = (x-1, y+1), NW = (x-1, y-1),
//                         SE = (x+1, y+1), SW = (x+1, y-1)
//
// A DIAGONAL IS ITS OWN EDGE. NE is never derived from N then E (on a real mud
// they often lead to different rooms); its grid delta is only where a newly
// recorded room is placed, exactly as for a cardinal step, and a diagonal that
// lands on a cell another room holds is the same layout collision a cardinal
// step meets. Diagonals are opt-in: a room has one only when its own exits say
// so (no permissive fallback, see storage.RoomExitsInDir), and a movement
// vocabulary steps diagonally only when it lists diagonal words.

// dirOrder is the canonical iteration order over direction letters, used
// wherever deterministic behavior matters (neighbor search, BFS) instead of Go
// map iteration order. The diagonals come LAST so the order of the six
// original directions — and every tie-break a six-direction map ever had —
// is unchanged. A direction's position here is also its ch bit (chBitOrder).
var dirOrder = []string{"N", "S", "E", "W", "U", "D", "NE", "NW", "SE", "SW"}

// IsDiagonal reports whether a canonical direction is one of NE/NW/SE/SW.
func IsDiagonal(dir string) bool {
	switch dir {
	case "NE", "NW", "SE", "SW":
		return true
	}
	return false
}

// DirOrder returns the canonical direction codes in canonical order.
func DirOrder() []string { return append([]string(nil), dirOrder...) }

// diagonalWords is what a route sends for a diagonal the session's vocabulary
// does not name: the full English word, never the two-letter code — the
// client's speedwalk expands an input made only of direction letters, so "ne"
// would leave as "n" and "e".
var diagonalWords = map[string]string{"NE": "northeast", "NW": "northwest", "SE": "southeast", "SW": "southwest"}

// Delta is the (dx,dy,dl) grid step for a canonical direction letter.
type Delta struct{ DX, DY, DL int }

// dirDelta maps a canonical direction letter to its grid step.
var dirDelta = map[string]Delta{
	"N": {-1, 0, 0},
	"S": {1, 0, 0},
	"W": {0, -1, 0},
	"E": {0, 1, 0},
	"U": {0, 0, 1},
	"D": {0, 0, -1},
	// Layout hints only; see the coordinate contract above.
	"NE": {-1, 1, 0},
	"NW": {-1, -1, 0},
	"SE": {1, 1, 0},
	"SW": {1, -1, 0},
}

// DirDelta returns the grid step for a canonical direction letter and whether it
// is a known direction.
func DirDelta(dir string) (Delta, bool) {
	d, ok := dirDelta[dir]
	return d, ok
}

// oppositeDir maps a direction letter to its reverse (for edge reverse-
// consistency: an edge A→B in dir d means B is entered from direction
// opposite(d)).
var oppositeDir = map[string]string{
	"N": "S", "S": "N", "E": "W", "W": "E", "U": "D", "D": "U",
	"NE": "SW", "SW": "NE", "NW": "SE", "SE": "NW",
}

// OppositeDir returns the reverse of a canonical direction letter.
func OppositeDir(dir string) string { return oppositeDir[dir] }

// defaultMoveCommands is the movement vocabulary of a room format that names
// none of its own (ProfileSpec.MoveCommands absent): every format stored before
// the field existed, and the zero Profile. It is the table the mapper used for
// every mud until the vocabulary moved into the format — Russian and English
// words alike — so such a format keeps exactly the behaviour it had. The first
// word of each direction is the command a route sends for it (the English
// letter, as routes always did).
//
// It is also the vocabulary of IMPORTED seam commands ("на восток" in a .mm2
// map, see seamDir): those are words of the map file, not of the server the
// session is connected to.
//
// This is the only list of movement COMMANDS in the Go code: builtin formats
// state theirs in their spec, and nothing else may restate one. (dirWordRU in
// path.go is not one: it renders a direction as the ARGUMENT of a door command,
// the "{dir}" of ProfileSpec.DoorOpen, and is reached only through a template
// that asks for it.)
var defaultMoveCommands = map[string][]string{
	"N": {"n", "с", "север", "north"},
	"S": {"s", "ю", "юг", "south"},
	"E": {"e", "в", "восток", "east"},
	"W": {"w", "з", "запад", "west"},
	"U": {"u", "вв", "вверх", "подняться", "up"},
	"D": {"d", "вн", "вниз", "опуститься", "down"},
}

// DefaultMoveCommands returns a copy of the default movement vocabulary.
func DefaultMoveCommands() map[string][]string { return cloneMoveCommands(defaultMoveCommands) }

func cloneMoveCommands(m map[string][]string) map[string][]string {
	if m == nil {
		return nil
	}
	out := make(map[string][]string, len(m))
	for dir, words := range m {
		out[dir] = append([]string(nil), words...)
	}
	return out
}

// Bounds of an explicit movement vocabulary: one map lookup per command either
// way, but a stored profile should not grow without limit.
const (
	maxMoveWordsPerDir = 16
	maxMoveWordRunes   = 32
)

// MoveTable is a compiled movement vocabulary: which single-word commands are a
// step in which direction, and which command a route sends for each direction.
// Immutable once compiled; safe to share between goroutines.
type MoveTable struct {
	dirOf map[string]string // lowercased word -> canonical letter
	step  map[string]string // canonical letter -> the word a route sends
}

// compileMoveCommands validates a vocabulary: the six canonical directions,
// each with at least one word, and optionally the diagonals NE/NW/SE/SW (a
// mud that has them lists them; an absent or empty diagonal means "this mud has
// no such step"); a word is one token (a step is a bare direction, see
// MoveDir), compared lowercased and trimmed, and names one direction only.
func compileMoveCommands(spec map[string][]string) (*MoveTable, error) {
	t := &MoveTable{dirOf: map[string]string{}, step: map[string]string{}}
	for dir := range spec {
		if _, ok := dirDelta[dir]; !ok {
			return nil, fmt.Errorf("movement commands: %q is not one of N/S/E/W/U/D/NE/NW/SE/SW", dir)
		}
	}
	for _, dir := range dirOrder {
		words := spec[dir]
		if len(words) == 0 {
			if IsDiagonal(dir) {
				continue
			}
			return nil, fmt.Errorf("movement commands: %s has no command; every direction needs at least one (the first is what a route sends)", dir)
		}
		if len(words) > maxMoveWordsPerDir {
			return nil, fmt.Errorf("movement commands: at most %d commands per direction", maxMoveWordsPerDir)
		}
		for i, configured := range words {
			word := strings.ToLower(strings.TrimSpace(configured))
			if word == "" {
				return nil, fmt.Errorf("movement commands: %s has an empty command", dir)
			}
			if strings.ContainsAny(word, " \t\r\n\x00") {
				return nil, fmt.Errorf("movement command %q must be one word: a step is a bare direction, a multi-word command is never one", word)
			}
			if utf8.RuneCountInString(word) > maxMoveWordRunes {
				return nil, fmt.Errorf("movement command %q is longer than %d characters", word, maxMoveWordRunes)
			}
			if other, dup := t.dirOf[word]; dup {
				if other == dir {
					return nil, fmt.Errorf("movement command %q is listed twice for %s", word, dir)
				}
				return nil, fmt.Errorf("movement command %q is listed for both %s and %s", word, other, dir)
			}
			t.dirOf[word] = dir
			if i == 0 {
				t.step[dir] = word
			}
		}
	}
	return t, nil
}

var defaultMoves = func() *MoveTable {
	t, err := compileMoveCommands(defaultMoveCommands)
	if err != nil {
		panic(err)
	}
	return t
}()

// DefaultMoves is the compiled default vocabulary (see defaultMoveCommands).
func DefaultMoves() *MoveTable { return defaultMoves }

// MoveDir returns the canonical direction letter for a single command token, or
// ("", false) if the token is not a movement command of this vocabulary. The
// token is matched case-insensitively and whitespace-trimmed. Only a bare
// direction command counts — a multi-word command (e.g. "открыть дверь") is not
// a move. A nil table is the default vocabulary.
//
// TWO CONSEQUENCES FOR THE HAND-DRAWN EDGE ATTRIBUTES (migration 018), both of
// them properties of this function and worth naming where it lives:
//
//  1. KNOWN LIMITATION, accepted. A traversal phrase ("двигать ящик") contains a
//     space, so it is not a move and never enters the tracker's pending queue. The
//     step is then resolved by the neighbour search instead of by dead reckoning,
//     which is strictly weaker: where two neighbours match the arriving room block
//     the tracker holds 🟡 (or 🔴) on a step a plain direction would have confirmed
//     🟢. Nothing here is wrong — the queue is fed from commands, and a phrase is
//     not a direction — but the position is less certain on a phrase edge than on
//     an ordinary one. Closing it means teaching the outgoing-command observer to
//     ask the index whether a command is a phrase on some edge leaving the current
//     cell; that is a tracker change, not a parsing one, and is deliberately not in
//     this tracker path.
//
//  2. NOT a limitation — a hole, and it is CLOSED at the write surfaces. The
//     mirror case is worse than (1): a one-word phrase or opening command that IS a
//     direction word ("вверх", "u") would be pushed onto the queue as a PHANTOM
//     STEP when the route emits it, moving the tracker's idea of where the player
//     is. That corrupts the position rather than merely weakening it, so
//     web.validateEdgeCommand refuses such a value on both write paths (REST and
//     MCP), asking the session's own vocabulary — a phrase that is a direction is
//     expressible as the direction anyway. The check lives there and not in
//     storage because storage cannot import this package (mapper already imports
//     storage), and restating a word table there is precisely the drift the
//     single table exists to prevent.
func (t *MoveTable) MoveDir(cmd string) (string, bool) {
	if t == nil {
		t = defaultMoves
	}
	tok := strings.ToLower(strings.TrimSpace(cmd))
	if tok == "" || strings.ContainsAny(tok, " \t") {
		return "", false
	}
	d, ok := t.dirOf[tok]
	return d, ok
}

// StepCommand is the command a route sends for a canonical direction letter
// (the first word the vocabulary lists for it), or "" for an unknown letter.
// A diagonal the vocabulary does not name falls back to its full English word
// (see diagonalWords). A nil table is the default vocabulary.
func (t *MoveTable) StepCommand(dir string) string {
	if t == nil {
		t = defaultMoves
	}
	dir = strings.ToUpper(dir)
	if word, ok := t.step[dir]; ok {
		return word
	}
	return diagonalWords[dir]
}

// Words is every movement word of this vocabulary, lowercased and sorted. A
// nil table is the default vocabulary.
func (t *MoveTable) Words() []string {
	if t == nil {
		t = defaultMoves
	}
	out := make([]string, 0, len(t.dirOf))
	for word := range t.dirOf {
		out = append(out, word)
	}
	sort.Strings(out)
	return out
}

// HasDiagonals reports whether this vocabulary names any diagonal step.
func (t *MoveTable) HasDiagonals() bool {
	if t == nil {
		return false
	}
	for _, dir := range dirOrder[6:] {
		if _, ok := t.step[dir]; ok {
			return true
		}
	}
	return false
}

// Has reports whether this vocabulary names a step in dir (a canonical
// letter): the six directions always, a diagonal only when the format lists
// it. A nil table is the default vocabulary.
func (t *MoveTable) Has(dir string) bool {
	if t == nil {
		t = defaultMoves
	}
	_, ok := t.step[strings.ToUpper(strings.TrimSpace(dir))]
	return ok
}

// Directions lists the steps this vocabulary names, in canonical order.
func (t *MoveTable) Directions() []string {
	out := make([]string, 0, len(dirOrder))
	for _, dir := range dirOrder {
		if t.Has(dir) {
			out = append(out, dir)
		}
	}
	return out
}
