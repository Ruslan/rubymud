package mapper

import "regexp"

// ---------------------------------------------------------------------------
// The builtin detector library.
//
// Two entries, deliberately: one entry proves nothing about a library
// mechanism. The second one is what forces the registry, the reference scheme,
// the grouped selector and the conformance suite to actually be general.
//
//   rmud     — Verified.  Today's RMUDSpec, byte-identical to the original
//              hardcoded detector. This is the DEFAULT (DefaultDetectorKey).
//   diku-en  — Starter.   A plausible English Diku-family spec that NOBODY has
//              run against a live server. Its fixtures are synthetic.
//
// Registration happens in this package's init(), so any binary that links
// `mapper` at all has both — there is no wiring line in main() to forget, and
// the session's default resolution can rely on "rmud" existing.
// ---------------------------------------------------------------------------

func init() {
	RegisterDetector(newRMUDDetector)
	RegisterDetector(newDikuENDetector)
	RegisterDetector(newAlterAeonDetector)
}

// --- rmud ------------------------------------------------------------------

// RMUDDetectorInfo is the builtin RMUD detector's self-description. Verified is
// claimed here and nowhere else: this is the only format that has been run
// against a live server (RMUD, 8034 rooms imported and walked).
func RMUDDetectorInfo() DetectorInfo {
	return DetectorInfo{
		Key:        DefaultDetectorKey,
		Title:      "RMUD",
		MUD:        "RMUD (rmud.ru)",
		Provenance: ProvenanceVerified,
		Description: "The format rubymud's mapper was written against. A room block is " +
			"the room name, then description lines each prefixed by the ASCII minimap " +
			"column, closed by a `[ Exits: ... ]` line; blocks are separated by blank " +
			"lines. Brief mode (the name and the exits line, no description) is " +
			"recognized on its own; the map then follows the player by name and exits. " +
			"Door exits keep their parentheses. This is the default for a session " +
			"with no room format chosen.",
	}
}

