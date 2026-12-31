package mapper

import (
	"strconv"
	"strings"
	"time"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/storage"
)

// Confidence is the tracker's freshness/position confidence: green = anchored
// (room-event matched a resolved
// cell), yellow = tracker-only (dead-reckoning, no legit resolve), red = lost
// (mismatch, no anchor).
type Confidence string

const (
	Green  Confidence = "green"  // 🟢 anchored
	Yellow Confidence = "yellow" // 🟡 tracker-only
	Red    Confidence = "red"    // 🔴 lost
)

// pendingCap bounds the FIFO pending-moves queue (speedwalks/aliases can enqueue
// many directions before the first room block). Beyond this we drop the head so
// the queue can never grow without bound.
const pendingCap = 64

// Position is the tracker's current best guess. Valid=false means no position at
// all (start of session / never anchored).
type Position struct {
	Valid      bool
	Coord      Coord
	Confidence Confidence
	Reason     string // populated on yellow/red

	// Exit diff, populated when we degrade to yellow by ASSUMING a predicted cell
	// on a soft/hard mismatch (the room-event did not exactly match the map cell,
	// but we still know the travel direction). These describe how the live event's
	// exits differ from the assumed map cell's exits:
	//   ExitsAddedLive   = +live : dirs the game reports that the map lacks (e.g. a
	//                      room that grew a U exit over years of new content).
	//   ExitsRemovedMap  = -map  : dirs the map has that the game no longer reports.
	// Empty on green/red and when there is no mismatch to describe. Consumers
	// (mud_where, room_position broadcast, a future map-patch tool) surface these
	// so accepting "the map is outdated" stays a conscious manual re-anchor.
	ExitsAddedLive  []string
	ExitsRemovedMap []string

	// ExitsNewLive: directions the current room block prints that the MAPPED cell
	// at Coord does not store at all — absent from its printed exits (EDirs) and
	// from its own connectivity bits (CH). "A new exit opened here." It is filled
	// on EVERY path where the block describes a mapped cell (green or yellow), not
	// only where the exits diverged, and is recomputed against a rebuilt index.
	//
	// Pure reporting: it never moves the position, never changes confidence, and
	// is not a write request — the map pane draws it as a potential passage while
	// the player stands here, and the manual "update cell" action stays the way
	// to record it. Distinct from ExitsAddedLive, which belongs to the divergence
	// paths (it drives their reason text, the step-0 reset and the patch payload)
	// and is relative to EDirs alone. Nil off a mapped, described cell.
	//
	// An edge derived from a NEIGHBOUR's exits line does not exclude a direction:
	// it is not this cell's printed exit, and a concealed passage (drawn dashed)
	// that the room starts printing is exactly "a hidden exit opened".
	ExitsNewLive []string

	// EventDescribesCell reports whether the room-event that produced THIS
	// position actually describes the cell at Coord. It is read-only reporting —
	// it takes part in NO reconciliation decision and is deliberately absent from
	// snapshot(), so it can never affect change detection or the room_position
	// broadcast cadence.
	//
	// The distinction matters to any WRITE that copies the live room text into
	// the map cell at Coord (the «Записать комнату» autorecord). Valid+Coord alone
	// are not enough: several branches legitimately hold the LAST-KNOWN coord
	// while the player has demonstrably moved somewhere else (ambiguous neighbor
	// match, hint-less pipe event, text veto, true loss). Writing the live text
	// into Coord in those states would overwrite a good, unrelated room.
	//
	// True only where the event resolved TO the cell now at Coord:
	//   step 1  confirmed dead-reckoned step (🟢 at the predicted cell)
	//   step 1b a mapper-owned hop's landing (🟢, or 🟡 with the exits diverged)
	//   step 2  neighbor/seam match (🟢 at the matched cell)
	//   step 3  unique-fingerprint auto-resync (🟢 at the resolved cell)
	//   step 5a hint agrees, exits diverged (🟡 at the assumed cell)
	//   step 5c predicted cell absent from the map (🟡 at the dead-reckoned coord)
	// and after Anchor(), where a human explicitly asserts "I am in this cell".
	// Step 0 (nothing moved: a look with an empty queue) leaves the position, and
	// with it this flag, exactly as it was.
	//
	// False everywhere else: 2-ambiguous, 4 (hint-less), 5b (text veto), 6 (true
	// loss), and with no index at all.
	EventDescribesCell bool

	// OnlyExitsAdded marks a 🟡 dead-reckoned step (5a, or a walk hop's 1b)
	// from a 🟢 cell whose block is the predicted cell by name — and by
	// description, when the block has one — and differs from it only by exits
	// the game prints and the map lacks (ExitsAddedLive set, ExitsRemovedMap
	// empty): a room that grew a passage. A step from a 🟡 never carries it,
	// so it cannot chain. The position stays 🟡, as for any step; a map walk
	// alone accepts it as its hop's landing (session.ObserveMapWalkPosition),
	// because the walk sent exactly that step and the next step's block checks
	// the cell again.
	// Like EventDescribesCell it is reporting only and absent from snapshot().
	OnlyExitsAdded bool
}

// Tracker is the per-session backend position state machine. It is NOT safe for
// concurrent use; the owning session serializes access (parser feed and move
// detection both run under the session's coordination). It holds the active
// set's index and the FIFO pending-moves queue.
// lookReplyWindow bounds how long after a player command a room block may still
// be read as that command's reply (a look). Past it, the block is read exactly
// as if nothing had been sent — as a move — which is the safe direction: it can
// cost a look on a very laggy link its "nothing moved" reading (the pre-rule
// behaviour: a jump to an identical neighbour or a 🔴), but it can never let a
// forgotten chat line hold a position the server has since moved. Three seconds
// is far above a normal round trip (tens to a few hundred milliseconds in the
// field logs) and well below the pace at which a player is dragged around.
const lookReplyWindow = 3 * time.Second

// lookAnswerWindow bounds how long a LOOK (a command the room format names in
// LookCommands, see NoteLook) stays outstanding, counted from the look itself.
// A look is answered by a room block, always and in order, so unlike chat or an
// action it cannot be "long since answered" while no block has arrived: a server
// still processing earlier commands answers it late, and a field log has look
// replies 3.0–4.7 s after the look (queued behind a batch of the player's own
// earlier commands) with a tail to ~10 s. The bound keeps a look that never
// produced a block (asleep, blind, the link stalled) from holding the position:
// past it the look no longer counts, whatever else was sent since.
const lookAnswerWindow = 15 * time.Second

type Tracker struct {
	idx     *Index
	pos     Position
	pending []string // canonical direction letters awaiting confirmation

	// lastFP is the fingerprint of the room event that produced the current
	// position, kept only while that event described the cell (never on 🔴). It lets a repeat of the same block with nothing queued (a look)
	// be recognised as "nothing moved" even where the map has no room to compare
	// against — the unrecorded cell «Записать комнату» is about to write. Anything
	// that moves the position by fiat (anchor, index reset, invalidation) clears it.
	lastFP string

	// anchorUnseen: the position is a human anchor on a cell the map does not
	// have, and no block has described it since. The anchor is the player's
	// statement "I am here", but it carries no room text, so lastFP is empty and
	// a look reprinting the room matched nothing and lost the position — on an
	// empty map set, right where «Записать комнату» tells the player to look
	// first. The first block that answers a look command there (and that no
	// recorded room carries) is taken as the anchored cell's own block. Spent
	// by the next block whatever it is; cleared by anything that moves the
	// position by fiat.
	anchorUnseen bool

	// briefGuess: the position is a 🟡 that a brief block (name and exits, no
	// description) picked out by itself, with no movement context (reconcile
	// step 3). A full block that is this cell word for word — a look — turns it
	// 🟢 (step 0). Spent by every reconcile that moves the position, and cleared
	// by anything that moves it by fiat.
	briefGuess bool

	// liveExits: the canonical exits of that same block, kept under the same
	// rule as lastFP (only while it describes the held cell). It is what
	// Position.ExitsNewLive is computed from, and what lets an index rebuild
	// recompute it without waiting for the next block.
	liveExits []string

	// commandSent / commandAt: the player sent a command that is not a queued
	// move (a look, an action, chat) after the last queued move, at commandAt.
	// Only a block answering such a command can be a look; one that arrives with
	// nothing outstanding (following, an escort, a server push) is a move by
	// definition. Set by NoteCommand; spent by PushMove (the server replies in
	// order, so the command was answered before the move's block), by the next
	// block that arrives with nothing queued, and by lookReplyWindow.
	commandSent bool
	commandAt   time.Time
	// answering is commandSent within lookReplyWindow, or a look still within
	// its lookAnswerWindow; fixed once per reconcile so every rule in one
	// reconcile reads the same answer.
	answering bool
	// lookSent / lookAt: among the outstanding commands is one the room format
	// names as a look (NoteLook), sent at lookAt. Spent like commandSent, but
	// windowed by lookAnswerWindow from lookAt — never refreshed by a later
	// command, so chat cannot keep a block-less look alive. answeringLook is its
	// per-reconcile reading. It widens answering (a late look reply is still a
	// look) and gates the adoption of a block after an anchor on an unmapped
	// cell: there the block becomes a cell's identity, so chat or an action
	// answered by a server push must not pass for a look.
	lookSent      bool
	lookAt        time.Time
	answeringLook bool

	// departed is the cell the last consumed queued step left, recorded only
	// when the block that consumed it answered nothing but that step (no command
	// sent after its push). Then the server demonstrably accepted the step, so a
	// look that merely reprints the same block can never put us back there (see
	// "same block again"). A step consumed by a look's block may be a phantom — a
	// refusal the tracker did not recognise — and proves nothing.
	departed   Coord
	departedOK bool

	// now is the tracker's clock: time.Now unless a test injects one.
	now func() time.Time

	// pushedAt is when the newest queued move was pushed (staleStepAge).
	pushedAt time.Time

	// hop: a mapper-owned move (a map-walk hop across a seam or portal) whose
	// exact landing the FIFO cannot carry, because the FIFO holds directions and
	// predicts them against the graph (see ExpectLanding). Outstanding from the
	// hop's write until the next block, which it is consumed by.
	hop *expectedHop

	// lookAhead: a look was still outstanding (lookSent, within its window)
	// when the oldest move now queued — or an outstanding hop — was sent, with
	// nothing queued before it. Replies come in order, so the next block is
	// that look's reply, not the move's: "см" then a walk step sent before the
	// room came back. It is spent by the next block, whatever it is (see
	// reconcile, "THE LOOK BEFORE THE MOVE"). lookAnswered marks the reconcile
	// that read the block as that reply, so it consumes neither the move nor
	// the hop.
	lookAhead    bool
	lookAheadAt  time.Time // when that look was sent: it expires like any look
	lookAnswered bool

	// lookClears counts the queues a look cleared (reconcile step 5d).
	lookClears uint64
}

// staleStepAge is how old the newest queued move must be before a look
// answered in place may clear the queue (reconcile step 5d): a move's own
// block comes right after it, a look sent after a refused move well after.
const staleStepAge = lookReplyWindow + time.Second

// LookClears counts the times a look answered in place cleared queued moves
// the MUD had refused in words the format does not know. A death-trap hold
// waiting for those moves must not be released by that: the session compares
// this count across the wait.
func (t *Tracker) LookClears() uint64 { return t.lookClears }

// SetClock replaces the tracker's clock (tests, replays).
func (t *Tracker) SetClock(now func() time.Time) { t.now = now }

