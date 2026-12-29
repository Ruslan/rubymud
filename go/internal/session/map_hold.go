package session

import (
	"log"
	"strconv"
	"sync"
	"time"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
)

// The death-trap guard's hold.
//
// A movement that enters a trap only if some unconfirmed steps failed (its trap
// cells come from a combination of the queue other than all of it succeeding)
// is neither sent nor refused: it is HELD. Behind it wait the rest of its own
// line — non-movement commands included, so the line keeps its order — and
// every MOVEMENT command (a direction, a known passage, #dtallow) sent meanwhile
// from any source, together with the later commands of those lines. A
// non-movement command of another line (a trigger's heal, a timer, a typed
// look, MCP chat, a bare Enter) is not held: only the order of movement is kept
// across sources. When the queue of unconfirmed steps drains (the room blocks
// arrived, a refusal was recognised, a look found the player in place, the
// player re-anchored) the held commands are released in order through the same
// guard: the held step is judged again from the now-known position — sent if
// safe, refused with the notice if it leads into a trap — and so is every
// movement after it, which may hold again.
//
// The wait is bounded: without a drain within holdTimeout (the map walk's hop
// timeout), or when the position goes 🔴/lost, the held step and the rest of
// its line's movement commands are dropped with a notice — never sent blind —
// while the line's other commands and the commands of later lines go on. A
// death-trap mark change or the start of a map walk drops every held movement
// the same way; a disconnect drops everything held. There is one hold per
// session, released by one runner at a time. The one-step permission is read
// when a held step is judged, so disarming or expiry while it waits applies to
// it, and a held step that is eventually sent spends it as usual.

// holdPollInterval is how often a waiting hold looks at the queue of
// unconfirmed steps by itself, for drains that do not come with an incoming
// line (a re-anchor, a re-index).
const holdPollInterval = 200 * time.Millisecond

// outgoing is one command of a line after alias/VM expansion: a MUD command or
// a #dtallow request, with the log entry a trigger command answers.
type outgoing struct {
	text    string
	dtAllow bool
	// gotoQuery: text is a #goto bookmark query. It starts a map walk when its
	// turn in the line comes, after the commands before it are written.
	gotoQuery bool
	// echoBuffer is where a #goto's own output goes: its result's
	// TargetBuffer ("" is main).
	echoBuffer string
	entryID    int64
	buffer     string
}

// dtLineBatch is one input line's (or one incoming line's trigger actions')
// commands as the death-trap guard sees them. After a refused step the rest of
// the batch's movement commands are dropped as well, and one notice says so.
// It also carries what a held command needs to be sent later as it would have
// been now.
type dtLineBatch struct {
	source           string
	publishMCP       bool
	trigger          bool
	originalCommand  string
	directManualMove bool
	// lat times the line's way to the socket (nil for a trigger's line).
	lat *commandLatency

	mu           sync.Mutex
	refused      int
	dropped      int // dropped since the last notice
	droppedTotal int
	held         int  // commands of this batch waiting in the hold
	inHold       bool // a command of this batch went into the hold: the rest follow it
	movesDropped bool // its held step's wait ended: the rest of its movement is dropped
	cancelled    bool // the connection closed while it was held: nothing more is sent
	sent         []string
	protected    []string // variables an agent's line was refused to change
	passDone     bool
	doneOnce     sync.Once
	done         chan struct{} // closed when the first pass ended and nothing of the batch is held
}

func newInputBatch(source string, publishMCP bool) *dtLineBatch {
	if source == "" {
		source = "input"
	}
	return &dtLineBatch{source: source, publishMCP: publishMCP, done: make(chan struct{})}
}

func newTriggerBatch() *dtLineBatch {
	return &dtLineBatch{source: "trigger", trigger: true, done: make(chan struct{})}
}

// stopsMoves: the batch's remaining movement commands are not sent — after a
// refused step, or after its held step's wait ended.
func (b *dtLineBatch) stopsMoves() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.refused > 0 || b.movesDropped || b.cancelled
}

func (b *dtLineBatch) isMovesDropped() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.movesDropped || b.cancelled
}

func (b *dtLineBatch) isCancelled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cancelled
}

func (b *dtLineBatch) refuse() {
	b.mu.Lock()
	b.refused++
	b.mu.Unlock()
}

func (b *dtLineBatch) drop(n int) {
	b.mu.Lock()
	b.dropped += n
	b.droppedTotal += n
	b.mu.Unlock()
}

