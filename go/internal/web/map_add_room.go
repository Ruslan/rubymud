package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// addRoomRequest is the body of POST /api/sessions/{id}/map-room-add and the
// argument set of mud_room_add.
type addRoomRequest struct {
	Zone             string `json:"zone"`
	X                int    `json:"x"`
	Y                int    `json:"y"`
	L                int    `json:"l"`
	Dir              string `json:"dir"`
	Length           *int   `json:"length"`
	Hint             string `json:"hint"`
	Command          string `json:"command"`
	ExpectedRevision *int64 `json:"expected_revision"`
	// MapSetID, when given, is the set the dialog was opened on: the write is
	// refused (409 mapper.knowledge.map_set_changed) when the session's active
	// set is another one — a revision alone does not tell two sets apart.
	MapSetID *int64 `json:"map_set_id"`
	DryRun   bool   `json:"dry_run"`
}

func (b addRoomRequest) input() storage.AddRoomInput {
	length := 1
	if b.Length != nil {
		length = *b.Length
	}
	return storage.AddRoomInput{
		Source: storage.EdgeCell{Zone: b.Zone, X: b.X, Y: b.Y, L: b.L},
		Dir:    b.Dir, Length: length, Hint: b.Hint, Command: b.Command,
		ExpectedRevision: b.ExpectedRevision,
	}
}

// addRoomRefusal maps a refusal of the add-room write to an HTTP status, a
// stable reason code and its typed arguments. ok=false means the error is not
// a refusal but a failure.
func addRoomRefusal(err error, requestDir string) (status int, key appi18n.Key, args map[string]any, ok bool) {
	var cell *storage.AddRoomRefusal
	coord := ""
	dir := ""
	if errors.As(err, &cell) {
		coord = fmt.Sprintf("%s (%d, %d, %d)", cell.Cell.Zone, cell.Cell.X, cell.Cell.Y, cell.Cell.L)
		dir = cell.Dir
	}
	switch {
	case errors.Is(err, session.ErrNoActiveMapSet):
		return http.StatusConflict, appi18n.MapperNoActiveMapSet, nil, true
	case errors.Is(err, storage.ErrAddRoomBadDirection):
		return http.StatusBadRequest, appi18n.MapperBadDirection, nil, true
	case errors.Is(err, session.ErrAddRoomUnknownDirection):
		return http.StatusBadRequest, appi18n.MapperAddRoomDirection, map[string]any{"dir": requestDir}, true
	case errors.Is(err, storage.ErrAddRoomLength):
		return http.StatusBadRequest, appi18n.MapperAddRoomLength, map[string]any{"max": storage.AddRoomMaxLength}, true
	case errors.Is(err, storage.ErrAddRoomLongNotFlat):
		return http.StatusBadRequest, appi18n.MapperAddRoomLongNotFlat, nil, true
	case errors.Is(err, storage.ErrAddRoomLongCommand):
		return http.StatusBadRequest, appi18n.MapperAddRoomLongCommand, nil, true
	case errors.Is(err, storage.ErrAddRoomHint):
		return http.StatusBadRequest, appi18n.MapperAddRoomHint, map[string]any{"max": storage.AddRoomMaxHint}, true
	case errors.Is(err, storage.ErrAddRoomCommand):
		return http.StatusBadRequest, appi18n.MapperAddRoomCommand, map[string]any{"max": storage.AddRoomMaxCommand}, true
	case errors.Is(err, storage.ErrAddRoomSourceMissing):
		return http.StatusNotFound, appi18n.MapperAddRoomSourceMissing, map[string]any{"coord": coord}, true
	case errors.Is(err, storage.ErrAddRoomSourcePipe):
		return http.StatusConflict, appi18n.MapperAddRoomSourcePipe, map[string]any{"coord": coord}, true
	case errors.Is(err, storage.ErrAddRoomOccupied):
		return http.StatusConflict, appi18n.MapperAddRoomOccupied, map[string]any{"coord": coord}, true
	case errors.Is(err, storage.ErrAddRoomFaceTaken):
		return http.StatusConflict, appi18n.MapperAddRoomFaceTaken, map[string]any{"coord": coord, "dir": dir}, true
	case errors.Is(err, storage.ErrAddRoomStaleRevision):
		return http.StatusConflict, appi18n.MapperAddRoomStaleRevision, nil, true
	case errors.Is(err, storage.ErrInvalidZoneName):
		return http.StatusBadRequest, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()}, true
	}
	return 0, "", nil, false
}