func (t *Tracker) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// NewTracker builds a tracker over an index (may be nil => everything degrades
// to red / no-op). The initial position is invalid+red (no anchor yet).
func NewTracker(idx *Index) *Tracker {
	return &Tracker{idx: idx, pos: Position{Confidence: Red, Reason: "no position yet"}}
}

// SetIndex swaps the index (active-set change / import). Position is invalidated
// because coords are only meaningful within one set; the queue is flushed.
func (t *Tracker) SetIndex(idx *Index) {
	t.idx = idx
	t.pos = Position{Confidence: Red, Reason: "index rebuilt — position reset"}
	t.pending = t.pending[:0]
	t.lastFP = ""
	t.anchorUnseen = false
	t.briefGuess = false
	t.liveExits = nil
	t.departedOK = false
	t.hop = nil
	t.lookAhead = false
}

// SetIndexPreservingPosition swaps the index to a rebuilt one (a topology write
// changed the graph, so the index must be rebuilt) WITHOUT resetting the tracker
// to 🔴 when the player has not moved. It captures the current
// (coord, confidence, pending queue) before the swap and, if that coord STILL
// EXISTS in the new index, restores the position + confidence + pending queue
// verbatim. It falls to 🔴 (SetIndex semantics) only when there is no valid
// position to preserve or the current cell no longer exists in the new index
// (e.g. it was deleted by the write). The confidence changes in one case only:
// a 🟡 that stood for exits the map had wrong turns 🟢 when the edit made the
// cell what the block on screen shows (confirmEditedCell). An outstanding hop
// (ExpectLanding) is kept while its landing exists. This is the topology-write
// refresh path: adding an exit to the CURRENT room must NOT lose position (same
// footgun class as the annotation-DT reset — a naive SetIndex would flush
// pending + go red).
//
// A nil new index degrades to SetIndex(nil) (no set — nothing to preserve into).
func (t *Tracker) SetIndexPreservingPosition(idx *Index) {
	prevPos := t.pos
	prevPending := append([]string(nil), t.pending...)
	prevHop := t.hop

	if idx == nil {
		t.SetIndex(nil)
		return
	}
	// Only a valid position anchored to a still-existing cell can be preserved.
	if !prevPos.Valid || idx.Room(prevPos.Coord) == nil {
		t.SetIndex(idx)
		return
	}
	t.idx = idx
	t.pos = prevPos
	t.pending = prevPending
	// An outstanding hop keeps its exact landing while that cell still exists:
	// the command is already on the wire whatever the edit did to the passage.
	t.hop = nil
	if prevHop != nil && idx.Room(prevHop.to) != nil {
		t.hop = prevHop
	}
	// The write may have recorded (or removed) the very exit we were showing as
	// new: compare the same live block against the rebuilt cell.
	t.pos.ExitsNewLive = t.newLiveExits()
	t.confirmEditedCell()
}

// confirmEditedCell turns a 🟡 that stood only for "the map's exits for this
// cell are outdated" into 🟢 once an edit has brought the cell up to date: the
// block the position rests on (lastFP) is now the rebuilt cell's own
// fingerprint, which is the evidence a step into it would have confirmed. A
// guess a brief block made with no movement context (briefGuess) stays a guess:
// it never rested on exits alone.
func (t *Tracker) confirmEditedCell() {
	if !t.pos.Valid || t.pos.Confidence != Yellow || !t.pos.EventDescribesCell || t.briefGuess ||
		len(t.pos.ExitsAddedLive)+len(t.pos.ExitsRemovedMap) == 0 || t.lastFP == "" {
		return
	}
	room := t.idx.Room(t.pos.Coord)
	if room == nil || !matchesFingerprint(room, t.lastFP) {
		return
	}
	t.pos = Position{Valid: true, Coord: room.Coord, Confidence: Green, EventDescribesCell: true,
		ExitsNewLive: t.newLiveExits()}
}

// RelocatePosition changes only the namespace of an exact logical cell. It is
// used by an atomic zone move before an index rebuild, so confidence and pending
// movement remain meaningful: coordinates and graph endpoints did not change.
func (t *Tracker) RelocatePosition(from, to string, x, y, l int) bool {
	if !t.pos.Valid || t.pos.Coord != (Coord{Zone: from, X: x, Y: y, L: l}) {
		return false
	}
	t.pos.Coord.Zone = to
	return true
}

// ShiftCells moves every coordinate the tracker holds that names a cell of
// moved by (dx,dy) in the same zone and level: the position, an outstanding
// hop's ends and the last departed cell. It is used by a shift of rooms
// (storage.TopoShiftRooms) and its undo before the index rebuild: the rooms and
// every edge between them moved together, so confidence and the pending queue
// stay meaningful — a queued step across a stretched passage now crosses its
// corridor, which skipPipeRun takes as the same one step.
func (t *Tracker) ShiftCells(moved func(Coord) bool, dx, dy int) {
	shift := func(c Coord) Coord {
		if moved(c) {
			c.X += dx
			c.Y += dy
		}
		return c
	}
	if t.pos.Valid {
		t.pos.Coord = shift(t.pos.Coord)
	}
	if t.hop != nil {
		h := *t.hop
		h.from, h.to = shift(h.from), shift(h.to)
		t.hop = &h
	}
	if t.departedOK {
		t.departed = shift(t.departed)
	}
}

// Index returns the current index (may be nil).
func (t *Tracker) Index() *Index { return t.idx }

// Position returns a snapshot of the current position.
func (t *Tracker) Position() Position { return t.pos }

// Invalidate drops a timed-out external movement expectation. It intentionally
// clears the FIFO so a later room event cannot be reconciled against a command
// whose outcome was never observed.
func (t *Tracker) Invalidate(reason string) {
	t.pos = Position{Confidence: Red, Reason: reason}
	t.pending = t.pending[:0]
	t.lastFP = ""
	t.anchorUnseen = false
	t.briefGuess = false
	t.liveExits = nil
	t.departedOK = false
	t.hop = nil
	t.lookAhead = false
}

// NoteCommand records that the player sent a command that is not a queued move
// — anything written to the game that the move detector did not recognise as a
// direction. The session calls it from its ordinary-command write path (input,
// keys, aliases, triggers, MCP); mapper-owned writes (route hops, the scan
// probe) and telnet negotiation do not, because none of them can be a look.
//
// It is the only thing that lets a block arriving with an empty queue be read as
// "nothing moved", and only while the command is outstanding: sent after the
// last queued move, not yet answered by a block, and no older than
// lookReplyWindow. The signal is deliberately coarse inside that window: it
// cannot tell a look from chat typed while the server is moving the player, nor
// from a command that moves without being a recognised direction (a typed flee, a
// multi-word passage command, an unknown abbreviation). Those residual cases
// land in an identical room as "nothing moved"; everything else about them is
// unchanged.
func (t *Tracker) NoteCommand() {
	t.commandSent = true
	t.commandAt = t.clock()
}

// NoteLook is NoteCommand for a command the room format names as a look
// (ProfileSpec.LookCommands): everything NoteCommand does, and the reply may
// also give an anchored unmapped cell its room (see anchorUnseen). A look also
// stays outstanding until a block answers it, up to lookAnswerWindow from the
// look rather than lookReplyWindow: the server answers it with the room even
// when it is still processing earlier commands.
func (t *Tracker) NoteLook() {
	t.NoteCommand()
	t.lookSent = true
	t.lookAt = t.commandAt
}

// PendingCount returns the number of unconfirmed moves in the FIFO queue.
// Orthogonal to confidence: you can be green with pending>0.
func (t *Tracker) PendingCount() int { return len(t.pending) }

// Pending returns a copy of the pending direction letters.
func (t *Tracker) Pending() []string {
	return append([]string(nil), t.pending...)
}

// CurrentRoom returns the IndexRoom at the current position, or nil.
func (t *Tracker) CurrentRoom() *IndexRoom {
	if t.idx == nil || !t.pos.Valid {
		return nil
	}
	return t.idx.Room(t.pos.Coord)
}

// PushMove enqueues a detected outgoing movement direction (canonical letter).
// Called from the move-detection point after alias/VM expansion. Directions that
// are not movement are filtered by the caller (the session format's MoveTable).
func (t *Tracker) PushMove(dir string) {
	if _, ok := dirDelta[dir]; !ok {
		return
	}
	t.noteLookAhead()
	t.pending = append(t.pending, dir)
	t.pushedAt = t.clock()
	t.hop = nil
	// Replies come in order: whatever was sent before this move is answered
	// before the move's own block, so it can no longer be what a later block
	// answers — except the very next block, when a look was sent before the
	// move and its room has not come back yet (lookAhead). A look typed after
	// the move ("e;см") is noted after this.
	t.commandSent = false
	t.lookSent = false
	if len(t.pending) > pendingCap {
		t.pending = t.pending[len(t.pending)-pendingCap:]
	}
}

// expectedHop is an outstanding mapper-owned move: sent from the cell from, it
// lands on the cell to.
type expectedHop struct {
	from, to Coord
	dir      string // the hop's canonical direction letter, "" when it has none
}

// ExpectLanding records that a mapper-owned move just sent from the cell from
// lands on the cell to — a map-walk hop across a seam or a portal; dir is its
// canonical direction letter when it has one (it only names the hop in a
// reason), else "". The FIFO cannot carry it: it holds direction letters and
// predicts each against the graph (predict takes the first seam whose command reads as that direction),
// and a portal's or an unparsed seam's command is no direction at all. With
// nothing queued, the hop's block would otherwise be searched for among every
// neighbour and seam target, and in brief mode (name and exits only) the
// landing can be a word-for-word twin of a grid neighbour: two candidates, a
// 🟡 "ambiguous match", and a walk that never confirms.
//
// The next block is read as that hop's answer, exactly as a queued step's
// block is read against its predicted cell (reconcile, step 1b): the landing
// cell confirms it 🟢 when the block is that cell, and only then; anything else
// is decided as before. It is one-shot — the next block consumes it, whatever
// it says — and it is void once the position is no longer from. Replies come in
// order, so, as with PushMove, a command sent before the hop can no longer be
// what a later block answers.
//
// Caller guarantees the FIFO is empty (a walk hop is only sent then); a move
// pushed after it supersedes it.
func (t *Tracker) ExpectLanding(from, to Coord, dir string) {
	t.noteLookAhead()
	t.hop = &expectedHop{from: from, to: to, dir: dir}
	t.commandSent = false
	t.lookSent = false
}

// noteLookAhead runs as a move or a hop is sent: a look still outstanding
// then, with nothing queued before it, is answered by the next block (see
// lookAhead).
func (t *Tracker) noteLookAhead() {
	if len(t.pending) == 0 && t.hop == nil && t.lookSent && t.clock().Sub(t.lookAt) <= lookAnswerWindow {
		t.lookAhead, t.lookAheadAt = true, t.lookAt
	}
}

// ExpectedLanding reports the outstanding hop of ExpectLanding, if any.
func (t *Tracker) ExpectedLanding() (from, to Coord, ok bool) {
	if t.hop == nil {
		return Coord{}, Coord{}, false
	}
	return t.hop.from, t.hop.to, true
}

