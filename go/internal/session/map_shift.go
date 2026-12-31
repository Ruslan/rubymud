package session

import (
	"fmt"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// ShiftRoomsOutcome is what Session.ShiftRooms wrote: the plan the write
// carried out, plus the shared topology-write report (set id, fork).
type ShiftRoomsOutcome struct {
	Plan  storage.ShiftRoomsPlan
	Write TopologyWriteResult
}

// PreviewShiftRooms is the dry run of «Удлинить проход» / «Сдвинуть…» /
// mud_rooms_shift on the session's active set: the plan (with the revision a
// write sends back as expected_revision) or the refusal, with the plan as far
// as it got. It never writes and never forks.
func (s *Session) PreviewShiftRooms(in storage.ShiftRoomsInput) (storage.ShiftRoomsPlan, int64, error) {
	in, err := storage.NormalizeShiftRoomsShape(in)
	if err != nil {
		return storage.ShiftRoomsPlan{}, 0, err
	}
	if s.store == nil {
		return storage.ShiftRoomsPlan{}, 0, ErrNoActiveMapSet
	}
	setID, ok, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil {
		return storage.ShiftRoomsPlan{}, 0, err
	}
	if !ok || setID <= 0 {
		return storage.ShiftRoomsPlan{}, 0, ErrNoActiveMapSet
	}
	in.GuardCheck = mapper.ShiftStepGuardsLost
	plan, err := s.store.PreviewShiftRooms(setID, in)
	return plan, setID, err
}

// ShiftRooms is the one write behind «Удлинить проход», «Сдвинуть…» and
// mud_rooms_shift (storage.TopoShiftRooms). It runs through the unified
// topology write path: a frozen set forks, the revision is fenced and bumped,
// ONE undo entry restores everything, recording stops (as for every hand edit)
// and every open map pane redraws. The tracker's position, an outstanding hop
// and the map walk's cells move with the rooms (reloadPreservingPositionAfterShift).
func (s *Session) ShiftRooms(in storage.ShiftRoomsInput) (ShiftRoomsOutcome, error) {
	var out ShiftRoomsOutcome
	in, err := storage.NormalizeShiftRoomsShape(in)
	if err != nil {
		return out, err
	}
	in.RecordOrigin = fmt.Sprintf("session:%d", s.sessionID)
	in.Result = &out.Plan
	// No step into a death trap may lose its guard (judged in the write).
	in.GuardCheck = mapper.ShiftStepGuardsLost
	out.Write, err = s.WriteTopology(storage.TopologyOp{Kind: storage.TopoShiftRooms, Shift: &in})
	return out, err
}

// cellShift is one shift as the live state needs it: which cells moved (their
// coordinates before) and by how much.
type cellShift struct {
	cells  map[mapper.Coord]bool
	dx, dy int
}

func (c cellShift) moved(p mapper.Coord) bool { return c.cells[p] }

func (c cellShift) apply(p mapper.Coord) mapper.Coord {
	if c.cells[p] {
		p.X += c.dx
		p.Y += c.dy
	}
	return p
}

// newCellShift is the shift of the rooms at moved (coordinates before it) by
// (dx,dy); undo makes it the reverse, from where the rooms are now.
func newCellShift(zone string, moved []storage.ZoneCoord, dx, dy int, undo bool) cellShift {
	out := cellShift{cells: make(map[mapper.Coord]bool, len(moved)), dx: dx, dy: dy}
	for _, c := range moved {
		cell := mapper.Coord{Zone: zone, X: c.X, Y: c.Y, L: c.L}
		if undo {
			cell.X += dx
			cell.Y += dy
		}
		out.cells[cell] = true
	}
	if undo {
		out.dx, out.dy = -dx, -dy
	}
	return out
}

// shiftOf is the shift a TopoShiftRooms wrote; undo is its reverse.
func shiftOf(b storage.ShiftBefore, undo bool) cellShift {
	return newCellShift(b.Zone, b.Moved, b.DX, b.DY, undo)
}

// RefreshTopologyAfterShift is the cross-session counterpart of the writer's
// refresh: another live session on the same editable set moves its tracker and
// walk with the rooms (the plan the write carried out) before it rebuilds.
func (s *Session) RefreshTopologyAfterShift(mapSetID int64, plan storage.ShiftRoomsPlan) {
	dx, dy := plan.Delta()
	s.reloadPreservingPositionAfterShift(newCellShift(plan.Zone, plan.Moved, dx, dy, false))
	s.broadcastRoomsChanged(mapSetID)
}

// reloadPreservingPositionAfterShift rebuilds the index after a shift (or its
// undo), moving first — in the same critical section as the swap, so no room
// block is reconciled in between — every coordinate the live state holds of a
// moved room: the tracker's position, hop and departed cell, and the map walk's
// target, expected landing, route cells and hazard pause. The walk is then
// carried across the edit like any other (carryMapWalkLocked): a paused walk
// stays paused and replans on resume, a running one replans its tail on the
// new map from where it stands.
func (s *Session) reloadPreservingPositionAfterShift(sh cellShift) {
	idx := s.buildActiveIndex()
	carry := s.installIndexPreservingPositionWith(idx, func(idx *mapper.Index) *mapper.Index {
		// A position on an EMPTY cell (anchored there, a candidate) does not
		// move; if the shift puts a room or a corridor cell on it, it no
		// longer describes where the player is.
		var empty *mapper.Coord
		if s.mapTracker != nil {
			if pos := s.mapTracker.Position(); pos.Valid && !sh.moved(pos.Coord) {
				if old := s.mapTracker.Index(); old != nil && old.Room(pos.Coord) == nil {
					c := pos.Coord
					empty = &c
				}
			}
			s.mapTracker.ShiftCells(sh.moved, sh.dx, sh.dy)
		}
		if s.mapWalk != nil {
			s.mapWalk.shiftCells(sh)
		}
		idx = s.rebuildIfMarksRacedLocked(idx)
		if empty != nil && idx != nil && idx.Room(*empty) != nil {
			s.mapTracker.Invalidate("the map was shifted onto the empty cell you stood on — use \"I'm here\" to re-anchor")
		}
		return idx
	})
	s.publishMapWalkCarry(carry)
	s.BroadcastMapPosition()
	s.pokeHold()
}

// rebuildIfMarksRacedLocked handles marks (death traps, conditions, knowledge)
// applied live while the shift's index was being built. The ordinary replay
// re-applies them at the coordinate they were logged with, which across a
// shift is ambiguous: one committed before the shift names the cell before
// it, one committed after names the cell after. Storage knows which, so when
// there are any the index is read again here, under mapMu: no mark can be
// logged meanwhile (logging takes mapMu), and each logged mark was committed
// before it was applied, so the new read holds them all and nothing needs a
// replay. The DB read under the lock happens only in that race. Caller holds
// mapMu.
func (s *Session) rebuildIfMarksRacedLocked(idx *mapper.Index) *mapper.Index {
	if idx == nil {
		return idx
	}
	raced := false
	for _, m := range s.dtMarks {
		if m.seq > idx.DTMarkSeq && m.setID == idx.MapSetID {
			raced = true
			break
		}
	}
	if !raced {
		return idx
	}
	fresh := s.buildActiveIndexFromStorage()
	if fresh == nil {
		return idx
	}
	fresh.DTMarkSeq = s.dtMarkSeq
	return fresh
}

// shiftCells moves the walk's coordinates of moved rooms. Caller holds
// mapWalkMu.
func (job *mapWalkJob) shiftCells(sh cellShift) {
	job.target = sh.apply(job.target)
	job.expected = sh.apply(job.expected)
	if job.desired != nil {
		d := sh.apply(*job.desired)
		job.desired = &d
	}
	steps := make([]mapper.PathStep, len(job.steps))
	for i, st := range job.steps {
		st.To = sh.apply(st.To)
		st.Passed = shiftCoords(sh, st.Passed)
		st.CondTraps = shiftCoords(sh, st.CondTraps)
		steps[i] = st
	}
	job.steps = steps
	if len(job.passedHazards) > 0 {
		passed := make(map[mapper.Coord]bool, len(job.passedHazards))
		for c, v := range job.passedHazards {
			passed[sh.apply(c)] = v
		}
		job.passedHazards = passed
	}
	job.ahead = shiftAhead(sh, job.ahead)
	job.hazardPause = shiftAhead(sh, job.hazardPause)
}

func shiftCoords(sh cellShift, in []mapper.Coord) []mapper.Coord {
	if in == nil {
		return nil
	}
	out := make([]mapper.Coord, len(in))
	for i, c := range in {
		out[i] = sh.apply(c)
	}
	return out
}

func shiftAhead(sh cellShift, a *MapWalkAhead) *MapWalkAhead {
	if a == nil {
		return nil
	}
	cell := func(c MapWalkAheadCell) MapWalkAheadCell {
		p := sh.apply(mapper.Coord{Zone: c.Zone, X: c.X, Y: c.Y, L: c.L})
		c.X, c.Y = p.X, p.Y
		return c
	}
	out := *a
	out.MapWalkAheadCell = cell(a.MapWalkAheadCell)
	out.Also = make([]MapWalkAheadCell, len(a.Also))
	for i, c := range a.Also {
		out.Also[i] = cell(c)
	}
	if a.Also == nil {
		out.Also = nil
	}
	return &out
}
