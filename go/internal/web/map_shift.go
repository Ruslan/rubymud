package web

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// shiftBodyLimit caps the REST body: a selection of storage.ShiftMaxRooms
// cells with large coordinates fits well inside, as for the zone move.
const shiftBodyLimit = 1 << 20

// shiftRoomsRequest is the body of POST /api/sessions/{id}/map-rooms-shift and
// the argument set of mud_rooms_shift: either rooms (the explicit set, «Сдвинуть…»
// on a selection) or from (the quick form, «Удлинить проход…»: the passage
// leaving from in dir; the set is computed on the server).
type shiftRoomsRequest struct {
	Zone             string              `json:"zone"`
	Rooms            []storage.ZoneCoord `json:"rooms"`
	From             *storage.ZoneCoord  `json:"from"`
	Dir              string              `json:"dir"`
	K                int                 `json:"k"`
	ExpectedRevision *int64              `json:"expected_revision"`
	// LineFallback lets a quick-form write push every room of the zone beyond
	// the line when the passage is part of a loop (the dry run plans that on
	// its own and reports line_fallback=true).
	LineFallback bool `json:"line_fallback"`
	// MapSetID, when given, is the set the dry run was made on: the write is
	// refused (409 mapper.knowledge.map_set_changed) when the session's active
	// set is another one — a revision alone does not tell two sets apart.
	MapSetID *int64 `json:"map_set_id"`
	DryRun   bool   `json:"dry_run"`
}

func (b shiftRoomsRequest) input() storage.ShiftRoomsInput {
	return storage.ShiftRoomsInput{Zone: b.Zone, Rooms: b.Rooms, From: b.From, Dir: b.Dir, Distance: b.K, ExpectedRevision: b.ExpectedRevision, LineFallback: b.LineFallback}
}

// shiftCellsText renders a refusal's cells for its message.
func shiftCellsText(ref *storage.ShiftRefusal) string {
	if ref == nil {
		return ""
	}
	parts := make([]string, 0, len(ref.Cells))
	for _, c := range ref.Cells {
		parts = append(parts, fmt.Sprintf("(%d, %d, %d)", c.X, c.Y, c.L))
	}
	text := strings.Join(parts, ", ")
	if ref.Truncated {
		text += ", …"
	}
	return text
}

// shiftRoomsRefusal maps a refusal of the shift to an HTTP status, a stable
// reason code and its arguments. ok=false means a failure, not a refusal.
func shiftRoomsRefusal(err error) (status int, key appi18n.Key, args map[string]any, ok bool) {
	var ref *storage.ShiftRefusal
	errors.As(err, &ref)
	cells := map[string]any{"cells": shiftCellsText(ref)}
	passage := func() map[string]any {
		dir := ""
		if ref != nil {
			dir = ref.Dir
		}
		return map[string]any{"cells": shiftCellsText(ref), "dir": dir}
	}
	switch {
	case errors.Is(err, session.ErrNoActiveMapSet):
		return http.StatusConflict, appi18n.MapperNoActiveMapSet, nil, true
	case errors.Is(err, storage.ErrShiftEmpty):
		return http.StatusBadRequest, appi18n.MapperShiftEmpty, nil, true
	case errors.Is(err, storage.ErrShiftTooMany):
		return http.StatusBadRequest, appi18n.MapperShiftTooMany, map[string]any{"max": storage.ShiftMaxRooms}, true
	case errors.Is(err, storage.ErrShiftBadDirection):
		return http.StatusBadRequest, appi18n.MapperShiftDirection, nil, true
	case errors.Is(err, storage.ErrShiftDistance):
		return http.StatusBadRequest, appi18n.MapperShiftDistance, map[string]any{"max": storage.ShiftMaxDistance}, true
	case errors.Is(err, storage.ErrShiftRoomMissing):
		return http.StatusNotFound, appi18n.MapperShiftRoomMissing, cells, true
	case errors.Is(err, storage.ErrShiftOccupied):
		return http.StatusConflict, appi18n.MapperShiftOccupied, cells, true
	case errors.Is(err, storage.ErrShiftOverlay):
		return http.StatusConflict, appi18n.MapperShiftOverlay, cells, true
	case errors.Is(err, storage.ErrShiftBreaks):
		return http.StatusConflict, appi18n.MapperShiftBreaks, passage(), true
	case errors.Is(err, storage.ErrShiftCompresses):
		return http.StatusConflict, appi18n.MapperShiftCompresses, passage(), true
	case errors.Is(err, storage.ErrShiftPhrase):
		return http.StatusConflict, appi18n.MapperShiftPhrase, passage(), true
	case errors.Is(err, storage.ErrShiftPipeRun):
		return http.StatusConflict, appi18n.MapperShiftPipeRun, map[string]any{"cells": shiftCellsText(ref), "max": storage.ShiftMaxPipeRun}, true
	case errors.Is(err, storage.ErrShiftRange):
		return http.StatusConflict, appi18n.MapperShiftRange, cells, true
	case errors.Is(err, storage.ErrShiftNoPassage):
		return http.StatusConflict, appi18n.MapperShiftNoPassage, passage(), true
	case errors.Is(err, storage.ErrShiftLoop):
		return http.StatusConflict, appi18n.MapperShiftLoop, cells, true
	case errors.Is(err, storage.ErrShiftDTGuard):
		return http.StatusConflict, appi18n.MapperShiftDTGuard, cells, true
	case errors.Is(err, storage.ErrShiftNewPassage):
		return http.StatusConflict, appi18n.MapperShiftNewPassage, cells, true
	case errors.Is(err, storage.ErrShiftDisplayCollision):
		return http.StatusConflict, appi18n.MapperShiftDisplayCollision, cells, true
	case errors.Is(err, storage.ErrShiftStaleRevision):
		return http.StatusConflict, appi18n.MapperShiftStaleRevision, nil, true
	case errors.Is(err, storage.ErrInvalidZoneName):
		return http.StatusBadRequest, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()}, true
	}
	return 0, "", nil, false
}