// Anchor sets the tracker position explicitly (manual re-anchor / mud_anchor_here
// / mud_set_active default). It resolves to a known room if one exists at the
// coord; confidence becomes green and the pending queue is flushed.
func (t *Tracker) Anchor(c Coord) (Position, bool) {
	// The anchored cell was asserted, not observed: no earlier block describes it,
	// and no step led here.
	t.lastFP = ""
	t.anchorUnseen = false
	t.briefGuess = false
	t.liveExits = nil
	t.departedOK = false
	t.hop = nil
	t.lookAhead = false
	// Whatever was sent before "I am here" answered the position the player
	// just corrected: a look sent then is not a look at the anchored cell.
	t.commandSent = false
	t.lookSent = false
	if t.idx == nil {
		t.pos = Position{Valid: true, Coord: c, Confidence: Yellow, Reason: "no active map set index",
			EventDescribesCell: true}
		t.pending = t.pending[:0]
		return t.pos, false
	}
	if t.idx.Room(c) == nil {
		// Anchor to a coord not in the set: keep it but mark yellow.
		t.pos = Position{Valid: true, Coord: c, Confidence: Yellow, Reason: "anchored to unmapped cell",
			EventDescribesCell: true}
		t.pending = t.pending[:0]
		t.anchorUnseen = true
		return t.pos, false
	}
	t.pos = Position{Valid: true, Coord: c, Confidence: Green, EventDescribesCell: true}
	t.pending = t.pending[:0]
	return t.pos, true
}

// CancelHead handles a movement refusal (the session asks the room-format
// profile which lines are one — ProfileSpec.Refusals): pop only the head of the
// queue (the failed step). Position does not move. Returns true if a head was popped.
func (t *Tracker) CancelHead() bool {
	// The refusal answers the head; a look sent before it was answered first.
	t.lookAhead = false
	if len(t.pending) == 0 {
		if t.hop == nil {
			// Nothing queued: the refusal answers the command outstanding —
			// a look the server refused ("not while asleep") printed no room,
			// and must not stay outstanding to claim the next block.
			t.commandSent = false
			t.lookSent = false
		}
		// A refusal of an outstanding hop (ExpectLanding): the player stayed.
		t.hop = nil
		return false
	}
	t.pending = t.pending[1:]
	return true
}

// Reconcile applies a parsed room-event to the tracker and returns the resulting
// position after per-step reconciliation, auto-resync, and edge-case handling. The
// changed flag reports whether the position/confidence/queue changed (so the
// session only broadcasts on change).
func (t *Tracker) Reconcile(ev RoomEvent) (pos Position, changed bool) {
	before := t.snapshot()
	wasGuess := t.briefGuess
	t.reconcile(ev)
	// Whatever the block said, it answered the outstanding hop — unless it was
	// the reply to a look sent before the hop.
	if !t.lookAnswered {
		t.hop = nil
	}
	t.lookAnswered = false
	t.holdBriefGuess(ev, wasGuess)
	after := t.snapshot()
	return t.pos, before != after
}

// holdBriefGuess keeps a position that a brief block alone picked out (see
// briefGuess) at 🟡 through further brief blocks. Name and exits that agree
// step after step prove nothing a recall into an unmapped twin of a mapped
// room would not also show: that twin's neighbours have the same names and
// exits as the mapped ones. Only a full block — a look — confirms it (step 0);
// a loss (🔴) ends it. A block with no name (a dark room, a pipe corridor)
// confirms nothing either, so the guess passes through it too.
func (t *Tracker) holdBriefGuess(ev RoomEvent, wasGuess bool) {
	hintless := strings.TrimSpace(ev.Hint) == ""
	if !wasGuess || !(ev.Brief || hintless) || !t.pos.Valid || t.pos.Confidence == Red {
		return
	}
	if t.pos.Confidence == Green {
		t.pos.Confidence = Yellow
		t.pos.Reason = briefGuessReason(t.pos.Coord)
	}
	// A step from a guess proves no more than the guess did, grown exit or not.
	t.pos.OnlyExitsAdded = false
	t.briefGuess = true
}

func briefMovedReason(c Coord) string {
	return "assumed " + coordStr(c) + " — a brief room answered a command and fits the cell next door too; look to confirm"
}

func descriptionDiffersReason(c Coord) string {
	return "assumed " + coordStr(c) + " — the look's description differs from the map (map may be outdated)"
}

func briefGuessReason(c Coord) string {
	return "assumed " + coordStr(c) + " by name and exits only (brief room) — look to confirm"
}

// snapshot is a comparable summary for change detection.
type trackerSnap struct {
	valid      bool
	coord      Coord
	conf       Confidence
	reason     string
	pendingLen int
	// newLive: ExitsNewLive as a direction bitmask (no allocation). A shown new
	// exit appearing or being withdrawn is a change the pane must hear about
	// even when the coord and confidence stand.
	newLive uint16
}

func (t *Tracker) snapshot() trackerSnap {
	return trackerSnap{
		valid:      t.pos.Valid,
		coord:      t.pos.Coord,
		conf:       t.pos.Confidence,
		reason:     t.pos.Reason,
		pendingLen: len(t.pending),
		newLive:    dirMask(t.pos.ExitsNewLive),
	}
}

