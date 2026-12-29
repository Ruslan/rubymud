package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// REST for room knowledge and bookmarks (the map pane's «Знания» popup and the
// bookmark list). Everything is addressed by the session's ACTIVE map set and
// a coordinate {zone,x,y,l}, like map-cell-dt: no room is required, a frozen
// set is edited in place and never forked, and nothing here touches rooms,
// edges, fingerprints, the topology revision or undo. Every write applies the
// cell's hazard and strategy to each live session on the set and sends the
// light annotations_changed broadcast.
//
//	GET   /api/sessions/{id}/map-cell-knowledge?zone=&x=&y=&l=   one cell
//	PATCH /api/sessions/{id}/map-cell-knowledge                   partial update
//	GET   /api/sessions/{id}/map-bookmarks?q=                      bookmark list
//	POST  /api/sessions/{id}/map-bookmark                          set/clear one
//
// The death-trap mark and its condition stay on map-cell-dt.

// knowledgeTextCap bounds a knowledge text field written from the UI, in runes
// (the same bound mud_room_annotate truncates to). The REST write refuses
// longer text instead of clipping what the player typed.
const knowledgeTextCap = annotationFieldCap

// knowledgeBodyLimit bounds a knowledge write body: four full text fields of
// Cyrillic text fit.
const knowledgeBodyLimit = 64 * 1024

// activeSetForKnowledge resolves the session's active map set for a knowledge
// request, writing the error response itself when there is none.
func (s *Server) activeSetForKnowledge(w http.ResponseWriter, r *http.Request, locale appi18n.Locale) (sessionID, setID int64, ok bool) {
	_, id, err := s.getSession(r)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidSessionID, nil)
		return 0, 0, false
	}
	setID, found, err := s.store.GetActiveMapSetID(id)
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return 0, 0, false
	}
	if !found || setID <= 0 {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperNoActiveMapSet, nil)
		return 0, 0, false
	}
	if _, err := s.store.GetMapSet(setID); err != nil {
		writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperNoActiveMapSet, nil)
		return 0, 0, false
	}
	return id, setID, true
}

// cellKnowledgeJSON is one cell's knowledge as the UI reads it.
func (s *Server) cellKnowledgeJSON(setID int64, zone string, x, y, l int) (map[string]any, error) {
	anno, exists, err := s.store.GetRoomAnnotation(setID, zone, x, y, l)
	if err != nil {
		return nil, err
	}
	roomExists, nativeDT, err := s.store.RoomIsDTInSet(setID, zone, x, y, l)
	if err != nil {
		return nil, err
	}
	roomName, _, err := s.store.RoomNameAt(setID, zone, x, y, l)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"ok": true, "map_set_id": setID, "zone": zone, "x": x, "y": y, "l": l,
		"exists": exists, "room_exists": roomExists, "room_name": roomName,
		"hazard": anno.Hazard, "strategy": anno.Strategy, "note": anno.Note, "battle_log": anno.BattleLog,
		"author": anno.Author, "updated_at": anno.UpdatedAt,
		"dt": anno.DT, "native_dt": nativeDT, "condition": nil,
		"favorite": anno.Favorite, "favorite_label": anno.FavoriteLabel, "favorite_order": anno.FavoriteOrder,
		"display_name": storage.RoomKnowledge{RoomAnnotation: anno, RoomName: roomName}.DisplayName(),
	}
	if !exists {
		out["updated_at"] = nil
	}
	if name, value, ok := anno.DTCondition(); ok {
		out["condition"] = map[string]any{"var": name, "value": value}
	}
	return out, nil
}

// getMapCellKnowledge handles GET map-cell-knowledge?zone=&x=&y=&l=. A cell
// without an annotation answers with empty fields (exists=false).
func (s *Server) getMapCellKnowledge(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, setID, ok := s.activeSetForKnowledge(w, r, locale)
	if !ok {
		return
	}
	q := r.URL.Query()
	zone, err := storage.NormalizeZoneName(q.Get("zone"))
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()})
		return
	}
	var coord [3]int
	for i, name := range []string{"x", "y", "l"} {
		v, err := strconv.Atoi(q.Get(name))
		if err != nil {
			writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": name + " must be an integer"})
			return
		}
		coord[i] = v
	}
	out, err := s.cellKnowledgeJSON(setID, zone, coord[0], coord[1], coord[2])
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	writeJSON(w, out)
}

// decodeKnowledgeBody decodes a strict JSON body of at most knowledgeBodyLimit.
func decodeKnowledgeBody(w http.ResponseWriter, r *http.Request, dst any, locale appi18n.Locale) bool {
	r.Body = http.MaxBytesReader(w, r.Body, knowledgeBodyLimit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()})
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperTrailingData, nil)
		return false
	}
	return true
}

