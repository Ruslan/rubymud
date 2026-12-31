package mapper

import (
	"container/heap"
	"strings"

	"rubymud/go/internal/storage"
)

// Pathfinding computes a lowest-weight route over the set's rooms. Death-trap
// cells are hard-excluded and seams are directed edges. Output is an ordered
// list of direction/command tokens for mud_send_command.

// DoorKind grades whether a route hop crosses a door, and on which side the map
// recorded it. A door is ONE physical object A↔B; hand-drawn maps often record it
// on only one face, so the target's reverse face must also be consulted.
type DoorKind int

const (
	DoorNone      DoorKind = iota // no door on this hop
	DoorConfirmed                 // the SOURCE room records a door on the walked face
	DoorPresumed                  // only the TARGET records a door on the reverse face
)

// PathStep is one emitted hop of a route — one command per ACTUAL server step.
// A single PathStep may span several map cells when it crosses a pipe corridor
// (the server traverses a whole pipe run with one command; see collapsePipeRuns).
//
// Command is the session format's STEP COMMAND for the direction (the first word
// of ProfileSpec.MoveCommands, see Index.SetMoves) for BOTH grid hops AND seams:
// n/s/e/w/u/d for rmud, diku-en and the default vocabulary. The English letter is
// the de-facto standard (RMUD accepts n/s/e/w alongside с/ю/в/з) and avoids
// clashing with client verb-aliases — crucially, a seam's raw .mm2 command "на
// восток" is parsed by the client as the verb "надеть" (wear) and derails the
// route, so we emit the direction instead and keep the raw command in
// SeamCommand for annotation. Dir carries the canonical english letter (or "" if a
// seam command could not be parsed to a direction — then Command falls back to
// the raw SeamCommand and SeamUnparsed is set so it is flagged, not silently
// emitted as an unusable token).
type PathStep struct {
	// To is the exact coordinate the server expects after this physical hop. It is
	// deliberately retained after pipe-run collapse: one command may span several
	// cells, but confirmation must match the final landing cell, not the first.
	To           Coord
	Command      string   // the format's step command for Dir ("n/s/e/w/u/d" by default); grid AND seam
	Dir          string   // canonical EN direction letter ("n/s/e/w/u/d"); "" if a seam couldn't be parsed
	Seam         bool     // true when this hop crosses a zone seam
	SeamCommand  string   // raw .mm2 seam command ("на восток") — annotation only, not emitted
	SeamUnparsed bool     // true when a seam command could not be mapped to a direction
	Portal       bool     // an exact-target portal (manual, no zone/tag): its command is the player's own
	Door         bool     // true when this hop crosses a door (confirmed OR presumed)
	DoorKind     DoorKind // grade of the door on this hop (none|confirmed|presumed)
	ToZone       string   // target zone of the hop (the cell this step lands on)
	Hint         string   // target room hint (may be empty)
	IsDT         bool     // target is a death trap (should never be true; DTs excluded)
	Cells        int      // number of map cells this one command traverses (>=1)
	// CondTraps are the conditional death traps this hop enters (its landing
	// cell, or a cell of its pipe run) whose safety condition held when the
	// route was planned. The walk checks them again just before it sends the hop.
	CondTraps []Coord
	// Passed are the cells a pipe-run hop crosses before it lands on To, in
	// walking order (nil for a one-cell hop). Route warnings read them: a note
	// on a corridor cell the one command runs through is on the route too.
	Passed []Coord

	// Phrase is the hand-drawn command that TAKES this passage instead of the
	// direction ("двигать ящик"). When set it IS the move — Command carries it too,
	// so a consumer that only reads Command still walks correctly, and Dir keeps the
	// geometric direction for anything that needs to know which way the step goes.
	Phrase string
	// OpenAction is the command to send BEFORE this move to get through the door on
	// it. Filled from the edge's own open command when the operator recorded one, and
	// otherwise from the SESSION'S ROOM-FORMAT PROFILE template (ProfileSpec.DoorOpen,
	// carried on the Index) — which is what the imported doors use, none of which
	// carries a command of its own.
	//
	// It is "" when the hop crosses no door, AND when it crosses one on a mud whose
	// room format describes no door verb: every profile but the builtin rmud, where
	// sending anything would be a guess at another server's vocabulary.
	OpenAction string
	// OpenDelayMS is the bounded pause after OpenAction and before Command. It is
	// carried as data so the session can wait without blocking its input loop.
	OpenDelayMS int
	// Locked says the door on this hop is marked locked by default from the side we
	// approach it. It does NOT stop the route (the player may hold the key); it is
	// reported so "the walk stopped here" has a name.
	Locked bool
}

