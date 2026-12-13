package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
)

// mapCellDT handles POST /api/sessions/{sessionID}/map-cell-dt with body
// {zone,x,y,l,dt?,condition?}: the map cell menu's «Пометить смертельной
// ловушкой», «Снять пометку ловушки» and the safety-condition editor.
// condition {var,value} makes the trap safe while the session variable equals
// the value; null removes it; absent leaves it. At least one of dt and
// condition is required. A condition without dt needs a trap already there (a
// dt mark or a native is_dt room); with dt:false it is refused, and dt:false
// alone removes the condition with the mark. An empty variable name is a 400.
// It writes only room_annotations.dt and the condition for the
// coordinate of the session's active set, with the same partial-update
// semantics as mud_room_annotate: no room is required (an unknown neighbour
// can be marked), an imported/frozen set is edited in place and never forked,
// and other annotation fields are left as they are. Every live session on the
// set updates its index in place (move guard, route target check) and gets
// annotations_changed, so every tab redraws the cell.
func (s *Server) mapCellDT(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, id, err := s.getSession(r)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidSessionID, nil)
		return
	}
	var body struct {
		Zone      string          `json:"zone"`
		X         int             `json:"x"`
		Y         int             `json:"y"`
		L         int             `json:"l"`
		DT        *bool           `json:"dt"`
		Condition json.RawMessage `json:"condition"`
	}
	if !decodeStrictJSON(w, r, &body, locale) {
		return
	}
	cond, condErr := parseDTConditionBody(body.Condition)
	if condErr != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": condErr.Error()})
		return
	}
	if body.DT == nil && cond == nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": "dt or condition is required"})
		return
	}
	if cond != nil && !cond.Clear {
		if body.DT != nil && !*body.DT {
			writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": "a safety condition needs a death-trap mark: dt cannot be false"})
			return
		}
		name, err := storage.ValidateDTConditionVar(cond.Var)
		if err != nil {
			writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()})
			return
		}
		cond.Var = name
	}
	zone, err := storage.NormalizeZoneName(body.Zone)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()})
		return
	}
	setID, ok, err := s.store.GetActiveMapSetID(id)
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	if !ok || setID <= 0 {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperNoActiveMapSet, nil)
		return
	}
	if _, err := s.store.GetMapSet(setID); err != nil {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperNoActiveMapSet, nil)
		return
	}
	roomExists, nativeDT, err := s.store.RoomIsDTInSet(setID, zone, body.X, body.Y, body.L)
	if err != nil {
		roomExists, nativeDT = false, false
	}
	if cond != nil && !cond.Clear && body.DT == nil {
		// A condition alone needs a trap there already.
		existing, ok, err := s.store.GetRoomAnnotation(setID, zone, body.X, body.Y, body.L)
		if err != nil {
			writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
			return
		}
		if !nativeDT && !(ok && existing.DT) {
			writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperDTCondNotTrap, nil)
			return
		}
	}
	anno, err := s.store.UpsertRoomAnnotation(setID, zone, body.X, body.Y, body.L, storage.AnnotationFields{DT: body.DT, DTCond: cond})
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, storage.ErrInvalidDTCondition) {
			status = http.StatusBadRequest
		}
		writeMapperTextError(w, status, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	s.manager.ApplyAnnotationDTShared(setID, anno, true)
	key := appi18n.MapperDTCellUnmarked
	var args map[string]any
	switch {
	case cond != nil && cond.Clear && (body.DT == nil || *body.DT):
		key = appi18n.MapperDTCondCleared
	case cond != nil && !cond.Clear:
		key = appi18n.MapperDTCondSet
		args = map[string]any{"condition": cond.Var + " = " + cond.Value}
	case anno.DT:
		key = appi18n.MapperDTCellMarked
	}
	out := map[string]any{
		"ok": true, "map_set_id": setID, "zone": anno.Zone, "x": anno.X, "y": anno.Y, "l": anno.L,
		"dt": anno.DT, "native_dt": nativeDT, "room_exists": roomExists, "condition": nil,
	}
	if name, value, ok := anno.DTCondition(); ok {
		out["condition"] = map[string]any{"var": name, "value": value}
	}
	writeJSON(w, addMapperReason(out, locale, key, args))
}

// parseDTConditionBody reads the condition field of a map-cell-dt body: absent
// (nil, nil), null (clear), or {var, value}.
func parseDTConditionBody(raw json.RawMessage) (*storage.DTConditionPatch, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if string(raw) == "null" {
		return &storage.DTConditionPatch{Clear: true}, nil
	}
	var c struct {
		Var   *string `json:"var"`
		Value *string `json:"value"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, errors.New("condition must be null or {\"var\": string, \"value\": string}")
	}
	if c.Var == nil || c.Value == nil {
		return nil, errors.New("condition needs both var and value")
	}
	return &storage.DTConditionPatch{Var: *c.Var, Value: *c.Value}, nil
}

// listMapDeathTraps handles GET /api/map-sets/{id}/death-traps?zone=<z>: the
// coordinates of one zone that carry a dt annotation or a safety condition,
// with or without a room, as [{x,y,l,dt,condition?}]. dt is the mark itself;
// an entry with dt=false only gives a native is_dt room its condition. The
// zone room payload keeps only the native is_dt (`s`); the map pane overlays
// these so an annotated room is drawn as a death trap, an empty marked
// coordinate gets its own mark, and a conditional trap its own colour.
func (s *Server) listMapDeathTraps(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid map set id", http.StatusBadRequest)
		return
	}
	zone := r.URL.Query().Get("zone")
	if zone == "" {
		http.Error(w, "missing zone", http.StatusBadRequest)
		return
	}
	rows, err := s.store.ListRoomAnnotations(id, zone)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type condition struct {
		Var   string `json:"var"`
		Value string `json:"value"`
	}
	type cell struct {
		X         int        `json:"x"`
		Y         int        `json:"y"`
		L         int        `json:"l"`
		DT        bool       `json:"dt"`
		Condition *condition `json:"condition,omitempty"`
	}
	out := make([]cell, 0)
	for _, row := range rows {
		name, value, hasCond := row.DTCondition()
		if !row.DT && !hasCond {
			continue
		}
		c := cell{X: row.X, Y: row.Y, L: row.L, DT: row.DT}
		if hasCond {
			c.Condition = &condition{Var: name, Value: value}
		}
		out = append(out, c)
	}
	writeJSON(w, out)
}

// mapDTAllow handles POST /api/sessions/{sessionID}/map-dt-allow with body
// {armed}: the map pane's «Разрешить шаг в ловушку» toggle. The permission is
// session state; every tab hears map_dt_allow. It needs a live session (a
// disconnected one has nothing to send).
func (s *Server) mapDTAllow(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, id, err := s.getSession(r)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidSessionID, nil)
		return
	}
	var body struct {
		Armed *bool `json:"armed"`
	}
	if !decodeStrictJSON(w, r, &body, locale) {
		return
	}
	if body.Armed == nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": "armed is required"})
		return
	}
	sess, ok := s.manager.GetSession(id)
	if !ok {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperSessionNotConnected, nil)
		return
	}
	sess.SetDeathTrapStepAllowed(*body.Armed)
	// The same snapshot every tab gets over the WS, with its sequence number, so
	// the caller can order this answer against a broadcast that overtakes it.
	msg := sess.DeathTrapStepMsg()
	writeJSON(w, map[string]any{"armed": msg.MapDTAllow != nil && *msg.MapDTAllow, "seq": msg.MapDTAllowSeq, "epoch": msg.MapDTAllowEpoch, "left_ms": msg.MapDTAllowLeftMS})
}
