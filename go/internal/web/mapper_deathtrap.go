package web

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
)

// mapCellDT handles POST /api/sessions/{sessionID}/map-cell-dt with body
// {zone,x,y,l,dt}: the map cell menu's «Пометить смертельной ловушкой» and
// «Снять пометку ловушки». It writes only room_annotations.dt for the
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
		Zone string `json:"zone"`
		X    int    `json:"x"`
		Y    int    `json:"y"`
		L    int    `json:"l"`
		DT   *bool  `json:"dt"`
	}
	if !decodeStrictJSON(w, r, &body, locale) {
		return
	}
	if body.DT == nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": "dt is required"})
		return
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
	anno, err := s.store.UpsertRoomAnnotation(setID, zone, body.X, body.Y, body.L, storage.AnnotationFields{DT: body.DT})
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	s.manager.ApplyAnnotationDTShared(setID, anno.Zone, anno.X, anno.Y, anno.L, body.DT)
	roomExists, err := s.store.RoomExistsInSet(setID, anno.Zone, anno.X, anno.Y, anno.L)
	if err != nil {
		roomExists = false
	}
	key := appi18n.MapperDTCellUnmarked
	if anno.DT {
		key = appi18n.MapperDTCellMarked
	}
	writeJSON(w, addMapperReason(map[string]any{
		"ok": true, "map_set_id": setID, "zone": anno.Zone, "x": anno.X, "y": anno.Y, "l": anno.L,
		"dt": anno.DT, "room_exists": roomExists,
	}, locale, key, nil))
}

// listMapDeathTraps handles GET /api/map-sets/{id}/death-traps?zone=<z>: the
// coordinates of one zone that carry a dt annotation, with or without a room,
// as [{x,y,l}]. The zone room payload keeps only the native is_dt (`s`); the
// map pane overlays these so an annotated room is drawn as a death trap and an
// empty marked coordinate gets its own mark.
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
	type cell struct {
		X int `json:"x"`
		Y int `json:"y"`
		L int `json:"l"`
	}
	out := make([]cell, 0)
	for _, row := range rows {
		if row.DT {
			out = append(out, cell{X: row.X, Y: row.Y, L: row.L})
		}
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