// PathResult is a computed route.
type PathResult struct {
	Steps     []PathStep
	Reachable bool
	DTTarget  bool // target itself is a death trap => refused
	Reason    string
	// VetoedOnly is set when the target is unreachable ONLY because of hand-drawn
	// "do not route me through here" marks: dropping them makes a route appear.
	// Without saying so, a veto is indistinguishable from a hole in the map and the
	// player goes looking for the hole. See FindPath.
	VetoedOnly bool
	// TrapOnly is set when the target is unreachable ONLY because routes never
	// enter a death trap: letting them in makes a route appear. "No route" would
	// send the player looking for a hole in the map; the honest answer is that
	// the one known way is deadly and another has to be explored. See FindPath.
	TrapOnly bool
	// TotalWeight is the uncollapsed sum of directed edge weights selected by the
	// router. Pipe collapse changes commands, never the cost of the route.
	TotalWeight float64 `json:"total_weight"`
}

// ConditionalTraps lists the conditional death traps the route enters, in
// walking order (see PathStep.CondTraps).
func (r PathResult) ConditionalTraps() []Coord {
	var out []Coord
	for _, st := range r.Steps {
		out = append(out, st.CondTraps...)
	}
	return out
}

type pathQueueItem struct {
	coord Coord
	cost  float64
	seq   uint64
}

type pathQueue []pathQueueItem

func (q pathQueue) Len() int { return len(q) }
func (q pathQueue) Less(i, j int) bool {
	if q[i].cost != q[j].cost {
		return q[i].cost < q[j].cost
	}
	return q[i].seq < q[j].seq
}
func (q pathQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *pathQueue) Push(x any)   { *q = append(*q, x.(pathQueueItem)) }
func (q *pathQueue) Pop() any {
	old := *q
	n := len(old)
	v := old[n-1]
	*q = old[:n-1]
	return v
}

// dirWordRU renders a canonical direction letter as the Russian word RMUD takes as
// the argument of an open command. Mirrors the command substitution in
// ui/src/map/edgeEditor.ts:renderDefaultOpen.
// It is reachable ONLY through a profile template that asks for "{dir}", so no
// Russian reaches a mud that did not request it.
var dirWordRU = map[string]string{
	"N": "север", "S": "юг", "E": "восток", "W": "запад", "U": "вверх", "D": "вниз",
	"NE": "северо-восток", "NW": "северо-запад", "SE": "юго-восток", "SW": "юго-запад",
}

// The placeholders a profile's door-open template may use for the hop's direction.
// TWO of them, so the template does not force a language on the argument the way a
// single Russian-only one would: `{dir}` is the Russian word RMUD wants, `{dir_en}`
// is the canonical english letter the router speaks everywhere else and what an
// English mud's "open door e" needs. A template that names neither (a lever, a
// password) is equally fine and is left untouched.
const (
	doorDirRU = "{dir}"
	doorDirEN = "{dir_en}"
)

// renderDoorTemplate substitutes the direction placeholders in a profile template.
// An unknown direction (a seam whose command is not a direction) drops the argument
// rather than emitting the literal placeholder.
func renderDoorTemplate(tmpl, dir string) string {
	up := strings.ToUpper(dir)
	out := strings.ReplaceAll(tmpl, doorDirEN, strings.ToLower(up))
	out = strings.ReplaceAll(out, doorDirRU, dirWordRU[up])
	return strings.TrimSpace(strings.Join(strings.Fields(out), " "))
}

// doorOpenAction renders the command that opens the door met on a hop walked in
// `dir`.
//
//   - `cmd` is the EDGE's own opening command. It wins outright, and it works on
//     every mud: a lever, a password or an English verb is exactly the case the
//     per-edge field exists for.
//   - `tmpl` is the session's ROOM-FORMAT PROFILE template (ProfileSpec.DoorOpen)
//     for a door nobody annotated. Empty — which is every profile except the
//     builtin rmud — means the route sends nothing, i.e. the pre-door-markup
//     behaviour. Better silent than "откр две north" on an English Diku.
func doorOpenAction(cmd, dir, tmpl string) string {
	if strings.TrimSpace(cmd) != "" {
		return cmd
	}
	if strings.TrimSpace(tmpl) == "" {
		return ""
	}
	return renderDoorTemplate(tmpl, dir)
}

// worldNeighbor is one adjacency edge from a node.
type worldNeighbor struct {
	to           Coord
	command      string // canonical english move to send (n/s/e/w/u/d)
	dir          string // canonical UPPER direction letter ("" if a seam couldn't be parsed)
	seam         bool
	seamCommand  string // raw .mm2 seam command (annotation only)
	seamUnparsed bool
	portal       bool     // an exact-target portal (see PathStep.Portal)
	doorKind     DoorKind // door grade on this edge (none|confirmed|presumed)
	toPipe       bool     // the cell this edge lands on is a pipe corridor
	toZone       string
	phrase       string // hand-drawn command that takes this passage, "" if none
	openAction   string // command to send before the move to get through a door
	openDelayMS  int    // bounded pause after openAction and before command
	locked       bool   // that door is marked locked by default from this side
	weight       float64
	exactCommand bool // corridor Command is transport truth; Phrase is annotation
}

