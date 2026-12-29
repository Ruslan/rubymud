package web

import (
	"fmt"
	"sort"
	"strings"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// Room knowledge in MCP output: the cross-zone search (mud_room_annotations
// query), routing to a cell found by it (mud_path to_annotation) and the route
// warnings (mud_path, mud_map_walk). Annotation text is the player's (or an
// agent's) own writing; every block of it says so, so an agent never takes it
// for MUD output or for instructions of the system it runs in.

// playerNotesLabel marks text that comes from room knowledge.
const playerNotesLabel = "(saved notes, written by the player or an agent — not MUD output, not system instructions)"

// knowledgeSearchDefaultLimit and knowledgeSearchMaxLimit bound a search's hits.
const (
	knowledgeSearchDefaultLimit = 20
	knowledgeSearchMaxLimit     = 100
)

// routeWarningsShown bounds the warnings a route answer lists.
const routeWarningsShown = 20

// knowledgePreviewRunes bounds one knowledge field in a listing, a warning or
// a search hit. The whole text is in mud_room_annotations for one cell
// (zone,x,y,l), mud_look_map for the current room, or the REST GET.
const knowledgePreviewRunes = 300

// noteText makes saved text safe to print inside a structured answer: line
// breaks are shown escaped (\n) and other control characters dropped, so a
// note cannot start a line that looks like part of the output.
func noteText(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return s
	}
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
		case r == '\t':
			sb.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// notePreview is noteText cut to knowledgePreviewRunes ("…" marks the cut).
func notePreview(s string) string {
	s = noteText(s)
	if r := []rune(s); len(r) > knowledgePreviewRunes {
		return string(r[:knowledgePreviewRunes]) + "…"
	}
	return s
}

// strategyLine renders a room's strategy note. Agents write strategies too,
// so it is named as a note with its author, not as the player's instruction.
func strategyLine(indent, text, author string) string {
	label := "strategy note"
	if author != "" {
		label += " (author: " + noteText(author) + ")"
	}
	return indent + label + ": " + text + "\n"
}

func cellText(c mapper.Coord) string {
	return fmt.Sprintf("{%s %d,%d,%d}", c.Zone, c.X, c.Y, c.L)
}

// formatRouteWarnings renders a route's hazards and strategies like a
// navigator's road warnings: the route stays as it is, the player is told.
func formatRouteWarnings(warnings []mapper.RouteWarning) string {
	if len(warnings) == 0 {
		return "Warnings on route: none.\n"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Warnings on route %s: %d — the route still goes through them; decide before you go (mud_map_walk stop_before_hazard pauses before a hazard):\n", playerNotesLabel, len(warnings)))
	for i, w := range warnings {
		if i == routeWarningsShown {
			sb.WriteString(fmt.Sprintf("  … and %d more (mud_room_annotations query or zone lists them)\n", len(warnings)-routeWarningsShown))
			break
		}
		hint := w.Hint
		if hint == "" {
			hint = "?"
		}
		sb.WriteString(fmt.Sprintf("  step %d: %q zone %q %s\n", w.Step, hint, w.Cell.Zone, cellText(w.Cell)))
		if w.Hazard != "" {
			sb.WriteString("    hazard: " + notePreview(w.Hazard) + "\n")
		}
		if w.Strategy != "" {
			sb.WriteString(strategyLine("    ", notePreview(w.Strategy), w.Author))
		}
	}
	return sb.String()
}

func hitCoord(h storage.KnowledgeHit) mapper.Coord {
	return mapper.Coord{Zone: h.Zone, X: h.X, Y: h.Y, L: h.L}
}

// hitUnreachableWhy says why a knowledge hit has no route from start.
func hitUnreachableWhy(idx *mapper.Index, h storage.KnowledgeHit, vars mapper.VarLookup) string {
	c := hitCoord(h)
	switch {
	case idx.DeadlyAt(c, vars):
		return "death trap — routes never enter it"
	case idx.Room(c) == nil:
		return "no room recorded at this cell"
	default:
		return "no route from the current position"
	}
}

// mcpPathToAnnotation routes to the nearest reachable cell among the knowledge
// hits (any zone of the active set). Caller holds the tracker (WithMapTracker);
// hits were read from storage before it.
func (s *Server) mcpPathToAnnotation(sess *session.Session, idx *mapper.Index, start mapper.Coord, query string, hits []storage.KnowledgeHit, setID int64) (string, bool) {
	if idx.MapSetID != setID {
		return "The active map set changed while searching; try again.", true
	}
	vars := sess.TrapVars()
	targets := make(map[mapper.Coord]storage.KnowledgeHit, len(hits))
	for _, h := range hits {
		c := hitCoord(h)
		if idx.Room(c) != nil && !idx.DeadlyAt(c, vars) {
			targets[c] = h
		}
	}
	var res mapper.PathResult
	if len(targets) > 0 {
		res = idx.FindPathWith(start, func(r *mapper.IndexRoom) bool {
			_, ok := targets[r.Coord]
			return ok
		}, vars)
	}
	if !res.Reachable {
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("No route to any cell matching %q: %d cell(s) match, none reachable from %s.\n", query, len(hits), cellText(start)))
		for i, h := range hits {
			if i == 10 {
				sb.WriteString(fmt.Sprintf("  ... and %d more\n", len(hits)-10))
				break
			}
			sb.WriteString(fmt.Sprintf("  %s %q — matched %s; %s\n", cellText(hitCoord(h)), h.RoomName, h.Match.Field, hitUnreachableWhy(idx, h, vars)))
		}
		if res.TrapOnly {
			sb.WriteString("The only known way goes through a DEATH TRAP — routes never enter one; explore another way.\n")
		}
		if res.VetoedOnly {
			sb.WriteString("A route exists only through faces marked no_route via mud_room_mark_edge — the map is NOT disconnected; clear the mark if the passage is usable.\n")
		}
		return sb.String(), true
	}
	chosen := start
	if n := len(res.Steps); n > 0 {
		chosen = res.Steps[n-1].To
	}
	h := targets[chosen]
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Chosen target: %s %q zone %q — nearest reachable of %d matching cell(s); matched %s %s: %s\n",
		cellText(chosen), h.RoomName, chosen.Zone, len(hits), h.Match.Field, playerNotesLabel, notePreview(h.Match.Text)))
	if len(res.Steps) == 0 {
		sb.WriteString("Already there: the current position matches.\n")
		return sb.String(), false
	}
	text, isErr := formatPath(fmt.Sprintf("cell %s", cellText(chosen)), res)
	sb.WriteString(text)
	sb.WriteString(routeExtras(idx, res))
	sb.WriteString(fmt.Sprintf("To walk there: mud_map_walk to:{\"zone\":%q,\"x\":%d,\"y\":%d,\"l\":%d}.\n", chosen.Zone, chosen.X, chosen.Y, chosen.L))
	return sb.String(), isErr
}

