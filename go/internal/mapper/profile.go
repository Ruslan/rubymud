package mapper

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"rubymud/go/internal/mapimport"
)

// ---------------------------------------------------------------------------
// Room-format profile: declarative input and its compiled runtime form.
//
// The room-block detector used to bake ONE mud's format into the code: the
// "[ Exits: ]" regex, the "[ Exits:" hot-path guard, the ASCII left-column
// glyph set, the "header = last non-column line before the first column line"
// rule and the "scan back to a blank line, cap 32" block rule. Those four
// concerns now live in a Profile value that the Accumulator takes as a
// parameter.
//
// The split is deliberate:
//
//   - ProfileSpec is PURE DATA (strings, ints, enums) with JSON tags. It is what
//     the persistence layer stores in SQLite and edits in the settings UI. It holds
//     no regexes and no derived state, so it round-trips through JSON unchanged.
//   - Profile is the COMPILED form: regexes and glyph lookup tables are built
//     once, at construction, and never rebuilt per line. The accumulator only
//     ever reads a Profile.
//
// Vocabulary: this package says "left column" throughout for the strippable
// left-hand region of a body line. On RMUD that column happens to be an ASCII
// minimap, but the rules are format-agnostic, so only RMUD-specific identifiers
// (RMUDGlyphs, RMUDSpec) mention the minimap.
//
// Nothing here touches the DB, the network, or the session. This package adds no
// persistence, no endpoints and no UI — only the parameterization.
// ---------------------------------------------------------------------------

// StripMode selects how the left column is removed from a body line before the
// prose is collected into the description.
type StripMode string

const (
	// StripGreedy removes the leading maximal run of glyph chars with NO minimum
	// length. This is the historical RMUD behaviour and it is lossy: a body line
	// that happens to start with a single glyph char loses that char (see
	// TestStripModes and the `v` hazard documented there).
	StripGreedy StripMode = "greedy"
	// StripMinRun is StripGreedy gated on a minimum run length: the leading glyph
	// run is removed only when it is at least MinRun runes long. A run shorter
	// than MinRun is left alone (the line is still space-trimmed).
	StripMinRun StripMode = "min_run"
	// StripFixedWidth cuts the line at a fixed rune column (Width) and trims.
	// A line of Width runes or fewer collapses to "".
	StripFixedWidth StripMode = "fixed_width"
)

// HeaderRule selects how the room name is picked out of a collected block.
type HeaderRule string

const (
	// HeaderLastBeforeStripped is the RMUD rule: the header is the last line that
	// does NOT carry a left column, immediately preceding the first line that
	// does. This exists so a movement preamble above the name ("Вы последовали за
	// … на север.") is excluded from the block. A block with no column line at
	// all is a room in brief mode or prose printed without a map; see
	// headerWithoutColumn for how the name is found there.
	HeaderLastBeforeStripped HeaderRule = "last_before_stripped"
	// HeaderFirst takes the first non-blank line of the block as the header.
	// Typical for servers that print no left column.
	HeaderFirst HeaderRule = "first"
	// HeaderANSIDelimited takes the text between one configured SGR sequence and
	// the next ANSI escape. It covers servers where colour is the only reliable
	// room-name marker.
	HeaderANSIDelimited HeaderRule = "ansi_delimited"
)

// BlockStop is one stop condition for the backward scan that reconstructs a
// block when the exits line arrives.
type BlockStop string

const (
	// StopBlank stops the scan at a blank (whitespace-only) line. The blank line
	// itself is not part of the block. RMUD depends on this: without it the scan
	// reaches back through blank separators into unrelated output.
	StopBlank BlockStop = "blank"
	// StopPrompt stops the scan at a line matching the profile's prompt regex.
	// The prompt line itself is not part of the block. This is the ONLY use of
	// the prompt in this profile model — it is not a room trigger and there is no
	// telnet-GA handling and no 3-tier prompt cascade here.
	StopPrompt BlockStop = "prompt"
	// StopMaxLines is INFORMATIONAL ONLY. Block.MaxLines is always applied: it
	// sizes and caps the accumulator's ring, so a block can never exceed it
	// whether or not this stop is listed. Listing it documents intent; omitting
	// it changes nothing. It exists so the spec reads as a complete ordered set
	// of boundaries rather than hiding one of them in the ring implementation.
	StopMaxLines BlockStop = "max_lines"
)

// TortillaPromptPattern is the "universal prompt" fallback pattern from the
// tortilla client: two or more "<number><stat-letter> " groups followed by an
// optional compass/door tail and a ">". Shipped as a named preset so a profile
// can opt in, and DELIBERATELY NOT enabled in BuiltinRMUD — RMUD's block
// boundary is the blank line, and turning the prompt on there would add a
// second boundary that could truncate blocks (and so drift fingerprints).
const TortillaPromptPattern = `(?:[0-9]+[HMVXCжэбом] +){2,}.*[СЮЗВПОv^()]*>`

// RMUDGlyphs is the RMUD left-column (ASCII minimap) glyph set: room cells
// [ ] [*] [^] [v], corridor connectors - | _, empty-cell dots, and the space
// that separates the column from the prose.
const RMUDGlyphs = `[]*^v.|_- `

// ExitsRule is one independently guarded exits-line grammar. Keeping the guard
// beside its regex lets a profile support several server wordings without
// putting a broad common prefix (or every incoming line) on the regex hot path.
type ExitsRule struct {
	Guard   string `json:"guard"`
	Pattern string `json:"pattern"`
}

// maxExitsAlternatives bounds work in LooksLikeExits: every incoming line
// checks the primary guard plus every alternative guard. Eight alternates leave
// room for substantially more wording variants than the built-in Diku profile's
// three while keeping a user-supplied profile from stretching that hot path.
const maxExitsAlternatives = 8

// ExitsSpec describes how the block-completing exits line is recognized.
type ExitsSpec struct {
	// Guard is the cheap literal prefix tested on EVERY incoming line before any
	// regex work. It must be a literal prefix of every line Pattern can match
	// (after space-trimming) or exits lines are missed, and it must not be empty
	// or every line pays the regex (AGENTS.md #3). Compile enforces both as far
	// as it can — see checkGuardMatchesPattern.
	Guard string `json:"guard"`
	// Pattern is the full-line exits regex. Its first capture group is the
	// token list. An optional second group lists doors printed apart from the
	// exits (Alter Aeon's "[Exits: north ] [Doors: east ]" with autodoor on):
	// each of its tokens joins the list as a door, "(east)", so a door is an
	// exit as it is in RMUD's "(E)". A doors group may only hold direction
	// words.
	Pattern string `json:"pattern"`
	// Alt holds additional guard+pattern pairs in matching order. The primary
	// pair above remains required for backward-compatible stored JSON; omitempty
	// keeps every existing one-rule profile byte-for-byte in the old shape.
	Alt []ExitsRule `json:"alt,omitempty"`
	// NoneToken is the canonical dead-end token, returned verbatim both when the
	// capture is empty and when it case-insensitively equals this token.
	NoneToken string `json:"none_token"`
	// KnownTokens, when true, accepts a matched line only if its tokens read as
	// exits: direction words ("east", "ne", "northeast", a door's "(west)"),
	// the none token, and at most three plain lower-case words that name
	// something to enter ("[Exits: north west tree ]"; such a word stays in the
	// exits text, where the map shows it, and never becomes a direction). Alter
	// Aeon's in-game help prints "[Exits: <directions> ]", and prose such as
	// "north and south" uses common English words; neither becomes a room.
	// Absent (every format stored before the field existed, RMUD) keeps the
	// capture as is. Checked only after the pattern matched, never on the
	// per-line guard.
	KnownTokens bool `json:"known_tokens,omitempty"`
}

// StripSpec describes the per-line left-column removal.
type StripSpec struct {
	Mode StripMode `json:"mode"`
	// Glyphs is the left-column character set, as data. It is NOT strip-only:
	// StripGreedy and StripMinRun use it to size the run they cut, and
	// HeaderLastBeforeStripped uses it (via HasLeftColumn) to locate the room
	// name, for EVERY strip mode. So it is required whenever either of those
	// applies — including under StripFixedWidth, which ignores it when cutting
	// but still needs it for the header rule. Compile enforces both halves.
	Glyphs string `json:"glyphs"`
	// MinRun is the minimum glyph-run length (in runes) for StripMinRun.
	MinRun int `json:"min_run,omitempty"`
	// Width is the cut column (in runes) for StripFixedWidth.
	Width int `json:"width,omitempty"`
}

// BlockSpec describes how far back the reconstruction scan goes.
type BlockSpec struct {
	// Stops is the ordered set of stop conditions; the first one that fires ends
	// the scan. Order is preserved so a future profile consumer can attach differing
	// include/exclude semantics per stop without changing the shape.
	Stops []BlockStop `json:"stops"`
	// MaxLines bounds the accumulator's ring and therefore every block. It is
	// ALWAYS applied — see StopMaxLines.
	MaxLines int `json:"max_lines"`
	// DescBlankRun, when > 0, ends the room DESCRIPTION at the first run of at
	// least this many consecutive blank lines after the room name: what follows
	// (objects, creatures, players — the room's contents) is part of the block
	// but not of the description, so it never reaches the fingerprint. It exists
	// for servers that print the exits line AFTER the contents (Alter Aeon:
	// description, two blank lines, contents, exits), where no backward stop can
	// separate the two. A shorter run (a single blank line inside a long
	// description) is skipped, as blank lines always are. Zero (absent, as in
	// every format stored before the field existed) keeps the whole body as the
	// description. It needs a block that can hold blank lines, i.e. no StopBlank.
	DescBlankRun int `json:"desc_blank_run,omitempty"`
	// ContentSGR, when set, ends the description at the first body line DRAWN
	// in one of these colours — the colour a server gives what is not the
	// room's description: objects, creatures, a time-of-day line. Colours are
	// compared as normalised states (see sgrState): attributes are a set
	// ("33;1" is "1;33"), resets and off codes cancel what came before
	// ("\x1b[0m\x1b[35m" is "35", "\x1b[1m\x1b[22m\x1b[33m" is "33"), the 0 of
	// an extended colour is a colour, and a leading non-SGR CSI ("\x1b[K") is
	// skipped. A line counts when both the colour it opens with and the colour
	// of its last visible character are entries: a wrapped description line
	// that merely starts with a highlighted word ends in the description's
	// colour and stays description. Compared against the raw line only. This
	// is the robust rule where the blank lines around the contents vary
	// (Alter Aeon).
	ContentSGR []string `json:"content_sgr,omitempty"`
	// IgnoreLines are regexps matched against a body line (escapes removed,
	// spaces trimmed). A matching line is left out of the description and does
	// not end it: lines a server inserts into room text now and then (a
	// weather or time-of-day message without a colour of its own) must not
	// change a room's identity. Absent keeps every line.
	IgnoreLines []string `json:"ignore_lines,omitempty"`
	// ParenAsides leaves out of the description a parenthesised aside: a line
	// that is wholly "( … )", or a paragraph that opens with "(" (after a blank
	// line or a finished sentence) and closes with ")" within a few lines. Alter
	// Aeon adds such help paragraphs to some rooms for new players. An opening
	// parenthesis that never closes stays description.
	ParenAsides bool `json:"paren_asides,omitempty"`
}