// worldNeighbors yields the room's traversable neighbors: its materialized grid
// edges plus its seam edges, with DT targets excluded.
//
// Since edge materialization this reads STORED edges instead of
// re-deriving connectivity per step: the index carries each room's grid edges
// indexed by direction and its seams in imported occurrence order, so the iteration order —
// and therefore BFS tie-breaking and every existing route golden — is unchanged.
// A dangling exit or a dead seam (To == nil) is a recorded, non-traversable edge
// and is skipped here exactly as the derivation used to drop it silently.
// `ignoreVetoes` drops the hand-drawn "do not route me through here" filter. It is
// how FindPath tells "there is no way" apart from "the only ways are ones you told
// me not to use" — the second pass runs with it on, and nothing else ever does.
// It also returns the destinations it DECLINED because of a routing veto, which is
// what lets FindPath ask the precise question "did a veto actually cut anything
// off" instead of the blunt "does a veto exist". Normally nil: nothing is allocated
// unless a veto is met.
func (idx *Index) worldNeighbors(c Coord, ignoreVetoes bool) (out []worldNeighbor, vetoedTo []Coord) {
	out, vetoedTo, _ = idx.routeNeighbors(c, routeRules{ignoreVetoes: ignoreVetoes})
	return out, vetoedTo
}

// routeRules names the router refusals one search lifts. Routing lifts none;
// FindPath's diagnostic second passes lift one each, only to tell the player why
// a route is missing, and their steps are never walked.
type routeRules struct {
	ignoreVetoes bool
	// throughTraps lets the search enter death traps: a room with IsDT, and an
	// empty coordinate the player marked (crossed straight through, between the
	// rooms whose grid edges point into it — the deadly cell is usually the one
	// cell nobody could record).
	throughTraps bool
	// vars are the session's variables, read when a conditional death trap is
	// met: one whose safety condition holds is an ordinary room for the route.
	// nil: every condition fails, every trap is deadly.
	vars VarLookup
}

// routeNeighbors is worldNeighbors under explicit rules. Besides the vetoed
// destinations it returns the death traps it declined (trapsTo): FindPath's
// signal that a route through a trap could exist.
func (idx *Index) routeNeighbors(c Coord, rules routeRules) (out []worldNeighbor, vetoedTo, trapsTo []Coord) {
	r := idx.Room(c)
	if r == nil {
		if rules.throughTraps && idx.dtAnno[c] {
			return idx.markedCellNeighbors(c), nil, nil
		}
		return nil, nil, nil
	}
	// deferred holds the derived grid hops into a cell a portal of this room
	// also leads to; they are offered after the seams (see yieldsToPortal).
	var deferred []worldNeighbor
	for i, dir := range dirOrder {
		e := r.grid[i]
		if e == nil {
			continue
		}
		if e.To == nil {
			// A dangling exit leads to a cell with no room. When that cell is a marked
			// death trap, the exit is a way through it for the diagnostic search.
			if e.Passable && !e.NoRoute {
				d := dirDelta[dir]
				nc := Coord{Zone: c.Zone, X: c.X + d.DX, Y: c.Y + d.DY, L: c.L + d.DL}
				if idx.Room(nc) == nil && idx.dtAnno[nc] {
					// An empty cell is never routed into; a safe one is just unknown.
					if idx.DeadlyAt(nc, rules.vars) {
						trapsTo = append(trapsTo, nc)
					}
					if rules.throughTraps {
						out = append(out, worldNeighbor{to: nc, command: idx.stepCommand(dir), dir: dir, toZone: nc.Zone, weight: e.EffectiveWeight()})
					}
				}
			}
			continue
		}
		// A hand-drawn NEGATION ("no way here, whatever the exits line says") is a
		// stored row precisely so it survives re-derivation; it is not a neighbour.
		// Skipping it HERE and not at index-build time keeps the row visible to
		// everything that reports on a room's exits.
		if !e.Passable {
			continue
		}
		// The routing VETO — a different statement from the negation above. The
		// passage exists and the tracker walks it normally (nothing in tracker.go reads
		// this); the router is simply told not to choose it.
		if e.NoRoute && !rules.ignoreVetoes {
			vetoedTo = append(vetoedTo, *e.To)
			continue
		}
		nc := *e.To
		nb := idx.Room(nc)
		if nb == nil {
			if idx.dtAnno[nc] {
				if idx.DeadlyAt(nc, rules.vars) {
					trapsTo = append(trapsTo, nc)
				}
				if rules.throughTraps {
					out = append(out, worldNeighbor{to: nc, command: idx.stepCommand(dir), dir: dir, toZone: nc.Zone, weight: e.EffectiveWeight()})
				}
			}
			continue
		}
		if idx.roomDeadly(nb, rules.vars) {
			trapsTo = append(trapsTo, nc)
			if !rules.throughTraps {
				continue
			}
		}
		door, openAct, openDelay, locked := doorOnHop(r, nb, dir, idx.doorOpen)
		cmd := idx.stepCommand(dir)
		exact := e.Kind == storage.EdgeKindCorridor
		if exact {
			cmd = e.Command
		}
		hop := worldNeighbor{
			to:           nc,
			command:      cmd,
			dir:          dir,
			seam:         false,
			doorKind:     door,
			toPipe:       nb.Pipe,
			toZone:       nc.Zone,
			phrase:       e.Phrase,
			openAction:   openAct,
			openDelayMS:  openDelay,
			locked:       locked,
			weight:       e.EffectiveWeight(),
			exactCommand: exact,
		}
		if yieldsToPortal(r, dir, e, nc, rules) {
			deferred = append(deferred, hop)
			continue
		}
		out = append(out, hop)
	}
	for _, e := range r.seams {
		if e.To == nil {
			continue // dead seam: its zone/tag does not exist in this set
		}
		if !e.Passable {
			continue // hand-drawn negation, same as the grid case above
		}
		if e.NoRoute && !rules.ignoreVetoes {
			vetoedTo = append(vetoedTo, *e.To)
			continue
		}
		tr := idx.Room(*e.To)
		if tr == nil {
			continue
		}
		if idx.roomDeadly(tr, rules.vars) {
			trapsTo = append(trapsTo, tr.Coord)
			if !rules.throughTraps {
				continue
			}
		}
		// A seam's raw .mm2 command ("на восток") must NOT be emitted — the client
		// parses "на <X>" as "надеть" (wear) and the route derails. Emit the
		// canonical english letter derived from the seam's RU direction word;
		// keep the raw command as an annotation. If it can't be parsed to a
		// direction, fall back to the raw command but flag it (don't silently emit
		// an unusable token).
		enDir := seamDir(e.Command) // canonical UPPER letter, or "" if unparsable
		cmd := idx.stepCommand(enDir)
		unparsed := false
		if enDir == "" {
			cmd = e.Command
			unparsed = true
		}
		if e.Phrase != "" {
			cmd = e.Phrase
			unparsed = false // explicit command is safer than an unknown raw automap verb
		}
		door, open := DoorNone, ""
		if e.Door {
			door = DoorConfirmed
			if e.OpenCmd != "" {
				open = e.OpenCmd
			} else if enDir != "" {
				open = doorOpenAction("", enDir, idx.doorOpen)
			}
		}
		// The manual semantic row owns these attributes across re-derivation and
		// shadows the parsed twin produced by the import materialization.
		out = append(out, worldNeighbor{
			to:           tr.Coord,
			command:      cmd,
			dir:          enDir,
			seam:         true,
			seamCommand:  e.Command,
			seamUnparsed: unparsed,
			portal:       e.Source == storage.EdgeSourceManual && e.TargetTag == nil,
			doorKind:     door,
			toPipe:       tr.Pipe,
			toZone:       tr.Zone,
			phrase:       e.Phrase,
			openAction:   open,
			openDelayMS:  e.OpenDelayMS,
			locked:       e.Locked,
			weight:       e.EffectiveWeight(),
		})
	}
	out = append(out, deferred...)
	return out, vetoedTo, trapsTo
}