func (t *Tracker) reconcile(ev RoomEvent) {
	if t.idx == nil {
		t.pos = Position{Valid: false, Confidence: Red, Reason: "no active map set"}
		return
	}

	// A brief-mode block (RMUD's краткий режим) shows the name and the exits and
	// no description: the description is UNKNOWN, not empty. Its key is the
	// name+exits one (IndexRoom.BriefFingerprint), so every search below asks
	// "a room with this name and these exits" instead of "a room whose
	// description is empty". A full block keeps its full fingerprint.
	brief := ev.Brief && strings.TrimSpace(ev.Hint) != ""
	var fp string
	if brief {
		fp = BriefFingerprint(ev.Hint, ev.Exits)
	} else {
		fp = mapimport.Fingerprint(ev.Hint, ev.Desc, ev.Exits)
	}
	matchFP := fp
	if strings.TrimSpace(ev.Hint) == "" {
		// Exits-only pipe events deliberately do not identify a physical room.
		matchFP = ""
	}
	// briefGuess: the position stands on a cell a brief block alone picked out
	// (step 3). It lasts while the position stands still; see step 0.
	briefGuess := t.briefGuess
	t.briefGuess = false
	lookAhead := t.lookAhead
	t.lookAhead = false
	evExits, _ := mapimport.NormExits(ev.Exits)
	from, queued := t.pos.Coord, len(t.pending)
	// A look is sure to be answered by a block, so it waits for one longer than
	// any other command does: lookAnswerWindow from the look itself. Any other
	// outstanding command answers within lookReplyWindow of the latest one.
	now := t.clock()
	t.answeringLook = t.lookSent && now.Sub(t.lookAt) <= lookAnswerWindow
	t.answering = t.answeringLook || (t.commandSent && now.Sub(t.commandAt) <= lookReplyWindow)
	// A block that answers an outstanding hop answers it the way a queued
	// step's block answers that step: a command sent after the hop (a look)
	// is still outstanding.
	defer t.noteEvent(ev, matchFP, evExits, from, queued, t.hop != nil)

	// THE LOOK BEFORE THE MOVE. A look was outstanding when the oldest queued
	// move (or the walk's hop) was sent, so this first block after it is the
	// look's reply, not the move's: the position stands and the move stays
	// queued for the block after. Without this, "см" followed by a step sent
	// before the room came back consumed the step with the look's reply — on a
	// row of word-for-word identical cells that was a 🟢 one cell ahead, and
	// the step's own block then put the position back where it came from.
	//
	// Only a block that can be that reply counts: a full one (a look prints
	// the whole room, even in brief mode, while a step there prints a brief
	// one) that is the cell we hold, arriving within the look's own
	// lookAnswerWindow. Anything else is decided as before. A look the server
	// answers with a refusal line (asleep: no room) is spent by that line
	// (CancelHead), so it never gets here. The residual case is a look that
	// produced neither a block nor a line the format knows as a refusal,
	// followed within the window by a step into a word-for-word copy of the
	// current cell in full mode: that step's block is read as the look and the
	// position stays one cell behind, the step still queued.
	if lookAhead && now.Sub(t.lookAheadAt) <= lookAnswerWindow && (len(t.pending) > 0 || t.hop != nil) &&
		t.pos.Valid && t.pos.Confidence != Red && !brief && matchFP != "" {
		current := t.idx.Room(t.pos.Coord)
		if (current != nil && matchesFingerprint(current, matchFP)) || (t.pos.EventDescribesCell && matchFP == t.lastFP) {
			t.briefGuess = briefGuess
			t.lookAnswered = true
			return
		}
	}

	// sameBlock: this block may be a look that reprints the block which put us
	// on the current cell. If a step put us here and nothing but that step was
	// outstanding when it was consumed, its cell of departure is off limits to
	// every search below — the server accepted the step that left it.
	var except *Coord
	if t.lookInPlace(matchFP) && matchFP == t.lastFP && t.departedOK {
		d := t.departed
		except = &d
	}

	// 0) NOTHING MOVED. A block that answers a command the player sent (not a
	//    queued move) and is identical to the MAPPED cell we hold is a look or a
	//    re-print after an action, and the position stands as it was.
	//
	//    Every search below exists to explain a block that is NOT where we are
	//    (following, teleport, a stale cell), so none of them looks at the current
	//    cell. Reaching them with a look was harmless only while the room was
	//    unique in the map: the global resolve happened to land back on it. On a
	//    map that repeats rooms word for word (a monastery's cells and corridors)
	//    the same look went 🔴 when an identical cell existed anywhere and jumped
	//    🟢 into an identical NEIGHBOUR.
	//
	//    Only a block that answers an outstanding command counts: one sent after
	//    the last queued move, not yet answered, at most lookReplyWindow ago. A
	//    block with nothing outstanding (following, an NPC escort, an automatic
	//    flee, a server push, or a command long since answered) cannot be a look
	//    and skips this step: the searches decide it exactly as they always did.
	//    What remains ambiguous is a block that does answer some command but was
	//    produced by a move the tracker did not see — chat or a trigger's command
	//    sent within the window while the server moves the player, or a command
	//    that moves without being a recognised direction (a typed flee, a
	//    multi-word passage command, an unknown abbreviation). If that move lands
	//    in a word-for-word copy of the current cell, it is taken as "nothing
	//    moved" and the position stays one cell behind; a different room is
	//    unaffected. See NoteCommand.
	//
	//    Only a cell the map HAS can confirm us here. On unrecorded ground the
	//    coordinate is our own dead-reckoned guess, and a mapped cell matching the
	//    block is better evidence than that guess — that is how a position pushed
	//    off course (a step the server refused without the tracker noticing)
	//    finds its way back. That case keeps the searches below and is decided
	//    only where they find nothing (see "same block again" before 5.5).
	//
	//    A 🔴 position is not a claim that we are there, so it is never revived
	//    here (lookInPlace excludes it); recovery stays with the fingerprint
	//    resync and manual anchors.
	if t.lookInPlace(matchFP) {
		if current := t.idx.Room(t.pos.Coord); current != nil && matchesFingerprint(current, matchFP) {
			// An exit diff the position still carries (a mutable hatch that was
			// open, exits that diverged on arrival) is no longer what the server
			// prints: the cell now reads exactly as mapped, which is the
			// confirmation that diff stood in for.
			if len(t.pos.ExitsAddedLive)+len(t.pos.ExitsRemovedMap) > 0 {
				t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Green, EventDescribesCell: true}
				return
			}
			// A full block (a look prints one even in brief mode) that is this
			// cell word for word confirms what a brief block could only guess.
			if briefGuess && !brief {
				t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Green, EventDescribesCell: true}
				return
			}
			// A BRIEF block answering a command is, in brief mode, almost always a
			// move: a look prints the full room. It names the room only by name and
			// exits, so it confirms "nothing moved" only when no cell next door has
			// the same name and exits. Otherwise the command (a flee, a portal word
			// the tracker does not know) may have carried the player into that
			// twin, and holding the old cell would also judge the next step — the
			// death-trap guard included — from the wrong place.
			//
			// The cell the last step left is no exception here (unlike for a look
			// reprinting the same block): a flee can lead straight back into it.
			if brief {
				if nb, ambiguous := t.neighborMatch(current.Coord, matchFP, false, nil); nb != nil {
					t.pos = Position{Valid: true, Coord: nb.Coord, Confidence: Yellow,
						Reason:             briefMovedReason(nb.Coord),
						EventDescribesCell: true}
					t.briefGuess = true
					return
				} else if ambiguous {
					t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Yellow,
						Reason: "ambiguous match (multiple adjacent cells) — dead-reckoning"}
					return
				}
			}
			return
		}
	}

	// A room may explicitly declare individual exits as mutable. Only those
	// directions are allowed to differ while the stable name+description still
	// match; every unmarked exit remains part of the room identity. An unmarked
	// exit-only variant must stop here at yellow: allowing neighbor/global lookup
	// to continue could jump to a distant text twin whose fingerprint happens to
	// contain the newly observed exits.
	if t.pos.Valid && t.pos.Confidence == Green && len(t.pending) == 0 && t.hop == nil {
		if current := t.idx.Room(t.pos.Coord); current != nil {
			if added, removed, exitOnly := current.ExitOnlyVariant(ev); exitOnly {
				if _, _, mutable := current.MutableExitVariant(ev); mutable {
					t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Green,
						ExitsAddedLive: added, ExitsRemovedMap: removed, EventDescribesCell: true}
					return
				}
				reason := "current room exits diverged — explicit mutable-exit confirmation required"
				if diff := formatExitDiff(added, removed); diff != "" {
					reason += "; exits " + diff
				}
				t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Yellow, Reason: reason,
					ExitsAddedLive: added, ExitsRemovedMap: removed, EventDescribesCell: true}
				return
			}
		}
	}

	// 1) If we have a valid position and a pending head, try the predicted cell.
	if t.pos.Valid && len(t.pending) > 0 {
		dir := t.pending[0]
		if pred, ok := t.predict(t.pos.Coord, dir); ok {
			// A single physical step may jump a whole pipe run: the server emits ONE
			// room-event for the far (real) cell, while the map stores the pipe cells
			// in between. When the immediate predicted cell is a pipe (untagged /
			// empty hint) and the EVENT carries a real hint, keep stepping in the same
			// direction through the pipe run to the first non-pipe cell and reconcile
			// THAT cell — otherwise the empty-hint pipe cell mismatches the real event
			// and flaps a false 🔴 for one step. (Hint-less events — walking INTO a
			// pipe the server does report — are handled separately below at 🟡.)
			if ev.Hint != "" {
				if skipped, ok2 := t.skipPipeRun(pred, dir); ok2 {
					pred = skipped
				}
			}
			next := ""
			if len(t.pending) > 1 {
				next = t.pending[1]
			}
			if room := t.idx.Room(pred); room != nil && (matchesFingerprint(room, matchFP) || t.placeholderLanding(room, matchFP, next)) {
				// confirmed step
				t.pos = Position{Valid: true, Coord: pred, Confidence: Green, EventDescribesCell: true}
				t.pending = t.pending[1:]
				return
			}
		}
	}

	// 1b) An outstanding mapper-owned hop (ExpectLanding) is step 1 for a move
	//    the FIFO cannot carry: its landing is known exactly, so its block is
	//    checked against that cell before any search could find a twin of it
	//    next door. The same evidence step 1 and step 5 accept for a queued
	//    step: the cell's own fingerprint (🟢), an exit-only variant on exits
	//    the player marked mutable (🟢), or the same name with the exits
	//    diverged (🟡, map may be outdated) — the last only when no neighbour
	//    or seam target is the block exactly. A block that is none of these is
	//    decided by the searches below, as if no hop were outstanding: the
	//    passage may not lead where the map says.
	if t.hop != nil && t.pos.Valid && len(t.pending) == 0 && t.pos.Coord == t.hop.from && matchFP != "" &&
		(except == nil || *except != t.hop.to) {
		room := t.idx.Room(t.hop.to)
		settled := false
		if room != nil && (matchesFingerprint(room, matchFP) || t.placeholderLanding(room, matchFP, "")) {
			t.pos = Position{Valid: true, Coord: room.Coord, Confidence: Green, EventDescribesCell: true}
			settled = true
		} else if nb, ambiguous := t.neighborMatch(t.pos.Coord, matchFP, true, except); nb == nil && !ambiguous {
			// The landing by name alone only when no cell next door is this
			// block exactly: a seam or portal command is the player's word for
			// where it leads, and an exact block elsewhere outweighs it.
			settled = t.assumeDiverged(room, t.hop.dir, ev, brief, evExits)
		}
		if settled {
			t.departed, t.departedOK = t.hop.from, !t.commandSent
			return
		}
	}

	// 2) Following / teleport with an empty queue: search neighbors (incl seams)
	//    for a cell matching the event.
	if t.pos.Valid && len(t.pending) == 0 {
		nb, ambiguous := t.neighborMatch(t.pos.Coord, matchFP, true, except)
		if nb != nil {
			t.pos = Position{Valid: true, Coord: nb.Coord, Confidence: Green, EventDescribesCell: true}
			return
		}
		if ambiguous {
			// Multiple neighbors/seams equally match — do not guess a cell. Hold
			// the last-known position at 🟡 (dead-reckoning) rather than false-🟢.
			t.pos = Position{Valid: true, Coord: t.pos.Coord, Confidence: Yellow,
				Reason: "ambiguous match (multiple candidate cells) — dead-reckoning"}
			return
		}
	}

	// 3) Legit auto-resync by unique fingerprint anywhere in the set — the intended
	//    RE-LOCALIZATION path when we have NO reliable pending directional context
	//    (recovering from 🔴/lost, or an empty queue whose neighbor search failed).
	//    A unique-hint match legitimately green-anchors THERE.
	//
	//    CRITICAL GATE (text is a veto, not a SELECTOR during dead-reckoning):
	//    when we are mid dead-reckoning step (valid position AND a pending
	//    directional move), we do NOT run whole-zone auto-resync. "Unique in the
	//    MAP" ≠ "unique in the WORLD" — a stale map can have one of two real twin
	//    rooms (e.g. NE/SE towers both "Кварзельская вышка"), so a unique-hint match
	//    to a cell that is NOT the predicted neighbor would text-select a false jump
	//    to a far, non-adjacent cell and green-anchor there (worst outcome). During
	//    a dead-reckoning step, only the graph-predicted neighbor (step 1) may
	//    green-anchor; a non-neighbor unique-hint match is a twin/teleport
	//    suspicion, handled at 🟡/🔴 below — never 🟢.
	//
	//    A BRIEF block resolves on name and exits alone, which is much weaker: two
	//    rooms with one name and the same exits but different descriptions are
	//    common, and the map need not hold both. It may still place a player who
	//    has no movement context (after a recall, a summon, a fresh connect), but
	//    only at 🟡 with a reason that asks for a look; the look's full block then
	//    confirms the cell (step 0) or relocates by its description (here).
	if ev.Hint != "" && !(t.pos.Valid && len(t.pending) > 0) {
		if r := t.idx.resolveFingerprint(fp); r != nil && (except == nil || r.Coord != *except) {
			if brief {
				t.pos = Position{Valid: true, Coord: r.Coord, Confidence: Yellow,
					Reason:             briefGuessReason(r.Coord),
					EventDescribesCell: true}
				t.pending = t.pending[:0]
				t.briefGuess = true
				return
			}
			t.pos = Position{Valid: true, Coord: r.Coord, Confidence: Green, EventDescribesCell: true}
			t.pending = t.pending[:0]
			return
		}
	}

	// 4) Pipe corridor / obscured room / no hint: never flip to red for lack of
	//    visible identity. Hold yellow on dead-reckoning if we have a position;
	//    else stay wherever. Obscured is distinct from a structural pipe so the
	//    UI can tell the player to restore visibility rather than edit topology.
	if ev.Hint == "" {
		reason := "pipe corridor (no hint to reconcile)"
		unknownReason := "pipe corridor, position unknown"
		if ev.Obscured {
			reason = "room obscured; restore visibility"
			unknownReason = "room obscured; position unknown until visibility is restored"
		}
		if t.pos.Valid {
			// Advance dead-reckoning through the pipe if a head is pending.
			if len(t.pending) > 0 {
				if pred, ok := t.predict(t.pos.Coord, t.pending[0]); ok {
					t.pos = Position{Valid: true, Coord: pred, Confidence: Yellow, Reason: reason}
					t.pending = t.pending[1:]
					return
				}
			}
			t.pos.Confidence = Yellow
			t.pos.Reason = reason
			// This branch MUTATES t.pos in place rather than replacing it, so the
			// previous event's flag must be cleared explicitly: a hint-less event
			// describes no cell.
			t.pos.EventDescribesCell = false
			t.pos.OnlyExitsAdded = false
			return
		}
		// No position and a pipe: stay yellow-unknown, do not go red.
		t.pos = Position{Valid: false, Confidence: Yellow, Reason: unknownReason}
		return
	}

	// 5) We had a position AND a pending directional move, but the room-event did
	//    not exactly match and no auto-resync fired. Split the mismatch by whether
	//    the HINT (name) agrees with the assumed cell — "text as veto":
	//
	//    (a) hint MATCHES, only the EXITS differ (e.g. a superset SW ⊂ SWU — the
	//        room grew a U over years): the map is merely outdated. Degrade to 🟡
	//        by ASSUMING the predicted cell and surface the exit diff (+live/-map).
	//        We do NOT auto-upgrade to 🟢 — accepting the outdated map must be a
	//        conscious manual re-anchor (mud_anchor_here).
	//
	//    (b) hint CONTRADICTS the assumed cell (the name differs): the server most
	//        likely teleported us / broke the edge. Holding a 🟡 "assumed" position
	//        would be a FALSE position an agent could path from. Full-flush to 🔴
	//        (text veto). Text is a veto, NOT a selector — we never re-anchor to a
	//        cell by name here; 🔴 waits for the exact-fingerprint auto-resync
	//        (still requires resolution to exactly one cell) or a manual anchor.
	if t.pos.Valid && len(t.pending) > 0 {
		dir := t.pending[0]

		// (0) THE STEP WAS TAKEN THROUGH A FACE THE PLAYER MARKED "NO PASSAGE". The
		//     tracker keeps refusing to predict through it — the mark is the player's
		//     own statement and outranks a guess — but it must SAY SO. Falling through
		//     to the text-veto below produced "lost — hint contradicts assumed cell
		//     (likely teleport); re-anchor with mud_anchor_here", which names the wrong
		//     cause (nothing teleported) and the wrong remedy (a re-anchor does not
		//     clear a mark, and the next step through the same face lands here again).
		//
		//     It matters most on unmapped ground: WITHOUT a negation this same step is
		//     the 🟡 "edge/cell not in map" state that «Записать комнату» draws a new
		//     room from; WITH one the player would silently lose that ability. The
		//     reason therefore names the mark and how to drop it.
		if e := t.deniedFace(t.pos.Coord, dir); e {
			lost := t.pos.Coord
			t.pos = Position{Valid: true, Coord: lost, Confidence: Red,
				Reason: "step " + dir + " crosses a face YOU marked as no-passage — the map cannot follow it. " +
					"Clear that mark (edge editor in ~map, or mud_room_mark_edge mark=\"auto\") if the passage is real, then re-anchor."}
			t.pending = t.pending[:0]
			return
		}

		assumed := t.pos.Coord
		if pred, ok := t.predict(t.pos.Coord, dir); ok {
			assumed = pred
			if skipped, ok2 := t.skipPipeRun(pred, dir); ok2 {
				assumed = skipped
			}
		}
		assumedRoom := t.idx.Room(assumed)

		// (a) exits diverged, hint matches -> 🟡 assumed cell + diff (🟢 when
		//     every changed exit is marked mutable).
		if t.assumeDiverged(assumedRoom, dir, ev, brief, evExits) {
			t.pending = t.pending[1:]
			return
		}

		// (d) A LOOK sent after the last queued move is answered with the very
		//     cell we hold, and that move is old. Replies come in order, so every
		//     queued move was answered before the look — and no block consumed
		//     any of them: they were refused in words the format does not list.
		//     The position stands and the queue is cleared, so stale steps no
		//     longer shape how later ones are judged (Tracker.LookClears counts
		//     it: a step held behind them must not go on the strength of this).
		//
		//     The age gate is what tells this from the first queued move's OWN
		//     block landing in a neighbour that prints the same text (identical
		//     cells, a door that hides an exit, stale exits): that block comes
		//     right after the move, a refused move's look well after it. The
		//     checks above, which let a move's block into its predicted cell,
		//     run first.
		if t.answeringLook && t.pos.Confidence != Red && matchFP != "" && now.Sub(t.pushedAt) > staleStepAge {
			if current := t.idx.Room(t.pos.Coord); current != nil && matchesFingerprint(current, matchFP) {
				t.pending = t.pending[:0]
				t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Green, EventDescribesCell: true}
				t.lookClears++
				return
			}
		}

		// (c) The predicted neighbor / edge is NOT in the map (unmapped edge or
		//     off-map cell): we walked a direction the map doesn't record (e.g.
		//     ascent through a U exit the stale map lacks). Do NOT fall through to
		//     whole-zone auto-resync (that would text-select a far unique-hint twin
		//     and false-🟢). Hold 🟡 at the dead-reckoning coord with an
		//     "edge not in map" reason; wait for a legit resync from a cleared
		//     state or a manual re-anchor.
		if assumedRoom == nil {
			t.pos = Position{
				Valid:      true,
				Coord:      assumed,
				Confidence: Yellow,
				Reason:     "assumed " + coordStr(assumed) + " by " + dir + " — edge/cell not in map (map may be outdated)",
				// The event describes the room we just walked into, which IS this
				// dead-reckoned coord — this is the "draw a new room" case.
				EventDescribesCell: true,
			}
			t.pending = t.pending[1:]
			return
		}

		// (b) hint contradicts -> text veto -> 🔴 full-flush; do NOT hold a false
		//     assumed position. Indicator stays on the last-known room.
		lost := t.pos.Coord
		t.pos = Position{Valid: true, Coord: lost, Confidence: Red,
			Reason: "lost — hint contradicts assumed cell (likely teleport); re-anchor with mud_anchor_here"}
		t.pending = t.pending[:0]
		return
	}

	// SAME BLOCK AGAIN. Nothing in the map explained this block — no neighbour, no
	//    unique fingerprint — but it is the very block that put us on this cell, and
	//    no move is queued: a look on ground the map does not have yet (or whose
	//    recorded exits differ). Losing the position here would throw away the 🟡
	//    "edge/cell not in map" state «Записать комнату» writes from and force the
	//    player to walk out and back in; nothing moved, so nothing changes.
	if t.lookInPlace(matchFP) && matchFP == t.lastFP {
		return
	}
	// THE FIRST LOOK AFTER AN ANCHOR ON AN UNMAPPED CELL. The same reasoning with
	// the anchor standing in for the block: the player said "I am here" on a cell
	// the map does not have, then sent a look command (one the room format names,
	// as «Записать комнату» asks them to), and the block is a room the map has
	// nowhere. It is the anchored room; keep the position (still 🟡: nothing in
	// the map confirms it) and let noteEvent remember the block, so «Записать
	// комнату» can write it after showing it in its preview. It holds after
	// every anchor alike, including a re-anchor that did not move the player: a
	// fresh look reply after an explicit anchor is the player's own statement of
	// where that text is, not stale text. A block the map DOES hold (a twin no
	// search could pick) is evidence of that mapped room, not of the new cell,
	// and is decided below as before. Chat or an action answered by a server
	// push is no look, so a pushed block stays a move.
	if t.lookInPlace(matchFP) && t.answeringLook && t.anchorUnseen && len(t.idx.roomsWithKey(fp)) == 0 {
		return
	}

	// 5.5) ADJACENCY FALLBACK. The graph knew of no neighbour matching this event and
	//    no unique fingerprint resolved it, but the cell next door does match. Take
	//    it — at 🟡, never 🟢: "I think you are here, the graph does not confirm it."
	//
	//    This exists because moving the neighbour search onto the materialized edges
	//    (see neighborMatch) is a correction the map data does not always deserve:
	//    629 of the 700 candidate faces it removed were rooms whose `ch` disagrees
	//    with an empty `edirs`, and losing the position outright on those turned 110
	//    live (cell, event) pairs into 🔴. A 🔴 costs the player their position,
	//    stops «Записать комнату» and demands a manual re-anchor; a 🟡 with a
	//    position costs them nothing but a colour.
	//
	//    IT CANNOT REVIVE THE 721cd67 FALSE-GREEN. That bug was whole-zone
	//    fingerprint selection jumping ~15 cells to a twin during a dead-reckoning
	//    step. This branch only ever considers cells ADJACENT to where we already
	//    are, only when the queue is EMPTY (never mid-step), and only yields 🟡 —
	//    all three of which that bug's fix turned on.
	//
	//    It runs AFTER the unique-fingerprint resync above on purpose: a unique
	//    fingerprint is hard evidence and deserves its 🟢; adjacency is a guess.
	if t.pos.Valid && len(t.pending) == 0 {
		nb, ambiguous := t.neighborMatch(t.pos.Coord, matchFP, false, except)
		if nb != nil {
			t.pos = Position{Valid: true, Coord: nb.Coord, Confidence: Yellow,
				Reason:             "assumed " + coordStr(nb.Coord) + " — adjacent and matching, but the map records no way there",
				EventDescribesCell: true}
			return
		}
		if ambiguous {
			t.pos = Position{Valid: true, Coord: t.pos.Coord, Confidence: Yellow,
				Reason: "ambiguous match (multiple adjacent cells) — dead-reckoning"}
			return
		}
	}

	// 5.6) A LOOK AFTER BRIEF STEPS, ON A CELL WHOSE STORED DESCRIPTION IS OUTDATED.
	//    Steps in brief mode confirmed this cell by name and exits; the look's full
	//    block has that name and those exits but another description, and nothing
	//    else in the map explains it. Full mode walking into the same cell holds it
	//    at 🟡 "map may be outdated" (step 5a); a brief walker must not pay a 🔴 for
	//    having looked. The look still describes the cell (EventDescribesCell), so
	//    «Записать комнату» can bring the description up to date. A cell a brief
	//    block only GUESSED (no movement context) is not this case: there the
	//    mismatch disproves the guess and the loss below stands.
	if !brief && !briefGuess && t.lookInPlace(matchFP) && strings.HasPrefix(t.lastFP, briefPrefix) {
		if current := t.idx.Room(t.pos.Coord); current != nil && current.BriefFingerprint == BriefFingerprint(ev.Hint, ev.Exits) {
			t.pos = Position{Valid: true, Coord: current.Coord, Confidence: Yellow,
				Reason: descriptionDiffersReason(current.Coord), EventDescribesCell: true}
			return
		}
	}

	// 6) True loss: we have no directional context (no pending move — teleport/
	//    following whose neighbor search failed) or no position at all. This is the
	//    only path that yields 🔴.
	//    A brief block says so: its name and exits fit several rooms (or none), and
	//    the way back is a look, which prints the description.
	if t.pos.Valid {
		lost := t.pos.Coord
		reason := "lost — no directional context (teleport/following, no match)"
		if brief {
			reason = BriefLostReason
		}
		t.pos = Position{Valid: true, Coord: lost, Confidence: Red, Reason: reason}
		t.pending = t.pending[:0]
		return
	}
	if brief {
		t.pos = Position{Valid: false, Confidence: Red, Reason: BriefUnknownReason}
		t.pending = t.pending[:0]
		return
	}
	t.pos = Position{Valid: false, Confidence: Red, Reason: "no resolve — unknown position"}
	t.pending = t.pending[:0]
}

