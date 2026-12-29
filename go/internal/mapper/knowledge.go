package mapper

// CellKnowledge is the part of a cell's room knowledge (room_annotations) that
// routing reports: the player's hazard warning and strategy ("what to do in
// this room"). It never changes a route: a hazard is reported, and a walk may
// be asked to stop before it, but routes still go through it (some places are
// reachable only that way, and the hazard may be one the player can pass).
type CellKnowledge struct {
	Hazard   string
	Strategy string
	// Author is who wrote the cell's annotation (the player or an agent),
	// shown next to the strategy.
	Author string
}

// Empty reports whether there is nothing to report.
func (k CellKnowledge) Empty() bool { return k.Hazard == "" && k.Strategy == "" }

// ApplyKnowledge installs the knowledge read from room_annotations at build
// time. Call once after BuildIndex, like ApplyAnnotationDT.
func (idx *Index) ApplyKnowledge(cells map[Coord]CellKnowledge) {
	if idx == nil {
		return
	}
	for c, k := range cells {
		idx.SetKnowledge(c, k)
	}
}

// SetKnowledge sets (or, when empty, removes) one cell's knowledge in place.
// The owning session must hold mapMu, as for SetAnnotationDT.
func (idx *Index) SetKnowledge(c Coord, k CellKnowledge) {
	if idx == nil {
		return
	}
	if k.Empty() {
		delete(idx.knowledge, c)
		return
	}
	if idx.knowledge == nil {
		idx.knowledge = make(map[Coord]CellKnowledge)
	}
	idx.knowledge[c] = k
}

// KnowledgeAt returns the cell's knowledge, if it has any.
func (idx *Index) KnowledgeAt(c Coord) (CellKnowledge, bool) {
	if idx == nil {
		return CellKnowledge{}, false
	}
	k, ok := idx.knowledge[c]
	return k, ok
}

// RouteWarning is one cell of a route that carries a hazard or a strategy.
type RouteWarning struct {
	// Step is the 1-based number of the route hop that enters the cell (a pipe
	// run's corridor cells share the hop that runs through them).
	Step     int
	Cell     Coord
	Hint     string // the room's name ("" without a room)
	Hazard   string
	Strategy string
	Author   string
}

// stepCells lists the cells a hop enters: its pipe run, then its landing.
func stepCells(st PathStep) []Coord {
	if len(st.Passed) == 0 {
		return []Coord{st.To}
	}
	return append(append([]Coord(nil), st.Passed...), st.To)
}

// RouteWarnings lists, in walking order, every cell after the start that the
// route enters (the destination included) whose knowledge has a hazard or a
// strategy. firstStep is the number the first given hop has (1 for a whole
// route; a walk that has done n hops passes its remaining steps and n+1).
func (idx *Index) RouteWarnings(steps []PathStep, firstStep int) []RouteWarning {
	if idx == nil || len(idx.knowledge) == 0 {
		return nil
	}
	var out []RouteWarning
	for i, st := range steps {
		for _, c := range stepCells(st) {
			k, ok := idx.knowledge[c]
			if !ok {
				continue
			}
			hint := ""
			if r := idx.byCoord[c]; r != nil {
				hint = r.Hint
			}
			out = append(out, RouteWarning{Step: firstStep + i, Cell: c, Hint: hint, Hazard: k.Hazard, Strategy: k.Strategy, Author: k.Author})
		}
	}
	return out
}

// HazardCell is one cell with a hazard and its knowledge.
type HazardCell struct {
	Cell Coord
	CellKnowledge
}

// HopHazards returns the cells of one hop (its pipe run, then its landing)
// whose knowledge has a hazard, in walking order, skipping the cells in
// passed. A strategy alone is no hazard. One hop is one command, so a walk
// that stops before it stops before all of them at once.
func (idx *Index) HopHazards(st PathStep, passed map[Coord]bool) []HazardCell {
	if idx == nil || len(idx.knowledge) == 0 {
		return nil
	}
	var out []HazardCell
	for _, c := range stepCells(st) {
		if passed[c] {
			continue
		}
		if k, ok := idx.knowledge[c]; ok && k.Hazard != "" {
			out = append(out, HazardCell{Cell: c, CellKnowledge: k})
		}
	}
	return out
}