// HeaderSpec describes how the room name is located inside a block.
type HeaderSpec struct {
	Rule HeaderRule `json:"rule"`
	// ColumnRun is how many leading glyph runes make a line "column-prefixed"
	// for HeaderLastBeforeStripped. RMUD uses 2.
	ColumnRun int `json:"column_run,omitempty"`
	// ANSIStart is the SGR parameter list without CSI and the final m, for
	// example "1;36" or "38;5;45". Used only by HeaderANSIDelimited.
	ANSIStart string `json:"ansi_start,omitempty"`
	// ANSILineStart narrows HeaderANSIDelimited to a line that OPENS with the
	// start colour, and then the name is the WHOLE visible line, escapes
	// removed and trimmed: colour changes inside it do not end it (Alter Aeon
	// prints "\x1b[1mRoom name" and resets on the next line, and a shop's name
	// line highlights a command word and ends in " - http://…/shops/N" in
	// another colour; that address is kept in the name, since it is the same
	// on every visit and keeps the fingerprint stable). The opening colour is read as the same normalised state
	// ContentSGR uses, so "\x1b[37m\x1b[0m\x1b[1m" opens with "1" and a bold
	// yellow "\x1b[1m\x1b[33m" line does not. The
	// same colour inside a line — a bold word in an object line — is never a
	// room name. False (absent) keeps the original rule: anywhere in the line,
	// closed by the next escape.
	ANSILineStart bool `json:"ansi_line_start,omitempty"`
	// Skip are regexps matched against a block line (escapes removed, spaces
	// trimmed) that is never the room name, whatever its colour: a line a
	// server prints before the name ("You have left <town>." on Alter Aeon).
	// Absent skips nothing. Independently of it, under ANSILineStart a run of
	// lines opening with the start colour, where the earlier ones close a
	// sentence, names the room after the last of them.
	Skip []string `json:"skip,omitempty"`
}

// ScanDirectionSpec identifies one server-authored line in the response to a
// mapper probe. Dir is a canonical mapper direction (the six letters or a
// diagonal); Prefix is compared after trimming the incoming line's surrounding
// whitespace. A prefix that ends in a letter or digit must end a WORD in the
// line ("North" matches "North 1 - ..." but not "Northeast 1 - ..."), so
// prefixes like "North" and "Northeast" can be configured side by side; the
// longest matching prefix wins.
type ScanDirectionSpec struct {
	Dir    string `json:"dir"`
	Prefix string `json:"prefix"`
}

// ScanSpec is optional. When present, map recording may send Command once for a
// confirmed frontier room and collect only the bounded direction lines below.
// The captured text is ephemeral UI context, never room identity or map data.
// Every line of a direction is collected (a server that prints one line per
// thing it sees repeats the direction).
type ScanSpec struct {
	Command    string              `json:"command"`
	Directions []ScanDirectionSpec `json:"directions"`
	// DistancePattern, when set, is a regex with exactly one capture group
	// matched against the text after the direction prefix: the capture is how
	// far away the thing is ("Northeast 1 - an old man" with `^(\d+)\s*-\s*`).
	// Only distance 1 is the neighbouring room the hint is about; a farther line
	// (or one the pattern does not match) is still part of the reply but gives
	// no hint. The hint text is what follows the pattern's match. Absent (every
	// format stored before the field existed): the whole remainder is the hint.
	DistancePattern string `json:"distance_pattern,omitempty"`
	// NearDirections are the prefixes of a second reply form whose lines always
	// describe the neighbouring room — Alter Aeon's short-range
	// "(east) The cave mouth opens up onto a grotto." next to its outdoor
	// "Northeast 1 - a tall fir tree". DistancePattern is never applied to them
	// and the whole remainder is the hint. A direction may appear both here and
	// in Directions; prefixes are unique across both lists.
	NearDirections []ScanDirectionSpec `json:"near_directions,omitempty"`
	// HintPattern, when set, is a regex with exactly one capture group matched
	// against a line's hint text (what follows the direction prefix and any
	// distance): the capture is the hint. Alter Aeon's `exits` prints
	// "north        - A small lean-to", and `^-\s*(.*)$` keeps only the room
	// name. A line the pattern does not match keeps its whole text as the hint
	// (it is only UI context, such as a "too dark" note). Absent: the whole
	// text is the hint, as before.
	HintPattern string `json:"hint_pattern,omitempty"`
	// HintIgnore are whole-hint patterns (at most 16, after HintPattern) of
	// answers that are not a room name — Alter Aeon's night-time "Too dark to
	// tell." for every exit. Such an answer gives no hint, and a name the
	// session already knows for that exit is kept. Absent: every answer is a
	// hint.
	HintIgnore []string `json:"hint_ignore,omitempty"`
}

// ProfileSpec is the pure-data description of one server's room format. It is
// the persistable/editable form; call Compile to get a usable Profile.
type ProfileSpec struct {
	Name   string     `json:"name"`
	Exits  ExitsSpec  `json:"exits"`
	Block  BlockSpec  `json:"block"`
	Prompt string     `json:"prompt,omitempty"` // consulted by StopPrompt; always validated when set
	Strip  StripSpec  `json:"strip"`
	Header HeaderSpec `json:"header"`
	Scan   *ScanSpec  `json:"scan,omitempty"`
	// ObscuredLines are exact, server-authored replacements for a room's visible
	// name and description (for example RMUD's darkness message). Matching one
	// makes the completed exits block movement evidence only: it must never be
	// fingerprinted or written as room identity.
	ObscuredLines []string `json:"obscured_lines,omitempty"`
	// LookCommands are the whole commands (case-insensitive, no arguments) that
	// make THIS mud reprint the room the player stands in — RMUD's «см» or
	// `look`, Diku's `l`. The mapper reads a room block that answers one of them
	// as the look it is: after an anchor on a cell the map does not have, that
	// block becomes the cell's room (what «Записать комнату» then writes). Any
	// other command — chat, an action, a look at an object («смо короб») — is
	// not a look, so a block the server pushes meanwhile is not adopted.
	//
	// It lives here for DoorOpen's reason: the verbs are the server's, not the
	// user's interface language. Empty (or absent, as in a format stored before
	// the field existed) means "no look command known": an anchored unmapped
	// cell then gets its room only by walking into it, as before.
	LookCommands []string `json:"look_commands,omitempty"`
	// MoveCommands are THIS mud's movement commands, per canonical direction
	// ("N", "S", "E", "W", "U", "D"): the single-word commands that take one step
	// that way (compared case-insensitively), the FIRST of each being what a
	// computed route sends for the direction. A command the player sends that is
	// one of them enters the tracker's queue of steps awaiting a room; anything
	// else is not a step. It lives here for DoorOpen's reason: «с» is north on
	// RMUD and means nothing to an English Diku, which has "n" and "north".
	//
	// ABSENT IS THE DEFAULT VOCABULARY (defaultMoveCommands: the Russian and
	// English words every format used before the field existed), so a format
	// stored earlier keeps the behaviour it had. Present, it must name all six
	// directions, each with at least one word; one word, one direction.
	MoveCommands map[string][]string `json:"move_commands,omitempty"`
	// DoorOpen is the command template a ROUTE sends to open a door it has no
	// per-edge opening command for. Two optional placeholders stand for the hop's
	// direction — "{dir}" the Russian word ("откр две {dir}" on RMUD), "{dir_en}"
	// the canonical english letter ("open door {dir_en}") — so the argument is not
	// forced into one language; a verb that takes no argument uses neither.
	//
	// IT IS AN OUTPUT-SHAPED RULE IN THIS SPEC, and that is deliberate. It
	// was a package-level constant for exactly one commit, which meant an English
	// Diku got "откр две north" in its walk. The mistake is the same class the
	// detector was rescued from: a property of ONE mud baked into shared code (the
	// minimap glyph set, before it became StripSpec.Glyphs). Scan is the other
	// server exchange: unlike this route fallback it has a bounded response parser.
	// Neither is an i18n string — i18n is the language we speak TO THE USER, while this is a
	// command we send TO THE SERVER, decided by which mud is on the other end and
	// not by the user's interface language. A player with an English UI on RMUD must
	// still send "откр две".
	//
	// The room-format profile is the only place in the schema that says "this is how
	// THIS mud talks", it is already per-session and already editable in settings, so
	// this lives here despite the rest of the spec mostly describing INPUT.
	//
	// EMPTY MEANS "DO NOT SEND ANYTHING". Only the builtin rmud profile ships a
	// value; every other profile — builtin, contributed or user — leaves it blank,
	// so an unannotated door on an unknown mud behaves exactly as it did before this
	// existed (the route reports the door and sends no opening command). A per-edge
	// open_cmd always wins over this and works on any profile.
	DoorOpen string `json:"door_open,omitempty"`
	// Refusals are regexes for the server's replies that mean "the move you just
	// sent did not happen" — a closed door, no exit that way, too tired, asleep.
	// A line matching one cancels the HEAD of the tracker's queued steps (and the
	// recording's accepted move, and pauses a route walk). Missing one is the
	// expensive failure: the refused step stays queued, the next room block — a
	// look, the room after the door is opened — consumes it, and the position is
	// moved onto a cell the player never reached, where «Записать комнату» then
	// writes a room in the wrong place.
	//
	// IT LIVES HERE FOR THE REASON DoorOpen DOES. It was a package-level constant
	// of three Russian substrings in tracker.go, i.e. one mud's wording in shared
	// code: an English Diku got Russian refusals, and RMUD itself missed every
	// door not literally called «дверь» or «ворота» («Люк закрыт.», «Решетка
	// закрыта.»). The refusal text is decided by the server on the other end, not
	// by the user's interface language, so it is not an i18n string either.
	//
	// MATCHING: each pattern runs against the ANSI-stripped line as it arrived —
	// NOT space-trimmed, only a leading "\r" (a "\n\r" line ending) is dropped —
	// so `^` means "column 0". A server that does not end its prompt with a newline
	// or GA puts the reply after the prompt on the same line, which defeats `^`. That is load-bearing
	// on RMUD, whose look-around listing prints the state of each exit's door on
	// an indented continuation line ("            дверь закрыта."), which a reply
	// to a move never is. Patterns are compiled once by Compile, never per line;
	// this check runs on every incoming line, which is why an anchored `^` (a
	// non-matching line fails at its first byte) is the expected shape.
	//
	// ABSENT IS NOT EMPTY, and the pointer is how JSON tells them apart:
	//   - absent (nil): a spec stored before this field existed. It keeps the
	//     exact behaviour it had — legacyRefusalPhrases — so nobody loses refusal
	//     detection on upgrade. The stored bytes stay absent until the user saves
	//     an explicit list.
	//   - present, including `[]`: used as-is. An empty list means "this format
	//     describes no refusals".
	Refusals *[]string `json:"refusals,omitempty"`
	// Kxwt opts this format into Alter Aeon's out-of-band kxwt protocol (see
	// kxwt.go): room identity by the server's room number, recording zones by
	// its area and placement by its coordinates. Absent (every other format)
	// changes nothing.
	Kxwt *KxwtSpec `json:"kxwt,omitempty"`
}

