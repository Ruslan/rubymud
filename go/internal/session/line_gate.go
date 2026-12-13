package session

// One MUD line, then its consequences for movement.
//
// The line that answers a step can also fire a trigger that changes what the
// next step may do: the prompt that confirms the walk's last hop sets
// `#var {fly} {0}`, and the cell ahead is a no-fly death trap again. So the
// two movement decisions such a line unlocks — releasing a step the
// death-trap guard holds until the queue drains, and sending the walk's next
// hop — are taken only after the line's triggers ran (beginLine/endLine
// around processLine). A step is still judged when it is sent, with the
// values known then: a status line the MUD prints after the room block, or a
// state change the MUD applies later, is not seen.

// beginLine starts a MUD line: until endLine no held step is released and the
// walk's next hop waits.
func (s *Session) beginLine() {
	s.lineGate.Lock()
	s.lineActive.Store(true)
}

// endLine ends the line begun by beginLine and takes the movement decisions
// it deferred, now that its trigger effects are in.
func (s *Session) endLine() {
	walk := s.lineWalkDispatch
	s.lineWalkDispatch = 0
	s.lineActive.Store(false)
	s.lineGate.Unlock()
	if walk != 0 {
		s.dispatchMapWalk(walk)
	}
	// A step held by the death-trap guard waits for the queue of unconfirmed
	// steps to drain; this line may have answered the last of them.
	if s.holdWaiting.Load() {
		s.checkHold()
	}
}

// deferWalkDispatch reports whether the walk's next hop must wait for the
// end of the current MUD line, and records it then.
func (s *Session) deferWalkDispatch(id uint64) bool {
	if !s.lineActive.Load() {
		return false
	}
	s.lineWalkDispatch = id
	return true
}