// yieldsToPortal reports a grid hop from r in dir into nc that routeNeighbors
// offers only after the seams, so that a portal of r into the same cell wins
// a tie.
//
// A portal into a grid-adjacent cell often has a derived grid edge beside it
// although the source room prints no exit that way: the target's exits line
// has the way back, and RoomsConnect trusts either side. Both reach the same
// room at the same weight, and the search keeps the first of two equal costs,
// so the grid edge, offered first, won: the route sent "e" where the player
// recorded "enter cave". That edge rests on someone else's exits line and a
// guess at which room fills the cell; the portal is the passage the player
// (or the server's own room number) proved.
//
// Only such an edge yields: derived (parsed or bare-adjacency), and not
// printed by r's own exits line. When r itself lists the direction, "e" is
// the server's own word and keeps winning a tie over a portal ("pull lever"
// into the same cell). Hand-drawn, reconciled and recorded (corridor) faces
// never yield, a lighter derived edge still wins on weight, and a portal the
// router may not use (avoid in routes) does not count.
func yieldsToPortal(r *IndexRoom, dir string, e *Edge, nc Coord, rules routeRules) bool {
	if e.Kind != storage.EdgeKindGrid || (e.Source != storage.EdgeSourceParsed && e.Source != storage.EdgeSourceGrid) {
		return false
	}
	if r.HasExplicitExits() && r.ExitsInDir(dir) {
		return false
	}
	for _, p := range r.seams {
		if p == nil || p.Source != storage.EdgeSourceManual || p.To == nil || *p.To != nc || !p.Passable {
			continue
		}
		if p.NoRoute && !rules.ignoreVetoes {
			continue
		}
		return true
	}
	return false
}

