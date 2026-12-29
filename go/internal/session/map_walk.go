package session

import (
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

const mapWalkHopTimeout = 12 * time.Second

// The configured delay starts after the opening write completes, while the MUD
// starts its own mechanism only after reading that command. A small transport
// cushion prevents an exactly-timed direction from arriving a few microseconds
// before a strict server-side gate opens; it does not block any goroutine.
const mapWalkOpenTransportCushion = 25 * time.Millisecond

func (s *Session) walkEpoch() int64 {
	if s.mapWalkEpoch != 0 {
		return s.mapWalkEpoch
	}
	// Unit harnesses construct Session values directly; retain a stable epoch
	// there without weakening production's per-live-transport generation.
	return s.sessionID
}

type mapWalkJob struct {
	id             uint64
	request        uint64
	steps          []mapper.PathStep
	current        int
	planning       bool
	dispatching    bool
	opening        bool
	openedCurrent  bool
	openWait       uint64
	inFlight       bool
	hop            uint64
	expected       mapper.Coord
	timer          *time.Timer
	stopping       bool
	stopReason     string
	paused         bool
	resuming       bool
	pauseReason    string
	target         mapper.Coord
	revision       uint64
	desired        *mapper.Coord
	desiredRequest uint64
	// conditions are the safety conditions of the conditional death traps the
	// route goes through ("fly = 1"), for the player's status line.
	conditions []string
	// endReason is why a walk stopping behind its in-flight hop ends, when a
	// map edit left it no route (carryMapWalkLocked); "" reports "stopped".
	endReason string
	// stopBeforeHazard pauses the walk on the cell before the first cell with
	// a hazard (MapWalkOptions). passedHazards are the hazard cells it already
	// stopped before: a resume walks through them and stops only at another.
	stopBeforeHazard bool
	passedHazards    map[mapper.Coord]bool
	// ahead is what the walk paused before, while it is paused there: the
	// cells of hazardPause that still have a hazard. hazardPause is the whole
	// pause (every cell it stopped before), kept while the walk stays paused
	// there, so a hazard cleared and written again is shown again.
	ahead       *MapWalkAhead
	hazardPause *MapWalkAhead
}

// MapWalkOptions are a walk request's choices.
type MapWalkOptions struct {
	// StopBeforeHazard pauses the walk on the cell right before the first route
	// cell whose room knowledge has a hazard (a strategy alone does not stop
	// it). Resume walks through that cell and stops before the next other one.
	// The route itself never avoids a hazard.
	StopBeforeHazard bool
}

// MapWalkAheadCell is one hazard cell ahead of a paused walk.
type MapWalkAheadCell struct {
	Zone     string `json:"zone"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	L        int    `json:"l"`
	Hint     string `json:"hint,omitempty"`
	Hazard   string `json:"hazard"`
	Strategy string `json:"strategy,omitempty"`
	Author   string `json:"author,omitempty"`
}

// MapWalkAhead is what a walk paused before: the first hazard cell of the
// next hop, and (Also) its other hazard cells — one hop is one command, so a
// pipe run through two hazards is one stop, and resume walks through all.
type MapWalkAhead struct {
	MapWalkAheadCell
	// Step is the route hop (1-based) that would enter the cells.
	Step int                `json:"step"`
	Also []MapWalkAheadCell `json:"also,omitempty"`
}

// mapWalkHazardClearedReason is the pause reason once every hazard the walk
// paused before has been cleared.
const mapWalkHazardClearedReason = "paused before a hazard that has since been cleared; continue the route"

// isHazardPauseReason reports whether a pause reason is still the pause
// before a hazard (or its "since cleared" form).
func isHazardPauseReason(reason string) bool {
	return strings.HasPrefix(reason, mapWalkHazardPrefix) || reason == mapWalkHazardClearedReason
}

// repauseLocked gives a paused walk another reason (an unknown manual move
// outcome, …). That reason now describes the pause: the hazard notice goes, and
// a later knowledge edit cannot write the hazard reason back over it. The
// cells already shown stay passed: the player saw them before this pause.
// Caller holds mapWalkMu.
func (job *mapWalkJob) repauseLocked(reason string) {
	job.pauseReason = reason
	job.ahead = nil
	job.hazardPause = nil
}

// refreshAhead brings the pause before a hazard up to date with a knowledge
// change of cell c, one of the cells the walk paused before: its text changes;
// its hazard cleared, the cell leaves the pause (with the last one the pause
// says the hazard is gone); written again during the same pause, it is shown
// again. A resume walks through the cells the pause shows (passedHazards) — a
// cleared one is not among them, so a hazard written there after the resume
// stops the walk again. It reports whether the pause changed. A walk paused
// again for another reason keeps that reason; only its hazard notice goes.
// Caller holds mapWalkMu.
func (job *mapWalkJob) refreshAhead(c mapper.Coord, k mapper.CellKnowledge) bool {
	pause := job.hazardPause
	if pause == nil {
		return false
	}
	if !isHazardPauseReason(job.pauseReason) {
		changed := job.ahead != nil
		job.ahead = nil
		job.hazardPause = nil
		return changed
	}
	cells := pause.cells()
	found := false
	for i := range cells {
		if (mapper.Coord{Zone: cells[i].Zone, X: cells[i].X, Y: cells[i].Y, L: cells[i].L}) == c {
			found = true
			cells[i].Hazard, cells[i].Strategy, cells[i].Author = k.Hazard, k.Strategy, k.Author
		}
	}
	if !found {
		return false
	}
	job.hazardPause = &MapWalkAhead{MapWalkAheadCell: cells[0], Step: pause.Step, Also: append([]MapWalkAheadCell(nil), cells[1:]...)}
	if k.Hazard == "" {
		delete(job.passedHazards, c)
	} else {
		if job.passedHazards == nil {
			job.passedHazards = make(map[mapper.Coord]bool)
		}
		job.passedHazards[c] = true
	}
	var shown []MapWalkAheadCell
	for _, cell := range cells {
		if cell.Hazard != "" {
			shown = append(shown, cell)
		}
	}
	if len(shown) == 0 {
		job.ahead = nil
		job.pauseReason = mapWalkHazardClearedReason
		return true
	}
	job.ahead = &MapWalkAhead{MapWalkAheadCell: shown[0], Step: pause.Step, Also: shown[1:]}
	job.pauseReason = mapWalkHazardPrefix + hazardPlace(shown[0])
	return true
}

// cells lists every hazard cell of the pause, first included.
func (a *MapWalkAhead) cells() []MapWalkAheadCell {
	return append([]MapWalkAheadCell{a.MapWalkAheadCell}, a.Also...)
}

// mapWalkHazardPrefix starts the reason of a walk paused before a hazard; the
// place follows it. The web layer localizes it by this prefix.
const mapWalkHazardPrefix = "paused before a hazard: "

// MapWalkHazardFromReason returns the place of a walk reason made for a pause
// before a hazard.
func MapWalkHazardFromReason(reason string) (string, bool) {
	if !strings.HasPrefix(reason, mapWalkHazardPrefix) {
		return "", false
	}
	return strings.TrimPrefix(reason, mapWalkHazardPrefix), true
}

// hazardPlace renders a hazard cell for a walk reason: "Room {zone x,y,l}".
func hazardPlace(a MapWalkAheadCell) string {
	place := fmt.Sprintf("{%s %d,%d,%d}", a.Zone, a.X, a.Y, a.L)
	if a.Hint != "" {
		place = a.Hint + " " + place
	}
	return place
}

// applyRequestOptsLocked gives a job the options of the newest request (a
// paused job retargeted to a deferred replacement). Caller holds mapWalkMu.
func (s *Session) applyRequestOptsLocked(job *mapWalkJob) {
	job.stopBeforeHazard = s.nextWalkOpts.StopBeforeHazard
	job.passedHazards = nil
	job.ahead = nil
	job.hazardPause = nil
}

// stoppedReason is the reason a walk that drained its last hop while stopping
// reports.
func (job *mapWalkJob) stoppedReason() string {
	if job.endReason != "" {
		return job.endReason
	}
	return "stopped"
}

// MapWalkState is the REST-facing progress snapshot for the single active walk.
type MapWalkState struct {
	Active       bool           `json:"active"`
	Epoch        int64          `json:"epoch"`
	JobID        uint64         `json:"job_id,omitempty"`
	Current      int            `json:"current"`
	Total        int            `json:"total"`
	Reason       string         `json:"reason,omitempty"`
	ReasonCode   string         `json:"reason_code,omitempty"`
	ReasonArgs   map[string]any `json:"reason_args,omitempty"`
	ReasonDetail string         `json:"reason_detail,omitempty"`
	State        string         `json:"state"`
	CanResume    bool           `json:"can_resume"`
	Revision     uint64         `json:"revision"`
	// Conditions: the safety conditions of the conditional death traps the
	// route goes through; the walk checks each before stepping in.
	Conditions []string `json:"conditions,omitempty"`
	// StopBeforeHazard: the walk pauses before a cell with a hazard.
	StopBeforeHazard bool `json:"stop_before_hazard,omitempty"`
	// Ahead is the hazard cell a paused walk stopped before (resume walks
	// through it).
	Ahead *MapWalkAhead `json:"ahead,omitempty"`
	// Request is the walk request this state answers (StartMapWalkWith,
	// ResumeMapWalk); 0 for any other snapshot. Not sent to clients.
	Request uint64 `json:"-"`
}

func (s *Session) mapWalkStateLocked(reason string) MapWalkState {
	if s.mapWalk == nil {
		return s.stoppedMapWalkStateLocked(reason)
	}
	s.mapWalk.revision++
	state := "running"
	if s.mapWalk.stopping {
		state = "stopping"
		reason = s.mapWalk.stopReason
	} else if s.mapWalk.paused {
		state = "paused"
		reason = s.mapWalk.pauseReason
	} else if s.mapWalk.opening {
		state = "waiting_open"
		reason = ""
	} else {
		reason = ""
	}
	st := MapWalkState{Active: true, Epoch: s.walkEpoch(), JobID: s.mapWalk.id, Current: s.mapWalk.current, Total: len(s.mapWalk.steps), Reason: reason, State: state, CanResume: s.mapWalk.paused && !s.manualMoveReserved && s.mapWalkCanResumeLocked(), Revision: s.mapWalk.revision, Conditions: s.mapWalk.conditions, StopBeforeHazard: s.mapWalk.stopBeforeHazard}
	if s.mapWalk.paused && s.mapWalk.ahead != nil {
		ahead := *s.mapWalk.ahead
		st.Ahead = &ahead
	}
	return st
}

// stoppedMapWalkStateLocked keeps REST and WebSocket terminal responses on the
// session's high-water generation. An id-zero stop is only valid for a pristine
// session and must not overwrite a newer active job in the browser.
func (s *Session) stoppedMapWalkStateLocked(reason string) MapWalkState {
	return MapWalkState{Epoch: s.walkEpoch(), JobID: s.nextWalk, Reason: reason, State: "stopped"}
}

func (s *Session) canonicalMapWalkStateLocked(reason string) MapWalkState {
	if s.mapWalk == nil {
		return s.stoppedMapWalkStateLocked(reason)
	}
	return s.mapWalkStateLocked("")
}

// mapWalkCanResumeLocked reports whether replanning can safely use the current
// tracker position. The caller owns mapWalkMu; map-walk dispatch uses this same
// lock order before it inspects the FIFO.
func (s *Session) mapWalkCanResumeLocked() bool {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil || s.mapTracker.PendingCount() != 0 {
		return false
	}
	pos := s.mapTracker.Position()
	return pos.Valid && pos.Confidence == mapper.Green
}

func walkMsg(st MapWalkState) ServerMsg {
	return ServerMsg{Type: "map_walk", WalkActive: st.Active, WalkEpoch: st.Epoch, WalkJobID: st.JobID, WalkCurrent: st.Current, WalkTotal: st.Total, WalkReason: st.Reason, WalkState: st.State, WalkCanResume: st.CanResume, WalkRevision: st.Revision, WalkAhead: st.Ahead}
}

func (s *Session) broadcastMapWalk(st MapWalkState) {
	st.Epoch = s.walkEpoch()
	s.broadcastMsg(walkMsg(st))
}

// StartMapWalk computes and owns a structured route. It never serializes steps
// through the VM or command queue: aliases may rewrite a direction and queueing
// the whole script would recreate the tail-after-refusal bug this job prevents.
func (s *Session) StartMapWalk(to mapper.Coord) (state MapWalkState) {
	return s.StartMapWalkWith(to, MapWalkOptions{})
}

// StartMapWalkWith is StartMapWalk with options (stop before a hazard).
func (s *Session) StartMapWalkWith(to mapper.Coord, opts MapWalkOptions) (state MapWalkState) {
	s.mapWalkMu.Lock()
	s.nextWalkRequest++
	request := s.nextWalkRequest
	s.nextWalkOpts = opts
	s.mapWalkMu.Unlock()
	state = s.startMapWalkRequest(to, request)
	state.Epoch = s.walkEpoch()
	state.Request = request
	return state
}

// startMapWalkRequest applies a user request whose generation was assigned by
// StartMapWalk. Deferred replacements retain that generation and are discarded
// if a later click has superseded them while a stopped event was broadcast.
func (s *Session) startMapWalkRequest(to mapper.Coord, request uint64) (state MapWalkState) {
	defer func() { state.Epoch = s.walkEpoch() }()
	// A previous physical hop may already be on the wire. Do not send a
	// replacement until that hop drains; retain only the target and replan from
	// the position it actually confirms.
	s.mapWalkMu.Lock()
	if request != s.nextWalkRequest {
		st := s.canonicalMapWalkStateLocked("route request superseded")
		s.mapWalkMu.Unlock()
		return st
	}
	if s.manualMoveReserved && s.mapWalk != nil && s.mapWalk.paused {
		st := s.mapWalkStateLocked("manual movement is being sent; finish it before replacing route")
		st.CanResume = false
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return st
	}
	if s.manualMoveReserved {
		st := s.canonicalMapWalkStateLocked("manual movement is being sent")
		s.mapWalkMu.Unlock()
		return st
	}
	if s.mapWalk != nil {
		copy := to
		s.mapWalk.stopping = true
		s.mapWalk.stopReason = "replacement waiting for in-flight confirmation"
		s.mapWalk.endReason = "" // a later stop is its own, not the edit's
		s.mapWalk.desired = &copy
		s.mapWalk.desiredRequest = request
		if !s.mapWalk.inFlight && !s.mapWalk.dispatching && !s.mapWalk.planning {
			old := s.mapWalk
			if old.timer != nil {
				old.timer.Stop()
			}
			s.mapWalk = nil
			stopped := MapWalkState{JobID: old.id, Current: old.current, Total: len(old.steps), Reason: "replaced", State: "stopped"}
			s.mapWalkMu.Unlock()
			s.broadcastMapWalk(stopped)
			return s.startMapWalkRequest(to, request)
		}
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return st
	}
	s.nextWalk++
	job := &mapWalkJob{id: s.nextWalk, request: request, planning: true, target: to, stopBeforeHazard: s.nextWalkOpts.StopBeforeHazard}
	s.mapWalk = job
	s.mapWalkMu.Unlock()
	return s.planMapWalk(job.id, to)
}

// planMapWalk computes a route after reserving the sole movement slot. The
// reservation is deliberately installed before touching the map: a concurrent
// manual command observes it and drains/rejects instead of slipping a physical
// move into the tracker's FIFO while planning is in progress.
func (s *Session) planMapWalk(id uint64, to mapper.Coord) MapWalkState {
	if s.conn == nil {
		return s.finishMapWalkPlan(id, "session not connected — no game transport")
	}
	s.mapMu.Lock()
	if s.mapTracker == nil || s.mapTracker.Index() == nil {
		s.mapMu.Unlock()
		return s.finishMapWalkPlan(id, "no active map set for this session")
	}
	if s.mapTracker.PendingCount() != 0 {
		s.mapMu.Unlock()
		return s.finishMapWalkPlan(id, "movement confirmation already pending")
	}
	pos := s.mapTracker.Position()
	if !pos.Valid || pos.Confidence == mapper.Red {
		s.mapMu.Unlock()
		return s.finishMapWalkPlan(id, "position lost — use \"I'm here\" to re-anchor")
	}
	if pos.Coord == to {
		s.mapMu.Unlock()
		return s.finishMapWalkPlan(id, "already here")
	}
	steps, conditions, reason := s.planRouteLocked(pos.Coord, to)
	s.mapMu.Unlock()
	if reason != "" {
		return s.finishMapWalkPlan(id, reason)
	}

	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || !s.mapWalk.planning {
		st := s.canonicalMapWalkStateLocked("route replaced before planning completed")
		s.mapWalkMu.Unlock()
		return st
	}
	if s.mapWalk.stopping {
		job := s.mapWalk
		desired := job.desired
		desiredRequest := job.desiredRequest
		s.mapWalk = nil
		st := MapWalkState{JobID: job.id, Reason: "stopped", State: "stopped"}
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		if desired != nil {
			return s.startMapWalkRequest(*desired, desiredRequest)
		}
		return st
	}
	s.mapWalk.planning = false
	s.mapWalk.steps = steps
	s.mapWalk.conditions = conditions
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	// A walk never enters a trap; the one-step permission is for a manual step
	// and does not outlive the start of a walk.
	s.endDeathTrapStep()
	s.clearHold(appi18n.MapperDTHoldReasonWalk)
	s.broadcastMapWalk(st)
	if terminal, failed := s.dispatchMapWalk(st.JobID); failed {
		return terminal
	}
	latest, _ := s.MapWalkSnapshot()
	return latest
}

// planRouteLocked plans a walk from one cell to another on the current index,
// judging conditional death traps with the variables now, and refuses a route
// a walk cannot send. reason is "" on success. Caller holds mapMu; the tracker
// and its index exist.
func (s *Session) planRouteLocked(from, to mapper.Coord) (steps []mapper.PathStep, conditions []string, reason string) {
	idx := s.mapTracker.Index()
	// A death-trap target is refused before planning, including an empty
	// coordinate the player marked: FindPath's own DT check sees only rooms, and
	// with no room there it would say "no route" instead of why. A conditional
	// trap is judged with the variables now, and the route through one is
	// checked again at every hop (walkHopDeadlyLocked).
	vars := s.trapVars()
	if idx.DeadlyAt(to, vars) {
		return nil, nil, "target is a death trap"
	}
	res := idx.FindPathWith(from, func(room *mapper.IndexRoom) bool { return room.Coord == to }, vars)
	if !res.Reachable {
		return nil, nil, res.Reason
	}
	for _, c := range res.ConditionalTraps() {
		if cond, ok := idx.DTConditionAt(c); ok {
			conditions = append(conditions, dtConditionText(cond))
		}
	}
	for _, step := range res.Steps {
		if strings.TrimSpace(step.Command) == "" {
			return nil, nil, "route contains an empty traversal command"
		}
		if step.Locked {
			return nil, nil, "route crosses a door marked locked; unlock it before auto-walk"
		}
		// A phrase is sent as a script while the tracker queues the edge's own
		// direction. Edits refuse a phrase that is a step, but against the format
		// the session had THEN; the format may have changed since, so the walk
		// asks the current one.
		if step.Phrase != "" {
			if dir, move := s.moveDir(strings.TrimSpace(step.Phrase)); move {
				return nil, nil, "traversal phrase \"" + step.Phrase + "\" is a movement command (" + dir + ") in this room format; take the passage by its direction or change the phrase"
			}
		}
		if step.OpenAction != "" {
			if _, move := s.moveDir(strings.TrimSpace(step.OpenAction)); move {
				return nil, nil, "door-opening command is a bare movement direction"
			}
		}
	}
	return append([]mapper.PathStep(nil), res.Steps...), conditions, ""
}

// finishMapWalkPlan removes a reservation that never produced a physical move.
func (s *Session) finishMapWalkPlan(id uint64, reason string) MapWalkState {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || !s.mapWalk.planning {
		st := s.canonicalMapWalkStateLocked(reason)
		s.mapWalkMu.Unlock()
		return st
	}
	job := s.mapWalk
	if job.resuming {
		if reason == "already here" {
			s.mapWalk = nil
			st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "completed", State: "stopped"}
			s.mapWalkMu.Unlock()
			s.broadcastMapWalk(st)
			return st
		}
		job.planning = false
		job.paused = true
		job.resuming = false
		job.pauseReason = reason
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return st
	}
	desired := job.desired
	desiredRequest := job.desiredRequest
	s.mapWalk = nil
	st := MapWalkState{JobID: job.id, Reason: reason, State: "stopped"}
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	if desired != nil {
		return s.startMapWalkRequest(*desired, desiredRequest)
	}
	return st
}

// CancelMapWalk cancels only the paced route; it intentionally does not touch
// the tracker FIFO or any user/scheduler commands already in flight.
func (s *Session) CancelMapWalk(reason string) (state MapWalkState) {
	defer func() { state.Epoch = s.walkEpoch() }()
	s.mapWalkMu.Lock()
	if s.mapWalk == nil {
		st := s.stoppedMapWalkStateLocked(reason)
		s.mapWalkMu.Unlock()
		return st
	}
	job := s.mapWalk
	job.stopping = true
	job.stopReason = reason
	job.endReason = "" // a later stop is its own, not the edit's
	job.desired = nil
	if !job.inFlight && !job.dispatching {
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: reason, State: "stopped"}
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return st
	}
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	return st
}

// ResumeMapWalk replans a paused route from the latest green tracker anchor.
// It always creates a newer job generation so delayed paused snapshots cannot
// overwrite resumed progress in a restored browser.
func (s *Session) ResumeMapWalk() (state MapWalkState) {
	defer func() { state.Epoch = s.walkEpoch() }()
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || !s.mapWalk.paused {
		st := s.canonicalMapWalkStateLocked("no paused route to continue")
		s.mapWalkMu.Unlock()
		return st
	}
	if s.manualMoveReserved {
		st := s.mapWalkStateLocked("")
		st.CanResume = false
		s.mapWalkMu.Unlock()
		return st
	}
	if !s.mapWalkCanResumeLocked() {
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		return st
	}
	target := s.mapWalk.target
	// A resume keeps the walk's choices and walks through the hazard it
	// paused before (passedHazards), stopping before another one.
	opts := MapWalkOptions{StopBeforeHazard: s.mapWalk.stopBeforeHazard}
	passed := s.mapWalk.passedHazards
	s.nextWalk++
	s.nextWalkRequest++
	s.nextWalkOpts = opts
	job := &mapWalkJob{id: s.nextWalk, request: s.nextWalkRequest, planning: true, resuming: true, target: target, stopBeforeHazard: opts.StopBeforeHazard, passedHazards: passed}
	s.mapWalk = job
	s.mapWalkMu.Unlock()
	st := s.planMapWalk(job.id, target)
	st.Request = job.request
	return st
}

// invalidateMapWalk drops a route immediately when the transport or map graph is
// no longer the one it was planned against. Unlike CancelMapWalk it does not
// drain an old hop: its caller has already invalidated or discarded that context.
func (s *Session) invalidateMapWalk(reason string) {
	s.mapWalkMu.Lock()
	var st *MapWalkState
	if s.mapWalk != nil {
		job := s.mapWalk
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		next := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: reason, State: "stopped"}
		st = &next
	}
	s.mapWalkMu.Unlock()

	if st != nil {
		// The old graph and this route's pending movement queue are inseparable.
		// Retaining its FIFO head across a topology/index change can reconcile an
		// old physical hop against a new edge, so drop both together. Unrelated
		// manual pending moves retain the established topology-edit semantics.
		s.broadcastMapPositionInvalidated(reason)
		s.broadcastMapWalk(*st)
	}
}

// mapWalkCarry is what carryMapWalkLocked decided about the active walk; it is
// published once the map locks are released.
type mapWalkCarry struct {
	state       *MapWalkState // a walk state to broadcast
	invalidated string        // the tracker was invalidated for this reason
	dispatch    uint64        // a job whose next hop is due
	// pausedRefresh: a paused walk stands; its state is re-sent.
	pausedRefresh bool
	// confirm: the edit made the in-flight hop's landing what the walk
	// waits for, and no block is coming to say so (confirmCarriedHop).
	confirm         bool
	confirmJob, hop uint64
}

// carryMapWalkLocked carries the active walk across a map edit that has just
// been installed in the tracker (an index rebuilt preserving position, or a
// death-trap mark set in place). An edit that leaves the walk's way intact must
// not break it, so:
//
//   - a paused walk is left as it is: Resume replans from the position anyway;
//   - an in-flight hop stands when the edited map still expects it where the
//     walk does — the position was kept, and the queued direction (or the hop's
//     exact landing, see mapper.Tracker.ExpectLanding) still predicts the
//     hop's landing, which still exists. Then only the untravelled tail is
//     replanned from that landing on the edited map. A tail that can no longer
//     be planned stops the walk once the hop has drained (stopping, with the
//     planner's reason), the position untouched;
//   - between hops the tail is replanned from the position.
//
// What cannot be judged falls back to dropping the walk: a hop whose landing
// the edited map no longer predicts (its old FIFO head would be reconciled
// against a new edge), a position the edit reset, and a hop caught mid-write.
// Those drop the tracker FIFO with it (Invalidate), as before; a walk still
// planning or waiting on a door's delay has nothing in flight and is only
// stopped.
//
// Caller holds mapWalkMu and then mapMu, after the edit is in the tracker. It
// never builds the state of a paused walk here: mapWalkStateLocked takes mapMu
// for that (mapWalkCanResumeLocked).
func (s *Session) carryMapWalkLocked(reason string) mapWalkCarry {
	job := s.mapWalk
	if job == nil {
		return mapWalkCarry{}
	}
	if job.paused {
		// Its resume eligibility reads the tracker under mapMu, which the
		// caller holds: it is refreshed after the locks.
		return mapWalkCarry{pausedRefresh: true}
	}
	if job.dispatching {
		return s.dropMapWalkLocked(job, reason, true)
	}
	if job.planning || job.opening {
		return s.dropMapWalkLocked(job, reason, false)
	}
	tr := s.mapTracker
	if tr == nil || tr.Index() == nil {
		return s.dropMapWalkLocked(job, reason, job.inFlight)
	}
	pos := tr.Position()
	if !pos.Valid || pos.Confidence == mapper.Red {
		return s.dropMapWalkLocked(job, reason, job.inFlight)
	}
	from, keep := pos.Coord, job.current
	if job.inFlight {
		if !s.walkHopStandsLocked(job, pos) {
			return s.dropMapWalkLocked(job, reason, true)
		}
		if job.stopping {
			// It ends when the hop drains, as it would have.
			st := s.mapWalkStateLocked("")
			return s.confirmIfLandedLocked(job, pos, mapWalkCarry{state: &st})
		}
		from, keep = job.expected, job.current+1
	}
	var steps []mapper.PathStep
	var conditions []string
	if from != job.target {
		var why string
		steps, conditions, why = s.planRouteLocked(from, job.target)
		if why != "" {
			// The edited map has no route a walk can take any more; why says
			// what stands in the way ("target is a death trap", "no route …").
			if !job.inFlight {
				return s.dropMapWalkLocked(job, why, false)
			}
			job.stopping = true
			job.stopReason = why
			job.endReason = why
			job.desired = nil
			st := s.mapWalkStateLocked("")
			return s.confirmIfLandedLocked(job, pos, mapWalkCarry{state: &st})
		}
	}
	job.steps = append(job.steps[:keep:keep], steps...)
	job.conditions = conditions
	if !job.inFlight && job.current >= len(job.steps) {
		// Between hops on the target itself: the route is done.
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "completed"}
		return mapWalkCarry{state: &st}
	}
	st := s.mapWalkStateLocked("")
	carry := mapWalkCarry{state: &st}
	if !job.inFlight {
		carry.dispatch = job.id
		return carry
	}
	return s.confirmIfLandedLocked(job, pos, carry)
}

// confirmIfLandedLocked asks for the in-flight hop to be confirmed when the
// position already is its landing the way ObserveMapWalkPosition accepts one,
// with nothing of the hop left queued. That is the case of an edit that made
// the cell what the hop's block showed (mapper.Tracker confirmEditedCell
// turned a 🟡 "exits diverged" 🟢): the block has come and gone, and without
// this the walk would wait for its timeout and lose the position. Caller
// holds mapWalkMu and mapMu.
func (s *Session) confirmIfLandedLocked(job *mapWalkJob, pos mapper.Position, carry mapWalkCarry) mapWalkCarry {
	tr := s.mapTracker
	if _, _, hop := tr.ExpectedLanding(); hop || tr.PendingCount() != 0 {
		return carry
	}
	if mapWalkLanded(pos, job.expected) {
		carry.confirm, carry.confirmJob, carry.hop = true, job.id, job.hop
	}
	return carry
}

// mapWalkLanded reports whether pos is the landing a walk hop waits for at
// expected: green there, or yellow on a room that only grew an exit
// (mapper.Position.OnlyExitsAdded), and the room block describes the cell.
func mapWalkLanded(pos mapper.Position, expected mapper.Coord) bool {
	landed := pos.Confidence == mapper.Green || pos.Confidence == mapper.Yellow && pos.OnlyExitsAdded
	return pos.Valid && landed && pos.EventDescribesCell && pos.Coord == expected
}

// confirmCarriedHop confirms hop of walk id from the position now, if that hop
// is still the one in flight (see confirmIfLandedLocked). The position is read
// inside the walk's own critical section (observeMapWalk), so a room block
// reconciled after the edit is what it judges, never a stale snapshot.
func (s *Session) confirmCarriedHop(id, hop uint64) {
	s.observeMapWalk(mapper.Position{}, &carriedHop{id: id, hop: hop})
}

// carriedHop names the in-flight hop a carried confirmation is for.
type carriedHop struct{ id, hop uint64 }

// carriedLandingLocked reads the tracker for a carried confirmation: the
// position, provided nothing of the hop is still queued. Caller holds
// mapWalkMu; it takes mapMu (the established order).
func (s *Session) carriedLandingLocked() (mapper.Position, bool) {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil || s.mapTracker.PendingCount() != 0 {
		return mapper.Position{}, false
	}
	if _, _, outstanding := s.mapTracker.ExpectedLanding(); outstanding {
		return mapper.Position{}, false
	}
	return s.mapTracker.Position(), true
}

// walkHopStandsLocked reports whether the walk's in-flight hop is still
// expected where the walk expects it on the map now in the tracker. Caller
// holds mapWalkMu and mapMu.
func (s *Session) walkHopStandsLocked(job *mapWalkJob, pos mapper.Position) bool {
	tr := s.mapTracker
	if tr.Index().Room(job.expected) == nil {
		return false
	}
	pending := tr.Pending()
	if from, to, ok := tr.ExpectedLanding(); ok {
		return len(pending) == 0 && from == pos.Coord && to == job.expected
	}
	switch len(pending) {
	case 0:
		// The hop's block has landed it; its confirmation is on the way.
		return pos.Coord == job.expected && pos.EventDescribesCell
	case 1:
		landing, ok := tr.PredictReportedLanding(pos.Coord, pending[0])
		return ok && landing == job.expected
	}
	return false
}

// dropMapWalkLocked ends the walk for an edit it cannot be carried across.
// invalidate also drops the tracker's position and FIFO: a hop of the old
// route may be on the wire. Caller holds mapWalkMu and mapMu.
func (s *Session) dropMapWalkLocked(job *mapWalkJob, reason string, invalidate bool) mapWalkCarry {
	if job.timer != nil {
		job.timer.Stop()
	}
	s.mapWalk = nil
	st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: reason, State: "stopped"}
	carry := mapWalkCarry{state: &st}
	if invalidate && s.mapTracker != nil {
		s.mapTracker.Invalidate(reason)
		carry.invalidated = reason
	}
	return carry
}

// publishMapWalkCarry broadcasts what carryMapWalkLocked decided. A hop that
// became due, or a landing to confirm (which sends the next hop), goes from a
// goroutine: the edit's caller may still hold lifecycle locks
// (mapReconcileMu, a topology lock) that Close takes before it closes the
// transport, and a hop write must never sit behind them. Both are fenced by
// the job's id and hop generation, so a late one changes nothing. Caller
// holds no map lock.
func (s *Session) publishMapWalkCarry(c mapWalkCarry) {
	if c.invalidated != "" {
		if msg, ok := s.RoomPositionSnapshot(); ok {
			s.broadcastMsg(msg)
		}
	}
	if c.state != nil {
		s.broadcastMapWalk(*c.state)
	}
	if c.pausedRefresh {
		s.broadcastPausedMapWalkEligibility()
	}
	if c.dispatch != 0 {
		go func(id uint64) {
			defer s.recoverGoroutine("map walk after a map edit")
			s.dispatchMapWalk(id)
		}(c.dispatch)
	}
	if c.confirm {
		go func(id, hop uint64) {
			defer s.recoverGoroutine("map walk after a map edit")
			s.confirmCarriedHop(id, hop)
		}(c.confirmJob, c.hop)
	}
}

// stopMapWalkForZoneMove cancels the route tail without invalidating tracker
// position or its pending FIFO. A zone move translates every incident endpoint,
// so an already-sent physical hop is still meaningful in the rebuilt index even
// though the remaining route must be replanned.
func (s *Session) stopMapWalkForZoneMove(reason string) {
	s.mapWalkMu.Lock()
	var st *MapWalkState
	if s.mapWalk != nil {
		job := s.mapWalk
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		next := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: reason, State: "stopped"}
		st = &next
	}
	s.mapWalkMu.Unlock()
	if st != nil {
		s.broadcastMapWalk(*st)
	}
}

// StopMapWalkForManualMove starts the same drain barrier and reports whether a
// manual movement must be retried. Calling code must not write that direction
// while true: otherwise it becomes a second uncorrelatable in-flight hop.
func (s *Session) StopMapWalkForManualMove() bool {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil {
		s.mapWalkMu.Unlock()
		return false
	}
	if s.mapWalk.paused {
		s.mapWalkMu.Unlock()
		return false
	}
	s.mapWalk.stopping = true
	s.mapWalk.stopReason = "manual movement requested; waiting for route hop"
	s.mapWalk.endReason = "" // a later stop is its own, not the edit's
	s.mapWalk.desired = nil
	if !s.mapWalk.inFlight && !s.mapWalk.dispatching {
		job := s.mapWalk
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "manual movement requested", State: "stopped"}
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return false
	}
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	return true
}

func (s *Session) MapWalkSnapshot() (MapWalkState, bool) {
	s.mapWalkMu.Lock()
	defer s.mapWalkMu.Unlock()
	if s.mapWalk == nil {
		return MapWalkState{Epoch: s.walkEpoch(), JobID: s.nextWalk, State: "stopped"}, false
	}
	return s.mapWalkStateLocked(""), true
}

func (s *Session) dispatchMapWalk(id uint64) (MapWalkState, bool) {
	// While a MUD line is being read the hop waits for its end, so the line's
	// triggers are in before the hop is judged (line_gate.go).
	if s.deferWalkDispatch(id) {
		return MapWalkState{}, false
	}
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || s.mapWalk.stopping || s.mapWalk.paused || s.mapWalk.opening || s.mapWalk.inFlight || s.mapWalk.dispatching || s.mapWalk.current >= len(s.mapWalk.steps) {
		s.mapWalkMu.Unlock()
		return MapWalkState{}, false
	}
	job := s.mapWalk
	step := job.steps[job.current]
	openAlreadySent := job.openedCurrent
	// Stop before a hazard: judged before anything of the hop runs (not even
	// its door script), against the knowledge now. A door already opened for
	// this hop was judged before it was opened.
	if job.stopBeforeHazard && !openAlreadySent {
		if ahead, stop := s.walkHopHazard(job, step); stop {
			if job.passedHazards == nil {
				job.passedHazards = make(map[mapper.Coord]bool)
			}
			for _, c := range ahead.cells() {
				job.passedHazards[mapper.Coord{Zone: c.Zone, X: c.X, Y: c.Y, L: c.L}] = true
			}
			job.paused = true
			job.pauseReason = mapWalkHazardPrefix + hazardPlace(ahead.MapWalkAheadCell)
			job.ahead = ahead
			full := *ahead
			full.Also = append([]MapWalkAheadCell(nil), ahead.Also...)
			job.hazardPause = &full
			st := s.mapWalkStateLocked("")
			s.mapWalkMu.Unlock()
			s.broadcastMapWalk(st)
			locale := s.appLocale()
			for _, c := range ahead.cells() {
				values := map[string]string{"place": hazardPlace(c), "hazard": c.Hazard}
				key := appi18n.MapperWalkHazardAhead
				if c.Strategy != "" {
					key = appi18n.MapperWalkHazardAheadStrategy
					values["strategy"] = c.Strategy
				}
				s.appendLocalNotice(appi18n.Message(locale, key, values))
			}
			return st, false
		}
	}
	job.dispatching = true
	s.mapWalkMu.Unlock()
	if s.mapWalkBeforeDispatchWrite != nil {
		s.mapWalkBeforeDispatchWrite()
	}
	if s.abortMapWalkDispatch(id) {
		return MapWalkState{}, false
	}

	var openCommands []string
	var openVars bool
	var err error
	if !openAlreadySent {
		openCommands, openVars, err = s.expandMapWalkScript(step.OpenAction)
	}
	if openVars {
		s.BroadcastVariables()
	}
	if err != nil {
		return s.finishMapWalkDispatch(id, "invalid door-opening script: "+err.Error(), false)
	}
	if !openAlreadySent && step.OpenAction != "" && len(openCommands) == 0 {
		return s.finishMapWalkDispatch(id, "door-opening script produced no MUD commands", false)
	}
	for _, command := range openCommands {
		if _, move := s.moveDir(command); move {
			return s.finishMapWalkDispatch(id, "door-opening script expands to a movement direction", false)
		}
	}

	// Directions retain their historical raw bypass: aliases must not rewrite a
	// canonical planned step. Phrases and a non-directional seam command are user
	// scripts, so they intentionally receive the ordinary input VM semantics.
	moveCommands := []string{strings.TrimSpace(step.Command)}
	moveVars := false
	moveScript := step.Command
	scriptedTraversal := step.Phrase != "" || step.SeamUnparsed
	if step.Phrase == "" && step.Seam && vm.HasMultipleStatements(step.SeamCommand) {
		// seamDir recognizes only a whole direction expression, but a raw
		// multi-statement seam is still a script. Preserve its prefix before the
		// mapper's canonical command can discard it.
		moveScript = step.SeamCommand
		scriptedTraversal = true
	}
	if scriptedTraversal {
		moveCommands, moveVars, err = s.expandMapWalkScript(moveScript)
		if moveVars {
			s.BroadcastVariables()
		}
		if err != nil {
			return s.finishMapWalkDispatch(id, "invalid traversal script: "+err.Error(), false)
		}
		if len(moveCommands) == 0 {
			return s.finishMapWalkDispatch(id, "traversal script produced no MUD commands", false)
		}
	}
	// A cancel/replacement can arrive while the optional open command is on the
	// wire. It must prevent the movement command from becoming a new tail.
	//
	// The I/O gate blocks parser reconciliation, not lifecycle operations. Never
	// hold mapWalkMu/mapMu across Write or SQLite: Close must be able to remove
	// this job and close a stuck transport immediately.
	s.mapWalkIOMu.Lock()
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || s.mapWalk.stopping || s.mapWalk.paused || !s.mapWalk.dispatching {
		if s.mapWalk != nil && s.mapWalk.id == id {
			job := s.mapWalk
			job.dispatching = false
			if job.stopping {
				desired := job.desired
				desiredRequest := job.desiredRequest
				s.mapWalk = nil
				st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "stopped", State: "stopped"}
				s.mapWalkMu.Unlock()
				s.mapWalkIOMu.Unlock()
				s.broadcastMapWalk(st)
				if desired != nil {
					s.startMapWalkRequest(*desired, desiredRequest)
				}
				return MapWalkState{}, false
			}
		}
		s.mapWalkMu.Unlock()
		s.mapWalkIOMu.Unlock()
		return MapWalkState{}, false
	}
	// The route was planned while a conditional death trap on it was safe; the
	// walk's own writes bypass the manual guard, so each hop asks again with the
	// variables now, before anything of it is written.
	if cond, deadly := s.walkHopDeadly(step); deadly {
		job := s.mapWalk
		job.dispatching = false
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		st := s.terminalMapWalkStateLocked(job, "stopped", mapWalkDTConditionReason(cond))
		s.mapWalkMu.Unlock()
		s.mapWalkIOMu.Unlock()
		s.broadcastMapWalk(st)
		s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperWalkDTConditionFailed, map[string]string{"condition": dtConditionText(cond)}))
		return st, true
	}
	s.mapWalkMu.Unlock()
	s.cancelMapScanForOutbound()

	sent, err := s.writeMapWalkCommands(id, openCommands)
	if err != nil {
		s.mapWalkIOMu.Unlock()
		return s.finishMapWalkDispatch(id, "failed to open door: "+err.Error(), sent)
	}
	if len(openCommands) > 0 && s.mapWalkAfterOpenWrite != nil {
		s.mapWalkAfterOpenWrite()
	}
	if !openAlreadySent && len(openCommands) > 0 && step.OpenDelayMS > 0 {
		s.mapWalkMu.Lock()
		if s.mapWalk == nil || s.mapWalk.id != id || s.mapWalk.stopping || s.mapWalk.paused || !s.mapWalk.dispatching {
			s.mapWalkMu.Unlock()
			s.mapWalkIOMu.Unlock()
			s.abortMapWalkDispatch(id)
			return MapWalkState{}, false
		}
		job := s.mapWalk
		job.dispatching = false
		job.opening = true
		job.openedCurrent = true
		job.openWait++
		wait := job.openWait
		job.timer = time.AfterFunc(time.Duration(step.OpenDelayMS)*time.Millisecond+mapWalkOpenTransportCushion, func() {
			s.resumeMapWalkAfterOpen(id, wait)
		})
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		s.mapWalkIOMu.Unlock()
		s.broadcastMapWalk(st)
		return MapWalkState{}, false
	}
	sentMove, err := s.writeMapWalkCommands(id, moveCommands)
	sent = sent || sentMove
	if err != nil {
		s.mapWalkIOMu.Unlock()
		if sent {
			state := s.stopMapRecordingNoWait("map walk command outcome unknown")
			s.broadcastMsg(mapRecordingMsg(state))
		}
		return s.finishMapWalkDispatch(id, "failed to send step: "+err.Error(), sent)
	}

	// Publish FIFO and expected landing together before allowing the parser to
	// process the response that Write may already have made readable.
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || !s.mapWalk.dispatching {
		s.mapWalkMu.Unlock()
		msg := s.invalidateMapPositionLocked("walk command completed after route was invalidated")
		recordingState := s.stopMapRecordingNoWait("map walk command outcome unknown")
		s.mapWalkIOMu.Unlock()
		if msg.Type != "" {
			s.broadcastMsg(msg)
		}
		s.broadcastMsg(mapRecordingMsg(recordingState))
		return MapWalkState{}, false
	}
	s.mapMu.Lock()
	if s.mapTracker == nil || s.mapTracker.PendingCount() != 0 {
		s.mapMu.Unlock()
		s.mapWalkMu.Unlock()
		msg := s.invalidateMapPositionLocked("walk command conflicted with another pending move")
		recordingState := s.stopMapRecordingNoWait("map walk command outcome unknown")
		s.mapWalkIOMu.Unlock()
		st, failed := s.finishMapWalkDispatch(id, "movement confirmation already pending", false)
		if msg.Type != "" {
			s.broadcastMsg(msg)
		}
		s.broadcastMsg(mapRecordingMsg(recordingState))
		return st, failed
	}
	if step.Seam {
		// A seam or portal hop is not a grid step: the FIFO holds directions and
		// re-predicts them against the graph, and a portal's command is often no
		// direction at all. The tracker is told the hop's exact landing instead,
		// so a brief block there is not mistaken for a twin next door.
		s.mapTracker.ExpectLanding(s.mapTracker.Position().Coord, step.To, strings.ToUpper(step.Dir))
	} else {
		s.mapTracker.PushMove(strings.ToUpper(step.Dir))
	}
	if len(moveCommands) > 0 {
		beforeRecordingRevision := s.mapRecordingRevision
		s.recordAcceptedMapMoveLocked(moveCommands[len(moveCommands)-1], strings.ToUpper(step.Dir), "map_walk", &step.To)
		if s.mapRecordingRevision != beforeRecordingRevision {
			state := s.mapRecordingStateLocked()
			defer s.broadcastMsg(mapRecordingMsg(state))
		}
	}
	s.mapWalk.dispatching = false
	s.mapWalk.openedCurrent = false
	s.mapWalk.inFlight = true
	s.mapWalk.expected = step.To
	s.mapWalk.hop++
	hop := s.mapWalk.hop
	s.mapWalk.timer = time.AfterFunc(mapWalkHopTimeout, func() { s.expireMapWalk(id, hop) })
	s.mapMu.Unlock()
	s.mapWalkMu.Unlock()
	s.mapWalkIOMu.Unlock()
	s.mu.Lock()
	s.lastCommandAt = time.Now()
	s.mu.Unlock()
	return MapWalkState{}, false
}

// mapWalkDTConditionPrefix starts the reason of a walk stopped before a
// conditional death trap whose condition failed after planning; the condition
// follows it ("fly = 1"). The web layer localizes it by this prefix.
const mapWalkDTConditionPrefix = "death trap safety condition no longer holds: "

func mapWalkDTConditionReason(cond mapper.DTCondition) string {
	return mapWalkDTConditionPrefix + dtConditionText(cond)
}

// MapWalkDTConditionFromReason returns the condition text of a walk reason made
// by mapWalkDTConditionReason.
func MapWalkDTConditionFromReason(reason string) (string, bool) {
	if !strings.HasPrefix(reason, mapWalkDTConditionPrefix) {
		return "", false
	}
	return strings.TrimPrefix(reason, mapWalkDTConditionPrefix), true
}

// dtConditionText renders a safety condition for the player: "fly = 1".
func dtConditionText(cond mapper.DTCondition) string {
	return cond.Var + " = " + cond.Value
}

// walkHopDeadly reports whether a route hop now enters a death trap: one of
// the conditional traps it was planned through (PathStep.CondTraps), or its
// landing cell, deadly with the variables now. It returns the failed condition.
// Caller holds mapWalkMu, not mapMu.
func (s *Session) walkHopDeadly(step mapper.PathStep) (mapper.DTCondition, bool) {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil {
		return mapper.DTCondition{}, false
	}
	idx := s.mapTracker.Index()
	if !idx.HasDeathTraps() {
		return mapper.DTCondition{}, false
	}
	vars := s.trapVars()
	for _, c := range append(append([]mapper.Coord(nil), step.CondTraps...), step.To) {
		if idx.DeadlyAt(c, vars) {
			cond, _ := idx.DTConditionAt(c)
			return cond, true
		}
	}
	return mapper.DTCondition{}, false
}

// walkHopHazard returns the hazard cells the hop would enter (its pipe run,
// then its landing) that the walk has not stopped before yet. Caller holds
// mapWalkMu, not mapMu.
func (s *Session) walkHopHazard(job *mapWalkJob, step mapper.PathStep) (*MapWalkAhead, bool) {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil {
		return nil, false
	}
	idx := s.mapTracker.Index()
	hazards := idx.HopHazards(step, job.passedHazards)
	if len(hazards) == 0 {
		return nil, false
	}
	cells := make([]MapWalkAheadCell, len(hazards))
	for i, h := range hazards {
		cells[i] = MapWalkAheadCell{Zone: h.Cell.Zone, X: h.Cell.X, Y: h.Cell.Y, L: h.Cell.L, Hazard: h.Hazard, Strategy: h.Strategy, Author: h.Author}
		if r := idx.Room(h.Cell); r != nil {
			cells[i].Hint = r.Hint
		}
	}
	return &MapWalkAhead{MapWalkAheadCell: cells[0], Step: job.current + 1, Also: cells[1:]}, true
}

// MapWalkWarningsState says what MapWalkRouteWarnings could report.
type MapWalkWarningsState int

const (
	// MapWalkWarningsNone: no route to report (no walk, a walk being stopped,
	// one still planning, or not the request asked about).
	MapWalkWarningsNone MapWalkWarningsState = iota
	// MapWalkWarningsReady: the warnings are the live route's.
	MapWalkWarningsReady
	// MapWalkWarningsPending: a replacement waits for the in-flight hop of
	// the old route; its route is planned (and its warnings known) after.
	// Only the replacement's own request (or a caller asking about whatever
	// is live, request 0) is told so.
	MapWalkWarningsPending
	// MapWalkWarningsReplaced: the request asked about is no longer the
	// session's walk — a newer request replaced it (live or waiting).
	MapWalkWarningsReplaced
)

// MapWalkRouteWarnings lists the hazards and strategies on the untravelled
// part of the live walk's route (step numbers count from the route's start),
// for the agent that started it. request != 0 asks about that request's
// route only: a live job made by another request, or one with another
// request's replacement waiting behind its in-flight hop, is not its route —
// that caller is told its route was replaced.
func (s *Session) MapWalkRouteWarnings(request uint64) ([]mapper.RouteWarning, MapWalkWarningsState) {
	s.mapWalkMu.Lock()
	defer s.mapWalkMu.Unlock()
	job := s.mapWalk
	if job == nil {
		return nil, MapWalkWarningsNone
	}
	if job.desired != nil {
		if request == 0 || job.desiredRequest == request {
			return nil, MapWalkWarningsPending
		}
		return nil, MapWalkWarningsReplaced
	}
	if request != 0 && job.request != request {
		return nil, MapWalkWarningsReplaced
	}
	if job.stopping || job.planning {
		return nil, MapWalkWarningsNone
	}
	if job.current >= len(job.steps) {
		return nil, MapWalkWarningsReady
	}
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil {
		return nil, MapWalkWarningsNone
	}
	return s.mapTracker.Index().RouteWarnings(job.steps[job.current:], job.current+1), MapWalkWarningsReady
}

// resumeMapWalkAfterOpen continues one route hop after its directed opening
// delay. The generation fence makes a cancelled/replaced job's timer a no-op.
func (s *Session) resumeMapWalkAfterOpen(id, wait uint64) {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || !s.mapWalk.opening || s.mapWalk.openWait != wait {
		s.mapWalkMu.Unlock()
		return
	}
	s.mapWalk.opening = false
	s.mapWalk.timer = nil
	s.mapWalkMu.Unlock()
	s.dispatchMapWalk(id)
}

// expandMapWalkScript is the route-only equivalent of the VM half of normal
// input processing. It intentionally does not call SendCommandWithTrace: that
// public path reserves a *manual* map move for every expanded direction, which
// would stop the route that owns this logical hop. Local echo and variable side
// effects still happen through the same VM execution; async local operations are
// explicitly rejected before any route command reaches the transport.
func (s *Session) expandMapWalkScript(script string) (commands []string, variablesChanged bool, err error) {
	if strings.TrimSpace(script) == "" {
		return nil, false, nil
	}
	if e := s.luaEngine(); e != nil {
		e.BeginInput() // one route step: its script alias calls share a budget
	}
	results, asyncEffects := s.vm.ProcessInputDetailedNoAsync(script)
	type echoMsg struct {
		text   string
		buffer string
	}
	echoes := make([]echoMsg, 0)
	for _, result := range results {
		variablesChanged = variablesChanged || result.VariablesChanged
		if result.IsInternal {
			continue
		}
		switch result.Kind {
		case vm.ResultCommand:
			if command := strings.TrimSpace(result.Text); command != "" {
				commands = append(commands, command)
			}
		case vm.ResultEcho:
			echoes = append(echoes, echoMsg{text: result.Text, buffer: result.TargetBuffer})
		case vm.ResultExec, vm.ResultWebFetch:
			err = fmt.Errorf("%s is not allowed during map walk", result.Kind)
		default:
			err = fmt.Errorf("unsupported VM result %q during map walk", result.Kind)
		}
	}
	if len(asyncEffects) > 0 {
		err = fmt.Errorf("async local effect %q is not allowed during map walk", asyncEffects[0])
	}
	for _, echo := range echoes {
		buffer := echo.buffer
		if buffer == "" {
			buffer = "main"
		}
		plain := stripANSI(echo.text)
		entryID, appendErr := s.store.AppendLogEntry(s.sessionID, buffer, echo.text, plain)
		if appendErr != nil {
			log.Printf("map-walk script echo failed: %v", appendErr)
			continue
		}
		entry := storage.LogEntry{ID: entryID, Buffer: buffer, RawText: echo.text, PlainText: plain}
		s.broadcastEntryWithText(entry, s.vm.ApplyHighlights(echo.text))
	}
	return commands, variablesChanged, err
}

// writeMapWalkCommands sends one already-expanded script as a single logical
// hop. It checks lifecycle state between physical commands, never observes them
// as manual movement, and records history only after an entire command write
// succeeds so rejected suffixes cannot pollute history.
func (s *Session) writeMapWalkCommands(id uint64, commands []string) (sent bool, err error) {
	for _, command := range commands {
		s.mapWalkMu.Lock()
		active := s.mapWalk != nil && s.mapWalk.id == id && s.mapWalk.dispatching && !s.mapWalk.stopping && !s.mapWalk.paused
		s.mapWalkMu.Unlock()
		if !active {
			return sent, fmt.Errorf("walk cancelled while dispatching script")
		}
		payload := []byte(command + "\n")
		n, writeErr := s.conn.Write(payload)
		if n > 0 {
			sent = true
		}
		if writeErr != nil {
			return sent, writeErr
		}
		if n != len(payload) {
			return sent, io.ErrShortWrite
		}
		s.noteKxwtWrite(command, false)
		if err := s.store.AppendHistoryEntry(s.sessionID, "map_walk", command); err != nil {
			// The command is already on the wire. Treat history as best-effort here:
			// failing the hop would falsely imply an unknown transport outcome.
			log.Printf("append map-walk history failed: %v", err)
		}
		s.mu.Lock()
		s.lastCommandAt = time.Now()
		s.mu.Unlock()
	}
	return sent, nil
}

// abortMapWalkDispatch resolves a lifecycle change that happened after a
// dispatch claimed the job but before its next physical write. It never calls a
// replacement under mapWalkMu, so replanning cannot recurse into a held lock.
func (s *Session) abortMapWalkDispatch(id uint64) bool {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || !s.mapWalk.dispatching {
		s.mapWalkMu.Unlock()
		return true
	}
	job := s.mapWalk
	if !job.stopping && !job.paused {
		s.mapWalkMu.Unlock()
		return false
	}
	job.dispatching = false
	if !job.stopping {
		s.mapWalkMu.Unlock()
		return true
	}
	desired := job.desired
	desiredRequest := job.desiredRequest
	s.mapWalk = nil
	st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "stopped", State: "stopped"}
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	if desired != nil {
		s.startMapWalkRequest(*desired, desiredRequest)
	}
	return true
}

// finishMapWalkDispatch handles a write failure. A zero-byte failure is safe to
// replace; a partial or full-length write with an error is ambiguous and must
// invalidate the tracker before a route can be resumed.
func (s *Session) finishMapWalkDispatch(id uint64, reason string, ambiguous bool) (MapWalkState, bool) {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id {
		s.mapWalkMu.Unlock()
		return MapWalkState{}, false
	}
	job := s.mapWalk
	desired := job.desired
	desiredRequest := job.desiredRequest
	if ambiguous {
		if job.timer != nil {
			job.timer.Stop()
		}
		job.timer = nil
		job.dispatching = false
		job.inFlight = false
		var positionMsg ServerMsg
		var recordingMsg ServerMsg
		s.mapMu.Lock()
		if s.mapTracker != nil {
			s.mapTracker.Invalidate("map walk command outcome unknown")
			before := s.mapRecordingRevision
			s.stopMapRecordingLocked("map walk command outcome unknown")
			if s.mapRecordingRevision != before {
				recordingMsg = mapRecordingMsg(s.mapRecordingStateLocked())
			}
			positionMsg = s.roomPositionMsgLocked()
		}
		s.mapMu.Unlock()
		var st MapWalkState
		if job.stopping && desired == nil {
			s.mapWalk = nil
			st = s.terminalMapWalkStateLocked(job, "stopped", job.stopReason)
		} else {
			job.stopping = false
			job.paused = true
			job.pauseReason = reason + "; command outcome unknown — re-anchor before continuing"
			if desired != nil {
				job.target = *desired
				s.applyRequestOptsLocked(job)
			}
			job.desired = nil
			st = s.mapWalkStateLocked("")
		}
		s.mapWalkMu.Unlock()
		if positionMsg.Type != "" {
			s.broadcastMsg(positionMsg)
		}
		if recordingMsg.Type != "" {
			s.broadcastMsg(recordingMsg)
		}
		s.broadcastMapWalk(st)
		return st, true
	}
	s.mapWalk = nil
	st := s.terminalMapWalkStateLocked(job, "failed", reason)
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	if desired != nil {
		s.startMapWalkRequest(*desired, desiredRequest)
	}
	return st, true
}

// terminalMapWalkStateLocked derives a terminal response from the just-finished
// job. It preserves the job generation and a monotonic revision for the REST
// caller and the WebSocket event that describe the same transition.
func (s *Session) terminalMapWalkStateLocked(job *mapWalkJob, state, reason string) MapWalkState {
	job.revision++
	return MapWalkState{Epoch: s.walkEpoch(), JobID: job.id, Current: job.current, Total: len(job.steps), Reason: reason, State: state, Revision: job.revision}
}

// ObserveMapWalkPosition is fed after every parsed room event. Only a green
// reconciliation at the exact expected final coordinate advances the job — or a
// yellow one there whose block names that cell and only shows exits the map
// lacks (mapper.Position.OnlyExitsAdded): the room grew a passage, the hop
// went where it was sent, and the next hop's block checks the cell again. A
// manual step into it is just as yellow and does not stop the player either.
func (s *Session) ObserveMapWalkPosition(pos mapper.Position) {
	s.observeMapWalk(pos, nil)
}

// observeMapWalk is ObserveMapWalkPosition; carried, when set, is a
// confirmation carried across a map edit (confirmCarriedHop): it acts only on
// that very hop, with the position read under the walk's lock.
func (s *Session) observeMapWalk(pos mapper.Position, carried *carriedHop) {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil {
		s.mapWalkMu.Unlock()
		return
	}
	if carried != nil {
		job := s.mapWalk
		if job.id != carried.id || job.hop != carried.hop || !job.inFlight {
			s.mapWalkMu.Unlock()
			return
		}
		var ok bool
		if pos, ok = s.carriedLandingLocked(); !ok {
			s.mapWalkMu.Unlock()
			return
		}
	}
	if s.mapWalk.paused && !s.mapWalk.inFlight {
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return
	}
	if !s.mapWalk.inFlight {
		s.mapWalkMu.Unlock()
		return
	}
	job := s.mapWalk
	if !mapWalkLanded(pos, job.expected) {
		// A random room event cannot drain an in-flight hop: only the exact
		// expected landing, an explicit refusal, or timeout may release it. In
		// particular, retain a queued replacement through stale old-room events.
		s.mapWalkMu.Unlock()
		return
	}
	if job.timer != nil {
		job.timer.Stop()
	}
	job.timer = nil
	job.inFlight = false
	if job.stopping {
		desired := job.desired
		desiredRequest := job.desiredRequest
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: job.stoppedReason(), State: "stopped"}
		s.mapWalk = nil
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		// The replacement is planned once this line's triggers ran: they may
		// change a death trap's safety condition (line_gate.go).
		if desired != nil && !s.deferWalkStart(*desired, desiredRequest) {
			s.startMapWalkRequest(*desired, desiredRequest)
		}
		return
	}
	job.current++
	if job.current == len(job.steps) {
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "completed"}
		s.mapWalk = nil
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return
	}
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
	// From a MUD line, the next hop goes once that line's triggers ran (they
	// may change a death trap's safety condition): dispatchMapWalk defers it.
	s.dispatchMapWalk(job.id)
}

func (s *Session) expireMapWalk(id, hop uint64) {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || s.mapWalk.id != id || s.mapWalk.hop != hop || !s.mapWalk.inFlight {
		s.mapWalkMu.Unlock()
		return
	}
	job := s.mapWalk
	if job.timer != nil {
		job.timer.Stop()
	}
	if job.stopping && job.desired == nil {
		job.timer = nil
		s.mapWalk = nil
		var positionMsg, recordingMsg ServerMsg
		s.mapMu.Lock()
		if s.mapTracker != nil {
			s.mapTracker.Invalidate("walk confirmation timeout")
			before := s.mapRecordingRevision
			s.stopMapRecordingLocked("walk confirmation timeout")
			if s.mapRecordingRevision != before {
				recordingMsg = mapRecordingMsg(s.mapRecordingStateLocked())
			}
			positionMsg = s.roomPositionMsgLocked()
		}
		s.mapMu.Unlock()
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: job.stoppedReason(), State: "stopped"}
		s.mapWalkMu.Unlock()
		if positionMsg.Type != "" {
			s.broadcastMsg(positionMsg)
		}
		if recordingMsg.Type != "" {
			s.broadcastMsg(recordingMsg)
		}
		s.broadcastMapWalk(st)
		return
	}
	job.timer = nil
	job.inFlight = false
	job.stopping = false
	job.paused = true
	job.pauseReason = "route confirmation timed out; re-anchor before continuing"
	if job.desired != nil {
		job.target = *job.desired
		s.applyRequestOptsLocked(job)
	}
	job.desired = nil
	if s.mapWalkBeforeTimeoutInvalidate != nil {
		s.mapWalkBeforeTimeoutInvalidate()
	}
	// Keep the route reservation while the old FIFO is invalidated. Otherwise a
	// manual write can publish between the timeout state change and Invalidate,
	// leaving a physical move with no tracker head.
	var positionMsg, recordingMsg ServerMsg
	s.mapMu.Lock()
	if s.mapTracker != nil {
		s.mapTracker.Invalidate("walk confirmation timeout")
		before := s.mapRecordingRevision
		s.stopMapRecordingLocked("walk confirmation timeout")
		if s.mapRecordingRevision != before {
			recordingMsg = mapRecordingMsg(s.mapRecordingStateLocked())
		}
		positionMsg = s.roomPositionMsgLocked()
	}
	s.mapMu.Unlock()
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	if positionMsg.Type != "" {
		s.broadcastMsg(positionMsg)
	}
	if recordingMsg.Type != "" {
		s.broadcastMsg(recordingMsg)
	}
	s.broadcastMapWalk(st)
}

// ObserveMapWalkRefusal drains an in-flight hop without accepting arbitrary
// room text as confirmation. The destination stays paused until an explicit
// resume; a refusal must never turn a trigger/open command into a route tail.
func (s *Session) ObserveMapWalkRefusal() {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil {
		s.mapWalkMu.Unlock()
		return
	}
	if s.mapWalk.paused && !s.mapWalk.inFlight {
		st := s.mapWalkStateLocked("")
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return
	}
	if !s.mapWalk.inFlight {
		s.mapWalkMu.Unlock()
		return
	}
	job := s.mapWalk
	if job.timer != nil {
		job.timer.Stop()
	}
	if job.stopping && job.desired == nil {
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: job.stoppedReason(), State: "stopped"}
		s.mapWalk = nil
		s.mapWalkMu.Unlock()
		s.broadcastMapWalk(st)
		return
	}
	job.timer = nil
	job.inFlight = false
	job.stopping = false
	job.paused = true
	job.pauseReason = "movement refused; resolve the obstacle and continue"
	if job.desired != nil {
		job.target = *job.desired
		s.applyRequestOptsLocked(job)
	}
	job.desired = nil
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
}

// broadcastPausedMapWalkEligibility refreshes a paused route after an external
// tracker transition such as re-anchoring. It deliberately does not dispatch:
// only the explicit ResumeMapWalk operation can leave paused state.
func (s *Session) broadcastPausedMapWalkEligibility() {
	s.mapWalkMu.Lock()
	if s.mapWalk == nil || !s.mapWalk.paused {
		s.mapWalkMu.Unlock()
		return
	}
	st := s.mapWalkStateLocked("")
	s.mapWalkMu.Unlock()
	s.broadcastMapWalk(st)
}

func (s *Session) broadcastMapPositionInvalidated(reason string) {
	msg := s.invalidateMapPositionLocked(reason)
	if msg.Type != "" {
		s.broadcastMsg(msg)
	}
}

// invalidateMapPositionLocked acquires mapMu and returns the resulting snapshot.
// Callers that already own mapWalkIOMu use it before opening the parser gate.
func (s *Session) invalidateMapPositionLocked(reason string) ServerMsg {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapTracker == nil {
		return ServerMsg{}
	}
	s.mapTracker.Invalidate(reason)
	return s.roomPositionMsgLocked()
}
