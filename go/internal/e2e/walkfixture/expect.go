package walkfixture

import (
	"fmt"
	"sort"
	"strings"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
)

// Expectation is what the mapper should do with a fixture: the walk is
// replayed from the seeded start room (green anchor, OBS armed) and the player
// presses OBS again whenever recording stopped and the position is green on a
// recorded room.
//
// It is NOT an independent specification. Expect re-implements, in a much
// smaller form, the tracker's reconcile order (mapper.Tracker.reconcile: look
// in place, predicted cell, graph neighbour, unique fingerprint, ... red) and
// the autorecord rules of docs/dev/planned/mapper-autorecord-reconciliation.md,
// written by reading that code and doc; it calls no mapper code. So it catches
// the live system disagreeing with that reading on real geometry (wrong cell,
// a missed or extra room or passage, OBS not stopping), but a rule the tracker
// and this mirror both get wrong passes. When the mapper's rules change on
// purpose, change Expect to match and rewrite the stored expectations with
// `go test ./internal/e2e/walkfixture -run TestCommittedFixturesMatchTheirExpectation -update`.
type Expectation struct {
	// Rooms are the recorded rooms (the seeded start room included) at the
	// mapper coordinates they must get, in the fixture's zone.
	Rooms []ExpectRoom `json:"rooms"`
	// Edges are the exact autorecord corridor faces (both faces of each
	// recorded passage).
	Edges []ExpectEdge `json:"edges"`
	// Steps holds the settled state after each fixture step.
	Steps []ExpectStep `json:"steps"`
}

type ExpectRoom struct {
	Room int `json:"room"`
	X    int `json:"x"`
	Y    int `json:"y"`
	L    int `json:"l"`
}

type ExpectEdge struct {
	From Coord  `json:"from"`
	Dir  string `json:"dir"`
	To   Coord  `json:"to"`
	Door bool   `json:"door,omitempty"`
}

type ExpectStep struct {
	// Mode is the OBS mode once the step settled: recording (armed counts as
	// recording), off or conflict.
	Mode string `json:"mode"`
	// Reason is why OBS stopped or conflicted (oracle vocabulary).
	Reason string `json:"reason,omitempty"`
	// Confidence and Position are the tracker's settled position.
	Confidence string `json:"confidence"`
	Position   Coord  `json:"position"`
	// Created is the fixture room the step records as a new map room.
	Created int `json:"created,omitempty"`
	// Rearm: the player presses OBS after this step.
	Rearm bool `json:"rearm,omitempty"`
}

type oracleRoom struct {
	id    int
	fp    string
	hint  string
	desc  string
	edirs map[string]bool
	doors map[string]bool
}

type faceKey struct {
	c   Coord
	dir string
}

type oracle struct {
	f     *Fixture
	rooms map[Coord]*oracleRoom
	faces map[faceKey]ExpectEdge

	// Tracker position.
	pos      Coord
	conf     string
	describe bool // the position rests on a block that describes the cell
	exitDiff bool // the position carries an exit diff (ExitsAddedLive/RemovedMap)
	lastFP   string
	departed Coord
	departOK bool

	mode   string
	reason string
}

var deltas = map[string]Coord{"N": {-1, 0, 0}, "S": {1, 0, 0}, "W": {0, -1, 0}, "E": {0, 1, 0}, "U": {0, 0, 1}, "D": {0, 0, -1}}

func (c Coord) step(dir string) Coord {
	d := deltas[dir]
	return Coord{c.X + d.X, c.Y + d.Y, c.L + d.L}
}