// markedCellNeighbors leads out of an empty marked coordinate: to every room
// beside it whose passable grid edge points back into it. Only the
// through-traps diagnostic search ever stands on such a cell.
func (idx *Index) markedCellNeighbors(c Coord) []worldNeighbor {
	var out []worldNeighbor
	for _, dir := range dirOrder {
		d := dirDelta[dir]
		nc := Coord{Zone: c.Zone, X: c.X + d.DX, Y: c.Y + d.DY, L: c.L + d.DL}
		nb := idx.Room(nc)
		if nb == nil {
			continue
		}
		back := nb.grid[chBitOrder[oppositeDir[dir]]]
		// Its exit into c: dangling (c has no room), or resolved to c.
		if back == nil || !back.Passable || back.NoRoute || (back.To != nil && *back.To != c) {
			continue
		}
		out = append(out, worldNeighbor{to: nc, command: idx.stepCommand(dir), dir: dir, toZone: nc.Zone, toPipe: nb.Pipe, weight: back.EffectiveWeight()})
	}
	return out
}

// doorGrade classifies the door on a hop from room a to neighbor b in direction
// dir. A door is one physical object A↔B; maps often record it on one face only:
//   - DoorConfirmed: the edge LEAVING a in dir carries a door.
//   - DoorPresumed:  it does not, but the edge leaving b in the REVERSE direction
//     does — the same one-sided-recorded door seen from the other end (the live
//     field bug: hop N into a cell whose SOUTH face carries the door).
//   - DoorNone:      neither directed row records a door on this passage.
//
// SINCE MIGRATION 018 IT ASKS THE EDGES, NOT rooms.doors. The two questions are the
// same one for an imported map — the derivation puts rooms.doors on the parsed rows
// face for face, so the grade this returns is unchanged element for element — but
// the edge is where a HAND-DRAWN door can live, and rooms.doors cannot hold one: it
// is rewritten from the exits line by the next «обновить комнату». The one-sided
// reading survives verbatim because the "other side" is now simply the passage's
// other directed row.
//
// We flag presumed generously: a false presumed is cheap (an open command is a
// harmless no-op when there is no door), whereas a MISSED door breaks the route.
func doorGrade(a, b *IndexRoom, dir string) DoorKind {
	if a != nil {
		if e := a.GridEdge(dir); e != nil && e.Door {
			return DoorConfirmed
		}
	}
	if b != nil {
		if e := b.GridEdge(OppositeDir(dir)); e != nil && e.Door {
			return DoorPresumed
		}
	}
	return DoorNone
}

// doorOnHop grades the door on a grid hop and resolves what to DO about it: the
// command that opens it and whether it is marked locked. Both come from the SIDE
// that records the door — the walked face when it is confirmed, the target's reverse
// face when it is only presumed — because the opening command and the lock are
// per-direction (a door locked from one side opens freely from the other).
func doorOnHop(a, b *IndexRoom, dir, tmpl string) (kind DoorKind, openAction string, openDelayMS int, locked bool) {
	kind = doorGrade(a, b, dir)
	switch kind {
	case DoorConfirmed:
		e := a.GridEdge(dir)
		return kind, doorOpenAction(e.OpenCmd, dir, tmpl), e.OpenDelayMS, e.Locked
	case DoorPresumed:
		// The door was recorded only on the far side. Its opening command is the one
		// stored there, but the LOCK is not: "locked from the other side" says nothing
		// about this one, and claiming it would report a lock the operator never marked.
		e := b.GridEdge(OppositeDir(dir))
		return kind, doorOpenAction(e.OpenCmd, dir, tmpl), e.OpenDelayMS, false
	default:
		return DoorNone, "", 0, false
	}
}

// FindPath runs deterministic Dijkstra from start to the lowest-cost goal. DT targets are
// refused. Returns Reachable=false with a reason when unreachable.
//
// WHEN IT FAILS IT ASKS ONCE MORE WITHOUT THE VETOES. A hand-drawn "do not route me
// through here" mark (map_edges.no_route) is invisible in the answer "no route to
// target": the map looks disconnected, and the player goes hunting for a passage
// that is right there and that they themselves closed to the router. So an
// unreachable result is re-run with the vetoes ignored, and if THAT finds a route
// the failure is reported as what it is. The extra search only ever runs on a
// failure, and only when the set carries at least one veto.
//
// THE SAME FOR DEATH TRAPS, which routes never enter. If the failed search declined
// a trap, one more search lets traps in; if that one arrives, the target is
// reachable only through a trap and the result says so (TrapOnly) instead of "no
// route" — the player must explore another way, not hunt for a hole in the map.
// A failed search explores its whole component, so this pass runs on every
// failure whose component borders a trap: rare, and only ever on a failure.
func (idx *Index) FindPath(start Coord, goal func(*IndexRoom) bool) PathResult {
	return idx.FindPathWith(start, goal, nil)
}