func newRMUDDetector() RoomDetector {
	return NewSpecDetector(BuiltinRMUD(), RMUDDetectorInfo()).
		WithConformance(
			StrippedLine(".[ ]-[ ]......... длинная скамья на восемь гребцов"),
			ConformanceCase{
				Name: "block_with_minimap_column",
				Feed: strippedLines(
					"",
					"Вторая",
					".[ ].....      two",
					"[ Exits: N ]",
				),
				Want: []RoomEvent{{Hint: "Вторая", Desc: "two", Exits: "N"}},
			},
			ConformanceCase{
				Name: "dead_end_reports_none",
				Feed: strippedLines(
					"",
					"Глухая каморка",
					"Простая комната.",
					"[ Exits: ]",
				),
				Want: []RoomEvent{{Hint: "Глухая каморка", Desc: "Простая комната.", Exits: "none", NoColumn: true}},
			},
			ConformanceCase{
				Name: "doors_are_preserved_verbatim",
				Feed: strippedLines(
					"",
					"Кормовая каюта",
					".[ ]-[ ]....   Вы стоите в большой каюте.",
					"[ Exits: (N) (E) S (W) (D) ]",
				),
				Want: []RoomEvent{{
					Hint:  "Кормовая каюта",
					Desc:  "Вы стоите в большой каюте.",
					Exits: "(N) (E) S (W) (D)",
				}},
			},
			ConformanceCase{
				Name: "ordinary_output_emits_nothing",
				Feed: strippedLines(
					"Вы говорите: 'привет'",
					"Кто-то machет вам рукой.",
					"Вы получаете 12 монет.",
				),
			},
			// Brief mode (краткий режим): a step prints the name and the exits line
			// only. The prompt above the name is not the name, and the missing
			// description is unknown (Brief), not empty.
			ConformanceCase{
				Name: "brief_block_after_prompt",
				Feed: strippedLines(
					"",
					"912ж 377б -4400123о 7310м Выходы:ВЗ>",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true}},
			},
			ConformanceCase{
				// The previous room's trailing lines (who is here) stay in the ring when
				// no blank line follows them; neither they nor the prompt name the room.
				Name: "brief_steps_with_trailing_lines_and_no_blank",
				Feed: strippedLines(
					"912ж 377б -4400123о 7310м Выходы:ВЗ>",
					"Сторожка шуврина",
					"[ Exits: E ]",
					"Хромой шуврин дремлет у очага.",
					"912ж 377б -4400123о 7308м Выходы:З>",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{
					{Hint: "Сторожка шуврина", Exits: "E", Brief: true, NoColumn: true},
					{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true},
				},
			},
			ConformanceCase{
				// A prompt the player customised past recognition and a movement
				// preamble: the room name is still the line right before the exits.
				Name: "brief_block_with_custom_prompt_and_preamble",
				Feed: strippedLines(
					"",
					"<жизнь 91% бодрость 77%>",
					"Вы последовали за хромым шуврином на восток.",
					"Жмыхорная галерея",
					"[ Exits: (E) W ]",
				),
				Want: []RoomEvent{{Hint: "Жмыхорная галерея", Exits: "(E) W", Brief: true, NoColumn: true}},
			},
			ConformanceCase{
				// Nothing but a prompt before the exits line: no name is visible, so
				// the event carries exits only (as a block with no lines at all).
				Name: "exits_after_only_a_prompt_has_no_name",
				Feed: strippedLines(
					"",
					"912ж 377б -4400123о 7310м Выходы:С>",
					"[ Exits: N ]",
				),
				Want: []RoomEvent{{Exits: "N"}},
			},
			ConformanceCase{
				// Brief steps and a look (which always prints the full room) in one
				// session: the look's block keeps its description, the next step is
				// brief again.
				Name: "brief_steps_around_a_full_look",
				Feed: strippedLines(
					"912ж 377б -4400123о 7310м Выходы:ВЗ>",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
					"",
					"912ж 377б -4400123о 7310м Выходы:ВЗ>",
					"Жмыхорная галерея",
					".[ ]-[*]-[ ]....      Вдоль стены тянутся рамы из зябрины.",
					"[ Exits: E W ]",
					"",
					"912ж 377б -4400123о 7309м Выходы:ВЗ>",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{
					{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true},
					{Hint: "Жмыхорная галерея", Desc: "Вдоль стены тянутся рамы из зябрины.", Exits: "E W"},
					{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true},
				},
			},
			ConformanceCase{
				// Lines that begin with minimap glyphs but are no column: an ellipsis
				// running straight into a word, and a bracketed prompt ending in '>'.
				Name: "ellipsis_and_bracketed_prompt_are_not_a_column",
				Feed: strippedLines(
					"",
					"[ 912H 377M ]>",
					"...и пол под ногами дрогнул.",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true}},
			},
			ConformanceCase{
				// A minimap row whose description ends in '>' is still a column: only
				// a line that reads as a prompt is excluded.
				Name: "minimap_row_ending_in_angle_bracket_is_a_column",
				Feed: strippedLines(
					"",
					"Жмыхорная галерея",
					".[ ]-[ ]....      Над аркой выжжено <вход>",
					".....[*]....      Вдоль стены тянутся рамы из зябрины.",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{{Hint: "Жмыхорная галерея", Desc: "Над аркой выжжено <вход> Вдоль стены тянутся рамы из зябрины.", Exits: "E W"}},
			},
			ConformanceCase{
				// A mob line closed by its state in brackets is chatter, not a name.
				Name: "mob_line_closed_by_brackets_is_chatter",
				Feed: strippedLines(
					"",
					"Шуврин кружит под потолком (летает)",
					"Жмыхорная галерея",
					"[ Exits: E W ]",
				),
				Want: []RoomEvent{{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true, NoColumn: true}},
			},
			ConformanceCase{
				// A description printed without the map column, after a prompt: the
				// prompt is dropped and the old first-line rule names the room.
				Name: "prose_without_column_after_prompt",
				Feed: strippedLines(
					"912ж 377б -4400123о 7310м Выходы:С>",
					"Глухая каморка",
					"Простая комната.",
					"[ Exits: N ]",
				),
				Want: []RoomEvent{{Hint: "Глухая каморка", Desc: "Простая комната.", Exits: "N", NoColumn: true}},
			},
		)
}

// --- diku-en ---------------------------------------------------------------

// DikuENDetectorInfo describes the English Diku starter. Read the Description:
// it is written for the person choosing it in the settings UI, and it says
// plainly that it is unverified and what it does not cover.
func DikuENDetectorInfo() DetectorInfo {
	return DetectorInfo{
		Key:        "diku-en",
		Title:      "Diku-family (English) — starter",
		MUD:        "Generic English Diku/Merc/ROM/Circle",
		Provenance: ProvenanceStarter,
		Description: "STARTER — nobody has run this against a live server; its test " +
			"fixtures are synthetic. It recognizes the two most common English Diku " +
			"exits lines (`There is/are N obvious exit(s): ...`, `The (only) obvious " +
			"exit(s) is/are: ...`, and `There are no obvious exits.`) and takes the " +
			"first line of the block as the room name. The block boundary is the " +
			"universal stat prompt (e.g. `100H 100M 100V >`). It does NOT cover the " +
			"`You see ... exit(s) leading ...` wording — the cheap prefix guard that " +
			"keeps the parser off the hot path is a single literal, and that wording " +
			"shares no prefix with the others; it needs its own format. Copy this and " +
			"adjust it to your server.",
	}
}

// DikuENSpec is the pure-data English Diku-family starter spec.
//
// The exits wordings and prompt fallback are deliberately plausible Diku-family
// defaults, not a claim of live compatibility. They remain Starter until a
// running server verifies the complete profile.
// Neither has been confirmed against a running server BY US — hence Starter.
func DikuENSpec() ProfileSpec {
	count := `(?:no|one|two|three|four|five|six|seven|eight|nine|ten|[0-9]+)`
	return ProfileSpec{
		Name: "diku-en",
		Exits: ExitsSpec{
			Guard:   "There is ",
			Pattern: `^There is ` + count + ` obvious exits?[:.]?\s*(.*?)\s*\.?$`,
			Alt: []ExitsRule{
				{Guard: "There are ", Pattern: `^There are ` + count + ` obvious exits?[:.]?\s*(.*?)\s*\.?$`},
				{Guard: "The only obvious exit", Pattern: `^The only obvious exits? (?:is|are)[:.]?\s*(.*?)\s*\.?$`},
				{Guard: "The obvious exit", Pattern: `^The obvious exits? (?:is|are)[:.]?\s*(.*?)\s*\.?$`},
			},
			NoneToken: "none",
		},
		Block: BlockSpec{
			// The prompt is the boundary here, NOT a blank line: Diku servers routinely
			// print a blank line between the room name and the description, so StopBlank
			// would cut the block in half and lose the name.
			Stops:    []BlockStop{StopPrompt, StopMaxLines},
			MaxLines: 32,
		},
		Prompt: TortillaPromptPattern,
		Strip: StripSpec{
			// There is no left column on a Diku server — no minimap, no gutter. The
			// glyph set is therefore just the space, which makes the strip equivalent to
			// a trim. It is not omitted because Compile (correctly) refuses an empty
			// glyph set for a run-based strip mode, and "trim only" is the honest
			// description of what this format needs.
			Mode:   StripGreedy,
			Glyphs: " ",
		},
		Header: HeaderSpec{
			// No column line exists, so last_before_stripped would degrade to "first"
			// anyway. Saying `first` states the intent instead of relying on that.
			Rule: HeaderFirst,
		},
		// The stock look command and its stock one-letter abbreviation.
		LookCommands: []string{"look", "l"},
		// The stock direction commands and their one-letter abbreviations, the
		// letter first (what a route sends). No Russian: «с» or «вверх» mean
		// nothing on an English Diku and must not queue a step there.
		MoveCommands: map[string][]string{
			"N": {"n", "north"},
			"S": {"s", "south"},
			"E": {"e", "east"},
			"W": {"w", "west"},
			"U": {"u", "up"},
			"D": {"d", "down"},
		},
		// The movement refusals the Diku family shares in its stock source:
		// "Alas, you cannot go that way..." (Diku/Circle) / "...that way." (Merc/ROM);
		// a closed door is "The <door> seems to be closed." / "It seems to be
		// closed." in Circle and "The <door> is closed." in Merc/ROM; "You are too
		// exhausted." and "You need a boat to go there." are common to all of them.
		// The position-gate replies ("No way! You're fighting for your life!" and
		// friends) are left out on purpose: their wording differs between the
		// families, and this starter claims only what the families have in common.
		// Unverified against a live server, like the rest of this profile.
		Refusals: refusalList(
			`^Alas, you cannot go that way`,
			`^The \S+ (?:seems to be|is) closed\.$`,
			`^It seems to be closed\.$`,
			`^You are too exhausted\.$`,
			`^You need a boat to go there\.$`,
		),
	}
}

var builtinDikuEN = MustCompile(DikuENSpec())

// BuiltinDikuEN returns the compiled English Diku starter profile.
func BuiltinDikuEN() Profile { return builtinDikuEN }

func newDikuENDetector() RoomDetector {
	return NewSpecDetector(BuiltinDikuEN(), DikuENDetectorInfo()).
		WithConformance(
			// The filler is the WORST case on purpose, not the average one.
			//
			// Ordinary prose beginning with "The" used to pay the combined exits regex.
			// Independent exact guards keep this worst-case filler on the prefix-only
			// path while preserving both Diku wording families.
			StrippedLine("The large orc hits you very hard."),
			ConformanceCase{
				Name: "there_are_n_obvious_exits",
				Feed: strippedLines(
					"100H 100M 100V > ",
					"The Temple Square",
					"You are standing on the temple square.",
					"There are 3 obvious exits: north, south, east.",
				),
				Want: []RoomEvent{{
					Hint:  "The Temple Square",
					Desc:  "You are standing on the temple square.",
					Exits: "north, south, east",
				}},
			},
			ConformanceCase{
				Name: "the_only_obvious_exit_is",
				Feed: strippedLines(
					"100H 100M 100V > ",
					"A Dead End",
					"The passage stops here.",
					"The only obvious exit is west.",
				),
				Want: []RoomEvent{{
					Hint:  "A Dead End",
					Desc:  "The passage stops here.",
					Exits: "west",
				}},
			},
			ConformanceCase{
				Name: "no_obvious_exits_reports_none",
				Feed: strippedLines(
					"100H 100M 100V > ",
					"A Sealed Vault",
					"Solid rock on every side.",
					"There are no obvious exits.",
				),
				Want: []RoomEvent{{
					Hint:  "A Sealed Vault",
					Desc:  "Solid rock on every side.",
					Exits: "none",
				}},
			},
			ConformanceCase{
				Name: "prompt_bounds_the_block_so_earlier_output_is_excluded",
				Feed: strippedLines(
					"Someone tells you 'meet me at the square'.",
					"100H 100M 100V > ",
					"The Temple Square",
					"There is one obvious exit: north.",
				),
				Want: []RoomEvent{{
					Hint:  "The Temple Square",
					Desc:  "",
					Exits: "north",
				}},
			},
			ConformanceCase{
				// The guard-hit / regex-miss shape, as a correctness case as well as the
				// benchmark filler: these lines are extremely common on a Diku server and
				// must never be mistaken for an exits line.
				Name: "prose_that_passes_the_cheap_guard_still_emits_nothing",
				Feed: strippedLines(
					"The large orc hits you very hard.",
					"The door swings shut behind you.",
					"There is a sword here.",
				),
			},
			ConformanceCase{
				Name: "ordinary_prose_starting_with_the_emits_nothing",
				Feed: strippedLines(
					"The guard glares at you.",
					"The door is locked.",
					"The obvious thing to do is leave.",
				),
			},
		)
}

// --- alter-aeon -------------------------------------------------------------

// AlterAeonDetectorInfo describes the Alter Aeon format. It is built from the
// SHAPE of a real session log (which lines carry which colour, where the blank
// lines fall); its fixtures are synthetic, and no one has mapped a live server
// with it yet — hence Starter.
func AlterAeonDetectorInfo() DetectorInfo {
	return DetectorInfo{
		Key:        "alter-aeon",
		Title:      "Alter Aeon — starter",
		MUD:        "Alter Aeon (English, Diku-derived)",
		Provenance: ProvenanceStarter,
		Description: "STARTER — derived from the layout of a real session log; the " +
			"fixtures are synthetic and nobody has mapped a live server with it yet. " +
			"The room name is the line that starts bold (SGR 1); the description runs " +
			"until the first line that opens with a non-description colour — the " +
			"bold yellow time-of-day line, an object (magenta) or a creature (cyan) — " +
			"and none of those is ever part of the room's identity. The " +
			"`[Exits: east west northeast ]` " +
			"line comes after the contents, and the `<62hp 66m 161mv>` prompt bounds " +
			"the block, so a customised prompt needs the prompt pattern adjusted.",
	}
}

// AlterAeonSpec is the Alter Aeon room format.
//
// A room as the server prints it (colours as SGR parameters):
//
//	<1>prompt<0>          bold prompt, blank lines around it
//	<1>Room name          bold, alone on its line, reset on the next line
//	<0>description...     one or more lines; single blank lines may occur and
//	                      words may be highlighted mid-line (<1><33>…<37><0>)
//	<1><33>time of day    optional ambient line, changes with the hour
//	<0><35>an object      objects; a following line may carry no SGR at all
//	<36>a creature        creatures and players
//	<37><0>[Exits: east west ]
//
// The blank lines between those parts vary (one, two, or none), so the exits
// line coming AFTER the contents is split from the description by COLOUR: the
// prompt bounds the block and ContentSGR ends the description at the first
// line opening with the ambient, object or creature colour.
func AlterAeonSpec() ProfileSpec {
	return ProfileSpec{
		Name: "alter-aeon",
		Exits: ExitsSpec{
			Guard: "[Exits:",
			// With autodoor on, closed doors follow in their own brackets:
			// "[Exits: north west ] [Doors: east ]" — the second group.
			Pattern:   `^\[Exits:\s*(.*?)\s*\](?:\s*\[Doors:\s*(.*?)\s*\])?$`,
			NoneToken: "none",
			// In-game help prints "[Exits: <directions> ]": not a room. A word
			// naming something to enter ("tree") is kept as written.
			KnownTokens: true,
		},
		Block: BlockSpec{
			// Blank lines are inside the block (around the name, inside and after
			// the description), so the prompt is the boundary. Contents can be long
			// in a busy room; 64 keeps the ring bounded.
			Stops:      []BlockStop{StopPrompt, StopMaxLines},
			MaxLines:   64,
			ContentSGR: []string{"1;33", "35", "36"},
			// A parenthesised help paragraph for new players ("(This place
			// is …)") is not the room's description.
			ParenAsides: true,
		},
		// "<120hp 80m 150mv>"; in a fight more fields and the target follow:
		// "<71hp 67m 180mv 32ac> a wounded bandit <pretty hurt>".
		Prompt: `^<-?[0-9]+hp -?[0-9]+m -?[0-9]+mv(?: [^<>]*)?>`,
		Strip: StripSpec{
			// No left column: trim only (see DikuENSpec).
			Mode:   StripGreedy,
			Glyphs: " ",
		},
		Header: HeaderSpec{
			Rule:          HeaderANSIDelimited,
			ANSIStart:     "1",
			ANSILineStart: true,
			// Walking out of or into a town prints this before the room name.
			Skip: []string{`^You have (?:left|entered) .+\.$`},
		},
		// The probe is `exits`, Alter Aeon's counterpart of RMUD's scan: it names
		// the room each exit leads to ("north        - A small lean-to"), where
		// its own `scan` lists only creatures and leaves an empty neighbour
		// without a hint. The direction is the whole lower-case word padded to a
		// column; the hint is the room name after " - " (a dark room may print a
		// note instead; any text is kept). The "You can go the following
		// directions:" header matches no prefix, and the prompt ends the reply.
		Scan: &ScanSpec{
			Command: "exits",
			Directions: []ScanDirectionSpec{
				{Dir: "N", Prefix: "north"}, {Dir: "E", Prefix: "east"},
				{Dir: "S", Prefix: "south"}, {Dir: "W", Prefix: "west"},
				{Dir: "U", Prefix: "up"}, {Dir: "D", Prefix: "down"},
				{Dir: "NE", Prefix: "northeast"}, {Dir: "NW", Prefix: "northwest"},
				{Dir: "SE", Prefix: "southeast"}, {Dir: "SW", Prefix: "southwest"},
			},
			HintPattern: `^-\s*(.*)$`,
			// At night every exit answers this instead of a room name.
			HintIgnore: []string{`(?i)^too dark to tell\.?$`},
		},
		LookCommands: []string{"look", "l"},
		MoveCommands: map[string][]string{
			"N": {"n", "north"},
			"S": {"s", "south"},
			"E": {"e", "east"},
			"W": {"w", "west"},
			"U": {"u", "up"},
			"D": {"d", "down"},
			// Diagonals, the FULL word first: that is what a route sends, and
			// the client's speedwalk would split a bare "ne" into "n" and "e".
			"NE": {"northeast", "ne"},
			"NW": {"northwest", "nw"},
			"SE": {"southeast", "se"},
			"SW": {"southwest", "sw"},
		},
		// The Diku-family stock replies (see DikuENSpec), the plainer "You can't
		// go that way" wording, and what Alter Aeon prints for a blocked exit
		// ("The outcropping blocks your way.", "A sentry blocks your path,
		// preventing you from passing.", "... is blocking your way ...") and a
		// fight. A line with a quote is speech, never a refusal. The hint line
		// after "Alas, ..." ("(use the 'exits' or 'look' commands ...)") is not
		// a second refusal.
		Refusals: refusalList(
			`^Alas, you cannot go that way`,
			`^[^'"]*\bblocks your (?:way|path)\b`,
			`^[^'"]*\bis blocking your way\b`,
			`^You can't just walk away from a fight!`,
			`^You (?:can't|cannot) go that way`,
			`^The \S+ (?:seems to be|is) closed\.$`,
			`^It seems to be closed\.$`,
			`^You are too exhausted\.$`,
			`^You need a boat to go there\.$`,
		),
		// The server's kxwt protocol, turned on at login: room identity by vnum,
		// zones by area, placement by the game's coordinates. A recall is a
		// teleport, not a passage.
		Kxwt: &KxwtSpec{Enabled: true, AutoEnable: true, TeleportCommands: []string{"recall"}},
	}
}

var builtinAlterAeon = MustCompile(AlterAeonSpec())

// BuiltinAlterAeon returns the compiled Alter Aeon profile.
func BuiltinAlterAeon() Profile { return builtinAlterAeon }

// Synthetic Alter Aeon-shaped fixture text. Invented names and prose.
const (
	aaPrompt = "\x1b[1m<120hp 80m 150mv>\x1b[0m"
	aaExits  = "\x1b[37m\x1b[0m[Exits: east west northeast ]"
)

func newAlterAeonDetector() RoomDetector {
	return NewSpecDetector(BuiltinAlterAeon(), AlterAeonDetectorInfo()).
		WithConformance(
			ansiLine("\x1b[36mA lanky tinker hums a tune.\x1b[0m"),
			ConformanceCase{
				Name: "room_with_contents_after_two_blank_lines",
				Feed: ansiLines(
					aaPrompt,
					"",
					"\x1b[1mBy the Copper Pump",
					"\x1b[0mThe cobbles here are slick around a squat copper pump.",
					"A gutter runs off toward the lane.",
					"",
					"",
					"\x1b[35mA dented pail lies on its side.",
					"\x1b[35mA small \x1b[1m\x1b[33mbrass key\x1b[0m\x1b[35m glints in a crack.",
					"\x1b[36mA lanky tinker hums a tune.",
					aaExits,
				),
				Want: []RoomEvent{{
					Hint:  "By the Copper Pump",
					Desc:  "The cobbles here are slick around a squat copper pump. A gutter runs off toward the lane.",
					Exits: "east west northeast",
				}},
			},
			ConformanceCase{
				Name: "single_blank_line_inside_the_description_is_kept",
				Feed: ansiLines(
					aaPrompt,
					"",
					"\x1b[1mThe Lantern Hall",
					"\x1b[0mRows of unlit lanterns hang from the beams.",
					"",
					"A faint smell of oil lingers.",
					"",
					"",
					"\x1b[36mA sleepy lamplighter dozes here.",
					aaExits,
				),
				Want: []RoomEvent{{
					Hint:  "The Lantern Hall",
					Desc:  "Rows of unlit lanterns hang from the beams. A faint smell of oil lingers.",
					Exits: "east west northeast",
				}},
			},
			ConformanceCase{
				Name: "room_without_contents_with_and_without_the_double_blank",
				Feed: ansiLines(
					aaPrompt,
					"",
					"\x1b[1mA Quiet Bend",
					"\x1b[0mThe path curls around a mossy stone.",
					"",
					"",
					"\x1b[37m\x1b[0m[Exits: south up ]",
					"",
					aaPrompt,
					"",
					"\x1b[1mA Quiet Bend",
					"\x1b[0mThe path curls around a mossy stone.",
					"\x1b[37m\x1b[0m[Exits: south up ]",
				),
				Want: []RoomEvent{
					{Hint: "A Quiet Bend", Desc: "The path curls around a mossy stone.", Exits: "south up"},
					{Hint: "A Quiet Bend", Desc: "The path curls around a mossy stone.", Exits: "south up"},
				},
			},
			ConformanceCase{
				// A command that re-shows the room wraps it in yellow dashed lines;
				// the dashes are not the name and the trailing one is not a room.
				Name: "dashed_redisplay",
				Feed: ansiLines(
					aaPrompt,
					"",
					"\x1b[1m\x1b[33m----------------------------------------\x1b[0m",
					"\x1b[1mBy the Copper Pump",
					"\x1b[0mThe cobbles here are slick around a squat copper pump.",
					"",
					"",
					"\x1b[35mA dented pail lies on its side.",
					aaExits,
					"\x1b[1m\x1b[33m----------------------------------------\x1b[0m",
					"",
					aaPrompt,
				),
				Want: []RoomEvent{{
					Hint:  "By the Copper Pump",
					Desc:  "The cobbles here are slick around a squat copper pump.",
					Exits: "east west northeast",
				}},
			},
			ConformanceCase{
				// Contents straight after the description, no blank lines: the
				// content colour still ends the description.
				Name: "contents_without_blank_lines_end_the_description_by_colour",
				Feed: ansiLines(
					aaPrompt,
					"\x1b[1mThe Lantern Hall",
					"\x1b[0mRows of unlit lanterns hang from the beams.",
					"\x1b[36mA sleepy lamplighter dozes here.",
					aaExits,
				),
				Want: []RoomEvent{{
					Hint:  "The Lantern Hall",
					Desc:  "Rows of unlit lanterns hang from the beams.",
					Exits: "east west northeast",
				}},
			},
			ConformanceCase{
				// The time-of-day line changes with the hour: never description.
				// Contents open with a reset and later lines carry no colour of
				// their own; a highlighted word inside the description stays.
				Name: "ambient_line_and_uncoloured_content_continuation",
				Feed: ansiLines(
					aaPrompt,
					"",
					"\x1b[1mThe Mouth of a Burrow",
					"\x1b[0mA low opening yawns in the hillside.",
					"",
					"Roots hang over a \x1b[1m\x1b[33mcarved marker\x1b[37m\x1b[0m half sunk in clay.",
					"",
					"\x1b[1m\x1b[33mPale morning light seeps in from outside.",
					"",
					"\x1b[0m\x1b[35mA pair of muddy clogs rests here.",
					"A bent spade lies here.",
					aaExits,
					"",
					aaPrompt,
					"",
					"\x1b[1mThe Mouth of a Burrow",
					"\x1b[0mA low opening yawns in the hillside.",
					"",
					"Roots hang over a \x1b[1m\x1b[33mcarved marker\x1b[37m\x1b[0m half sunk in clay.",
					"",
					"\x1b[1m\x1b[33mThe last of the dusk fades away.",
					"",
					aaExits,
				),
				Want: []RoomEvent{
					{Hint: "The Mouth of a Burrow", Desc: "A low opening yawns in the hillside. Roots hang over a carved marker half sunk in clay.", Exits: "east west northeast"},
					{Hint: "The Mouth of a Burrow", Desc: "A low opening yawns in the hillside. Roots hang over a carved marker half sunk in clay.", Exits: "east west northeast"},
				},
			},
			ConformanceCase{
				Name: "ordinary_output_emits_nothing",
				Feed: ansiLines(
					aaPrompt,
					"\x1b[36mA lanky tinker hums a tune.\x1b[0m",
					"You say 'hello'",
					"[Exits are what you make of them]",
				),
			},
		)
}

// ansiSGRRE strips SGR sequences from fixture text. Fixtures only.
var ansiSGRRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

// ansiLine builds a Line from raw fixture text the way the session does: Raw
// keeps the escapes, Stripped drops them.
func ansiLine(raw string) Line { return Line{Stripped: ansiSGRRE.ReplaceAllString(raw, ""), Raw: raw} }

func ansiLines(lines ...string) []Line {
	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		out = append(out, ansiLine(l))
	}
	return out
}

// strippedLines is fixture sugar: fixtures are written as plain text, and a
// declarative detector never reads Line.Raw.
func strippedLines(lines ...string) []Line {
	out := make([]Line, 0, len(lines))
	for _, l := range lines {
		out = append(out, StrippedLine(l))
	}
	return out
}