// legacyRefusalPhrases is the refusal rule every profile had before
// ProfileSpec.Refusals existed: a case-insensitive SUBSTRING match of three RMUD
// phrases (formerly mapper.RefusalPhrases in tracker.go). It applies ONLY to a
// spec whose refusals field is absent (see ProfileSpec.Refusals) — never as a
// default for new or builtin profiles, each of which states its own list. It is
// kept as the original algorithm rather than as regexes: three unanchored
// case-folded regexes cost several times the old per-line price.
var legacyRefusalPhrases = []string{"не можете идти", "дверь закрыта", "ворота закрыты"}

func legacyRefusal(stripped string) bool {
	low := strings.ToLower(stripped)
	for _, phrase := range legacyRefusalPhrases {
		if strings.Contains(low, phrase) {
			return true
		}
	}
	return false
}

// maxLookCommands bounds ProfileSpec.LookCommands: one map lookup per player
// command, but a stored profile should not grow without limit.
const maxLookCommands = 16

// IsLookCommand reports whether a player command (as written to the server,
// whitespace trimmed, compared case-insensitively) is one of this format's
// look commands. One map lookup; nothing for a format that names none.
func (p *Profile) IsLookCommand(command string) bool {
	if len(p.looks) == 0 {
		return false
	}
	return p.looks[strings.ToLower(strings.TrimSpace(command))]
}

// Moves is this format's movement vocabulary (ProfileSpec.MoveCommands, or the
// default vocabulary when the spec names none — and for the zero Profile, so a
// session whose format failed to compile still recognises the steps it sends).
func (p *Profile) Moves() *MoveTable {
	if p.moves == nil {
		return defaultMoves
	}
	return p.moves
}

// maxRefusalPatterns bounds the per-line refusal check, which every incoming
// line pays. RMUD needs ten; 32 leaves room without letting a stored profile
// grow the per-line check without limit.
const maxRefusalPatterns = 32

// refusalList builds the pointer form of an explicit refusal list.
func refusalList(patterns ...string) *[]string {
	out := append([]string{}, patterns...)
	return &out
}

// clone returns a deep copy of the spec. Its slices must not be shared or a
// caller mutating the value it got
// from Spec() would rewrite the profile it came from — including the
// package-level builtin, process-wide and permanently.
func (s ProfileSpec) clone() ProfileSpec {
	out := s
	if s.Exits.Alt != nil {
		out.Exits.Alt = append([]ExitsRule(nil), s.Exits.Alt...)
	}
	if s.Block.Stops != nil {
		out.Block.Stops = append([]BlockStop(nil), s.Block.Stops...)
	}
	if s.Block.ContentSGR != nil {
		out.Block.ContentSGR = append([]string(nil), s.Block.ContentSGR...)
	}
	if s.Block.IgnoreLines != nil {
		out.Block.IgnoreLines = append([]string(nil), s.Block.IgnoreLines...)
	}
	if s.Header.Skip != nil {
		out.Header.Skip = append([]string(nil), s.Header.Skip...)
	}
	if s.Scan != nil {
		scan := *s.Scan
		scan.Directions = append([]ScanDirectionSpec(nil), s.Scan.Directions...)
		if s.Scan.HintIgnore != nil {
			scan.HintIgnore = append([]string(nil), s.Scan.HintIgnore...)
		}
		if s.Scan.NearDirections != nil {
			scan.NearDirections = append([]ScanDirectionSpec(nil), s.Scan.NearDirections...)
		}
		out.Scan = &scan
	}
	out.ObscuredLines = append([]string(nil), s.ObscuredLines...)
	out.LookCommands = append([]string(nil), s.LookCommands...)
	out.MoveCommands = cloneMoveCommands(s.MoveCommands)
	if s.Refusals != nil {
		// Explicitly non-nil even when empty: `[]` and absent mean different things.
		out.Refusals = refusalList(*s.Refusals...)
	}
	out.Kxwt = s.Kxwt.clone()
	return out
}

// Profile is a compiled ProfileSpec: same rules, plus the precompiled regexes
// and glyph lookup tables.
//
// Copying a Profile is safe: the compiled members (regexes, glyph tables) are
// immutable and shared by design, and reference-typed spec members are never
// mutated internally and are deep-copied both into Compile and out of Spec().
//
// Profile is a non-trivial value (the spec strings plus the 128-byte glyph
// table and optional scan rules), so the rule appliers below take a POINTER
// receiver — a value receiver copies the whole struct on every call, which is measurable on the per-line
// path. Only the trivial accessors (Spec, Name, MaxLines) use value receivers,
// so BuiltinRMUD().Name() still compiles.
//
// The zero Profile is NOT usable — build one with Compile, MustCompile or
// BuiltinRMUD. It is however inert rather than explosive: a zero Profile never
// recognizes an exits line and never emits an event, so an ignored Compile
// error degrades to "this session has no mapper" instead of panicking in the
// session's read loop.
type Profile struct {
	spec ProfileSpec

	exitsRules       []compiledExitsRule
	promptRE         *regexp.Regexp // compiled whenever spec.Prompt is set, used only when stopPrompt
	ansiHeaderPrefix string
	// ansiHeaderState is ANSIStart as a leading colour state (ANSILineStart).
	ansiHeaderState string

	glyphASCII [128]bool
	glyphWide  []rune // non-ASCII glyphs, expected empty in practice

	stopBlank  bool
	stopPrompt bool
	// descBlankRun / contentSGR end the description inside the block (see
	// BlockSpec); both zero for every format that does not ask for it.
	descBlankRun int
	contentSGR   map[string]bool
	// ignoreREs / parenAsides leave lines out of the description (BlockSpec).
	ignoreREs   []*regexp.Regexp
	parenAsides bool
	// headerSkipREs are HeaderSpec.Skip, compiled once.
	headerSkipREs []*regexp.Regexp
	scan          *ScanConfig
	obscured      []string
	// looks holds LookCommands lowercased; nil when the format names none.
	looks map[string]bool
	// moves is the compiled MoveCommands, defaultMoves when the spec has none.
	// nil only in the zero Profile, which Moves() reads as the default too.
	moves *MoveTable
	// refusalREs are the refusal patterns (explicit or legacy), compiled once.
	// Deliberately separate rather than one alternation: Go's regexp recognizes a
	// top-level `^` and rejects a non-matching line at its first byte, but a `^`
	// inside an alternation group does not anchor the whole expression, so the
	// combined form tries every start position — ~25x slower on an ordinary line.
	refusalREs []*regexp.Regexp
	// legacyRefusals: the spec has no refusals field; apply legacyRefusal.
	legacyRefusals bool
	// kxwt is the compiled ProfileSpec.Kxwt, nil unless enabled.
	kxwt *KxwtConfig
}

// ScanConfig is the validated, bounded scan contract exposed to the session.
// The prompt regexp and the exits rules stay private; callers use Boundary and
// RoomLine rather than compiling or evaluating server-owned patterns themselves.
type ScanConfig struct {
	Command    string
	Directions []ScanDirectionSpec
	// Near are ScanSpec.NearDirections (no distance, always the neighbour).
	Near []ScanDirectionSpec
	// dirs is every configured direction once: Directions' order, then Near's.
	dirs []string
	// byLength is Directions and Near ordered longest prefix first (Match's order).
	byLength []scanRule
	// distanceRE is the compiled ScanSpec.DistancePattern, nil when unset.
	distanceRE *regexp.Regexp
	// hintRE is the compiled ScanSpec.HintPattern, nil when unset.
	hintRE *regexp.Regexp
	// hintIgnore is the compiled ScanSpec.HintIgnore.
	hintIgnore []*regexp.Regexp
	MaxLines  int
	StopBlank bool
	promptRE  *regexp.Regexp
	// exitsRules are the profile's own compiled exits rules (shared, immutable).
	exitsRules []compiledExitsRule
	// knownTokens and noneToken mirror ExitsSpec.KnownTokens for RoomLine.
	knownTokens bool
	noneToken   string
}

// scanRule is one compiled scan prefix; near marks a NearDirections prefix.
type scanRule struct {
	ScanDirectionSpec
	near bool
}

// Dirs is every direction the scan reports, once each, in configured order.
func (s ScanConfig) Dirs() []string {
	if s.dirs == nil {
		out := make([]string, 0, len(s.Directions))
		for _, rule := range s.Directions {
			out = append(out, rule.Dir)
		}
		return out
	}
	return append([]string(nil), s.dirs...)
}