// FindPathWith is FindPath with the session's variables: a conditional death
// trap whose safety condition holds under vars right now is routed through like
// any room (its hop lists it in CondTraps); one whose condition fails is a
// death trap. FindPath (vars nil) treats every conditional trap as deadly.
func (idx *Index) FindPathWith(start Coord, goal func(*IndexRoom) bool, vars VarLookup) PathResult {
	res, trapCut := idx.findPathVetoAware(start, goal, vars)
	if res.Reachable || res.DTTarget || res.VetoedOnly || !trapCut {
		return res
	}
	if alt, _, _ := idx.search(start, goal, routeRules{throughTraps: true, vars: vars}); alt.Reachable {
		res.TrapOnly = true
		res.Reason = "the only known route to the target goes through a death trap"
	}
	return res
}

// findPathVetoAware is the routing search plus the veto diagnosis below; it also
// passes on the search's trap signal.
func (idx *Index) findPathVetoAware(start Coord, goal func(*IndexRoom) bool, vars VarLookup) (PathResult, bool) {
	res, vetoCutSomethingOff, trapCut := idx.search(start, goal, routeRules{vars: vars})
	if res.Reachable || res.DTTarget || idx == nil {
		return res, trapCut
	}
	// THE SECOND SEARCH RUNS ONLY IF A VETO ACTUALLY CUT SOMETHING OFF — i.e. the
	// first search declined an edge into a cell it then never reached by any other
	// way. That is the only situation in which lifting the vetoes could produce a
	// route, and the search itself answers it for free while it walks.
	//
	// Two blunter versions were measured on the live corpus and both were wrong to
	// keep. "Does the set contain a veto anywhere" (a whole-set scan) cost O(set) on
	// EVERY failed search. "Did the search meet a veto" was free but still fired on
	// every fully-failed search, because a failed search explores the entire
	// reachable component and so meets every veto in it. "No route" is an ordinary
	// answer, produced under the session's mapMu — which the incoming-line path
	// contends for — so the question has to be the precise one.
	if !vetoCutSomethingOff {
		return res, trapCut
	}
	if alt, _, _ := idx.search(start, goal, routeRules{ignoreVetoes: true, vars: vars}); alt.Reachable {
		res.VetoedOnly = true
		res.Reason = "a route exists only through edges marked \"avoid in routes\" — " +
			"clear the mark in the edge editor if the passage is usable"
	}
	return res, trapCut
}

// findPath is one Dijkstra pass. `sawVeto` reports whether it DECLINED an edge because
// of a routing veto — the cheap, exact signal FindPath uses to decide whether the
// veto-ignoring second pass could possibly help.
func (idx *Index) findPath(start Coord, goal func(*IndexRoom) bool, ignoreVetoes bool) (PathResult, bool) {
	res, cut, _ := idx.search(start, goal, routeRules{ignoreVetoes: ignoreVetoes})
	return res, cut
}

// search is one Dijkstra pass under rules. Besides findPath's veto signal it
// reports trapCut: the search declined a death trap, so a route through one could
// exist (a declined trap is never entered, so it is always cut off).
func (idx *Index) search(start Coord, goal func(*IndexRoom) bool, rules routeRules) (PathResult, bool, bool) {
	if idx == nil {
		return PathResult{Reason: "no active map set"}, false, false
	}
	// Refuse a DT target up front (check the full index incl. DTs).
	for _, r := range idx.rooms {
		if r.IsDT && goal(r) && idx.roomDeadly(r, rules.vars) {
			return PathResult{DTTarget: true, Reason: "target is a death trap"}, false, false
		}
	}
	startRoom := idx.Room(start)
	if startRoom == nil {
		return PathResult{Reason: "start room not in the active set"}, false, false
	}
	if idx.roomDeadly(startRoom, rules.vars) {
		return PathResult{Reason: "start room is a death trap"}, false, false
	}
	sr := idx.dijkstra(start, rules, func(c Coord, r *IndexRoom) bool { return r != nil && goal(r) })
	prev, declined, trapCut := sr.prev, sr.declined, sr.trapCut
	goalCoord := sr.stopAt
	dist := sr.dist

	if goalCoord == nil {
		// DID A VETO ACTUALLY CUT SOMETHING OFF? Only a declined destination that the
		// search never reached by any other way could open a new route if the veto were
		// lifted — a veto beside a cell the search walked into anyway changes nothing.
		// Asking the blunt question instead ("was any veto met") made every fully-failed
		// search pay for the second pass, because a failed search explores the whole
		// reachable component and therefore meets every veto in it.
		cut := false
		for _, c := range declined {
			if _, seen := prev[c]; !seen {
				cut = true
				break
			}
		}
		return PathResult{Reachable: false, Reason: "no route to target in the active set"}, cut, trapCut
	}

	// Reconstruct the per-cell raw steps (one per map cell traversed) and
	// collapse pipe runs.
	return PathResult{Steps: sr.stepsTo(*goalCoord), Reachable: true, TotalWeight: dist[*goalCoord]}, false, false
}

// pathPrev is the edge a Dijkstra pass reached a cell by.
type pathPrev struct {
	from Coord
	step rawStep
}