// knowledgeWrite is the shared body of the knowledge writes.
type knowledgeWrite struct {
	Zone          string  `json:"zone"`
	X             *int    `json:"x"`
	Y             *int    `json:"y"`
	L             *int    `json:"l"`
	Hazard        *string `json:"hazard"`
	Strategy      *string `json:"strategy"`
	Note          *string `json:"note"`
	BattleLog     *string `json:"battle_log"`
	Author        *string `json:"author"`
	Favorite      *bool   `json:"favorite"`
	FavoriteLabel *string `json:"favorite_label"`
	FavoriteOrder *int    `json:"favorite_order"`
	// MapSetID, when given, is the set the editor shows: a write is refused
	// (409) when the session's active set is another one, so text typed for
	// one set never lands in the next.
	MapSetID *int64 `json:"map_set_id"`
}

// refuseOtherSet answers 409 when a write names a map set that is not the
// session's active one. It reports whether it did.
func refuseOtherSet(w http.ResponseWriter, locale appi18n.Locale, expected *int64, active int64) bool {
	if expected == nil || *expected == active {
		return false
	}
	writeMapperTextError(w, http.StatusConflict, locale, appi18n.MapperKnowledgeSetChanged, map[string]any{"active": active, "expected": *expected})
	return true
}

// validate checks a knowledge write and returns its fields, or the detail of
// a 400.
func (b knowledgeWrite) validate() (storage.AnnotationFields, string) {
	if b.X == nil || b.Y == nil || b.L == nil {
		return storage.AnnotationFields{}, "zone, x, y and l are required"
	}
	for _, f := range []struct {
		name string
		v    *string
		cap  int
	}{
		{"hazard", b.Hazard, knowledgeTextCap}, {"strategy", b.Strategy, knowledgeTextCap},
		{"note", b.Note, knowledgeTextCap}, {"battle_log", b.BattleLog, knowledgeTextCap},
		{"author", b.Author, knowledgeTextCap}, {"favorite_label", b.FavoriteLabel, storage.FavoriteLabelCap},
	} {
		if f.v != nil && len([]rune(*f.v)) > f.cap {
			return storage.AnnotationFields{}, fmt.Sprintf("%s is longer than %d characters", f.name, f.cap)
		}
	}
	if b.Favorite != nil && !*b.Favorite && ((b.FavoriteLabel != nil && *b.FavoriteLabel != "") || b.FavoriteOrder != nil) {
		return storage.AnnotationFields{}, "favorite:false removes the bookmark; it takes no label or order"
	}
	f := storage.AnnotationFields{
		Hazard: b.Hazard, Strategy: b.Strategy, Note: b.Note, BattleLog: b.BattleLog, Author: b.Author,
		Favorite: b.Favorite, FavoriteLabel: b.FavoriteLabel, FavoriteOrder: b.FavoriteOrder,
	}
	if f.Hazard == nil && f.Strategy == nil && f.Note == nil && f.BattleLog == nil && f.Author == nil &&
		f.Favorite == nil && f.FavoriteLabel == nil && f.FavoriteOrder == nil {
		return storage.AnnotationFields{}, "no field to change"
	}
	return f, ""
}

// writeKnowledge applies a validated write and answers with the cell.
func (s *Server) writeKnowledge(w http.ResponseWriter, locale appi18n.Locale, setID int64, b knowledgeWrite, f storage.AnnotationFields) {
	zone, err := storage.NormalizeZoneName(b.Zone)
	if err != nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": err.Error()})
		return
	}
	anno, err := s.store.UpsertRoomAnnotation(setID, zone, *b.X, *b.Y, *b.L, f)
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	// marks=false: the death-trap mark is not this write's; hazard and
	// strategy reach every live session on the set.
	s.manager.ApplyAnnotationDTShared(setID, anno, false)
	out, err := s.cellKnowledgeJSON(setID, anno.Zone, anno.X, anno.Y, anno.L)
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	writeJSON(w, out)
}

// patchMapCellKnowledge handles PATCH map-cell-knowledge with body
// {zone,x,y,l, hazard?, strategy?, note?, battle_log?, author?, favorite?,
// favorite_label?, favorite_order?, map_set_id?}: the partial-update contract of
// mud_room_annotate — an omitted field is unchanged, an empty string clears it.
// A label or order alone makes the cell a bookmark; favorite:false removes it
// with its label and order. dt and the safety condition are refused here
// (unknown fields): they belong to map-cell-dt.
func (s *Server) patchMapCellKnowledge(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, setID, ok := s.activeSetForKnowledge(w, r, locale)
	if !ok {
		return
	}
	var body knowledgeWrite
	if !decodeKnowledgeBody(w, r, &body, locale) {
		return
	}
	if refuseOtherSet(w, locale, body.MapSetID, setID) {
		return
	}
	f, detail := body.validate()
	if detail != "" {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": detail})
		return
	}
	s.writeKnowledge(w, locale, setID, body, f)
}

