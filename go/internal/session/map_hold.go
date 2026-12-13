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
// A movement that enters a trap only if an earlier unconfirmed step failed (its
// trap cells come from a shorter prefix of the queue, not from its end) is
// neither sent nor refused: it is HELD, with everything after it — the rest of
// its line, non-movement commands included, and any command sent meanwhile from
// any source — so the order the player typed is kept. When the queue of
// unconfirmed steps drains (the room blocks arrived, or the refusals were
// recognised) the held commands are released in order through the same guard:
// the held step is judged again from the now-known position — sent if safe,
// refused with the notice if it leads into a trap — and so is every movement
// after it, which may hold again.
//
// The wait is bounded: without a drain within holdTimeout (the map walk's hop
// timeout), or when the position goes 🔴/lost, the held step and the rest of
// its line are dropped with a notice — never sent blind — and the commands of
// later lines queued behind it go on. A disconnect, the start of a map walk or
// a death-trap mark change drops everything held, with a notice. There is one
// hold per session; the one-step permission is read when a held step is judged,
// so disarming or expiry while it waits applies to it, and a held step that is
// eventually sent spends it as usual.

// outgoing is one command of a line after alias/VM expansion: a MUD command or
// a #dtallow request, with the log entry a trigger command answers.
type outgoing struct {
	text    string
	dtAllow bool
	entryID int64
	buffer  string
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

	mu           sync.Mutex
	refused      int
	dropped      int // dropped since the last notice
	droppedTotal int
	held         int // commands of this batch waiting in the hold
	sent         []string
	passDone     bool
	queuedNoted  bool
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

func (b *dtLineBatch) isRefused() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.refused > 0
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

func (b *dtLineBatch) addHeld(n int) {
	b.mu.Lock()
	b.held += n
	b.mu.Unlock()
}

// resolveHeld: n held commands of the batch were sent, refused or dropped.
func (b *dtLineBatch) resolveHeld(n int) {
	b.mu.Lock()
	b.held -= n
	b.mu.Unlock()
	b.maybeDone()
}

// dropHeld: n held commands of the batch were dropped for good.
func (b *dtLineBatch) dropHeld(n int) {
	b.mu.Lock()
	b.droppedTotal += n
	b.held -= n
	b.mu.Unlock()
	b.maybeDone()
}

func (b *dtLineBatch) maybeDone() {
	b.mu.Lock()
	done := b.passDone && b.held <= 0
	b.mu.Unlock()
	if done {
		b.doneOnce.Do(func() { close(b.done) })
	}
}

// firstQueued reports, once, that a command of this batch waits behind a hold.
func (b *dtLineBatch) firstQueued() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	first := !b.queuedNoted
	b.queuedNoted = true
	return first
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
	queue   []heldCommand
	waiting bool
	running bool // a runHold is releasing the queue; there is never a second
	gen     uint64
	timer   *time.Timer
}

// holdTimeout bounds the wait for the queue of unconfirmed steps.
func (s *Session) holdTimeout() time.Duration {
	if s.dtHoldTimeout > 0 {
		return s.dtHoldTimeout
	}
	return mapWalkHopTimeout
}

// queueBehindHold puts a command behind the current hold, if there is one.
func (s *Session) queueBehindHold(b *dtLineBatch, item outgoing) bool {
	s.holdMu.Lock()
	h := s.hold
	if h == nil {
		s.holdMu.Unlock()
		return false
	}
	h.queue = append(h.queue, heldCommand{batch: b, item: item})
	b.addHeld(1)
	first := b.firstQueued()
	s.holdMu.Unlock()
	if first && !item.dtAllow {
		s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTHoldQueued, map[string]string{"command": item.text}))
	}
	return true
}

// holdOutgoing holds item at the head of the hold and starts the wait.
func (s *Session) holdOutgoing(b *dtLineBatch, item outgoing) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil {
		h = &dtHold{}
		s.hold = h
	}
	h.queue = append([]heldCommand{{batch: b, item: item}}, h.queue...)
	b.addHeld(1)
	b.firstQueued()
	h.waiting = true
	s.holdWaiting.Store(true)
	s.holdGen++
	gen := s.holdGen
	h.gen = gen
	if h.timer != nil {
		h.timer.Stop()
	}
	h.timer = time.AfterFunc(s.holdTimeout(), func() { s.expireHold(gen) })
	s.holdMu.Unlock()
	s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTHoldWaiting, map[string]string{"command": item.text}))
}

// checkHold is called after an incoming line was reconciled while a step is
// held: a drained queue releases it, a lost position drops its line.
func (s *Session) checkHold() {
	s.mapMu.Lock()
	lost, drained := true, false
	if s.mapTracker != nil {
		pos := s.mapTracker.Position()
		lost = !pos.Valid || pos.Confidence == mapper.Red
		drained = s.mapTracker.PendingCount() == 0
	}
	s.mapMu.Unlock()
	switch {
	case lost:
		s.dropHeldLine(appi18n.MapperDTHoldLost)
	case drained:
		s.resumeHold()
	}
}

// resumeHold releases a waiting hold.
func (s *Session) resumeHold() {
	s.holdMu.Lock()
	h := s.hold
	if h == nil || !h.waiting {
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

// expireHold ends the wait started as generation gen when nothing released it.
func (s *Session) expireHold(gen uint64) {
	s.holdMu.Lock()
	h := s.hold
	stale := h == nil || !h.waiting || h.gen != gen
	s.holdMu.Unlock()
	if !stale {
		s.dropHeldLine(appi18n.MapperDTHoldTimedOut)
	}
}

// dropHeldLine drops the held step and the rest of its line, with the notice
// key, and lets the commands of later lines go on.
func (s *Session) dropHeldLine(key appi18n.Key) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil || !h.waiting || len(h.queue) == 0 {
		s.holdMu.Unlock()
		return
	}
	head := h.queue[0]
	keep := make([]heldCommand, 0, len(h.queue))
	n := 0
	for _, c := range h.queue {
		if c.batch == head.batch {
			n++
		} else {
			keep = append(keep, c)
		}
	}
	h.queue = keep
	s.stopWaitLocked(h)
	if len(keep) == 0 {
		s.hold = nil
	}
	s.holdMu.Unlock()
	head.batch.dropHeld(n)
	s.appendLocalNotice(appi18n.Message(s.appLocale(), key, map[string]string{"command": head.item.text, "count": strconv.Itoa(n)}))
	if len(keep) > 0 {
		s.runHold(h)
	}
}

// clearHold drops everything held, with a notice naming why (reason is one of
// the MapperDTHoldReason keys).
func (s *Session) clearHold(reason appi18n.Key) {
	s.holdMu.Lock()
	h := s.hold
	if h == nil {
		s.holdMu.Unlock()
		return
	}
	s.hold = nil
	s.stopWaitLocked(h)
	queue := h.queue
	h.queue = nil
	s.holdMu.Unlock()
	for _, c := range queue {
		c.batch.dropHeld(1)
	}
	if len(queue) > 0 {
		locale := s.appLocale()
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTHoldCleared, map[string]string{
			"count":  strconv.Itoa(len(queue)),
			"reason": appi18n.Message(locale, reason, nil),
		}))
	}
}
