package session

import (
	"errors"
	"fmt"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// ErrAddRoomUnknownDirection refuses a direction the session's room format
// (mapper profile) has no step for — a diagonal on a mud without diagonals.
var ErrAddRoomUnknownDirection = errors.New("direction is not a movement of this room format")

// AddRoomOutcome is what Session.AddRoom wrote: the cells, plus the shared
// topology-write report (set id, fork).
type AddRoomOutcome struct {
	Result storage.AddRoomResult
	Write  TopologyWriteResult
}

// AddRoomOptions is the read-only half of «Добавить комнату…»: the
// directions the session's room format can step in and the active set's
// current topology revision, which a client sends back as expected_revision.
type AddRoomOptions struct {
	Directions []string
	MapSetID   int64
	Revision   int64
}

// AddRoomOptions reports the directions and revision a dialog needs. It never
// writes and never forks.
func (s *Session) AddRoomOptions() (AddRoomOptions, error) {
	out := AddRoomOptions{Directions: s.Moves().Directions()}
	if s.store == nil {
		return out, ErrNoActiveMapSet
	}
	setID, ok, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil {
		return out, err
	}
	if !ok || setID <= 0 {
		return out, ErrNoActiveMapSet
	}
	set, err := s.store.GetMapSet(setID)
	if err != nil {
		return out, err
	}
	out.MapSetID, out.Revision = setID, set.TopologyRevision
	return out, nil
}

// AddRoom is the one write behind «Добавить комнату…» and mud_room_add: a
// placeholder room in a direction from an existing room, optionally at the end
// of a long passage of legacy pipe cells (storage.TopoAddRoom). It runs through
// the unified topology write path, so a frozen set forks, the revision is
// fenced and bumped, ONE undo entry restores every touched cell, the tracker
// keeps its position and every open map pane redraws.
func (s *Session) AddRoom(in storage.AddRoomInput) (AddRoomOutcome, error) {
	var out AddRoomOutcome
	in, err := storage.NormalizeAddRoomShape(in)
	if err != nil {
		return out, err
	}
	if !s.Moves().Has(in.Dir) {
		return out, fmt.Errorf("%w: %s", ErrAddRoomUnknownDirection, in.Dir)
	}
	in.RecordOrigin = fmt.Sprintf("session:%d", s.sessionID)
	// The tracker reads seam commands with mapper.SeamDir (predict); a seam
	// that reads as this direction already is the passage.
	in.SeamDir = mapper.SeamDir
	in.Result = &out.Result
	out.Write, err = s.WriteTopology(storage.TopologyOp{Kind: storage.TopoAddRoom, AddRoom: &in})
	return out, err
}