// Expect computes the expected outcome of walking f with OBS on. It returns an
// error when the walk leaves the part of the mapper this mirror models (a
// fixture must end at its first conflict: resolving one needs a human choice).
func Expect(f *Fixture) (*Expectation, error) {
	start, ok := f.RoomByID(f.Start)
	if !ok {
		return nil, fmt.Errorf("start room missing")
	}
	o := &oracle{f: f, rooms: map[Coord]*oracleRoom{}, faces: map[faceKey]ExpectEdge{}, conf: "green", describe: true, mode: "recording"}
	o.rooms[Coord{}] = newOracleRoom(start, start.Exits)
	out := &Expectation{Rooms: []ExpectRoom{}, Edges: []ExpectEdge{}, Steps: []ExpectStep{}}
	lastDark := false
	for i, s := range f.Steps {
		if o.mode == "conflict" {
			return nil, fmt.Errorf("step %d follows a conflict; a fixture must end at its conflict", i)
		}
		created := 0
		switch s.Kind {
		case StepMove:
			room, _ := f.RoomByID(s.To)
			created = o.move(s, room)
			lastDark = s.Dark
		case StepRefused:
			// The refusal pops the queued step: nothing moves, nothing is written.
			if o.mode == "recording" && o.conf == "red" {
				o.stopBeforeStep()
			}
		case StepAction:
			// A message only; nothing moves.
		case StepLook, StepRelocate:
			room, _ := f.RoomByID(s.To)
			o.relocate(s, room)
			lastDark = s.Dark
		}
		// Losing the position stops OBS at once, not only at the next move.
		if o.mode == "recording" && o.conf == "red" {
			o.mode, o.reason = "off", "position_lost"
		}
		es := ExpectStep{Mode: o.mode, Reason: o.reason, Confidence: o.conf, Position: o.pos, Created: created}
		if o.mode == "off" && o.conf == "green" && o.describe && !lastDark && o.rooms[o.pos] != nil {
			es.Rearm = true
			o.mode, o.reason = "recording", ""
		}
		out.Steps = append(out.Steps, es)
	}
	for c, r := range o.rooms {
		out.Rooms = append(out.Rooms, ExpectRoom{Room: r.id, X: c.X, Y: c.Y, L: c.L})
	}
	sort.Slice(out.Rooms, func(i, j int) bool {
		a, b := out.Rooms[i], out.Rooms[j]
		if a.X != b.X {
			return a.X < b.X
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.L < b.L
	})
	for _, e := range o.faces {
		out.Edges = append(out.Edges, e)
	}
	sort.Slice(out.Edges, func(i, j int) bool {
		a, b := out.Edges[i], out.Edges[j]
		if a.From != b.From {
			return fmt.Sprint(a.From) < fmt.Sprint(b.From)
		}
		return a.Dir < b.Dir
	})
	return out, nil
}

func newOracleRoom(r Room, exits string) *oracleRoom {
	dirs, doors := mapimport.NormExits(exitsInner(exits))
	o := &oracleRoom{id: r.ID, fp: r.Fingerprint(exits), hint: r.Hint, desc: strings.Join(r.Desc, " "), edirs: map[string]bool{}, doors: map[string]bool{}}
	for _, d := range dirs {
		o.edirs[d] = true
	}
	for _, d := range doors {
		o.doors[d] = true
	}
	return o
}

// stopBeforeStep: OBS records a step only from a position that is green and
// describes the player's cell (the autorecord contract: "green anchor + one
// accepted move + one complete room block"); from a lost or merely held
// position it stops instead of writing.
func (o *oracle) stopBeforeStep() {
	if o.conf == "red" {
		o.mode, o.reason = "off", "position_lost"
		return
	}
	o.mode, o.reason = "off", "position_unconfirmed"
}

// edgeTarget is the cell an existing passable face leads to: a recorded
// corridor, or the derived grid face between two adjacent recorded rooms (the
// edge exists when either room lists the direction toward the other).
func (o *oracle) edgeTarget(c Coord, dir string) (Coord, bool) {
	if e, ok := o.faces[faceKey{c, dir}]; ok {
		return e.To, true
	}
	a, b := o.rooms[c], o.rooms[c.step(dir)]
	if a != nil && b != nil && (a.edirs[dir] || b.edirs[mapper.OppositeDir(dir)]) {
		return c.step(dir), true
	}
	return Coord{}, false
}

func (o *oracle) predict(c Coord, dir string) Coord {
	if to, ok := o.edgeTarget(c, dir); ok {
		return to
	}
	return c.step(dir)
}

func (o *oracle) move(s Step, room Room) (created int) {
	recording := o.mode == "recording"
	if recording && o.conf == "red" {
		o.stopBeforeStep()
		recording = false
	}
	if recording && !o.describe && !s.Dark {
		// Not met in the recorded logs (a lit step right after a held position);
		// modelled as the autorecord contract reads, see stopBeforeStep.
		o.stopBeforeStep()
		recording = false
	}
	from := o.pos
	expected := o.predict(from, s.Dir)
	exits := s.ObservedExits(room)
	o.departed, o.departOK = from, true

	if s.Dark {
		// Tracker: a hint-less block advances dead reckoning at yellow and
		// describes no cell. OBS stops: no identity to compare or persist.
		o.pos, o.conf, o.describe, o.exitDiff, o.lastFP = expected, "yellow", false, false, ""
		if recording {
			o.mode, o.reason = "off", "room_obscured"
		}
		return 0
	}
	fp := room.Fingerprint(exits)
	// Tracker reconcile with one queued step.
	if r := o.rooms[expected]; r != nil && r.fp == fp {
		o.pos, o.conf, o.describe, o.exitDiff = expected, "green", true, false
	} else if r == nil {
		o.pos, o.conf, o.describe, o.exitDiff = expected, "yellow", true, false
	} else if mapimport.NormText(r.hint) == mapimport.NormText(room.Hint) {
		o.pos, o.conf, o.describe = expected, "yellow", true
		o.exitDiff = exitsDiffer(r, exits)
	} else {
		o.conf, o.describe, o.exitDiff = "red", false, false
	}
	o.lastFP = ""
	if o.describe {
		o.lastFP = fp
	}
	if !recording {
		return 0
	}
	if r := o.rooms[expected]; r != nil {
		if r.fp != fp {
			o.mode, o.reason = "conflict", "occupied_mismatch"
		}
		return 0
	}
	// Autorecord: one provisional room and both corridor faces; the tracker is
	// anchored green on it once the write commits.
	nr := newOracleRoom(room, exits)
	o.rooms[expected] = nr
	src := o.rooms[from]
	o.faces[faceKey{from, s.Dir}] = ExpectEdge{From: from, Dir: s.Dir, To: expected, Door: src != nil && src.doors[s.Dir]}
	back := mapper.OppositeDir(s.Dir)
	o.faces[faceKey{expected, back}] = ExpectEdge{From: expected, Dir: back, To: from, Door: nr.doors[back]}
	o.pos, o.conf, o.describe, o.exitDiff, o.lastFP = expected, "green", true, false, fp
	return room.ID
}

func exitsDiffer(r *oracleRoom, exits string) bool {
	dirs, _ := mapimport.NormExits(exitsInner(exits))
	if len(dirs) != len(r.edirs) {
		return true
	}
	for _, d := range dirs {
		if !r.edirs[d] {
			return true
		}
	}
	return false
}

// relocate models a room block with no queued move, in the tracker's order:
// a look at the held cell, an exits-only change of the current room, a graph
// neighbour, a fingerprint unique in the map, the same block again, an
// adjacent cell, and otherwise loss.
func (o *oracle) relocate(s Step, room Room) {
	if s.Dark {
		// A dark block with nothing queued: no identity, the position is held at
		// yellow and no longer describes a cell. OBS consumes no step.
		o.conf, o.describe, o.exitDiff, o.lastFP = "yellow", false, false, ""
		return
	}
	exits := s.ObservedExits(room)
	fp := room.Fingerprint(exits)
	answering := s.Cmd != ""
	cur := o.rooms[o.pos]
	lookInPlace := answering && o.describe
	var except *Coord
	if lookInPlace && fp == o.lastFP && o.departOK {
		d := o.departed
		except = &d
	}
	defer func() {
		o.lastFP = ""
		if o.describe {
			o.lastFP = fp
		}
	}()

	// 0) a look at the mapped cell: nothing moved.
	if lookInPlace && cur != nil && cur.fp == fp {
		if o.exitDiff {
			o.conf, o.describe, o.exitDiff = "green", true, false
		}
		return
	}
	// The current room printed other exits (a door opened, a passage
	// revealed): yellow until the player confirms the mutable exit.
	if o.conf == "green" && cur != nil &&
		mapimport.NormText(cur.hint) == mapimport.NormText(room.Hint) &&
		mapimport.NormText(cur.desc) == mapimport.NormText(strings.Join(room.Desc, " ")) &&
		exitsDiffer(cur, exits) {
		o.conf, o.describe, o.exitDiff = "yellow", true, true
		return
	}
	// 2) neighbours through passable faces (all six when the cell is unrecorded).
	if nb, ambiguous := o.neighbourMatch(fp, true, except); nb != nil {
		o.pos, o.conf, o.describe, o.exitDiff = *nb, "green", true, false
		return
	} else if ambiguous {
		o.conf, o.describe, o.exitDiff = "yellow", false, false
		return
	}
	// 3) a fingerprint unique in the whole map.
	var same []Coord
	for c, r := range o.rooms {
		if r.fp == fp {
			same = append(same, c)
		}
	}
	if len(same) == 1 && (except == nil || same[0] != *except) {
		o.pos, o.conf, o.describe, o.exitDiff = same[0], "green", true, false
		return
	}
	// The same block again on unrecorded ground: nothing moved.
	if lookInPlace && fp == o.lastFP {
		return
	}
	// 5.5) an adjacent cell matches although no face leads there: yellow.
	if nb, ambiguous := o.neighbourMatch(fp, false, except); nb != nil {
		o.pos, o.conf, o.describe, o.exitDiff = *nb, "yellow", true, false
		return
	} else if ambiguous {
		o.conf, o.describe, o.exitDiff = "yellow", false, false
		return
	}
	// 6) nothing explains it: lost.
	o.conf, o.describe, o.exitDiff = "red", false, false
}

func (o *oracle) neighbourMatch(fp string, graphOnly bool, except *Coord) (*Coord, bool) {
	cur := o.rooms[o.pos]
	var cands []Coord
	for _, dir := range []string{"N", "S", "E", "W", "U", "D"} {
		nc := o.pos.step(dir)
		if cur != nil {
			if to, ok := o.edgeTarget(o.pos, dir); ok {
				nc = to
			} else if graphOnly {
				continue
			}
		}
		if except != nil && nc == *except {
			continue
		}
		if r := o.rooms[nc]; r != nil && r.fp == fp {
			cands = appendCoord(cands, nc)
		}
	}
	switch len(cands) {
	case 0:
		return nil, false
	case 1:
		return &cands[0], false
	default:
		return nil, true
	}
}

func appendCoord(list []Coord, c Coord) []Coord {
	for _, x := range list {
		if x == c {
			return list
		}
	}
	return append(list, c)
}