// Match recognizes one configured scan line. It never treats unprefixed MUD
// output as scan data, so interleaved NPC chatter is harmless. A line about
// something farther than the neighbouring room (ScanSpec.DistancePattern) is a
// scan line too, with an empty hint; MatchNeighbour tells the two apart.
func (s ScanConfig) Match(line string) (dir, hint string, ok bool) {
	dir, hint, ok, _ = s.MatchNeighbour(line)
	return dir, hint, ok
}

// MatchNeighbour is Match plus whether the line is about the neighbouring room
// (always true without a distance pattern).
func (s ScanConfig) MatchNeighbour(line string) (dir, hint string, ok, neighbour bool) {
	line = strings.TrimSpace(line)
	rules := s.byLength
	if rules == nil {
		for _, rule := range s.Directions {
			rules = append(rules, scanRule{ScanDirectionSpec: rule})
		}
	}
	for _, rule := range rules {
		if !scanPrefixMatches(line, rule.Prefix) {
			continue
		}
		rest := strings.TrimSpace(line[len(rule.Prefix):])
		if s.distanceRE != nil && !rule.near {
			m := s.distanceRE.FindStringSubmatchIndex(rest)
			if m == nil || m[2] < 0 || strings.TrimLeft(rest[m[2]:m[3]], "0") != "1" {
				return rule.Dir, "", true, false
			}
			rest = strings.TrimSpace(rest[m[1]:])
		}
		if s.hintRE != nil {
			if m := s.hintRE.FindStringSubmatchIndex(rest); m != nil && m[2] >= 0 {
				rest = strings.TrimSpace(rest[m[2]:m[3]])
			}
		}
		for _, re := range s.hintIgnore {
			if re.MatchString(rest) {
				rest = ""
				break
			}
		}
		return rule.Dir, rest, true, true
	}
	return "", "", false, false
}