// checkAddRoomRequest runs the checks that need no database: the shape of the
// passage and the traversal command against the session's own movement words
// (a command that IS a direction would be counted as a step and move the
// tracker — the same refusal the edge editor gives a traversal phrase).
func checkAddRoomRequest(moves *mapper.MoveTable, in storage.AddRoomInput) (storage.AddRoomInput, map[string]any, error) {
	in, err := storage.NormalizeAddRoomShape(in)
	if err != nil {
		return in, nil, err
	}
	if in.Command != "" {
		command := in.Command
		if args, refused := edgeCommandsRefusalArgs(moves, storage.EdgeAttrPatch{Phrase: &command}); refused {
			return in, args, nil
		}
	}
	return in, nil, nil
}

// mapAddRoom handles POST /api/sessions/{sessionID}/map-room-add — the write
// behind the cell menu's «Добавить комнату…» dialog.
//
// Body: {zone,x,y,l, dir, length (default 1), hint, command, expected_revision,
// map_set_id, dry_run}. dry_run answers {directions, revision, map_set_id, max_length} and
// writes nothing: the dialog offers only the directions of the session's room
// format and sends the revision back as expected_revision, so a map that
// changed meanwhile is refused (409 mapper.add_room.stale_revision) instead of
// written blind.
//
// A write answers {created, set_id, target, pipes, source_exit_added,
// hidden_exit, forked_to?}. Refusals are a status plus the localized reason as
// text and its code in X-RubyMUD-Reason-Code, like map-room-delete.
func (s *Server) mapAddRoom(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, id, err := s.getSession(r)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidSessionID, nil)
		return
	}
	var body addRoomRequest
	if !decodeStrictJSON(w, r, &body, locale) {
		return
	}
	sess, ok := s.manager.GetSession(id)
	if !ok {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperSessionNotConnected, nil)
		return
	}
	if body.DryRun {
		opts, err := sess.AddRoomOptions()
		if err != nil {
			s.writeAddRoomError(w, locale, err, "")
			return
		}
		writeJSON(w, map[string]any{
			"directions": opts.Directions, "revision": opts.Revision, "map_set_id": opts.MapSetID,
			"max_length": storage.AddRoomMaxLength,
		})
		return
	}
	if body.MapSetID != nil {
		opts, err := sess.AddRoomOptions()
		if err != nil {
			s.writeAddRoomError(w, locale, err, "")
			return
		}
		if refuseOtherSet(w, locale, body.MapSetID, opts.MapSetID) {
			return
		}
	}
	in, movement, err := checkAddRoomRequest(sess.Moves(), body.input())
	if movement != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperEdgeMovementCommand, movement)
		return
	}
	if err != nil {
		s.writeAddRoomError(w, locale, err, in.Dir)
		return
	}
	out, err := sess.AddRoom(in)
	if err != nil {
		s.writeAddRoomError(w, locale, err, in.Dir)
		return
	}
	if !out.Write.Applied {
		writeMapperTextError(w, http.StatusNotFound, locale, appi18n.MapperAddRoomSourceMissing, map[string]any{"coord": fmt.Sprintf("%s (%d, %d, %d)", in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L)})
		return
	}
	s.manager.RefreshSharedTopology(out.Write.SetID, id)
	resp := map[string]any{
		"created":           true,
		"set_id":            out.Write.SetID,
		"target":            cellJSON(out.Result.Target),
		"pipes":             cellsJSON(out.Result.Pipes),
		"source_exit_added": out.Result.SourceExitAdded,
		"hidden_exit":       out.Result.HiddenExit,
	}
	if out.Write.Forked {
		resp["forked_to"] = out.Write.ForkedTo
	}
	writeJSON(w, resp)
}