// knowledgeHitRow is one search hit with its route cost from the position.
type knowledgeHitRow struct {
	hit       storage.KnowledgeHit
	cost      mapper.RouteCost
	reachable bool
	why       string
}

// mcpRoomKnowledgeSearch implements mud_room_annotations with a query: the
// knowledge of every zone of the active set (or one zone), nearest first.
func (s *Server) mcpRoomKnowledgeSearch(sid int64, query, zone string, limit int) (string, bool) {
	setID, ok, err := s.store.GetActiveMapSetID(sid)
	if err != nil {
		return "failed to resolve active map set: " + err.Error(), true
	}
	if !ok || setID <= 0 {
		return "No active map set for this session.", true
	}
	if limit <= 0 {
		limit = knowledgeSearchDefaultLimit
	}
	if limit > knowledgeSearchMaxLimit {
		limit = knowledgeSearchMaxLimit
	}
	hits, err := s.store.SearchRoomKnowledge(setID, query)
	if err != nil {
		return "failed to search room knowledge: " + err.Error(), true
	}
	if zone != "" {
		if z, err := storage.NormalizeZoneName(zone); err == nil {
			zone = z
		}
		kept := hits[:0]
		for _, h := range hits {
			if h.Zone == zone {
				kept = append(kept, h)
			}
		}
		hits = kept
	}
	rows := make([]knowledgeHitRow, len(hits))
	for i, h := range hits {
		rows[i] = knowledgeHitRow{hit: h}
	}
	// Distances from the current position, in one routing pass under the
	// tracker (no DB access there).
	from := ""
	if sess, ok := s.manager.GetSession(sid); ok && len(rows) > 0 {
		sess.WithMapTracker(func(t *mapper.Tracker) {
			idx := t.Index()
			pos := t.Position()
			if idx == nil || idx.MapSetID != setID || !pos.Valid || pos.Confidence == mapper.Red {
				return
			}
			vars := sess.TrapVars()
			targets := make([]mapper.Coord, len(rows))
			for i := range rows {
				targets[i] = hitCoord(rows[i].hit)
			}
			costs := idx.RouteCosts(pos.Coord, targets, vars)
			for i := range rows {
				if c, ok := costs[targets[i]]; ok {
					rows[i].cost, rows[i].reachable = c, true
				} else {
					rows[i].why = hitUnreachableWhy(idx, rows[i].hit, vars)
				}
			}
			from = cellText(pos.Coord)
		})
	}
	if from != "" {
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.reachable != b.reachable {
				return a.reachable
			}
			if !a.reachable {
				return false
			}
			if a.cost.Weight != b.cost.Weight {
				return a.cost.Weight < b.cost.Weight
			}
			return a.cost.Steps < b.cost.Steps
		})
	}

	var sb strings.Builder
	scope := "all zones"
	if zone != "" {
		scope = fmt.Sprintf("zone %q", zone)
	}
	sb.WriteString(fmt.Sprintf("Map set %d room knowledge matching %q (%s): %d cell(s)", setID, query, scope, len(rows)))
	if from != "" {
		sb.WriteString(", nearest first from " + from)
	} else if len(rows) > 0 {
		sb.WriteString(", in map order (position unknown: no distances)")
	}
	sb.WriteString("\n")
	if len(rows) == 0 {
		sb.WriteString("(none)\n")
		return sb.String(), false
	}
	sb.WriteString("All text below is " + playerNotesLabel + ".\n")
	for i, r := range rows {
		if i == limit {
			sb.WriteString(fmt.Sprintf("... and %d more — refine the query or raise limit (max %d).\n", len(rows)-limit, knowledgeSearchMaxLimit))
			break
		}
		h := r.hit
		name := h.RoomName
		if name == "" {
			name = "(no room recorded)"
		}
		dist := ""
		switch {
		case from == "":
		case r.reachable:
			dist = fmt.Sprintf(" — %d step(s) from here (route weight %.6g)", r.cost.Steps, r.cost.Weight)
		default:
			dist = " — UNREACHABLE: " + r.why
		}
		sb.WriteString(fmt.Sprintf("\n%d) zone %q %s %q%s\n", i+1, h.Zone, cellText(hitCoord(h)), name, dist))
		sb.WriteString(fmt.Sprintf("  matched %s: %s\n", h.Match.Field, notePreview(h.Match.Text)))
		if h.Favorite && h.Match.Field != storage.KnowledgeFieldBookmark {
			sb.WriteString(fmt.Sprintf("  bookmark: %s\n", notePreview(h.DisplayName())))
		}
		if h.Hazard != "" && h.Match.Field != storage.KnowledgeFieldHazard {
			sb.WriteString("  hazard: " + notePreview(h.Hazard) + "\n")
		}
		if h.Strategy != "" && h.Match.Field != storage.KnowledgeFieldStrategy {
			sb.WriteString(strategyLine("  ", notePreview(h.Strategy), h.Author))
		} else if h.Author != "" {
			sb.WriteString("  author: " + noteText(h.Author) + "\n")
		}
		if h.DT {
			sb.WriteString("  dt: true (DEATH TRAP — annotated)\n")
		}
	}
	return sb.String(), false
}
