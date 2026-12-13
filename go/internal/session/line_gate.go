package session

import "rubymud/go/internal/mapper"

// One MUD line, then its consequences for movement.
//
// The line that answers a step can also fire a trigger that changes what the
// next step may do: the prompt that confirms the walk's last hop sets
// `#var {fly} {0}`, and the cell ahead is a no-fly death trap again. So the
// movement decisions such a line unlocks — releasing a step the death-trap
// guard holds until the queue drains, starting a replacement walk that waited
// for the hop, and sending any walk's next hop — are taken only after the
// line's triggers ran (beginLine/endLine around processLine). A walk hop that
// would go out while a line is being read (a REST or MCP start, a resume, a
// door's opening delay) waits for the end of that line too. A step is still
// judged when it is sent, with the values known then: a status line the MUD
// prints after the room block, or a state change the MUD applies later, is
// not seen.

// lineDeferred is what the current MUD line put off until its end. Guarded by
// lineMu.
type lineDeferred struct {
	active bool
	// walk is the job whose next hop waits (0: none). Only the current job's
	// dispatch does anything, so a later deferral replaces an earlier one.
	walk uint64
	// start is a replacement walk that waited for the hop this line confirmed.
	start *deferredWalkStart
}

type deferredWalkStart struct {
	to      mapper.Coord
	request uint64
}

// beginLine starts a MUD line: until endLine no held step is released and no
// walk hop is sent.
func (s *Session) beginLine() {
	s.lineGate.Lock()
	s.lineMu.Lock()
	s.lineDefer = lineDeferred{active: true}
	s.lineMu.Unlock()
}

// endLine ends the line begun by beginLine and takes the movement decisions
// it deferred, now that its trigger effects are in.
func (s *Session) endLine() {
	s.lineMu.Lock()
	deferred := s.lineDefer
	s.lineDefer = lineDeferred{}
	s.lineMu.Unlock()
	s.lineGate.Unlock()
	if deferred.start != nil {
		// Planned now, with the variables the line's triggers left.
		s.startMapWalkRequest(deferred.start.to, deferred.start.request)
	}
	if deferred.walk != 0 {
		s.dispatchMapWalk(deferred.walk)
	}
	// A step held by the death-trap guard waits for the queue of unconfirmed
	// steps to drain; this line may have answered the last of them.
	if s.holdWaiting.Load() {
		s.checkHold()
	}
}

// deferWalkDispatch reports whether the walk's next hop must wait for the
// end of the MUD line being read, and records it then. Any goroutine.
func (s *Session) deferWalkDispatch(id uint64) bool {
	s.lineMu.Lock()
	defer s.lineMu.Unlock()
	if !s.lineDefer.active {
		return false
	}
	s.lineDefer.walk = id
	return true
}

// deferWalkStart reports whether a replacement walk must be planned at the
// end of the MUD line being read, and records it then.
func (s *Session) deferWalkStart(to mapper.Coord, request uint64) bool {
	s.lineMu.Lock()
	defer s.lineMu.Unlock()
	if !s.lineDefer.active {
		return false
	}
	s.lineDefer.start = &deferredWalkStart{to: to, request: request}
	return true
}