// searchResult is one Dijkstra pass: how each reached cell was reached, its
// cost, the cell it stopped at (nil when it ran out), the cells a veto kept it
// out of, and whether it declined a death trap.
type searchResult struct {
	prev     map[Coord]*pathPrev
	dist     map[Coord]float64
	stopAt   *Coord
	declined []Coord
	trapCut  bool
}

// dijkstra runs one routing pass from start under rules until stop reports
// true for a settled cell (its room, nil for an empty coordinate) or the
// reachable component is exhausted. The caller has checked start.
func (idx *Index) dijkstra(start Coord, rules routeRules, stop func(Coord, *IndexRoom) bool) searchResult {
	res := searchResult{prev: map[Coord]*pathPrev{start: nil}, dist: map[Coord]float64{start: 0}}
	queue := &pathQueue{{coord: start, cost: 0}}
	heap.Init(queue)
	var seq uint64
	for queue.Len() > 0 {
		item := heap.Pop(queue).(pathQueueItem)
		n := item.coord
		if known := res.dist[n]; item.cost != known {
			continue
		}
		if stop(n, idx.Room(n)) {
			c := n
			res.stopAt = &c
			break
		}
		nbs, vetoed, traps := idx.routeNeighbors(n, rules)
		res.declined = append(res.declined, vetoed...)
		if len(traps) > 0 && !rules.throughTraps {
			res.trapCut = true
		}
		for _, nb := range nbs {
			nextCost := item.cost + nb.weight
			if old, seen := res.dist[nb.to]; seen && old <= nextCost {
				continue
			}
			target := idx.Room(nb.to)
			rs := rawStep{
				to:           nb.to,
				command:      nb.command,
				dir:          nb.dir,
				seam:         nb.seam,
				seamCommand:  nb.seamCommand,
				seamUnparsed: nb.seamUnparsed,
				portal:       nb.portal,
				doorKind:     nb.doorKind,
				toPipe:       nb.toPipe,
				toZone:       nb.toZone,
				phrase:       nb.phrase,
				openAction:   nb.openAction,
				openDelayMS:  nb.openDelayMS,
				locked:       nb.locked,
				exactCommand: nb.exactCommand,
			}
			if target != nil {
				rs.hint = target.Hint
				rs.isDT = target.IsDT
				if target.IsDT && !idx.roomDeadly(target, rules.vars) {
					// A conditional trap that is safe right now.
					rs.isDT = false
					rs.condTrap = true
				}
			}
			res.prev[nb.to] = &pathPrev{from: n, step: rs}
			res.dist[nb.to] = nextCost
			seq++
			heap.Push(queue, pathQueueItem{coord: nb.to, cost: nextCost, seq: seq})
		}
	}
	return res
}

// stepsTo rebuilds the collapsed route to a reached cell.
func (sr searchResult) stepsTo(goal Coord) []PathStep {
	var raw []rawStep
	for c := goal; sr.prev[c] != nil; {
		e := sr.prev[c]
		raw = append(raw, e.step)
		c = e.from
	}
	for l, r := 0, len(raw)-1; l < r; l, r = l+1, r-1 {
		raw[l], raw[r] = raw[r], raw[l]
	}
	return collapsePipeRuns(raw)
}

// RouteCost is the route from a start to one target: its command count (what
// a walk sends, pipe runs collapsed) and its total weight (what routing
// minimizes).
type RouteCost struct {
	Steps  int
	Weight float64
}

// RouteCosts computes, in one routing pass from start, the route cost to each
// target the routes can reach (FindPathWith's rules: vetoes and death traps
// respected, conditional traps judged with vars). A target missing from the
// result is unreachable: no route, no room there, or a death trap; the start
// itself costs zero. The pass stops once every target is settled.
func (idx *Index) RouteCosts(start Coord, targets []Coord, vars VarLookup) map[Coord]RouteCost {
	out := make(map[Coord]RouteCost)
	if idx == nil || len(targets) == 0 {
		return out
	}
	startRoom := idx.Room(start)
	if startRoom == nil || idx.roomDeadly(startRoom, vars) {
		return out
	}
	want := make(map[Coord]bool, len(targets))
	for _, c := range targets {
		if r := idx.Room(c); r != nil && !idx.DeadlyAt(c, vars) {
			want[c] = true
		}
	}
	remaining := len(want)
	if remaining == 0 {
		return out
	}
	var found []Coord
	sr := idx.dijkstra(start, routeRules{vars: vars}, func(c Coord, _ *IndexRoom) bool {
		if want[c] {
			found = append(found, c)
			remaining--
		}
		return remaining == 0
	})
	for _, c := range found {
		out[c] = RouteCost{Steps: len(sr.stepsTo(c)), Weight: sr.dist[c]}
	}
	return out
}

// rawStep is one per-cell routing edge before pipe-run collapse.
type rawStep struct {
	to           Coord
	command      string
	dir          string // canonical dir letter ("" if a seam couldn't be parsed)
	seam         bool
	seamCommand  string
	seamUnparsed bool
	portal       bool
	doorKind     DoorKind
	toPipe       bool // the cell this edge lands on is a pipe corridor
	toZone       string
	hint         string
	isDT         bool
	condTrap     bool // lands on a conditional death trap that is safe right now
	phrase       string
	openAction   string
	openDelayMS  int
	locked       bool
	exactCommand bool
}