// scanPrefixMatches is HasPrefix plus a word boundary after a prefix that ends
// in a letter or digit (see ScanDirectionSpec).
func scanPrefixMatches(line, prefix string) bool {
	if !strings.HasPrefix(line, prefix) {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(prefix)
	if !isWordRune(last) || len(line) == len(prefix) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(line[len(prefix):])
	return !isWordRune(next)
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// RoomLine reports whether line is this format's room exits line — the line
// that completes a room block for the room detector. A scan reply never prints
// one: it is made of the direction lines Match recognizes and whatever the MUD
// interleaves (creatures, chat), followed by its boundary. So an exits line
// inside the reply window means a room block reached the client before the
// reply (the server moved the player: following a leader, a flee, a summons),
// and the session must hand that block to the detector instead of swallowing
// it. Same guard-then-regex check as the accumulator's, so it costs one prefix
// compare on an ordinary line.
func (s ScanConfig) RoomLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	for _, rule := range s.exitsRules {
		if !strings.HasPrefix(trimmed, rule.guard) {
			continue
		}
		if !s.knownTokens {
			if rule.re.MatchString(trimmed) {
				return true
			}
			continue
		}
		if m := rule.re.FindStringSubmatch(trimmed); m != nil {
			if _, ok := exitsInner(m, s.noneToken, true); ok {
				return true
			}
		}
	}
	return false
}

// Boundary reports a configured prompt boundary. Blank-line termination is
// kept explicit in StopBlank because the capture only accepts a blank after at
// least one direction match.
func (s ScanConfig) Boundary(line string) bool {
	return s.promptRE != nil && s.promptRE.MatchString(strings.TrimSpace(line))
}

// RoomBoundary reports the line after which a scan command may safely be
// written for a newly observed room. A configured prompt wins over StopBlank:
// formats that emit both commonly place a blank before the prompt, and writing
// between those two lines would let the trailing prompt terminate the scan.
func (s ScanConfig) RoomBoundary(line string) bool {
	line = strings.TrimSpace(line)
	if s.promptRE != nil {
		return s.promptRE.MatchString(line)
	}
	return s.StopBlank && line == ""
}

// HasRoomBoundary reports whether this format exposes a stream boundary after
// a room. Max-lines-only formats have no such line and must start scanning
// immediately after the exits event.
func (s ScanConfig) HasRoomBoundary() bool {
	return s.StopBlank || s.promptRE != nil
}

type compiledExitsRule struct {
	guard string
	re    *regexp.Regexp
}

// Spec returns the pure-data spec this profile was compiled from. The returned
// value is a deep copy: mutating it (as the future settings UI will) cannot
// affect this profile or any other holder.
func (p Profile) Spec() ProfileSpec { return p.spec.clone() }

// Name is the profile's human-readable name.
func (p Profile) Name() string { return p.spec.Name }

// DoorOpen is the profile's door-opening command template, or "" when this mud's
// format does not describe one (in which case a route sends no opening command).
func (p Profile) DoorOpen() string { return p.spec.DoorOpen }

// Scan returns a detached scan config. False means the profile deliberately
// disables mapper-driven probing.
func (p Profile) Scan() (ScanConfig, bool) {
	if p.scan == nil {
		return ScanConfig{}, false
	}
	out := *p.scan
	out.Directions = append([]ScanDirectionSpec(nil), p.scan.Directions...)
	if p.scan.Near != nil {
		out.Near = append([]ScanDirectionSpec(nil), p.scan.Near...)
	}
	out.dirs = append([]string(nil), p.scan.dirs...)
	out.byLength = append([]scanRule(nil), p.scan.byLength...)
	return out, true
}

// MaxLines is the configured block/ring bound, as specified.
func (p Profile) MaxLines() int { return p.spec.Block.MaxLines }

// ringBound is MaxLines clamped to a usable value. It is the single source of
// truth for the accumulator's ring size and cap, so the zero Profile (MaxLines
// 0) neither panics in push nor grows the ring without bound.
func (p *Profile) ringBound() int {
	if n := p.spec.Block.MaxLines; n > 0 {
		return n
	}
	return 1
}

// Compile validates a spec and precompiles its regexes and lookup tables. The
// validation is deliberately strict: these specs will come from JSON and from
// LLM/MCP callers, where a silently-degrading profile (a strip
// that never strips, a guard no line can match) is far worse than a loud error,
// because it fails INVISIBLY — hint and exits still match, only the description
// and therefore mapimport.Fingerprint drift.
func Compile(spec ProfileSpec) (Profile, error) {
	p := Profile{spec: spec.clone()}
	fail := func(format string, args ...any) (Profile, error) {
		return Profile{}, fmt.Errorf("mapper: profile %q: "+format, append([]any{spec.Name}, args...)...)
	}

	// --- exits ---
	if len(spec.Exits.Alt) > maxExitsAlternatives {
		return fail("at most %d alternative exits rules are allowed; every incoming line checks each alternative guard", maxExitsAlternatives)
	}
	compileExitsRule := func(rule ExitsRule, label string) error {
		if rule.Pattern == "" {
			return fmt.Errorf("%sempty exits pattern", label)
		}
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			return fmt.Errorf("%sexits pattern: %w", label, err)
		}
		if n := re.NumSubexp(); n != 1 && n != 2 {
			return fmt.Errorf("%sexits pattern must have 1 capture group (the exits) or 2 (exits, doors), has %d", label, n)
		}
		if rule.Guard == "" {
			return fmt.Errorf("%sempty exits guard: every incoming line would pay the exits regex", label)
		}
		if err := checkGuardMatchesPattern(rule.Guard, rule.Pattern); err != nil {
			return fmt.Errorf("%s%w", label, err)
		}
		p.exitsRules = append(p.exitsRules, compiledExitsRule{guard: rule.Guard, re: re})
		return nil
	}
	if err := compileExitsRule(ExitsRule{Guard: spec.Exits.Guard, Pattern: spec.Exits.Pattern}, ""); err != nil {
		return fail("%w", err)
	}
	for i, rule := range spec.Exits.Alt {
		if err := compileExitsRule(rule, fmt.Sprintf("alternative %d: ", i+1)); err != nil {
			return fail("%w", err)
		}
	}

	// --- block ---
	if len(spec.Block.Stops) == 0 {
		return fail("block has no stop conditions: the scan would reach back through unrelated output")
	}
	for _, s := range spec.Block.Stops {
		switch s {
		case StopBlank:
			p.stopBlank = true
		case StopPrompt:
			p.stopPrompt = true
		case StopMaxLines:
			// Informational; MaxLines is always applied. See StopMaxLines.
		default:
			return fail("unknown block stop %q", s)
		}
	}
	if p.stopPrompt && spec.Prompt == "" {
		return fail("block stop %q needs a prompt pattern", StopPrompt)
	}
	if spec.Prompt != "" {
		// Always compiled, even when StopPrompt is not listed: otherwise a broken
		// prompt regex is accepted here and only explodes later, when someone
		// enables the stop.
		pre, err := regexp.Compile(spec.Prompt)
		if err != nil {
			return fail("prompt pattern: %w", err)
		}
		p.promptRE = pre
	}
	if spec.Block.MaxLines <= 0 {
		return fail("block max_lines must be > 0, got %d", spec.Block.MaxLines)
	}
	if n := spec.Block.DescBlankRun; n != 0 {
		if n < 1 || n > maxDescBlankRun {
			return fail("block desc_blank_run must be between 1 and %d, got %d", maxDescBlankRun, n)
		}
		if p.stopBlank {
			// The blank stop ends the backward scan at the first blank line, so a
			// run of blank lines can never be inside the block: the rule would be
			// silently dead.
			return fail("block desc_blank_run needs a block that can contain blank lines; remove the %q stop", StopBlank)
		}
		p.descBlankRun = n
	}
	if len(spec.Block.ContentSGR) > maxContentSGR {
		return fail("at most %d content SGR sequences are allowed", maxContentSGR)
	}
	for _, sgr := range spec.Block.ContentSGR {
		if !validSGRParams(sgr) {
			return fail("content SGR %q must contain only SGR parameters such as %q", sgr, "35")
		}
		// Stored normalised, as a line's state is read: "33;1" is "1;33".
		key := normalizeSGR(sgr)
		if key == "" {
			return fail("content SGR %q must name a colour, such as %q", sgr, "1;33")
		}
		if p.contentSGR[key] {
			return fail("duplicate content SGR %q", sgr)
		}
		if p.contentSGR == nil {
			p.contentSGR = make(map[string]bool, len(spec.Block.ContentSGR))
		}
		p.contentSGR[key] = true
	}

	compileList := func(field string, patterns []string) ([]*regexp.Regexp, error) {
		if len(patterns) > maxLinePatterns {
			return nil, fmt.Errorf("at most %d %s patterns are allowed", maxLinePatterns, field)
		}
		out := make([]*regexp.Regexp, 0, len(patterns))
		for _, pattern := range patterns {
			if strings.TrimSpace(pattern) == "" {
				return nil, fmt.Errorf("%s patterns must not be empty", field)
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return nil, fmt.Errorf("%s pattern %q: %w", field, pattern, err)
			}
			out = append(out, re)
		}
		return out, nil
	}
	var err error
	if p.ignoreREs, err = compileList("block ignore_lines", spec.Block.IgnoreLines); err != nil {
		return fail("%w", err)
	}
	if p.headerSkipREs, err = compileList("header skip", spec.Header.Skip); err != nil {
		return fail("%w", err)
	}
	p.parenAsides = spec.Block.ParenAsides
	if err := validateKxwtSpec(spec.Kxwt); err != nil {
		return fail("%w", err)
	}
	p.kxwt = compileKxwt(spec.Kxwt)

	// Exact phrases only. This is intentionally not regex-driven: an obscured
	// room is a safety boundary, so a broad user expression must not suppress
	// ordinary room identity. The small cap keeps the exits-time scan bounded.
	if len(spec.ObscuredLines) > 16 {
		return fail("at most 16 obscured-room lines are allowed")
	}
	seenObscured := make(map[string]bool, len(spec.ObscuredLines))
	for _, configured := range spec.ObscuredLines {
		line := strings.TrimSpace(configured)
		if line == "" {
			return fail("obscured-room lines must not be empty")
		}
		if strings.ContainsAny(line, "\r\n\x00") {
			return fail("obscured-room marker %q must be exactly one line", line)
		}
		if utf8.RuneCountInString(line) > 512 {
			return fail("obscured-room marker is longer than 512 characters")
		}
		if seenObscured[line] {
			return fail("duplicate obscured-room marker %q", line)
		}
		seenObscured[line] = true
		p.obscured = append(p.obscured, line)
	}

	// --- movement commands --- (before every check that asks "is this a move?")
	p.moves = defaultMoves
	if spec.MoveCommands != nil {
		moves, err := compileMoveCommands(spec.MoveCommands)
		if err != nil {
			return fail("%w", err)
		}
		p.moves = moves
	}

	// --- look commands ---
	if len(spec.LookCommands) > maxLookCommands {
		return fail("at most %d look commands are allowed", maxLookCommands)
	}
	for _, configured := range spec.LookCommands {
		command := strings.ToLower(strings.TrimSpace(configured))
		if command == "" {
			return fail("look commands must not be empty")
		}
		if strings.ContainsAny(command, "\r\n\x00") {
			return fail("look command %q must be exactly one line", command)
		}
		if utf8.RuneCountInString(command) > 64 {
			return fail("look command %q is longer than 64 characters", command)
		}
		if _, movement := p.moves.MoveDir(command); movement {
			return fail("look command %q is a movement command", command)
		}
		if p.looks[command] {
			return fail("duplicate look command %q", command)
		}
		if p.looks == nil {
			p.looks = make(map[string]bool, len(spec.LookCommands))
		}
		p.looks[command] = true
	}

	// --- movement refusals ---
	var refusals []string
	if spec.Refusals == nil {
		p.legacyRefusals = true
	} else {
		refusals = *spec.Refusals
		if err := validateRefusals(refusals); err != nil {
			return fail("%w", err)
		}
	}
	for _, pattern := range refusals {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return fail("refusal pattern %q: %w", pattern, err)
		}
		p.refusalREs = append(p.refusalREs, re)
	}

	// --- optional scan probe ---
	if spec.Scan != nil {
		command := strings.TrimSpace(spec.Scan.Command)
		if command == "" {
			return fail("scan command must not be empty")
		}
		if strings.ContainsAny(command, "\r\n\x00") {
			return fail("scan command must be exactly one line")
		}
		if _, movement := p.moves.MoveDir(command); movement {
			return fail("scan command %q is a movement command", command)
		}
		if len(spec.Scan.Directions)+len(spec.Scan.NearDirections) == 0 ||
			len(spec.Scan.Directions) > len(dirOrder) || len(spec.Scan.NearDirections) > len(dirOrder) {
			return fail("scan needs between 1 and %d direction prefixes per form", len(dirOrder))
		}
		seenPrefix := make(map[string]bool, len(spec.Scan.Directions)+len(spec.Scan.NearDirections))
		var dirs []string
		seenAny := make(map[string]bool, len(dirOrder))
		scanErr := func(format string, args ...any) error {
			_, err := fail(format, args...)
			return err
		}
		compileRules := func(list []ScanDirectionSpec, near bool) ([]ScanDirectionSpec, error) {
			seenDir := make(map[string]bool, len(list))
			rules := make([]ScanDirectionSpec, 0, len(list))
			for _, rule := range list {
				dir := strings.ToUpper(strings.TrimSpace(rule.Dir))
				prefix := strings.TrimSpace(rule.Prefix)
				if _, ok := dirDelta[dir]; !ok {
					return nil, scanErr("scan direction %q is not one of N/E/S/W/U/D/NE/NW/SE/SW", rule.Dir)
				}
				if seenDir[dir] {
					if near {
						return nil, scanErr("duplicate near scan direction %q", dir)
					}
					return nil, scanErr("duplicate scan direction %q", dir)
				}
				if prefix == "" {
					return nil, scanErr("scan prefix for %s must not be empty", dir)
				}
				if seenPrefix[prefix] {
					return nil, scanErr("duplicate scan prefix %q", prefix)
				}
				for other := range seenPrefix {
					if scanPrefixesOverlap(other, prefix) {
						return nil, scanErr("scan prefixes %q and %q overlap", other, prefix)
					}
				}
				seenDir[dir], seenPrefix[prefix] = true, true
				if !seenAny[dir] {
					seenAny[dir] = true
					dirs = append(dirs, dir)
				}
				rules = append(rules, ScanDirectionSpec{Dir: dir, Prefix: prefix})
			}
			return rules, nil
		}
		rules, err := compileRules(spec.Scan.Directions, false)
		if err != nil {
			return Profile{}, err
		}
		nearRules, err := compileRules(spec.Scan.NearDirections, true)
		if err != nil {
			return Profile{}, err
		}
		if len(nearRules) == 0 {
			nearRules = nil
		}
		var distanceRE *regexp.Regexp
		if pattern := spec.Scan.DistancePattern; pattern != "" {
			if strings.ContainsAny(pattern, "\r\n\x00") || utf8.RuneCountInString(pattern) > 256 {
				return fail("scan distance pattern must be one line of at most 256 characters")
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return fail("scan distance pattern: %w", err)
			}
			if re.NumSubexp() != 1 {
				return fail("scan distance pattern must have exactly 1 capture group (the distance), has %d", re.NumSubexp())
			}
			distanceRE = re
		}
		var hintRE *regexp.Regexp
		if pattern := spec.Scan.HintPattern; pattern != "" {
			if strings.ContainsAny(pattern, "\r\n\x00") || utf8.RuneCountInString(pattern) > 256 {
				return fail("scan hint pattern must be one line of at most 256 characters")
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return fail("scan hint pattern: %w", err)
			}
			if re.NumSubexp() != 1 {
				return fail("scan hint pattern must have exactly 1 capture group (the hint), has %d", re.NumSubexp())
			}
			hintRE = re
		}
		hintIgnore, err := compileList("scan hint_ignore", spec.Scan.HintIgnore)
		if err != nil {
			return fail("%w", err)
		}
		byLength := make([]scanRule, 0, len(rules)+len(nearRules))
		for _, rule := range rules {
			byLength = append(byLength, scanRule{ScanDirectionSpec: rule})
		}
		for _, rule := range nearRules {
			byLength = append(byLength, scanRule{ScanDirectionSpec: rule, near: true})
		}
		sort.SliceStable(byLength, func(i, j int) bool { return len(byLength[i].Prefix) > len(byLength[j].Prefix) })
		var scanPromptRE *regexp.Regexp
		if p.stopPrompt {
			scanPromptRE = p.promptRE
		}
		p.scan = &ScanConfig{Command: command, Directions: rules, Near: nearRules, dirs: dirs, byLength: byLength, distanceRE: distanceRE, hintRE: hintRE, hintIgnore: hintIgnore, MaxLines: spec.Block.MaxLines, StopBlank: p.stopBlank, promptRE: scanPromptRE, exitsRules: p.exitsRules, knownTokens: spec.Exits.KnownTokens, noneToken: spec.Exits.NoneToken}
	}

	// --- strip ---
	switch spec.Strip.Mode {
	case StripGreedy, StripMinRun:
		if spec.Strip.Glyphs == "" {
			// An empty glyph set would make the strip a silent no-op AND silently
			// degrade HeaderLastBeforeStripped to HeaderFirst (no line ever looks
			// column-prefixed).
			return fail("strip mode %q needs a non-empty glyph set", spec.Strip.Mode)
		}
		if spec.Strip.Mode == StripMinRun && spec.Strip.MinRun < 1 {
			return fail("strip min_run needs MinRun >= 1, got %d", spec.Strip.MinRun)
		}
	case StripFixedWidth:
		if spec.Strip.Width < 1 {
			// An omitted Width is the likeliest JSON/LLM mistake and would mean
			// "cut at column 0", i.e. no strip at all.
			return fail("strip fixed_width needs Width >= 1, got %d", spec.Strip.Width)
		}
	default:
		return fail("unknown strip mode %q", spec.Strip.Mode)
	}
	for _, r := range spec.Strip.Glyphs {
		if r < 128 {
			p.glyphASCII[r] = true
		} else {
			p.glyphWide = append(p.glyphWide, r)
		}
	}

	// --- header ---
	switch spec.Header.Rule {
	case HeaderLastBeforeStripped:
		if spec.Header.ColumnRun < 1 {
			return fail("header %q needs ColumnRun >= 1, got %d", spec.Header.Rule, spec.Header.ColumnRun)
		}
		// Strip.Glyphs has TWO consumers, and only one of them is the strip:
		// HasLeftColumn -> HeaderIndex uses the glyph set to find the first
		// column-prefixed line, for EVERY strip mode. StripFixedWidth ignores
		// Glyphs when cutting, so the strip switch above does not require it —
		// which used to leave this hole open: fixed_width + last_before_stripped +
		// no glyphs compiles, then no line ever looks column-prefixed, firstMap
		// stays -1, and the header silently becomes the FIRST line of the block —
		// i.e. the movement preamble ("Вы последовали за ... на север.") instead
		// of the room name. Every hint is then wrong, so every reconcile fails and
		// the player sits yellow/red forever, with no error anywhere. Exactly the
		// silent-degradation class the rest of this validation exists to prevent.
		if spec.Strip.Glyphs == "" {
			return fail("header %q needs a non-empty glyph set: it locates the room name by the first line carrying a left column, so with no glyphs no line ever does and the header silently becomes the first line of the block (typically a movement preamble, not the room name)", spec.Header.Rule)
		}
	case HeaderFirst:
	case HeaderANSIDelimited:
		if !validSGRParams(spec.Header.ANSIStart) {
			return fail("header %q needs ansi_start containing only SGR parameters such as %q", spec.Header.Rule, "1;36")
		}
		p.ansiHeaderPrefix = "\x1b[" + spec.Header.ANSIStart + "m"
	default:
		return fail("unknown header rule %q", spec.Header.Rule)
	}
	if spec.Header.ANSILineStart && spec.Header.Rule != HeaderANSIDelimited {
		return fail("header ansi_line_start needs the %q rule", HeaderANSIDelimited)
	}
	if spec.Header.ANSILineStart {
		state := normalizeSGR(spec.Header.ANSIStart)
		if state == "" {
			return fail("header ansi_line_start needs ansi_start to name a colour, such as %q", "1")
		}
		p.ansiHeaderState = state
	}

	return p, nil
}