// assumeDiverged settles a block on the cell a step was predicted to enter
// when the block is not that cell's fingerprint (reconcile steps 5a and 1b):
//
//   - an exit-only variant whose every changed exit the player marked mutable
//     is the cell, 🟢;
//   - the same name with the exits diverged is the cell on an outdated map, 🟡
//     with the diff (+live/-map). Accepting the outdated map stays a conscious
//     act (a re-anchor, or an edit that brings the cell up to date).
//
// dir names the step in the reason; "" for a hop that is no direction. It
// reports false, leaving the position alone, when the block is neither.
func (t *Tracker) assumeDiverged(room *IndexRoom, dir string, ev RoomEvent, brief bool, evExits []string) bool {
	// A placeholder's name is only what the player typed: no identity to assume
	// a cell by (placeholderLanding is the one way onto it).
	if room == nil || room.Placeholder {
		return false
	}
	// The step left a confirmed cell: a step from an unconfirmed 🟡 (an
	// ambiguous match, a guess, an earlier grown room) is no better than it.
	fromGreen := t.pos.Confidence == Green
	variant := room.MutableExitVariant
	if brief {
		variant = room.briefMutableExitVariant
	}
	if added, removed, ok := variant(ev); ok {
		t.pos = Position{Valid: true, Coord: room.Coord, Confidence: Green,
			ExitsAddedLive: added, ExitsRemovedMap: removed, EventDescribesCell: true}
		return true
	}
	if ev.Hint == "" || mapimport.NormText(room.Hint) != mapimport.NormText(ev.Hint) {
		return false
	}
	added, removed := exitDiff(room.EDirs, evExits)
	reason := "assumed " + coordStr(room.Coord)
	if dir != "" {
		reason += " by " + dir
	}
	reason += " (exits diverged — map may be outdated)"
	if d := formatExitDiff(added, removed); d != "" {
		reason += "; exits " + d
	}
	t.pos = Position{
		Valid:           true,
		Coord:           room.Coord,
		Confidence:      Yellow,
		Reason:          reason,
		ExitsAddedLive:  added,
		ExitsRemovedMap: removed,
		// The hint matched the assumed cell, so the event describes it.
		EventDescribesCell: true,
		// Only exits the map lacks, and the description (when the block has
		// one) agrees: the room grew a passage. See Position.OnlyExitsAdded.
		OnlyExitsAdded: fromGreen && len(added) > 0 && len(removed) == 0 &&
			(brief || mapimport.NormText(room.Desc) == mapimport.NormText(ev.Desc)),
	}
	return true
}

// The reasons a brief block that settles nothing leaves (reconcile step 6),
// exported for the web layer's localization.
const (
	BriefLostReason    = "lost — a brief room (name and exits only) fits no single cell here; look to relocate"
	BriefUnknownReason = "unknown position — a brief room (name and exits only) fits no single cell; look to relocate"
)

