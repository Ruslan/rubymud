// Package walkfixture turns a recorded RMUD session into a *walk* (ordered room
// observations and the moves between them), anonymizes a walk into a committed
// E2E fixture, and serves such a fixture as a deterministic loopback MUD.
//
// Only the anonymized fixtures are committed. The extractor's raw output keeps
// real game text and must stay in the gitignored tmp/ directory; see
// go/cmd/e2e-walk-extract.
//
// Room blocks are recognised by the real builtin `rmud` room-format profile
// (mapper.BuiltinRMUD through mapper.SpecDetector), and moves by the mapper's own
// movement words (the rmud format, rmudMoveDir). There is deliberately no second parser
// here: the fixtures must exercise exactly what the live session runs.
package walkfixture

import (
	"strings"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
)

// Line is one server-output line, in log order.
type Line struct {
	ID    int64
	Plain string
	Raw   string
}

// Command is one command the client sent. AnchorID is the id of the last log
// line that was visible when it was sent: the command follows that line.
type Command struct {
	AnchorID int64
	Text     string
	// Source is "player" for typed input/keys and "trigger" for commands sent by
	// automation.
	Source string
}

// Observation is one parsed room block.
type Observation struct {
	LogID    int64  `json:"log_id"`
	Hint     string `json:"hint"`
	Desc     string `json:"desc"`
	Exits    string `json:"exits"`
	Obscured bool   `json:"obscured,omitempty"`
	// FP is the mapper fingerprint (hint+desc+exit directions, doors ignored).
	FP string `json:"fp"`
	// TextFP ignores the exits: equal TextFP and different FP is an exits change.
	TextFP string `json:"text_fp"`
}

// Event kinds of a raw walk.
const (
	EventMove       = "move"        // a room block answering a queued movement command
	EventRefused    = "refused"     // a refusal line answering a queued movement command
	EventRelocated  = "relocated"   // a room block nobody's movement command explains
	EventCommand    = "command"     // a non-movement command (door opener, flee, recall...)
	EventLostMove   = "lost_move"   // a movement command that was never answered
	EventServerNote = "server_note" // a server line that hints at a relocation cause
)

// Event is one entry of a raw walk.
type Event struct {
	Kind    string       `json:"kind"`
	LogID   int64        `json:"log_id"`
	Command string       `json:"command,omitempty"`
	Source  string       `json:"source,omitempty"`
	Dir     string       `json:"dir,omitempty"`
	Room    *Observation `json:"room,omitempty"`
	Text    string       `json:"text,omitempty"`
	// Context holds, for a relocation, the commands sent and the notable server
	// lines seen since the previous room block (private raw text, tmp/ only).
	Context []string `json:"context,omitempty"`
}

type pendingMove struct {
	dir     string
	command string
	source  string
	logID   int64
}

// lostMoveAfterLines drops a queued move nobody answered after this many
// server lines, so one unrecognised reply cannot shift every later pairing.
const lostMoveAfterLines = 80

// Extractor pairs commands with the room blocks and refusals that answer them.
// Feed lines and commands in log order (a command right after its anchor line).
type Extractor struct {
	det     *mapper.SpecDetector
	pending []pendingMove
	// headAge counts server lines since the queue head last changed.
	headAge int
	events  []Event
	context []string
}

// NewExtractor uses the builtin RMUD room format.
func NewExtractor() *Extractor {
	return &Extractor{det: mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{})}
}

// Events returns the walk so far.
func (e *Extractor) Events() []Event { return e.events }

// DropEvents forgets the events returned so far (a streaming consumer keeps
// memory flat); the detector and the move queue are kept.
func (e *Extractor) DropEvents() { e.events = e.events[:0] }

// FeedCommand records one sent command.
func (e *Extractor) FeedCommand(c Command) {
	text := strings.TrimSpace(c.Text)
	if text == "" {
		return
	}
	if dir, ok := rmudMoveDir(text); ok {
		e.pending = append(e.pending, pendingMove{dir: dir, command: text, source: c.Source, logID: c.AnchorID})
		return
	}
	e.events = append(e.events, Event{Kind: EventCommand, LogID: c.AnchorID, Command: text, Source: c.Source})
	e.note("> " + text)
}

// FeedLine records one server line.
func (e *Extractor) FeedLine(l Line) {
	if len(e.pending) > 0 {
		e.headAge++
		if e.headAge > lostMoveAfterLines {
			head := e.pop()
			e.events = append(e.events, Event{Kind: EventLostMove, LogID: head.logID, Command: head.command, Source: head.source, Dir: head.dir})
		}
	}
	plain := strings.TrimRight(l.Plain, "\r")
	if e.det.IsMoveRefusal(plain) {
		if len(e.pending) > 0 {
			head := e.pop()
			e.events = append(e.events, Event{Kind: EventRefused, LogID: l.ID, Command: head.command, Source: head.source, Dir: head.dir, Text: plain})
		} else {
			e.note(plain)
		}
	} else if relocationHint(plain) {
		e.note(plain)
	}
	raw := l.Raw
	if raw == "" {
		raw = l.Plain
	}
	ev, ok := e.det.Feed(mapper.Line{Stripped: l.Plain, Raw: raw})
	if !ok {
		return
	}
	obs := &Observation{
		LogID: l.ID, Hint: ev.Hint, Desc: ev.Desc, Exits: ev.Exits, Obscured: ev.Obscured,
		FP: mapimport.Fingerprint(ev.Hint, ev.Desc, ev.Exits), TextFP: mapimport.Fingerprint(ev.Hint, ev.Desc, ""),
	}
	if len(e.pending) > 0 {
		head := e.pop()
		e.events = append(e.events, Event{Kind: EventMove, LogID: l.ID, Command: head.command, Source: head.source, Dir: head.dir, Room: obs})
	} else {
		e.events = append(e.events, Event{Kind: EventRelocated, LogID: l.ID, Room: obs, Context: e.context})
	}
	e.context = nil
}

// rmudMoves is the builtin rmud format's movement vocabulary. The walks are
// RMUD sessions and the fixtures are served as RMUD, so every "is this a step"
// question in this package is the rmud format's, as the live session asks it.
var rmudMoves = func() *mapper.MoveTable { p := mapper.BuiltinRMUD(); return p.Moves() }()

func rmudMoveDir(cmd string) (string, bool) { return rmudMoves.MoveDir(cmd) }

func (e *Extractor) pop() pendingMove {
	head := e.pending[0]
	e.pending = e.pending[1:]
	e.headAge = 0
	return head
}

func (e *Extractor) note(text string) {
	if len(e.context) >= 24 {
		copy(e.context, e.context[1:])
		e.context = e.context[:len(e.context)-1]
	}
	e.context = append(e.context, text)
}

// relocationHint keeps server lines worth reading when a room block appears
// without a movement command: the extractor's raw output shows them next to
// the relocation so causes (flee, recall, death, summons, following) can be
// counted. It is a coarse keyword filter, not a classifier.
func relocationHint(plain string) bool {
	lower := strings.ToLower(plain)
	for _, key := range relocationKeywords {
		if strings.Contains(lower, key) {
			return true
		}
	}
	return false
}

var relocationKeywords = []string{
	"сбежал", "бежать", "убежал", "паник", "мертв", "умерл", "убил", "возврат", "молитв",
	"призвал", "перенес", "переместил", "телепорт", "портал", "следуете", "последовал",
	"упали", "уносит", "течение", "вспышк", "исчез", "появил",
}