// discard counts n commands not sent without a "rest dropped" notice of their
// own (the notice that ended the hold covers them).
func (b *dtLineBatch) discard(n int) {
	b.mu.Lock()
	b.droppedTotal += n
	b.mu.Unlock()
}

func (b *dtLineBatch) noteSent(cmd string) {
	b.mu.Lock()
	b.sent = append(b.sent, cmd)
	b.mu.Unlock()
}

func (b *dtLineBatch) sentSnapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.sent...)
}

// report is what reached the MUD, what the guard kept back for good, and what
// still waits in the hold.
func (b *dtLineBatch) report() (sent []string, refused, held int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.sent...), b.refused + b.droppedTotal, b.held
}

// noteProtectedVars records the variables the line was refused to change.
func (b *dtLineBatch) noteProtectedVars(names []string) {
	if len(names) == 0 {
		return
	}
	b.mu.Lock()
	b.protected = append(b.protected, names...)
	b.mu.Unlock()
}

func (b *dtLineBatch) protectedVarsReport() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.protected...)
}

// enterHold counts one more command of the batch in the hold and reports
// whether the batch was in the hold before.
func (b *dtLineBatch) enterHold() (wasIn bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	wasIn = b.inHold
	b.inHold = true
	b.held++
	return wasIn
}

func (b *dtLineBatch) isInHold() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inHold
}

// resolveHeld: n held commands of the batch were sent, refused or dropped.
func (b *dtLineBatch) resolveHeld(n int) {
	b.mu.Lock()
	b.held -= n
	b.mu.Unlock()
	b.maybeDone()
}

func (b *dtLineBatch) dropMoves() {
	b.mu.Lock()
	b.movesDropped = true
	b.mu.Unlock()
}

func (b *dtLineBatch) cancel() {
	b.mu.Lock()
	b.cancelled = true
	b.mu.Unlock()
}

func (b *dtLineBatch) maybeDone() {
	b.mu.Lock()
	done := b.passDone && b.held <= 0
	b.mu.Unlock()
	if done {
		b.doneOnce.Do(func() { close(b.done) })
	}
}

// flushNotice writes the "rest dropped" notice for drops since the last one.
func (b *dtLineBatch) flushNotice(s *Session) {
	b.mu.Lock()
	n := b.dropped
	b.dropped = 0
	b.mu.Unlock()
	if n > 0 {
		s.noticeRestDropped(n)
	}
}

// finishPass ends the batch's first pass: the notice for what it dropped, and
// done once nothing of it is held.
func (b *dtLineBatch) finishPass(s *Session) {
	b.flushNotice(s)
	b.mu.Lock()
	b.passDone = true
	b.mu.Unlock()
	b.maybeDone()
}

// heldCommand is one command waiting in the hold.
type heldCommand struct {
	batch *dtLineBatch
	item  outgoing
}

// dtHold is the session's one hold: queue[0] is the held step while waiting.
type dtHold struct {
	queue       []heldCommand
	waiting     bool
	running     bool   // a runHold is releasing the queue; there is never a second
	queuedNoted bool   // the "queued behind the hold" notice was written
	lookClears  uint64 // the tracker's LookClears when the wait began
	gen         uint64
	deadline    time.Time
	timer       *time.Timer
}

// holdTimeout bounds the wait for the queue of unconfirmed steps.
func (s *Session) holdTimeout() time.Duration {
	if s.dtHoldTimeout > 0 {
		return s.dtHoldTimeout
	}
	return mapWalkHopTimeout
}

// isMovementItem: does the command take part in the order of movement — a
// direction word, a known passage command, or #dtallow (the permission applies
// to the next step after it)?
func (s *Session) isMovementItem(item outgoing) bool {
	if item.dtAllow || item.gotoQuery {
		// #goto starts a walk: it keeps its place among the steps.
		return true
	}
	if _, move := s.moveDir(item.text); move {
		return true
	}
	return s.mayBePassage(item.text)
}

// queueBehindHold puts a command behind the current hold, if there is one and
// the command has to keep its place: a movement command, or any command of a
// line that already has one in the hold.
func (s *Session) queueBehindHold(b *dtLineBatch, item outgoing) bool {
	s.holdMu.Lock()
	h := s.hold
	if h == nil || (!b.isInHold() && !s.isMovementItem(item)) {
		s.holdMu.Unlock()
		return false
	}
	h.queue = append(h.queue, heldCommand{batch: b, item: item})
	notice := !b.enterHold() && !h.queuedNoted
	if notice {
		h.queuedNoted = true
	}
	s.holdMu.Unlock()
	if notice {
		s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTHoldQueued, map[string]string{"command": item.text}))
	}
	return true
}