// setMapBookmark handles POST map-bookmark with body
// {zone,x,y,l, favorite: bool, label?, order?, map_set_id?}: favorite:true sets (or
// updates) the bookmark, with its label (” shows the room's name) and order;
// favorite:false removes it.
func (s *Server) setMapBookmark(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, setID, ok := s.activeSetForKnowledge(w, r, locale)
	if !ok {
		return
	}
	var body struct {
		Zone     string  `json:"zone"`
		X        *int    `json:"x"`
		Y        *int    `json:"y"`
		L        *int    `json:"l"`
		Favorite *bool   `json:"favorite"`
		Label    *string `json:"label"`
		Order    *int    `json:"order"`
		MapSetID *int64  `json:"map_set_id"`
	}
	if !decodeKnowledgeBody(w, r, &body, locale) {
		return
	}
	if refuseOtherSet(w, locale, body.MapSetID, setID) {
		return
	}
	if body.Favorite == nil {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": "favorite is required"})
		return
	}
	kw := knowledgeWrite{Zone: body.Zone, X: body.X, Y: body.Y, L: body.L, Favorite: body.Favorite, FavoriteLabel: body.Label, FavoriteOrder: body.Order}
	f, detail := kw.validate()
	if detail != "" {
		writeMapperTextError(w, http.StatusBadRequest, locale, appi18n.MapperInvalidBody, map[string]any{"detail": detail})
		return
	}
	s.writeKnowledge(w, locale, setID, kw, f)
}

// bookmarkJSON is one bookmark of the list.
func bookmarkJSON(b storage.RoomKnowledge) map[string]any {
	return map[string]any{
		"zone": b.Zone, "x": b.X, "y": b.Y, "l": b.L,
		"name": b.DisplayName(), "label": b.FavoriteLabel, "order": b.FavoriteOrder,
		"room_name": b.RoomName, "room_exists": b.RoomExists,
		"hazard": b.Hazard, "strategy": b.Strategy, "dt": b.DT,
	}
}

// listMapBookmarks handles GET map-bookmarks?q=: every bookmark of the active
// set (all zones), filtered by q over label, room name and zone
// (case-insensitive, Cyrillic folded), in their stable order (favorite_order,
// then name). A bookmark whose room was deleted (room_exists=false) stays in
// the list so an undo brings it back; it is no walk target until then.
func (s *Server) listMapBookmarks(w http.ResponseWriter, r *http.Request) {
	locale := s.mapperLanguage()
	_, setID, ok := s.activeSetForKnowledge(w, r, locale)
	if !ok {
		return
	}
	list, err := s.store.ListBookmarks(setID, r.URL.Query().Get("q"))
	if err != nil {
		writeMapperTextError(w, http.StatusInternalServerError, locale, appi18n.MapperTopologyWriteFailed, map[string]any{"detail": err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, b := range list {
		out = append(out, bookmarkJSON(b))
	}
	writeJSON(w, map[string]any{"ok": true, "map_set_id": setID, "bookmarks": out})
}

// routeDetailsJSON adds the route card's structured detail to a reachable
// map-path response: every hop, the zones crossed in order, the portal count
// and the route warnings (hazards and strategies on the cells after the start,
// destination included). The route itself is unchanged by any of it.
func routeDetailsJSON(out map[string]any, idx *mapper.Index, start mapper.Coord, res mapper.PathResult) {
	steps := make([]map[string]any, 0, len(res.Steps))
	zones := []string{start.Zone}
	portals := 0
	for i, st := range res.Steps {
		step := map[string]any{
			"step": i + 1, "command": st.Command, "zone": st.To.Zone, "x": st.To.X, "y": st.To.Y, "l": st.To.L,
			"hint": st.Hint, "cells": st.Cells,
		}
		if st.Seam {
			step["seam"] = true
		}
		if st.Portal {
			step["portal"] = true
			portals++
		}
		switch st.DoorKind {
		case mapper.DoorConfirmed:
			step["door"] = "confirmed"
		case mapper.DoorPresumed:
			step["door"] = "presumed"
		}
		if st.OpenAction != "" {
			step["open_action"] = st.OpenAction
		}
		if st.OpenDelayMS > 0 {
			step["open_delay_ms"] = st.OpenDelayMS
		}
		if st.Locked {
			step["locked"] = true
		}
		if st.Phrase != "" {
			step["phrase"] = st.Phrase
		}
		if len(st.CondTraps) > 0 {
			step["conditional_trap"] = true
		}
		steps = append(steps, step)
		if zones[len(zones)-1] != st.To.Zone {
			zones = append(zones, st.To.Zone)
		}
	}
	warnings := make([]map[string]any, 0)
	for _, w := range idx.RouteWarnings(res.Steps, 1) {
		warnings = append(warnings, map[string]any{
			"step": w.Step, "zone": w.Cell.Zone, "x": w.Cell.X, "y": w.Cell.Y, "l": w.Cell.L,
			"hint": w.Hint, "hazard": w.Hazard, "strategy": w.Strategy,
		})
	}
	out["steps"] = steps
	out["zones"] = zones
	out["portals"] = portals
	out["warnings"] = warnings
}