// lookInPlace reports whether this block can be a look at the cell we hold: it
// answers a command the player sent after the last queued move and within
// lookReplyWindow, no move is queued and no hop is outstanding (ExpectLanding:
// the hop's block comes first), the position rests on a
// block or an anchor that describes the cell, and the block carries an identity
// at all.
//
// A 🔴 position is never a look target, and needs no check of its own here:
// every 🔴 the tracker produces clears EventDescribesCell (the lost coord is held
// for display only). TestTrackerLookInPlaceNeverRevivesALostPosition pins that
// invariant on the real loss paths.
func (t *Tracker) lookInPlace(matchFP string) bool {
	return t.answering && t.pos.Valid && len(t.pending) == 0 && t.hop == nil &&
		t.pos.EventDescribesCell && matchFP != ""
}

// noteEvent runs after every reconcile. It records which block the position now
// rests on (only a block that describes the held cell — never a 🔴, see
// lookInPlace — can later stand for "the same block again"), which cell a
// consumed step left, and whether the outstanding command has been answered: a
// block that arrived with nothing queued answers it; one consumed as a queued
// step does not, so "e;см" still reads the second block as a look. hop: the
// block answered an outstanding hop (ExpectLanding), which counts as a queued
// step here.
//
// A step's departure is recorded only when no command was sent after its push
// (commandSent is spent by PushMove, so it is set here exactly when one was):
// otherwise the consuming block may be a look's reply and the step a phantom
// the server refused in words the tracker does not know.
//
// The departure is deliberately NOT cleared when the position changes without a
// step. It is consulted only when a look reprints the very block the position
// rests on, and a position reached without a step rests on a MAPPED cell whose
// own fingerprint is that block — step 0 settles that look before the departure
// is ever read.
func (t *Tracker) noteEvent(ev RoomEvent, matchFP string, evExits []string, from Coord, queued int, hop bool) {
	if t.pos.Valid && t.pos.EventDescribesCell {
		t.lastFP = matchFP
		// The new-exit diff needs more than "describes the cell": step 5a holds
		// its 🟡 on a NAME match alone, and same-named rooms with different
		// descriptions are everywhere, so that block's exits may belong to another
		// room. Only a block that IS this cell by name and description counts.
		t.liveExits = nil
		if room := t.idx.Room(t.pos.Coord); room != nil && blockIsRoom(room, matchFP, ev) {
			t.liveExits = evExits
		}
	} else {
		t.lastFP = ""
		t.liveExits = nil
	}
	// One place for every path, including the ones that leave the position as it
	// was (a look in place, the same block again): whatever the decision, the
	// block now on screen is what the new-exit hint must describe.
	t.pos.ExitsNewLive = t.newLiveExits()
	if queued > 0 && len(t.pending) == queued-1 {
		if t.commandSent {
			t.departedOK = false
		} else {
			t.departed, t.departedOK = from, true
		}
	}
	if queued == 0 && !hop {
		t.commandSent = false
		t.lookSent = false
	}
	t.anchorUnseen = false
}

// blockIsRoom reports whether the block is this room by identity: its exact
// fingerprint (name + description + exits), or the same name AND description
// with only the exits differing (the exit-only and mutable variants, step 5a
// when the description agrees too). The fingerprint compare is a string
// equality and settles every green path; text is normalized only on the rare
// paths whose exits diverged.
func blockIsRoom(room *IndexRoom, matchFP string, ev RoomEvent) bool {
	if matchFP != "" && room.Fingerprint == matchFP {
		return true
	}
	if strings.TrimSpace(ev.Hint) == "" || strings.TrimSpace(ev.Desc) == "" {
		return false
	}
	return mapimport.NormText(room.Hint) == mapimport.NormText(ev.Hint) &&
		mapimport.NormText(room.Desc) == mapimport.NormText(ev.Desc)
}

// storedOnCell reports whether direction d is already part of what the map
// stores for THIS cell, so a block printing it is not news. Stored means any of:
//
//   - the cell's printed exits (EDirs) or its own connectivity bits (CH);
//   - a direction the player declared mutable (known to open and close);
//   - ANY impassable row on the cell's OWN outgoing face d, whatever its source
//     (the player's manual negation, a reconciled/autorecord tombstone):
//     predictGrid refuses that face and deniedFace turns a step through it 🔴,
//     so a "go this way" arrow there would lead the player into a loss — and
//     "add exit" cannot help, because exit derivation keeps those rows;
//   - a passable row on that face whose source records knowledge about this
//     cell: manual (a hand-drawn passage), or reconciled/autorecord (grid or
//     corridor) — the passage was walked and recorded or confirmed.
//
// NOT stored, and therefore still reported (passable rows only):
//
//   - a parsed row on a face missing from EDirs/CH: derivation put it there
//     only because the NEIGHBOUR's exits line prints the reverse direction (or
//     a legacy import entry did) — the concealed passage the map draws dashed;
//   - a grid-fallback row: bare adjacency of two cells with no exit data.
func storedOnCell(room *IndexRoom, d string) bool {
	if hasDir(room.EDirs, d) || room.HasCh(d) || hasDir(room.MutableExits, d) {
		return true
	}
	e := room.GridEdge(d)
	if e == nil {
		return false
	}
	if !e.Passable {
		return true
	}
	switch e.Source {
	case storage.EdgeSourceManual:
		return true
	case storage.EdgeSourceReconciled, storage.EdgeSourceAutorecord:
		return true
	}
	return false
}

// newLiveExits returns the directions the block behind the position prints that
// the mapped cell at the position does not store (storedOnCell), in canonical
// order, or nil. Only a block that is the MAPPED cell by name and description
// has anything to compare (liveExits is nil otherwise). Runs once per room
// block: at most six letters against six, and it allocates only when there is
// something to report.
func (t *Tracker) newLiveExits() []string {
	if len(t.liveExits) == 0 || t.idx == nil || !t.pos.Valid || !t.pos.EventDescribesCell {
		return nil
	}
	room := t.idx.Room(t.pos.Coord)
	if room == nil {
		return nil
	}
	var out []string
	for _, d := range dirOrder {
		if hasDir(t.liveExits, d) && !storedOnCell(room, d) {
			out = append(out, d)
		}
	}
	return out
}

// hasDir is a membership test over a short direction list. Not containsDir: that
// one is kept as the corpus test's independent reference (see its comment).
func hasDir(list []string, dir string) bool {
	for _, d := range list {
		if d == dir {
			return true
		}
	}
	return false
}

// dirMask folds a direction list into a bitmask in CH bit order.
func dirMask(dirs []string) uint16 {
	var m uint16
	for _, d := range dirs {
		if bit, ok := chBitOrder[d]; ok {
			m |= 1 << bit
		}
	}
	return m
}

// deniedFace reports whether the face leaving c in dir carries a hand-drawn
// negation — the one reason predict() refuses a step that the player can fix, and
// therefore the one that has to be reported in its own words rather than as a
// suspected teleport.
func (t *Tracker) deniedFace(c Coord, dir string) bool {
	room := t.idx.Room(c)
	if room == nil {
		return false
	}
	e := room.GridEdge(dir)
	return e != nil && !e.Passable
}

// coordStr formats a coord for human-readable reasons: "(x,y,l)".
func coordStr(c Coord) string {
	return "(" + strconv.Itoa(c.X) + "," + strconv.Itoa(c.Y) + "," + strconv.Itoa(c.L) + ")"
}

// predict returns the predicted neighbor coord for a step from c in dir,
// accounting for seams: if the current room has a seam whose command matches the
// direction word, the prediction is the seam target (discontinuous coords).
//
// It consults the MATERIALIZED edge of the face before falling back to the raw
// coordinate delta, because since the hand-drawn layer exists the two can
// disagree, and the edge is the authority the router already uses:
//
//   - a face carrying a hand-drawn NEGATION has no prediction at all (ok=false).
//     The player's mark says this step is impossible; predicting the cell anyway
//     is how the tracker used to CONFIRM a step onto it and green-anchor on a cell
//     it had been told was unreachable — a false fix an agent would then path from.
//   - a face carrying an edge predicts that edge's target. For the grid-adjacent
//     marks the hand-drawn layer writes that equals the delta, so nothing changes today; it
//     is what keeps this correct when a jump link (non-adjacent target) arrives.
//
// The DELTA FALLBACK IS LOAD-BEARING and deliberately kept: unmapped territory has
// no edge rows at all, and dead-reckoning into it is exactly what «Записать
// комнату» writes from (the candidate cell). "No row" must keep meaning "unknown",
// never "impossible" — only an explicit negation means impossible.
func (t *Tracker) predict(c Coord, dir string) (Coord, bool) {
	return predictOn(t.idx, c, dir)
}

func predictOn(idx *Index, c Coord, dir string) (Coord, bool) {
	room := idx.Room(c)
	// Seam check first: a seam command may correspond to this direction.
	if room != nil {
		for _, e := range room.seams {
			if e.Passable && seamDir(e.Command) == dir && e.To != nil {
				return *e.To, true
			}
		}
	}
	return predictGridOn(idx, c, dir)
}

// predictGrid follows the authoritative directed grid face when one exists,
// including an exact endpoint in another zone. The coordinate fallback preserves
// dead-reckoning into unmapped territory. Pipe expansion uses this narrower
// helper because an arbitrary seam command must not be swallowed into one long
// corridor step.
func (t *Tracker) predictGrid(c Coord, dir string) (Coord, bool) {
	return predictGridOn(t.idx, c, dir)
}

func predictGridOn(idx *Index, c Coord, dir string) (Coord, bool) {
	if room := idx.Room(c); room != nil {
		if e := room.GridEdge(dir); e != nil {
			if !e.Passable {
				return Coord{}, false
			}
			if e.To != nil {
				return *e.To, true
			}
		}
	}
	d, ok := dirDelta[dir]
	if !ok {
		return Coord{}, false
	}
	return Coord{Zone: c.Zone, X: c.X + d.DX, Y: c.Y + d.DY, L: c.L + d.DL}, true
}

// PredictReportedLanding applies the same seam/grid and pipe-run semantics used
// by Reconcile for a room event with a non-empty hint.
func (t *Tracker) PredictReportedLanding(c Coord, dir string) (Coord, bool) {
	pred, ok := t.predict(c, dir)
	if !ok {
		return Coord{}, false
	}
	if skipped, skippedOK := t.skipPipeRun(pred, dir); skippedOK {
		pred = skipped
	}
	return pred, true
}

// StepTargets predicts every cell one MORE step in dir could enter. It is the
// death-trap guard's question, so it errs towards "could": a false refusal costs
// the player a #dtallow, a missed trap costs the character.
//
// The step is judged from every cell the queue of unconfirmed steps can leave
// the player in (queuePositions): each queued step is answered on its own — a
// refused n does not cancel the e after it — so any combination of them may
// have failed, possibly with a reply the format does not list. Judging only
// from the end of the queue would let the step into the trap next to where
// they really stand. From each such cell the step follows the same seam/portal, recorded grid or
// corridor face, or coordinate delta Reconcile uses (predict), then through a
// pipe run as far as skipPipeRun would land — including a room-less cell where
// the run leaves the map. A face marked "no passage" still has a cell beyond it:
// the plain coordinate delta is checked too, since a hand-drawn negation is an
// opinion and the death trap is a fact.
//
// ok=false means the tracker cannot know where the step leads: no index, no
// valid position or a 🔴 position. The guard lets such a step through.
func (t *Tracker) StepTargets(dir string) ([]Coord, bool) {
	j, ok := t.StepTargetsByLikelihood(dir)
	if !ok {
		return nil, false
	}
	return mergeCoords(j.Hypothetical, j.Likely), true
}