func (s *Server) writeAddRoomError(w http.ResponseWriter, locale appi18n.Locale, err error, dir string) {
	if status, key, args, ok := addRoomRefusal(err, dir); ok {
		writeMapperTextError(w, status, locale, key, args)
		return
	}
	writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
}

func cellJSON(c storage.EdgeCell) map[string]any {
	return map[string]any{"zone": c.Zone, "x": c.X, "y": c.Y, "l": c.L}
}

func cellsJSON(cells []storage.EdgeCell) []map[string]any {
	out := make([]map[string]any, 0, len(cells))
	for _, c := range cells {
		out = append(out, cellJSON(c))
	}
	return out
}

// mcpRoomAdd implements mud_room_add through the same session write as the
// REST endpoint. Refusals are English tool errors rendered from the same
// reason codes.
func (s *Server) mcpRoomAdd(sid int64, body addRoomRequest) (string, bool) {
	sess, ok := s.manager.GetSession(sid)
	if !ok {
		return "session not connected — no live tracker.", true
	}
	in, movement, err := checkAddRoomRequest(sess.Moves(), body.input())
	if movement != nil {
		return renderMapperWireText(appi18n.English, string(appi18n.MapperEdgeMovementCommand), movement), true
	}
	if err == nil {
		var out session.AddRoomOutcome
		out, err = sess.AddRoom(in)
		if err == nil {
			if !out.Write.Applied {
				return fmt.Sprintf("No room at {%s %d,%d,%d} in the active set — nothing to add a room from.", in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L), true
			}
			s.manager.RefreshSharedTopology(out.Write.SetID, sid)
			return addRoomResultText(in, out), false
		}
	}
	if errors.Is(err, session.ErrNoActiveMapSet) {
		return "No active map set for this session — set one with mud_set_active_map_set first.", true
	}
	if _, key, args, ok := addRoomRefusal(err, in.Dir); ok {
		return "Refused: " + renderMapperWireText(appi18n.English, string(key), args) + ". Nothing was written.", true
	}
	return "failed to write topology: " + err.Error(), true
}

func addRoomResultText(in storage.AddRoomInput, out session.AddRoomOutcome) string {
	t := out.Result.Target
	var sb strings.Builder
	name := "unnamed"
	if in.Hint != "" {
		name = fmt.Sprintf("%q", in.Hint)
	}
	sb.WriteString(fmt.Sprintf("Added placeholder room %s at {%s %d,%d,%d}, %s of {%s %d,%d,%d}, on map set %d.\n",
		name, t.Zone, t.X, t.Y, t.L, in.Dir, in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L, out.Write.SetID))
	if n := len(out.Result.Pipes); n > 0 {
		sb.WriteString(fmt.Sprintf("Passage: %d cells — %d pipe corridor cell(s) between the rooms, routed and tracked as one step.\n", in.Length, n))
	}
	switch {
	case out.Result.HiddenExit && in.Command != "":
		sb.WriteString(fmt.Sprintf("The passage is a hidden exit: a route sends %q instead of the direction; the source room's exits line is unchanged.\n", in.Command))
	case out.Result.HiddenExit:
		sb.WriteString(fmt.Sprintf("The source room does not print a %s exit, so the passage is a hidden exit; its exits line is unchanged (the tracker keeps matching it).\n", in.Dir))
	case out.Result.SourceExitAdded:
		sb.WriteString(fmt.Sprintf("Exit %s was added to the source room's exits (as mud_room_link does).\n", in.Dir))
	}
	sb.WriteString("The new room has the way back and no description: it is a placeholder until a step into it with OBS on fills it from the live room, or the player stands in it (mud_anchor_here) and uses «Обновить комнату из живого стейта».\n")
	writeTopologyResultText(&sb, out.Write)
	sb.WriteString("Undo: mud_map_undo takes back the room, the corridor and the exit in one step.\n")
	return sb.String()
}