// Bounds of the description-end rules (BlockSpec.DescBlankRun, ContentSGR).
const (
	maxDescBlankRun = 8
	maxContentSGR   = 8
	// maxLinePatterns bounds BlockSpec.IgnoreLines and HeaderSpec.Skip; both
	// run only once per completed block, never per incoming line.
	maxLinePatterns = 16
)

// scanPrefixesOverlap reports two prefixes one line could match both of. One
// being a prefix of the other is fine only when the word boundary tells them
// apart: the shorter ends in a letter or digit and the longer continues with
// one ("North" / "Northeast"), so Match's boundary check keeps them apart.
func scanPrefixesOverlap(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if !strings.HasPrefix(b, a) {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(a)
	next, _ := utf8.DecodeRuneInString(b[len(a):])
	return !(isWordRune(last) && isWordRune(next))
}

// refusalNonMatchProbes are lines no refusal pattern may match. They are chosen
// to be impossible as real refusals on any mud: a lone letter, the same letter
// indented, and a plain description-like sentence in each of the two languages
// the builtins speak, with no movement, door, position or fatigue vocabulary in
// them. A pattern that matches one is matching SHAPE — any letter (`.`, `\w`),
// any indent (`^\s`), any capitalized sentence (`^[A-Z]`, `\.$`) — and since
// the check runs on every incoming line, it would cancel queued steps on ordinary
// output. They catch overbroad patterns, not every bad one.
var refusalNonMatchProbes = []string{
	"x",
	" x",
	"A narrow path winds between old trees toward the river.",
	"Узкая тропа петляет между старыми деревьями к реке.",
}

// validateRefusals checks an explicit refusal list. Every rule here closes a way
// for a stored list to fail INVISIBLY: a pattern that also matches a blank line
// (or an ordinary line, see refusalNonMatchProbes) cancels a queued step on
// everyday output, and a pattern with a stray edge space (a textarea artefact)
// silently never matches.
func validateRefusals(patterns []string) error {
	if len(patterns) > maxRefusalPatterns {
		return fmt.Errorf("at most %d refusal patterns are allowed; every incoming line is checked against them", maxRefusalPatterns)
	}
	seen := make(map[string]bool, len(patterns))
	for _, pattern := range patterns {
		if strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("refusal patterns must not be empty")
		}
		if pattern != strings.TrimSpace(pattern) {
			return fmt.Errorf("refusal pattern %q has leading or trailing whitespace; write a significant edge space as \\s or [ ]", pattern)
		}
		if strings.ContainsAny(pattern, "\r\n\x00") {
			return fmt.Errorf("refusal pattern %q must be exactly one line", pattern)
		}
		if utf8.RuneCountInString(pattern) > 512 {
			return fmt.Errorf("refusal pattern is longer than 512 characters")
		}
		if seen[pattern] {
			return fmt.Errorf("duplicate refusal pattern %q", pattern)
		}
		seen[pattern] = true
		re, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("refusal pattern %q: %w", pattern, err)
		}
		if re.MatchString("") {
			return fmt.Errorf("refusal pattern %q matches an empty line: every blank line would cancel a queued move", pattern)
		}
		for _, probe := range refusalNonMatchProbes {
			if re.MatchString(probe) {
				return fmt.Errorf("refusal pattern %q matches the ordinary line %q: it would cancel queued moves on everyday output; describe the server's refusal sentence itself", pattern, probe)
			}
		}
	}
	return nil
}