// holdOutgoing holds item at the head of the hold and starts the wait.
func (s *Session) holdOutgoing(b *dtLineBatch, item outgoing) {
	lookClears := s.trackerLookClears()
	s.holdMu.Lock()
	h := s.hold
	if h == nil {
		h = &dtHold{}
		s.hold = h
	}
	h.queue = append([]heldCommand{{batch: b, item: item}}, h.queue...)
	b.enterHold()
	h.deadline = time.Now().Add(s.holdTimeout())
	h.lookClears = lookClears
	s.startWaitLocked(h)
	s.holdMu.Unlock()
	s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTHoldWaiting, map[string]string{"command": item.text}))
	// The reply that drains the queue may have been read while this step was
	// being judged, before the wait began: look once more now.
	s.checkHold()
}

// startWaitLocked starts (or resumes) h's wait until h.deadline, polling the
// queue of unconfirmed steps meanwhile. Caller holds holdMu.
func (s *Session) startWaitLocked(h *dtHold) {
	h.waiting = true
	s.holdWaiting.Store(true)
	s.holdGen++
	h.gen = s.holdGen
	if h.timer != nil {
		h.timer.Stop()
	}
	s.armHoldTimerLocked(h, h.gen)
}

// armHoldTimerLocked schedules the next look at the hold: a poll, or the
// timeout when the deadline comes first. Caller holds holdMu.
func (s *Session) armHoldTimerLocked(h *dtHold, gen uint64) {
	wait := time.Until(h.deadline)
	if wait <= 0 {
		wait = time.Millisecond
	}
	if wait > holdPollInterval {
		h.timer = time.AfterFunc(holdPollInterval, func() { s.pollHold(gen) })
		return
	}
	h.timer = time.AfterFunc(wait, func() { s.expireHold(gen) })
}

// pollHold looks at the queue of unconfirmed steps of the wait gen, and plans
// the next look if it still waits.
func (s *Session) pollHold(gen uint64) {
	s.checkHold()
	s.holdMu.Lock()
	h := s.hold
	if h != nil && h.waiting && h.gen == gen {
		s.armHoldTimerLocked(h, gen)
	}
	s.holdMu.Unlock()
}

// pokeHold checks a waiting hold; cheap when there is none.
func (s *Session) pokeHold() {
	if s.holdWaiting.Load() {
		s.checkHold()
	}
}

// checkHold: a drained queue releases the held step, a lost position drops its
// line's movement. So does a queue a look cleared (Tracker.LookClears): that
// look proves the steps before the held one were refused, which is not the
// confirmation the held step waited for — the player repeats it.
func (s *Session) checkHold() {
	// Never in the middle of a MUD line: the line that drained the queue may
	// still fire a trigger that changes the held step's verdict. The line
	// checks again when it is done (endLine).
	if !s.lineGate.TryRLock() {
		return
	}
	defer s.lineGate.RUnlock()
	s.holdMu.Lock()
	h := s.hold
	waiting := h != nil && h.waiting
	gen, lookClears := uint64(0), uint64(0)
	if waiting {
		gen, lookClears = h.gen, h.lookClears
	}
	s.holdMu.Unlock()
	if !waiting {
		return
	}
	s.mapMu.Lock()
	lost, drained, lookCleared := true, false, false
	if s.mapTracker != nil {
		pos := s.mapTracker.Position()
		lost = !pos.Valid || pos.Confidence == mapper.Red
		drained = s.mapTracker.PendingCount() == 0
		lookCleared = s.mapTracker.LookClears() != lookClears
	}
	s.mapMu.Unlock()
	switch {
	case lost:
		s.dropHeldLine(appi18n.MapperDTHoldLost, gen)
	case drained && lookCleared:
		s.dropHeldLine(appi18n.MapperDTHoldLookCleared, gen)
	case drained:
		s.resumeHold(gen)
	}
}

// trackerLookClears is the tracker's LookClears (0 without a tracker).
func (s *Session) trackerLookClears() uint64 {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil {
		return 0
	}
	return s.mapTracker.LookClears()
}

// resumeHold releases the wait gen.
func (s *Session) resumeHold(gen uint64) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil || !h.waiting || h.gen != gen {
		s.holdMu.Unlock()
		return
	}
	s.stopWaitLocked(h)
	s.holdMu.Unlock()
	s.runHold(h)
}