// strongerDoor returns the stronger door signal of two kinds: confirmed beats
// presumed beats none (used when collapsing a pipe run that contains doors).
func strongerDoor(a, b DoorKind) DoorKind {
	if a == DoorConfirmed || b == DoorConfirmed {
		return DoorConfirmed
	}
	if a == DoorPresumed || b == DoorPresumed {
		return DoorPresumed
	}
	return DoorNone
}

// collapsePipeRuns folds a run of consecutive same-direction grid cells that pass
// THROUGH pipe corridors into a single emitted command — because the MUD server
// traverses a whole pipe run with one step/command, while the map stores it as N
// adjacent cells. Rule: a raw step continues the previous emitted command (does
// not emit a new one) when it is a grid move in the SAME direction as the running
// command AND the cell it departs from is a pipe corridor. The emitted step then
// lands on the run's final cell (its hint/zone/dt), keeping seams and doors from
// wherever they occur in the run. Non-pipe and direction-changing steps flush a
// new command as usual. Seams never collapse (a seam is always its own command).
//
// A DOOR does not break the run: the one move that walks the whole corridor is
// the move the door must be opened for, so its opening action goes before that
// move whether the door stands at the corridor's entrance (the first cell's
// face) or at its exit (a door recorded only on the far room, presumed from
// here). The tracker reads the run the same way (Tracker.skipPipeRun crosses
// it in one step), so a route that split at a door would expect a landing the
// tracker never reports. «Удлинить проход» puts a corridor behind doors that
// used to open straight into the next room.
func collapsePipeRuns(raw []rawStep) []PathStep {
	var out []PathStep
	for i := 0; i < len(raw); i++ {
		rs := raw[i]
		// Can this step continue the previous emitted command? Only when: there is
		// a previous emitted step, neither is a seam, it is the same grid
		// direction, and the cell we are LEAVING (raw[i-1]'s landing cell) is a
		// pipe corridor traversed in one server step.
		// A hop that needs its OWN command — a hand-drawn traversal phrase, or an
		// exact corridor's recorded command — can never be folded into a
		// neighbour's single command, and cannot swallow a following cell either:
		// the server does not walk a pipe run with "двигать ящик". So such a step
		// both refuses to continue the previous command and stops the next one
		// from continuing it. A door is not such a hop (see above): its opening
		// action rides on the run's one move.
		ownCommand := rs.phrase != "" || rs.exactCommand
		prevOwn := len(out) > 0 && (out[len(out)-1].Phrase != "" || raw[i-1].exactCommand)
		if len(out) > 0 && !ownCommand && !prevOwn && !rs.seam && !out[len(out)-1].Seam &&
			rs.dir != "" && rs.dir == raw[i-1].dir && raw[i-1].toPipe {
			last := &out[len(out)-1]
			if rs.openAction != "" && last.OpenAction == "" {
				// A door further along the run (at its far end) is opened before
				// the run's one move, as one at its entrance is.
				last.OpenAction = rs.openAction
				last.OpenDelayMS = rs.openDelayMS
				last.Locked = rs.locked
			}
			last.Cells++
			last.Passed = append(last.Passed, last.To)
			last.To = rs.to
			last.ToZone = rs.toZone
			last.Hint = rs.hint
			last.IsDT = last.IsDT || rs.isDT
			if rs.condTrap {
				last.CondTraps = append(last.CondTraps, rs.to)
			}
			last.DoorKind = strongerDoor(last.DoorKind, rs.doorKind)
			last.Door = last.DoorKind != DoorNone
			continue
		}
		// A traversal phrase REPLACES the direction as the thing to send. It goes into
		// Command as well as Phrase so every existing consumer — which reads Command —
		// walks the passage correctly without knowing the attribute exists; Dir keeps
		// the geometry for whoever needs to know which way the step goes.
		cmd := rs.command
		if rs.phrase != "" && !rs.exactCommand {
			cmd = rs.phrase
		}
		out = append(out, PathStep{
			To:           rs.to,
			Command:      cmd,
			Dir:          strings.ToLower(rs.dir),
			Seam:         rs.seam,
			SeamCommand:  rs.seamCommand,
			SeamUnparsed: rs.seamUnparsed,
			Portal:       rs.portal,
			Door:         rs.doorKind != DoorNone,
			DoorKind:     rs.doorKind,
			ToZone:       rs.toZone,
			Hint:         rs.hint,
			IsDT:         rs.isDT,
			Cells:        1,
			Phrase:       rs.phrase,
			OpenAction:   rs.openAction,
			OpenDelayMS:  rs.openDelayMS,
			Locked:       rs.locked,
		})
		if rs.condTrap {
			out[len(out)-1].CondTraps = []Coord{rs.to}
		}
	}
	return out
}