// shiftPlanJSON is the plan as the dialog reads it.
func shiftPlanJSON(p storage.ShiftRoomsPlan) map[string]any {
	moved := p.Moved
	if moved == nil {
		moved = []storage.ZoneCoord{}
	}
	pipes := p.Pipes
	if pipes == nil {
		pipes = []storage.ZoneCoord{}
	}
	dtCopies := p.DTCopies
	if dtCopies == nil {
		dtCopies = []storage.ZoneCoord{}
	}
	passages := p.Passages
	if passages == nil {
		passages = []storage.ShiftPassage{}
	}
	return map[string]any{
		"revision": p.Revision, "zone": p.Zone, "dir": p.Dir, "k": p.Distance,
		"moved": moved, "pipes": pipes, "passages": passages,
		"annotations": p.Annotations, "inhabitants": p.Inhabitants, "layouts": p.Layouts, "portals": p.Portals,
		"dt_copies": dtCopies, "line_fallback": p.LineFallback,
	}
}

// mapShiftRooms handles POST /api/sessions/{sessionID}/map-rooms-shift — the
// write behind «Удлинить проход…» (cell menu) and «Сдвинуть…» (room selection).
//
// dry_run answers 200 {ok, map_set_id, max_k, revision, moved, pipes, passages,
// annotations, inhabitants, layouts, portals, dt_copies, line_fallback} and, when the shift would be
// refused, ok=false plus refused {reason, reason_code, reason_args, cells, dir}:
// the plan as far as it got still names the set so the pane can draw it. The
// write sends the dry run's revision back as expected_revision and its
// map_set_id; a map that changed meanwhile is refused (409
// mapper.shift.stale_revision), another active set too (409
// mapper.knowledge.map_set_changed). A write
// answers {shifted, set_id, forked_to?} plus the plan, revision being the one
// it committed. Refusals are a status plus the localized reason as text and its
// code in X-RubyMUD-Reason-Code, like map-room-add.
func (s *Server) mapShiftRooms(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, id, err := s.getSession(r)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidSessionID, nil)
		return
	}
	var body shiftRoomsRequest
	// A selection of up to storage.ShiftMaxRooms rooms: the zone move's cap.
	if !decodeStrictJSONLimit(w, r, &body, locale, shiftBodyLimit) {
		return
	}
	sess, ok := s.manager.GetSession(id)
	if !ok {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperSessionNotConnected, nil)
		return
	}
	if body.DryRun {
		plan, setID, err := sess.PreviewShiftRooms(body.input())
		var ref *storage.ShiftRefusal
		errors.As(err, &ref)
		if _, _, _, refusal := shiftRoomsRefusal(err); err != nil && (!refusal || errors.Is(err, session.ErrNoActiveMapSet) || errors.Is(err, storage.ErrInvalidZoneName)) {
			s.writeShiftRoomsError(w, locale, err)
			return
		}
		out := shiftPlanJSON(plan)
		out["ok"] = err == nil
		out["map_set_id"] = setID
		out["max_k"] = storage.ShiftMaxDistance
		if err != nil {
			_, key, args, _ := shiftRoomsRefusal(err)
			refused := addMapperReason(map[string]any{}, locale, key, args)
			refused["cells"] = []storage.ZoneCoord{}
			if ref != nil && len(ref.Cells) > 0 {
				refused["cells"] = ref.Cells
			}
			if ref != nil && ref.Dir != "" {
				refused["dir"] = ref.Dir
			}
			out["refused"] = refused
		}
		writeJSON(w, out)
		return
	}
	if body.MapSetID != nil {
		active, ok, err := s.store.GetActiveMapSetID(id)
		if err != nil {
			s.writeShiftRoomsError(w, locale, err)
			return
		}
		if !ok {
			s.writeShiftRoomsError(w, locale, session.ErrNoActiveMapSet)
			return
		}
		if refuseOtherSet(w, locale, body.MapSetID, active) {
			return
		}
	}
	out, err := sess.ShiftRooms(body.input())
	if err != nil {
		s.writeShiftRoomsError(w, locale, err)
		return
	}
	if !out.Write.Applied {
		writeMapperTextError(w, http.StatusNotFound, locale, appi18n.MapperShiftEmpty, nil)
		return
	}
	s.manager.RefreshSharedShift(out.Write.SetID, id, out.Plan)
	resp := shiftPlanJSON(out.Plan)
	resp["shifted"] = true
	resp["set_id"] = out.Write.SetID
	if out.Write.Forked {
		resp["forked_to"] = out.Write.ForkedTo
	}
	writeJSON(w, resp)
}