// StepJudgement is StepTargets split for the death-trap guard.
type StepJudgement struct {
	// Likely is what the step enters from the end of the queue — where the
	// player stands if every queued step succeeded, or the confirmed position
	// with an empty queue. A trap here refuses the step.
	Likely []Coord
	// Hypothetical is what it enters only from a cell some failed queued steps
	// leave the player in. A trap here holds the step until the queue is
	// answered.
	Hypothetical []Coord
	// Truncated: there were more such cells than maxQueuePositions, so
	// Hypothetical is partial. The guard then holds the step (fails closed).
	Truncated bool
}

// StepTargetsByLikelihood splits StepTargets into the likely and the
// hypothetical cells (StepJudgement).
func (t *Tracker) StepTargetsByLikelihood(dir string) (StepJudgement, bool) {
	if _, ok := dirDelta[dir]; !ok {
		return StepJudgement{}, false
	}
	end, all, truncated, ok := t.queuePositions()
	if !ok {
		return StepJudgement{}, false
	}
	likely := t.stepTargetsFrom([]Coord{end}, dir)
	hypothetical := t.stepTargetsFrom(withoutCoord(all, end), dir)
	return StepJudgement{Likely: likely, Hypothetical: subtractCoords(hypothetical, likely), Truncated: truncated}, true
}

// withoutCoord is list without c.
func withoutCoord(list []Coord, c Coord) []Coord {
	out := make([]Coord, 0, len(list))
	for _, x := range list {
		if x != c {
			out = append(out, x)
		}
	}
	return out
}

// mergeCoords is a ∪ b, keeping order, without repeats.
func mergeCoords(a, b []Coord) []Coord {
	out := append([]Coord(nil), a...)
	return append(out, subtractCoords(b, a)...)
}

// subtractCoords is a \ b, keeping order.
func subtractCoords(a, b []Coord) []Coord {
	drop := make(map[Coord]bool, len(b))
	for _, x := range b {
		drop[x] = true
	}
	var out []Coord
	for _, c := range a {
		if !drop[c] {
			out = append(out, c)
		}
	}
	return out
}

// stepTargetsFrom is StepTargets from the given start cells.
func (t *Tracker) stepTargetsFrom(from []Coord, dir string) []Coord {
	return StepTargetsOn(t.idx, from, dir)
}

// StepTargetsOn is the death-trap guard's step computation on an index: the
// cells a step in dir from each of from could enter. The tracker's guard and
// the shift's guard check (ShiftStepGuardsLost) share it, so the two cannot
// disagree about which cell a step faces.
func StepTargetsOn(idx *Index, from []Coord, dir string) []Coord {
	var cells []Coord
	seen := map[Coord]bool{}
	add := func(c Coord) {
		if !seen[c] {
			seen[c] = true
			cells = append(cells, c)
		}
	}
	for _, at := range from {
		first, ok := predictOn(idx, at, dir)
		if !ok {
			d := dirDelta[dir]
			add(Coord{Zone: at.Zone, X: at.X + d.DX, Y: at.Y + d.DY, L: at.L + d.DL})
			continue
		}
		add(first)
		if room := idx.Room(first); room == nil || !room.Pipe {
			continue
		}
		cur := first
		for i := 0; i < maxPipeSkip; i++ {
			next, ok := predictGridOn(idx, cur, dir)
			if !ok {
				break
			}
			add(next)
			nr := idx.Room(next)
			if nr == nil || !nr.Pipe {
				break // off the map (an empty cell, maybe a marked one) or a real room
			}
			cur = next
		}
	}
	return cells
}

// CommandTargets predicts the cells a command that is not a direction word could
// enter: a passable seam or portal whose map command or traversal phrase it is,
// or a grid face whose traversal phrase or corridor command it is, from every
// cell the queued steps could have left the player in. ok=false as StepTargets;
// an empty result means the command takes no known passage.
func (t *Tracker) CommandTargets(cmd string) ([]Coord, bool) {
	j, ok := t.CommandTargetsByLikelihood(cmd)
	if !ok {
		return nil, false
	}
	return mergeCoords(j.Hypothetical, j.Likely), true
}

// CommandTargetsByLikelihood splits CommandTargets as StepTargetsByLikelihood
// splits StepTargets.
func (t *Tracker) CommandTargetsByLikelihood(cmd string) (StepJudgement, bool) {
	cmd = strings.ToLower(strings.TrimSpace(cmd))
	if cmd == "" {
		return StepJudgement{}, false
	}
	end, all, truncated, ok := t.queuePositions()
	if !ok {
		return StepJudgement{}, false
	}
	likely := t.commandTargetsFrom([]Coord{end}, cmd)
	hypothetical := t.commandTargetsFrom(withoutCoord(all, end), cmd)
	return StepJudgement{Likely: likely, Hypothetical: subtractCoords(hypothetical, likely), Truncated: truncated}, true
}

// commandTargetsFrom is CommandTargets from the given start cells; cmd is
// already lower-cased and trimmed.
func (t *Tracker) commandTargetsFrom(from []Coord, cmd string) []Coord {
	matches := func(e *Edge) bool {
		if e == nil || !e.Passable || e.To == nil {
			return false
		}
		if strings.ToLower(strings.TrimSpace(e.Phrase)) == cmd {
			return true
		}
		return (e.Kind == storage.EdgeKindSeam || e.Kind == storage.EdgeKindCorridor) &&
			strings.ToLower(strings.TrimSpace(e.Command)) == cmd
	}
	var cells []Coord
	seen := map[Coord]bool{}
	for _, at := range from {
		room := t.idx.Room(at)
		if room == nil {
			continue
		}
		edges := append([]*Edge(nil), room.seams...)
		for _, e := range room.grid {
			edges = append(edges, e)
		}
		for _, e := range edges {
			if matches(e) && !seen[*e.To] {
				seen[*e.To] = true
				cells = append(cells, *e.To)
			}
		}
	}
	return cells
}

// queuePositions answers where the queue of unconfirmed steps can leave the
// player. end is the cell after all of them succeeded (a step across a face
// marked "no passage" does not move it). all is every cell some combination of
// them succeeding or failing leaves the player in — the replies come in order,
// but each step is answered on its own: a refused n does not cancel the e
// after it — the confirmed position included, without repeats and at most
// maxQueuePositions cells; truncated reports that the cap cut it short.
func (t *Tracker) queuePositions() (end Coord, all []Coord, truncated, ok bool) {
	if t.idx == nil || !t.pos.Valid || t.pos.Confidence == Red {
		return Coord{}, nil, false, false
	}
	end = t.pos.Coord
	all = []Coord{end}
	seen := map[Coord]bool{end: true}
	for _, queued := range t.pending {
		if next, ok := t.PredictReportedLanding(end, queued); ok {
			end = next
		}
		if truncated {
			continue
		}
		for i, n := 0, len(all); i < n; i++ {
			next, ok := t.PredictReportedLanding(all[i], queued)
			if !ok || seen[next] {
				continue
			}
			if len(all) >= maxQueuePositions {
				truncated = true
				break
			}
			seen[next] = true
			all = append(all, next)
		}
	}
	return end, all, truncated, true
}

// maxQueuePositions bounds queuePositions. A straight line of n steps has n+1
// such cells and a walk mixing the four compass directions about (n/4+1)^4, so
// a 20-step speedwalk stays well under it; past it the guard holds a step on a
// map with death traps rather than judge it from a partial list.
const maxQueuePositions = 1024

// maxPipeSkip caps how many consecutive pipe cells the dead-reckoning skip will
// step over, to guard against an unbounded loop on malformed pipe data.
const maxPipeSkip = 32

// skipPipeRun, given a predicted cell `c` and the travel direction `dir`, walks
// forward in the same direction through any run of pipe corridors (untagged /
// empty-hint cells with Pipe=true) and returns the first NON-pipe (real/tagged)
// cell — the cell the server actually reports after a single physical step that
// jumps the pipe run. It returns (c,false) when the immediate cell is not a pipe
// (nothing to skip), and stops at a missing cell or the skip cap. It never
// crosses a seam (seams are handled by predict), but it may cross a zone boundary
// through an exact directed grid edge after rooms were split into another zone.
func (t *Tracker) skipPipeRun(c Coord, dir string) (Coord, bool) {
	room := t.idx.Room(c)
	if room == nil || !room.Pipe {
		return c, false
	}
	cur := c
	for i := 0; i < maxPipeSkip; i++ {
		next, ok := t.predictGrid(cur, dir)
		if !ok {
			return cur, true
		}
		nr := t.idx.Room(next)
		if nr == nil {
			// Pipe run runs off the map — best we can do is the last pipe cell.
			return cur, true
		}
		cur = next
		if !nr.Pipe {
			// Reached the first real cell past the pipe run.
			return cur, true
		}
	}
	return cur, true
}

// seamDir maps a seam command that IS a direction expression ("на восток",
// "восток", "в", "east") to a canonical dir, and anything else to "".
// A seam command is a word of the IMPORTED map file, not of the server the
// session talks to, so it is read with the default vocabulary (see
// defaultMoveCommands), never with the session's format.
//
// Only a bare direction word, or one after a seamDirPrefixes word, counts.
// Imported .mm2 seams are exactly that ("на север", or a bare "вниз"),
// and so are the legacy seams a player re-targeted or annotated, which keep
// the imported command. A command that merely ENDS in a direction word is
// the player's own ("climb up", "crawl north", a portal kxwt recorded from a
// typed command): it is not a step that way, so the route sends it verbatim
// and the tracker does not take a typed "u" for it.
func seamDir(cmd string) string {
	fields := strings.Fields(strings.ToLower(cmd))
	switch {
	case len(fields) == 1:
	case len(fields) == 2 && seamDirPrefixes[fields[0]]:
		fields = fields[1:]
	default:
		return ""
	}
	d, _ := defaultMoves.MoveDir(fields[0])
	return d
}

// seamDirPrefixes are the words an imported seam command puts before its
// direction: the .mm2 "на восток" ("to the east"). The client must never send
// that form itself (it reads "на" as "надеть", to wear), which is why the
// router translates such a seam to the direction's step command.
var seamDirPrefixes = map[string]bool{"на": true}

// SeamDir is seamDir for callers outside the package that annotate an imported
// seam command with its direction (MCP, the map pane payload).
func SeamDir(cmd string) string { return seamDir(cmd) }