// stopWaitLocked ends h's wait. Caller holds holdMu.
func (s *Session) stopWaitLocked(h *dtHold) {
	h.waiting = false
	s.holdWaiting.Store(false)
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
}

// runHold sends the held commands in order, through the guard, until the
// queue is empty or a step holds again. Only one runs at a time: one asked to
// run while another is releasing returns at once, and the running one goes on
// (a wait that ended meanwhile no longer stops it).
func (s *Session) runHold(h *dtHold) {
	s.holdMu.Lock()
	if h.running {
		s.holdMu.Unlock()
		return
	}
	h.running = true
	s.holdMu.Unlock()
	var touched []*dtLineBatch
	for {
		s.holdMu.Lock()
		if s.hold != h || h.waiting {
			h.running = false
			s.holdMu.Unlock()
			break
		}
		if len(h.queue) == 0 {
			h.running = false
			s.hold = nil
			s.holdMu.Unlock()
			break
		}
		next := h.queue[0]
		h.queue = h.queue[1:]
		s.holdMu.Unlock()
		if !containsBatch(touched, next.batch) {
			touched = append(touched, next.batch)
		}
		err := s.dispatchOutgoing(next.batch, next.item, true)
		if IsMapWalkManualBarrier(err) {
			// A map walk's hop is in flight (the attempt asked it to stop): the
			// step keeps its place and the wait goes on, against the same
			// deadline, until the hop is answered.
			lookClears := s.trackerLookClears()
			s.holdMu.Lock()
			if s.hold == h {
				h.queue = append([]heldCommand{next}, h.queue...)
				h.lookClears = lookClears
				s.startWaitLocked(h)
			}
			h.running = false
			s.holdMu.Unlock()
			break
		}
		next.batch.resolveHeld(1)
		if err != nil {
			log.Printf("held command %q failed: %v", next.item.text, err)
			s.clearHold(appi18n.MapperDTHoldReasonDisconnect)
			break
		}
	}
	for _, b := range touched {
		b.flushNotice(s)
	}
}

func containsBatch(list []*dtLineBatch, b *dtLineBatch) bool {
	for _, x := range list {
		if x == b {
			return true
		}
	}
	return false
}

// expireHold ends the wait gen when nothing released it in time.
func (s *Session) expireHold(gen uint64) {
	s.dropHeldLine(appi18n.MapperDTHoldTimedOut, gen)
}

// dropHeldLine ends the wait gen without sending the held step: it and the
// rest of its line's movement commands are dropped with the notice key; the
// line's other commands and the commands of later lines go on.
func (s *Session) dropHeldLine(key appi18n.Key, gen uint64) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil || !h.waiting || h.gen != gen || len(h.queue) == 0 {
		s.holdMu.Unlock()
		return
	}
	head := h.queue[0]
	h.queue = h.queue[1:]
	head.batch.dropMoves()
	s.stopWaitLocked(h)
	s.holdMu.Unlock()
	head.batch.discard(1)
	head.batch.resolveHeld(1)
	s.appendLocalNotice(appi18n.Message(s.appLocale(), key, map[string]string{"command": head.item.text}))
	s.runHold(h)
}

// clearHold ends the hold for reason (one of the MapperDTHoldReason keys). On a
// disconnect nothing held is sent; otherwise (a map walk started, a death-trap
// mark changed) every held movement command is dropped and the other held
// commands go out in order.
func (s *Session) clearHold(reason appi18n.Key) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil {
		s.holdMu.Unlock()
		return
	}
	s.stopWaitLocked(h)
	queue := append([]heldCommand(nil), h.queue...)
	moves := 0
	for _, c := range queue {
		if s.isMovementItem(c.item) {
			moves++
		}
	}
	disconnect := reason == appi18n.MapperDTHoldReasonDisconnect
	if disconnect {
		s.hold = nil
		h.queue = nil
	}
	s.holdMu.Unlock()
	count := moves
	if disconnect {
		count = len(queue)
	}
	for _, c := range queue {
		if disconnect {
			c.batch.cancel()
			c.batch.discard(1)
			c.batch.resolveHeld(1)
		} else {
			c.batch.dropMoves()
		}
	}
	if count > 0 {
		locale := s.appLocale()
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTHoldCleared, map[string]string{
			"count":  strconv.Itoa(count),
			"reason": appi18n.Message(locale, reason, nil),
		}))
	}
	if !disconnect {
		s.runHold(h)
	}
}