func (s *Server) writeShiftRoomsError(w http.ResponseWriter, locale appi18n.Locale, err error) {
	if status, key, args, ok := shiftRoomsRefusal(err); ok {
		writeMapperTextError(w, status, locale, key, args)
		return
	}
	writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
}

// mcpRoomsShiftListCap bounds the cells mud_rooms_shift prints per list.
const mcpRoomsShiftListCap = 20

// mcpRoomsShift implements mud_rooms_shift through the same session calls as
// the REST endpoint. Refusals are English tool errors from the same codes.
func (s *Server) mcpRoomsShift(sid int64, body shiftRoomsRequest) (string, bool) {
	sess, ok := s.manager.GetSession(sid)
	if !ok {
		return "session not connected — no live tracker.", true
	}
	refused := func(err error) (string, bool) {
		if errors.Is(err, session.ErrNoActiveMapSet) {
			return "No active map set for this session — set one with mud_set_active_map_set first.", true
		}
		if _, key, args, ok := shiftRoomsRefusal(err); ok {
			return "Refused: " + renderMapperWireText(appi18n.English, string(key), args) + ". Nothing was written.", true
		}
		return "failed to shift rooms: " + err.Error(), true
	}
	if body.DryRun {
		plan, setID, err := sess.PreviewShiftRooms(body.input())
		if err != nil {
			text, isErr := refused(err)
			if plan.LineFallback {
				text += "\n" + shiftLineFallbackText(plan)
			}
			if len(plan.Moved) > 0 {
				text += fmt.Sprintf("\nThe set would have been %d room(s): %s", len(plan.Moved), shiftCellsList(plan.Moved))
			}
			return text, isErr
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Dry run on map set %d (revision %d) — nothing was written.\n", setID, plan.Revision))
		writeShiftPlanText(&sb, plan, "Would move")
		if plan.LineFallback {
			sb.WriteString(shiftLineFallbackText(plan) + "\n")
			sb.WriteString(fmt.Sprintf("Apply with the same arguments, dry_run=false, line_fallback=true and expected_revision=%d.\n", plan.Revision))
		} else {
			sb.WriteString(fmt.Sprintf("Apply with the same arguments, dry_run=false and expected_revision=%d.\n", plan.Revision))
		}
		return sb.String(), false
	}
	out, err := sess.ShiftRooms(body.input())
	if err != nil {
		return refused(err)
	}
	if !out.Write.Applied {
		return "Nothing to shift.", true
	}
	s.manager.RefreshSharedShift(out.Write.SetID, sid, out.Plan)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Shifted on map set %d (now revision %d).\n", out.Write.SetID, out.Plan.Revision))
	writeShiftPlanText(&sb, out.Plan, "Moved")
	if out.Plan.LineFallback {
		sb.WriteString(shiftLineFallbackText(out.Plan) + "\n")
	}
	writeTopologyResultText(&sb, out.Write)
	sb.WriteString("The player's position and an active map walk moved with the rooms. Undo: mud_map_undo takes the whole shift back in one step.\n")
	return sb.String(), false
}

func writeShiftPlanText(sb *strings.Builder, p storage.ShiftRoomsPlan, verb string) {
	sb.WriteString(fmt.Sprintf("%s %d room(s) of zone %q %d cell(s) %s: %s\n", verb, len(p.Moved), p.Zone, p.Distance, p.Dir, shiftCellsList(p.Moved)))
	if len(p.Passages) == 0 {
		sb.WriteString("No passage is stretched (no passage joins the moved rooms to the rest along the shift).\n")
	} else {
		parts := make([]string, 0, len(p.Passages))
		for i, ps := range p.Passages {
			if i == mcpRoomsShiftListCap {
				parts = append(parts, fmt.Sprintf("… %d more", len(p.Passages)-i))
				break
			}
			ext := ""
			if ps.Extended {
				ext = " (extends a corridor)"
			}
			parts = append(parts, fmt.Sprintf("%d,%d,%d→%d,%d,%d%s", ps.Stay.X, ps.Stay.Y, ps.Stay.L, ps.Moved.X, ps.Moved.Y, ps.Moved.L, ext))
		}
		sb.WriteString(fmt.Sprintf("Stretched passage(s): %s — filled with %d pipe corridor cell(s), each run walked and routed as one step: %s\n",
			strings.Join(parts, "; "), len(p.Pipes), shiftCellsList(p.Pipes)))
	}
	sb.WriteString(fmt.Sprintf("Moved with the rooms: %d annotation(s) (notes, hazards, bookmarks, death-trap marks), %d inhabitant placement(s), %d layout(s), %d portal/seam/cross-zone contact(s).\n",
		p.Annotations, p.Inhabitants, p.Layouts, p.Portals))
	if len(p.DTCopies) > 0 {
		sb.WriteString(fmt.Sprintf("Death-trap mark(s) duplicated so a step that led into one stays guarded from both sides: %s\n", shiftCellsList(p.DTCopies)))
	}
}

// shiftLineFallbackText explains a loop fallback (ShiftRoomsPlan.LineFallback)
// with its counts: rooms per floor and passages stretched.
func shiftLineFallbackText(p storage.ShiftRoomsPlan) string {
	perFloor := map[int]int{}
	var floors []int
	for _, c := range p.Moved {
		if perFloor[c.L] == 0 {
			floors = append(floors, c.L)
		}
		perFloor[c.L]++
	}
	sort.Ints(floors)
	parts := make([]string, 0, len(floors))
	for _, l := range floors {
		parts = append(parts, fmt.Sprintf("level %d: %d", l, perFloor[l]))
	}
	return fmt.Sprintf("Loop: the passage is part of a loop (its far side leads back to the room), so the set is the WHOLE zone beyond the line — %d room(s) (%s), %d passage(s) stretched.",
		len(p.Moved), strings.Join(parts, ", "), len(p.Passages))
}

func shiftCellsList(cells []storage.ZoneCoord) string {
	parts := make([]string, 0, min(len(cells), mcpRoomsShiftListCap)+1)
	for i, c := range cells {
		if i == mcpRoomsShiftListCap {
			parts = append(parts, fmt.Sprintf("… %d more", len(cells)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("%d,%d,%d", c.X, c.Y, c.L))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}