func validSGRParams(value string) bool {
	if value == "" {
		return false
	}
	for _, part := range strings.Split(value, ";") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// checkGuardMatchesPattern catches the silent-death case: a Guard that the
// Pattern can never match means LooksLikeExits rejects every line the regex
// would have accepted, so the detector never fires again and the map simply
// stops updating — with no error anywhere.
//
// Go's LiteralPrefix returns "" for any ^-anchored pattern (verified), and
// every realistic exits pattern is anchored, so the anchor is stripped before
// probing. When the pattern starts with an alternation or a character class the
// literal prefix is legitimately empty; that is unprovable rather than wrong, so
// it is allowed through.
func checkGuardMatchesPattern(guard, pattern string) error {
	probe, err := regexp.Compile(strings.TrimPrefix(pattern, "^"))
	if err != nil {
		return nil // the real pattern already compiled; nothing to add
	}
	lit, _ := probe.LiteralPrefix()
	if lit == "" {
		return nil // cannot determine a literal prefix — not provably wrong
	}
	if strings.HasPrefix(guard, lit) || strings.HasPrefix(lit, guard) {
		return nil
	}
	return fmt.Errorf("exits guard %q can never match the pattern, whose literal prefix is %q — the detector would never fire", guard, lit)
}

// MustCompile is Compile for profiles known good at build time (the builtins).
func MustCompile(spec ProfileSpec) Profile {
	p, err := Compile(spec)
	if err != nil {
		panic(err)
	}
	return p
}

// RMUDSpec is the pure-data form of the builtin RMUD profile. These are exactly
// the constants the detector used to hardcode; changing any of them changes
// every parsed description and therefore every mapimport.Fingerprint, which is
// the tracker's only re-localization path. Do not "tidy" them.
func RMUDSpec() ProfileSpec {
	return ProfileSpec{
		Name: "rmud",
		Exits: ExitsSpec{
			Guard:     "[ Exits:",
			Pattern:   `^\[ Exits:\s*(.*?)\s*\]$`,
			NoneToken: "none",
		},
		Block: BlockSpec{
			// StopBlank is load-bearing, not decoration: RMUD separates room blocks
			// from surrounding output with a blank line, and without this stop the
			// scan reaches back into whatever preceded the room.
			// The 3 fixture blocks are ~12 lines (header + up to ~11 column/desc
			// lines + exits); 32 is a safe cap that keeps memory bounded and the
			// reconstruction cheap.
			Stops:    []BlockStop{StopBlank, StopMaxLines},
			MaxLines: 32,
		},
		// Prompt deliberately empty: RMUD's boundary is the blank line. See
		// TortillaPromptPattern for the preset a profile can opt into.
		Prompt: "",
		Strip: StripSpec{
			Mode:   StripGreedy,
			Glyphs: RMUDGlyphs,
		},
		Header: HeaderSpec{
			Rule:      HeaderLastBeforeStripped,
			ColumnRun: 2,
		},
		Scan: &ScanSpec{
			Command: "scan",
			Directions: []ScanDirectionSpec{
				{Dir: "N", Prefix: "На севере:"},
				{Dir: "E", Prefix: "На востоке:"},
				{Dir: "S", Prefix: "На юге:"},
				{Dir: "W", Prefix: "На западе:"},
				{Dir: "U", Prefix: "Наверху:"},
				{Dir: "D", Prefix: "Внизу:"},
			},
		},
		ObscuredLines: []string{"Здесь кромешная тьма."},
		// «смотреть» and the prefixes the server accepts for it; «см» and «смо»
		// are what players type (a session log answers them with the room block
		// 88% and 100% of the time). «осмотреться» («ог») is NOT a look: it
		// prints a direction listing, not the room. `look` is accepted as well.
		LookCommands: []string{"см", "смо", "смот", "смотр", "смотре", "смотрет", "смотреть", "look"},
		// Every word a session log shows the player moving with (full words,
		// one-letter abbreviations, «вв»/«вн», English letters and words) — the
		// same vocabulary as the default. The English letter comes first because
		// it is what a route sends: RMUD accepts it, and it cannot collide with a
		// player's Russian verb aliases the way a raw .mm2 seam command does.
		MoveCommands: DefaultMoveCommands(),
		// RMUD's own door verb. It lives HERE and nowhere else — see the field's
		// comment for why a global constant was the wrong home. The direction word is
		// an optional argument to `откр две` on RMUD, and mandatory when a room holds
		// two doors, so the template always passes it.
		DoorOpen: "откр две {dir}",
		Refusals: refusalList(RMUDRefusalPatterns...),
	}
}

// RMUDRefusalPatterns are RMUD's replies to a movement command that did not
// move the player. They were derived from a live session log (~2.4M server
// lines), keeping only replies that answer a move; each is a translation of a
// stock CircleMUD movement or position-gate message, which is why the set is
// exactly what it is. Every one is anchored at column 0 so the indented door
// states of the look-around listing never match.
var RMUDRefusalPatterns = []string{
	// "Alas, you cannot go that way..." — no exit in that direction.
	`^(?:Увы, )?Вы не можете идти`,
	// "The <door> seems to be closed." — the door's builder keyword followed by
	// the agreeing participle: Дверь/Решетка/Дверца закрыта, Люк закрыт,
	// Ворота/Двери закрыты. One word, so the look-around continuation lines
	// (indented) and multi-word container messages ("Кожаный мешок (в руках) закрыт.")
	// stay out; a one-word container ("Ларец закрыт.") is the accepted residue
	// (see the residual risk below).
	`^\S+ закрыт[аоы]?\.$`,
	// "You need a boat to go there." and its underwater sibling.
	`^Чтобы передвигаться в этом направлении,`,
	// "There isn't enough room there for more than one person!"
	`^Там не хватает места для двоих\.$`,
	// "You are too exhausted." — only ever seen with 0-4 movement points left.
	`^Вы слишком устали\.$`,
	// The command gate's position refusals. They answer ANY command the position
	// forbids, a move included. A refusal line is matched regardless of which
	// command it answers, and nothing here attributes replies to commands, so
	// there is a residual risk. A reply to an EARLIER non-move command cancels a
	// LATER queued move whenever the position changes between the two (the fight
	// ends, the player stands up), and the same happens with a one-word container
	// reply ("Ларец закрыт.") to взять/положить. The step is then popped while the
	// move really succeeds. A unique room resyncs green. A run of identical rooms
	// stays one cell behind (yellow, ambiguous). The autorecord frontier goes red,
	// and a map walk pauses. That is accepted as the cheaper failure: a missed
	// refusal moves the position onto a cell the player never reached.
	`^Сделать это во сне, что ли\?$`,                       // sleeping
	`^Вы слишком расслаблены, и Вам сейчас не до этого\.$`, // resting
	`^Для этого необходимо встать на ноги\.$`,              // sitting
	// Knocked down in a fight (a bash): the gate's reply while the player lies
	// on the ground. Missing from the list until a replay of the field log
	// found moves answered with it and no room, the next look then reading the
	// unchanged room as that step. It answers the attempt to stand and combat
	// skills as well (5386 lines, about 90 with a step queued), the same
	// residual risk as the position refusals around it.
	`^Вам следует встать на ноги!$`,
	`^Не получится, Вы сражаетесь за свою жизнь!$`, // fighting
}

// builtinRMUD is compiled once at init; BuiltinRMUD hands out copies.
var builtinRMUD = MustCompile(RMUDSpec())

// BuiltinRMUD returns the builtin RMUD profile — the one that reproduces the
// pre-parameterization detector byte for byte.
func BuiltinRMUD() Profile { return builtinRMUD }

// ---------------------------------------------------------------------------
// Rule application.
//
// Exactly ONE of these runs per incoming line: LooksLikeExits. Everything else
// runs once per completed room block, which on a walking player is a few times
// a second rather than a few thousand.
// ---------------------------------------------------------------------------

// LooksLikeExits is the cheap prefix guard the accumulator runs on EVERY
// incoming line before any regex work: only a line beginning with the profile's
// guard is a candidate for the block-completing regex. One literal prefix
// compare, no regex, no allocation.
//
// The argument must already be space-trimmed — Accumulator.Feed trims once and
// passes the result to both this and ParseExits.
func (p *Profile) LooksLikeExits(trimmed string) bool {
	for _, rule := range p.exitsRules {
		if strings.HasPrefix(trimmed, rule.guard) {
			return true
		}
	}
	return false
}

// ParseExits normalizes a raw exits line (already ANSI/CR-stripped) into the
// inner token string, or returns ok=false if the line is not an exits line.
// Returns the profile's NoneToken for a dead-end, else the captured tokens.
func (p *Profile) ParseExits(stripped string) (inner string, ok bool) {
	if len(p.exitsRules) == 0 {
		// Zero Profile (an ignored Compile error). Recognize nothing rather than
		// panicking inside the session's line pipeline.
		return "", false
	}
	line := strings.TrimSpace(stripped)
	var m []string
	for _, rule := range p.exitsRules {
		if strings.HasPrefix(line, rule.guard) {
			m = rule.re.FindStringSubmatch(line)
			if m != nil {
				break
			}
		}
	}
	if m == nil {
		return "", false
	}
	return exitsInner(m, p.spec.Exits.NoneToken, p.spec.Exits.KnownTokens)
}

// exitsInner turns an exits-pattern match into the token list: the exits
// group, then each token of the optional doors group as a door "(dir)". A
// dead end with no doors is the none token. known applies
// ExitsSpec.KnownTokens; a doors group always holds direction words only.
func exitsInner(m []string, noneToken string, known bool) (string, bool) {
	inner := strings.TrimSpace(m[1])
	if strings.EqualFold(inner, noneToken) {
		inner = ""
	}
	var doors []string
	if len(m) > 2 {
		doors = strings.Fields(m[2])
		if len(doors) > 0 && !mapimport.AllDirectionWords(m[2]) {
			return "", false
		}
	}
	if inner == "" && len(doors) == 0 {
		return noneToken, true
	}
	if inner != "" && known && !mapimport.ExitTokensLookValid(inner) {
		return "", false
	}
	if len(doors) == 0 {
		return inner, true
	}
	var b strings.Builder
	b.WriteString(inner)
	for _, d := range doors {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("(" + strings.Trim(d, "()") + ")")
	}
	return b.String(), true
}

// isGlyph reports whether r is in the profile's left-column glyph set.
func (p *Profile) isGlyph(r rune) bool {
	if r < 128 {
		return p.glyphASCII[r]
	}
	for _, g := range p.glyphWide {
		if g == r {
			return true
		}
	}
	return false
}

// glyphRun returns the byte end and rune length of the leading glyph run.
func (p *Profile) glyphRun(line string) (end, runes int) {
	end = len(line)
	for i, r := range line {
		if !p.isGlyph(r) {
			return i, runes
		}
		runes++
	}
	return end, runes
}

// HasLeftColumn reports whether a line begins with a left-column run of at
// least Header.ColumnRun glyphs. Used only by HeaderLastBeforeStripped to
// locate the block header.
//
// Two shapes that start with glyphs are not a column. An ellipsis — a run of
// dots straight into a word («...и тут пол уходит из-под ног») — is prose: a
// minimap row is set off from its prose by spaces. A prompt that starts with a
// bracket («[ 404H 127M ]>») is no column either: a line that ends in '>' AND
// reads as a prompt (the profile's own pattern, else the Tortilla one). A row
// whose description merely ends in '>' («… Надпись <вход>») stays a column.
// Without these a brief block (no column at all) took the line above such a
// line as its name.
func (p *Profile) HasLeftColumn(line string) bool {
	n, dotsOnly := 0, true
	for _, r := range line {
		if !p.isGlyph(r) {
			if dotsOnly && n > 0 && unicode.IsLetter(r) {
				return false
			}
			break
		}
		n++
		if r != '.' {
			dotsOnly = false
		}
	}
	if n < p.spec.Header.ColumnRun {
		return false
	}
	trimmed := strings.TrimSpace(line)
	return !strings.HasSuffix(trimmed, ">") || !p.looksLikePrompt(trimmed)
}

// StripColumn removes the left column from a body line per the profile's strip
// mode, returning the right-hand prose (best-effort). A line that is entirely
// column collapses to "".
func (p *Profile) StripColumn(line string) string {
	switch p.spec.Strip.Mode {
	case StripMinRun:
		end, runes := p.glyphRun(line)
		if runes < p.spec.Strip.MinRun {
			// Run too short to be a real column — keep the whole line.
			return strings.TrimSpace(line)
		}
		return strings.TrimSpace(line[end:])
	case StripFixedWidth:
		// Walk rune starts until column Width; a line of Width runes or fewer has
		// no prose.
		n := 0
		for i := range line {
			if n == p.spec.Strip.Width {
				return strings.TrimSpace(line[i:])
			}
			n++
		}
		return ""
	default: // StripGreedy
		end, _ := p.glyphRun(line)
		return strings.TrimSpace(line[end:])
	}
}

// isBlockStop reports whether the backward block scan must stop at this line.
// Called once per candidate line during reconstruction only — never per
// incoming line — so the prompt regex stays off the hot path.
//
// StopMaxLines is absent by design: MaxLines is enforced by the ring, so a
// block can never exceed it. See StopMaxLines.
func (p *Profile) isBlockStop(line string) bool {
	if p.stopBlank && strings.TrimSpace(line) == "" {
		return true
	}
	if p.stopPrompt && p.promptRE != nil && p.promptRE.MatchString(line) {
		return true
	}
	return false
}

// IsRefusal reports whether a line is this mud's refusal of a movement command.
// It runs on EVERY incoming line, so it is the precompiled patterns and nothing
// else: no space trim (see ProfileSpec.Refusals — `^` is column 0 on purpose), no case
// folding, no allocation. A legacy spec (no refusals field) keeps the original
// substring rule and its one allocation. The zero Profile refuses nothing.
func (p *Profile) IsRefusal(stripped string) bool {
	// Servers that end lines with "\n\r" (Merc/ROM) leave the CR at the START of
	// the next line, where it would defeat every `^` pattern. TrimLeft is a
	// subslice: no allocation. Only CR is dropped; leading spaces stay
	// significant (they keep the indented look-around listing out).
	stripped = strings.TrimLeft(stripped, "\r")
	if p.legacyRefusals {
		return legacyRefusal(stripped)
	}
	for _, re := range p.refusalREs {
		if re.MatchString(stripped) {
			return true
		}
	}
	return false
}

// IsObscured reports an exact configured visibility-loss line. It runs only
// while reconstructing a completed exits block, never on the per-line hot path.
func (p *Profile) IsObscured(line string) bool {
	line = strings.TrimSpace(line)
	for _, marker := range p.obscured {
		if line == marker {
			return true
		}
	}
	return false
}

// selectHeader returns the room name and the first body-line index. ANSI rules
// can return a substring rather than the whole line; found=false means the
// profile must emit an exits-only event instead of guessing a room name.
// brief=true means the block is a room printed without any description (RMUD's
// brief mode, see headerWithoutColumn).
func (p *Profile) selectHeader(block []bufferedLine) (name string, bodyStart int, found, brief bool) {
	switch p.spec.Header.Rule {
	case HeaderFirst:
		for i, l := range block {
			if name := strings.TrimSpace(l.stripped); name != "" {
				return name, i + 1, true, false
			}
		}
		return "", 0, false, false
	case HeaderANSIDelimited:
		if p.spec.Header.ANSILineStart {
			found := -1
			for i, l := range block {
				if found >= 0 {
					// A run of start-coloured lines: a town or narration line
					// printed in the name's colour just before it closes a
					// sentence, a room name does not. Blank lines between are
					// passed over; anything else ends the run.
					if strings.TrimSpace(l.stripped) == "" {
						continue
					}
					if !p.headerCandidate(l) || !endsLikeProse(strings.TrimSpace(block[found].stripped)) {
						break
					}
					found = i
					continue
				}
				if p.headerCandidate(l) {
					found = i
				}
			}
			if found < 0 {
				return "", 0, false, false
			}
			// The name is the whole visible line: a colour change inside it (a
			// highlighted command word, a shop's web address) does not end it.
			return strings.TrimSpace(block[found].stripped), found + 1, true, false
		}
		for i, l := range block {
			start := strings.Index(l.raw, p.ansiHeaderPrefix)
			if start < 0 {
				continue
			}
			remaining := l.raw[start+len(p.ansiHeaderPrefix):]
			end := strings.IndexByte(remaining, '\x1b')
			if end < 0 {
				continue
			}
			if name := strings.TrimSpace(remaining[:end]); name != "" {
				return name, i + 1, true, false
			}
		}
		return "", 0, false, false
	default: // HeaderLastBeforeStripped
		// The block is [preamble?] header [column+desc lines]. The header is the
		// last non-column line immediately preceding the first column-prefixed
		// line, so a following/teleport preamble above it (e.g. "Вы последовали за
		// ...") is excluded. A block with no column line at all is decided by
		// headerWithoutColumn (RMUD's brief mode, or prose with no map).
		//
		// firstMap == 0 (the block STARTS with a column line) must fall through to
		// 0, not 0-1: the `> 0` here is load-bearing against an index panic in the
		// session read loop. TestHeaderBlockStartsWithColumnLine covers it.
		firstMap := -1
		for i, l := range block {
			if p.HasLeftColumn(l.stripped) {
				firstMap = i
				break
			}
		}
		if firstMap > 0 {
			idx := firstMap - 1
			return strings.TrimSpace(block[idx].stripped), idx + 1, true, false
		}
		if firstMap == 0 {
			return strings.TrimSpace(block[0].stripped), 1, true, false
		}
		return p.headerWithoutColumn(block)
	}
}

// headerCandidate reports a line ANSILineStart may take as the room name: it
// opens with the start colour STATE, read as content_sgr reads it
// ("\x1b[37m\x1b[0m\x1b[1mName" opens with "1", a bold yellow narration line
// with "1;33"), it is not blank, and no HeaderSpec.Skip pattern matches it.
func (p *Profile) headerCandidate(l bufferedLine) bool {
	state, _, ok := leadingSGR(strings.TrimLeft(l.raw, " \r"))
	if !ok || state != p.ansiHeaderState {
		return false
	}
	name := strings.TrimSpace(l.stripped)
	if name == "" {
		return false
	}
	return !p.headerSkipped(name)
}

// headerSkipped reports a trimmed line one of HeaderSpec.Skip matches.
func (p *Profile) headerSkipped(trimmed string) bool {
	for _, re := range p.headerSkipREs {
		if re.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// ignoredBodyLine reports a body line BlockSpec.IgnoreLines leaves out.
func (p *Profile) ignoredBodyLine(trimmed string) bool {
	for _, re := range p.ignoreREs {
		if re.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// maxAsideLines bounds how far a parenthesised aside may run (ParenAsides).
const maxAsideLines = 8

// asideEnd returns the index of the line closing a parenthesised aside that
// opens at body[i], or -1 when body[i] opens none. prevEnded says the line
// before it was blank or closed a sentence: a parenthesis in the middle of a
// wrapped sentence is description.
func asideEnd(body []bufferedLine, i int, prevEnded bool) int {
	first := strings.TrimSpace(body[i].stripped)
	if !strings.HasPrefix(first, "(") {
		return -1
	}
	if strings.HasSuffix(first, ")") {
		return i
	}
	if !prevEnded {
		return -1
	}
	for j := i + 1; j < len(body) && j <= i+maxAsideLines; j++ {
		line := strings.TrimSpace(body[j].stripped)
		if line == "" {
			return -1
		}
		if strings.HasSuffix(line, ")") {
			return j
		}
	}
	return -1
}

// headerWithoutColumn picks the room name out of a block that carries no left
// column at all. On RMUD that is BRIEF mode (краткий режим): a step prints the
// room name and the exits line and nothing between them, and the scan back to
// the last blank line collects whatever came before the name as well — the
// prompt printed after the previous answer, the previous room's trailing mob
// lines, a movement preamble («Вы последовали за …»). Taking the first line of
// that block, as the rule used to, named the room after the prompt.
//
// Two rules, so that neither carries it alone:
//
//  1. A prompt ends the block: nothing above the last line that looks like a
//     prompt (the profile's own Prompt pattern, else TortillaPromptPattern)
//     belongs to this room. A prompt the player customised past recognition
//     only leaves this rule silent.
//  2. Of what remains, a single line is the room name. Of several, when the
//     first reads as chatter (it closes a sentence or ends in '>', like a
//     prompt) and the last does not close a sentence, the last is the room
//     name and the block is brief. Anything else keeps the old rule — the first
//     line is the name, the rest the description — so a description printed
//     without a column ("name", "prose") still reads as it always did.
//
// brief reports the first case: the block has no description at all, which
// the tracker reads as "description unknown", never as "description empty".
// found=false (nothing but a prompt before the exits line) makes the
// accumulator emit a nameless, exits-only event, as for a block with no lines.
func (p *Profile) headerWithoutColumn(block []bufferedLine) (name string, bodyStart int, found, brief bool) {
	start := 0
	for i := len(block) - 1; i >= 0; i-- {
		if p.looksLikePrompt(block[i].stripped) {
			start = i + 1
			break
		}
	}
	rest := block[start:]
	if len(rest) == 0 {
		return "", 0, false, false
	}
	last := strings.TrimSpace(rest[len(rest)-1].stripped)
	first := strings.TrimSpace(rest[0].stripped)
	if len(rest) == 1 || (!endsLikeProse(last) && endsLikeChatter(first)) {
		return last, len(block), last != "", true
	}
	return first, start + 1, true, false
}

// briefPromptRE recognises a prompt for headerWithoutColumn when the profile
// has no Prompt pattern of its own (RMUD deliberately has none, see
// TortillaPromptPattern: there it would be a block stop). It runs only while a
// block with no left column is reconstructed, never per incoming line.
var briefPromptRE = regexp.MustCompile(TortillaPromptPattern)

// looksLikePrompt reports whether a block line is a prompt: the profile's own
// Prompt pattern when it has one, else the tortilla preset.
func (p *Profile) looksLikePrompt(line string) bool {
	if p.promptRE != nil {
		return p.promptRE.MatchString(line)
	}
	return briefPromptRE.MatchString(line)
}

// endsLikeProse reports whether a trimmed line closes a sentence. Room names do
// not; description lines, movement preambles and mob lines do.
func endsLikeProse(line string) bool {
	r, _ := utf8.DecodeLastRuneInString(line)
	switch r {
	case '.', '!', '?', '…':
		return true
	}
	return false
}

// endsLikeChatter reports whether a trimmed line reads as something other than
// a room name: a sentence (a mob line, a movement preamble), a mob line closed
// by its state in brackets («…(летает)», «…[в отряде]»), a quotation, or a
// prompt, which ends in '>' however the player customised it. Only the FIRST
// line of a block with no column is asked, and a block whose last line closes
// a sentence keeps the old reading whatever this says.
func endsLikeChatter(line string) bool {
	if endsLikeProse(line) {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(line)
	switch r {
	case '>', ')', ']', '»':
		return true
	}
	return false
}

// endsDescription reports whether this format closes the description before
// this body line: a blank line that completes a run of DescBlankRun, or a line
// opened by one of the content colours. blankRun is the count of blank lines
// seen just before (updated here). Runs once per body line of a completed block,
// never per incoming line.
func (p *Profile) endsDescription(l bufferedLine, blankRun *int) bool {
	if strings.TrimSpace(l.stripped) == "" {
		*blankRun++
		return p.descBlankRun > 0 && *blankRun >= p.descBlankRun
	}
	*blankRun = 0
	return p.contentSGR != nil && p.leadingSGRIsContent(l.raw)
}

// leadingSGRIsContent reports whether a raw line is drawn in a configured
// non-description colour: the colour it OPENS with (its leading SGR state) is
// one, and so is the colour its last visible character is drawn in. A wrapped
// description line that merely starts with a highlighted word
// ("\x1b[1m\x1b[33mcarved marker\x1b[37m\x1b[0m stands by the door.") ends in
// the description's colour and stays description; an ambient line stays bold
// yellow to its end; an object line with an inline-coloured word returns to
// its own colour.
func (p *Profile) leadingSGRIsContent(raw string) bool {
	state, rest, opened := readLeadingSGR(raw)
	if !opened || !p.contentSGR[state.key()] {
		return false
	}
	return p.contentSGR[visibleEndState(state, rest)]
}

// leadingSGRState is the normalised colour state that opens a raw line (see
// sgrState). ok=false when the line opens with no SGR at all or the state is
// the default colour (a bare reset).
func leadingSGRState(raw string) (string, bool) {
	state, _, ok := leadingSGR(raw)
	return state, ok
}

// leadingSGR is leadingSGRState plus the text after the leading sequences.
func leadingSGR(raw string) (state, rest string, ok bool) {
	st, rest, opened := readLeadingSGR(raw)
	key := st.key()
	if !opened || key == "" {
		return "", rest, false
	}
	return key, rest, true
}

// readsWithoutColumn reports a block that the last_before_stripped rule had to
// read without its left column (headerWithoutColumn). On RMUD full mode always
// prints the minimap, so such a block — brief, or one the heuristics read as a
// name and a description — is followed but never written to the map.
func (p *Profile) readsWithoutColumn(block []bufferedLine) bool {
	if p.spec.Header.Rule != HeaderLastBeforeStripped {
		return false
	}
	for _, l := range block {
		if p.HasLeftColumn(l.stripped) {
			return false
		}
	}
	return true
}