// neighborMatch searches all grid neighbors and seam targets of c for a room
// matching the event while following or teleporting with an empty queue. It collects
// every matching candidate and returns the match ONLY when it is unique: if more
// than one neighbor/seam equally matches, it returns nil+ambiguous=true so the
// caller stays 🟡 rather than green-anchoring to an arbitrary cell. Iteration is
// over a fixed direction order (N,S,E,W,U,D, then the diagonals) so results are deterministic, not
// dependent on Go map order.
//
// WHICH NEIGHBOURS COUNT is decided by the MATERIALIZED edges when graphOnly is
// set, and by bare grid adjacency when it is not. Both modes exist, and reconcile
// runs them in that order, because they carry different amounts of evidence:
//
//	graphOnly=true   the graph says you can walk there  -> good enough to 🟢
//	graphOnly=false  the cells are merely adjacent      -> at most 🟡
//
// THE GRAPH MODE is the one that green-anchors, so it must read the same source
// the router does:
//
//   - a denied face is not a neighbour, so a cell the player marked unreachable
//     can no longer be anchored to by a name match;
//   - a hidden exit IS a neighbour even though no exits line mentions it, so
//     following someone through a secret passage resolves instead of dropping to 🟡.
//
// Switching to it also ended a THIRD re-derivation of connectivity next to the
// router's and the materializer's, and that has consequences well beyond the
// hand-drawn layer. MEASURED on the live editable set (8 043 rooms, 19 189 edges),
// TWO mechanisms drop candidates the old rule offered — 700 faces over 505 rooms:
//
//   - `ch` is authoritative over `edirs`: a room with ch bits and an empty edirs
//     list is explicit, not permissive, so denied directions stay out of the graph.
//   - bare adjacency is not connectivity when an explicit neighboring face
//     denies the reverse link.
//
// Correcting the rule cost real behaviour: 110 of 17 511 (cell, event) pairs went
// from a resolved position to 🔴 "no directional context", and 🔴 is not just
// noise — it halts «Записать комнату» and demands a re-anchor. Hence the ADJACENT
// mode: when the graph knows of no candidate, reconcile retries on bare adjacency
// and holds the result at 🟡. The player keeps a position and an honest label ("the
// graph does not confirm this"), instead of losing the position to a rule change.
//
// The adjacent mode still refuses a hand-drawn NEGATION: that is the player's own
// explicit "there is no way here", not an inference the map failed to record.
//
// A cell with no room in the index is never a candidate; when the tracker stands
// on a cell that is not in the map at all there are no rows to read, so even the
// graph mode falls back to raw deltas for that one hop.
func (t *Tracker) neighborMatch(c Coord, fingerprint string, graphOnly bool, except *Coord) (match *IndexRoom, ambiguous bool) {
	room := t.idx.Room(c)
	var cands []*IndexRoom
	// grid neighbors, in a fixed direction order.
	for _, dir := range dirOrder {
		d := dirDelta[dir]
		nc := Coord{Zone: c.Zone, X: c.X + d.DX, Y: c.Y + d.DY, L: c.L + d.DL}
		if IsDiagonal(dir) && (room == nil || room.GridEdge(dir) == nil) {
			// A diagonal is a neighbour only through its own edge: bare diagonal
			// adjacency is no evidence (a six-direction map never offered it).
			continue
		}
		if room != nil {
			e := room.GridEdge(dir)
			switch {
			case e != nil && !e.Passable:
				continue // hand-drawn negation — refused in BOTH modes
			case e == nil:
				if graphOnly {
					continue
				}
			default:
				if e.To != nil {
					nc = *e.To
				}
			}
		}
		if except != nil && nc == *except {
			continue
		}
		if nb := t.idx.Room(nc); nb != nil && matchesFingerprint(nb, fingerprint) {
			cands = appendUniqueRoom(cands, nb)
		}
	}
	// The materialized seam already contains the importer's target resolution.
	// Dead seams have To=nil and are not graph neighbours.
	if room != nil {
		for _, e := range room.seams {
			if e.Passable && e.To != nil && (except == nil || *e.To != *except) {
				if tr := t.idx.Room(*e.To); tr != nil && matchesFingerprint(tr, fingerprint) {
					cands = appendUniqueRoom(cands, tr)
				}
			}
		}
	}
	switch len(cands) {
	case 0:
		return nil, false
	case 1:
		return cands[0], false
	default:
		return nil, true
	}
}

// appendUniqueRoom appends r unless an entry with the same Coord is already
// present (the same cell reachable two ways is one candidate, not two).
func appendUniqueRoom(list []*IndexRoom, r *IndexRoom) []*IndexRoom {
	for _, e := range list {
		if e.Coord == r.Coord {
			return list
		}
	}
	return append(list, r)
}

// matchesFingerprint uses the same normalized hint+description+exits identity
// as import and global resync. Room names are routinely repeated in MUDs; the
// cleaned description is what distinguishes those cells. Door markers remain
// irrelevant because mapimport.Fingerprint canonicalizes the exit directions.
//
// A brief block's key (BriefFingerprint, its own namespace) is compared with the
// room's name+exits key instead: the description it does not show is unknown.
//
// It never selects a placeholder («Добавить комнату…»): its
// stored text is only what the player typed, so it is no identity. The one
// way onto a placeholder by text is placeholderLanding.
func matchesFingerprint(room *IndexRoom, fingerprint string) bool {
	return !room.Placeholder && fingerprint != "" && (room.Fingerprint == fingerprint || room.BriefFingerprint == fingerprint)
}

// placeholderLanding decides a block arriving on room, the cell the graph
// itself predicts for a queued step (step 1) or a mapper-owned hop (step 1b) —
// never a search. A placeholder has no text to compare, so the step is the
// evidence, and only a trustworthy one: the position it starts from must be
// 🟢 (a 🟡 guess or a 🔴 lost cell predicts nothing), and the block must not
// be a room the map already knows — a FULL block (with its description) that
// resolves uniquely anywhere in the set, a room the current cell has a
// passage to (grid edge or seam: a graph neighbour, not bare adjacency), or
// the landing of the next queued step (next: when a step was refused by a
// line the tracker does not know, the block belongs to the one after it).
// A brief block (name and exits) unique elsewhere is no veto: names repeat
// and brief mode is common, so it is weak evidence against a step. Such a
// block decides by the searches below instead; a room behind a passage that
// prints exactly another known room's text goes 🔴 and is placed with «Я здесь». Accepted, the step confirms
// the placeholder (🟢) and the block describes the cell, so the OBS write for
// that step (or «Обновить комнату») can fill it.
func (t *Tracker) placeholderLanding(room *IndexRoom, fingerprint, next string) bool {
	if !room.Placeholder || fingerprint == "" || !t.pos.Valid || t.pos.Confidence != Green {
		return false
	}
	if !strings.HasPrefix(fingerprint, briefPrefix) && t.idx.resolveFingerprint(fingerprint) != nil {
		return false
	}
	if nb, ambiguous := t.neighborMatch(t.pos.Coord, fingerprint, true, nil); nb != nil || ambiguous {
		return false
	}
	if next != "" {
		if c, ok := t.predict(t.pos.Coord, next); ok {
			if skipped, ok := t.skipPipeRun(c, next); ok {
				c = skipped
			}
			if r := t.idx.Room(c); r != nil && matchesFingerprint(r, fingerprint) {
				return false
			}
		}
	}
	return true
}

// MutableExitVariant accepts an exit-only variant of this exact room when, and
// only when, every changed direction was explicitly marked mutable. It never
// participates in global lookup, so repeated room text cannot select a distant
// cell. added/removed are returned for scan/frontier UI even on a trusted match.
func (r *IndexRoom) MutableExitVariant(ev RoomEvent) (added, removed []string, ok bool) {
	if r == nil || len(r.MutableExits) == 0 {
		return nil, nil, false
	}
	added, removed, ok = r.ExitOnlyVariant(ev)
	if !ok {
		return added, removed, false
	}
	allowed := make(map[string]bool, len(r.MutableExits))
	for _, dir := range r.MutableExits {
		allowed[dir] = true
	}
	for _, dir := range append(append([]string(nil), added...), removed...) {
		if !allowed[dir] {
			return added, removed, false
		}
	}
	return added, removed, true
}

// briefMutableExitVariant is MutableExitVariant for a brief block, which has no
// description to compare: the name must agree and every changed direction must
// be marked mutable. Only the dead-reckoned step (reconcile step 5) asks it, where
// the graph has already picked the cell; a search over candidates never does, so
// a same-named room elsewhere cannot be selected by it.
func (r *IndexRoom) briefMutableExitVariant(ev RoomEvent) (added, removed []string, ok bool) {
	if r == nil || len(r.MutableExits) == 0 || strings.TrimSpace(ev.Hint) == "" ||
		mapimport.NormText(r.Hint) != mapimport.NormText(ev.Hint) {
		return nil, nil, false
	}
	evExits, _ := mapimport.NormExits(ev.Exits)
	added, removed = exitDiff(r.EDirs, evExits)
	if len(added)+len(removed) == 0 {
		return nil, nil, false
	}
	for _, dir := range append(append([]string(nil), added...), removed...) {
		if !hasDir(r.MutableExits, dir) {
			return added, removed, false
		}
	}
	return added, removed, true
}

// ObservedMutableExitVariant is MutableExitVariant for whatever block the
// server printed last: a brief block (no description) is judged by name and
// exits, as the tracker's dead-reckoned step judged it.
func (r *IndexRoom) ObservedMutableExitVariant(ev RoomEvent) (added, removed []string, ok bool) {
	if ev.Brief {
		return r.briefMutableExitVariant(ev)
	}
	return r.MutableExitVariant(ev)
}

// ExitOnlyVariant identifies a safe-to-offer mutable-exit candidate. It does
// not itself trust the observation: callers must either require MutableExits or
// ask the player before persisting the differing directions.
func (r *IndexRoom) ExitOnlyVariant(ev RoomEvent) (added, removed []string, ok bool) {
	if r == nil || strings.TrimSpace(ev.Hint) == "" || strings.TrimSpace(ev.Desc) == "" {
		return nil, nil, false
	}
	if mapimport.NormText(r.Hint) != mapimport.NormText(ev.Hint) || mapimport.NormText(r.Desc) != mapimport.NormText(ev.Desc) {
		return nil, nil, false
	}
	evExits, _ := mapimport.NormExits(ev.Exits)
	added, removed = exitDiff(r.EDirs, evExits)
	return added, removed, len(added)+len(removed) > 0
}

// containsDir is a membership test over a direction list. Since migration 018 moved
// doors onto the edges its only remaining caller is the corpus test's PRE-018
// doorGrade (edge_corpus_test.go), which reads rooms.doors on purpose: it is the
// reference the edge-based grade has to reproduce face for face. It stays here, and
// exported to that test by being in the same package, precisely so that reference
// cannot quietly become a copy of the thing it checks.
func containsDir(list []string, dir string) bool {
	for _, d := range list {
		if d == dir {
			return true
		}
	}
	return false
}

// exitDiff computes the exit-set difference between a live room-event and an
// assumed map cell, in canonical direction order:
//
//	addedLive   = +live : dirs in the event's exits but not the map cell's edirs.
//	removedMap  = -map  : dirs in the map cell's edirs but not the event's exits.
//
// Both are nil when the sets are equal. mapEDirs is the map cell's canonical exit
// letters; evExits is the event's canonical exit letters (door markers already
// stripped by NormExits).
func exitDiff(mapEDirs, evExits []string) (addedLive, removedMap []string) {
	mapSet := map[string]bool{}
	for _, d := range mapEDirs {
		mapSet[d] = true
	}
	evSet := map[string]bool{}
	for _, d := range evExits {
		evSet[d] = true
	}
	for _, d := range dirOrder {
		if evSet[d] && !mapSet[d] {
			addedLive = append(addedLive, d)
		}
		if mapSet[d] && !evSet[d] {
			removedMap = append(removedMap, d)
		}
	}
	return addedLive, removedMap
}

// formatExitDiff renders the exit diff as "+U -D" style tokens for the Reason
// string; returns "" when there is no diff.
func formatExitDiff(addedLive, removedMap []string) string {
	parts := make([]string, 0, len(addedLive)+len(removedMap))
	for _, d := range addedLive {
		parts = append(parts, "+"+d)
	}
	for _, d := range removedMap {
		parts = append(parts, "-"+d)
	}
	return strings.Join(parts, " ")
}
