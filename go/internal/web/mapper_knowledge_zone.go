package web

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
)

// listMapZoneKnowledge handles GET /api/map-sets/{id}/knowledge?zone=<z>: the
// cells of one zone that carry room knowledge (a hazard, a strategy, a note, a
// battle log or a bookmark), with or without a room, for the map pane's
// markers, hover tip and the cell menu's bookmark star. Like death-traps it is
// addressed by the set the pane shows. Notes and battle logs are only flagged:
// their text is read per cell (map-cell-knowledge) when the popup opens, and
// the query tests them in SQL without reading them.
//
//	[{x,y,l, hazard, strategy, note:bool, battle_log:bool, favorite, label}]
func (s *Server) listMapZoneKnowledge(w http.ResponseWriter, r *http.Request) {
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
	rows, err := s.store.ListZoneKnowledgeMarks(id, zone)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type cell struct {
		X         int    `json:"x"`
		Y         int    `json:"y"`
		L         int    `json:"l"`
		Hazard    string `json:"hazard"`
		Strategy  string `json:"strategy"`
		Note      bool   `json:"note"`
		BattleLog bool   `json:"battle_log"`
		Favorite  bool   `json:"favorite"`
		Label     string `json:"label"`
	}
	out := make([]cell, 0, len(rows))
	for _, row := range rows {
		out = append(out, cell{
			X: row.X, Y: row.Y, L: row.L,
			Hazard: row.Hazard, Strategy: row.Strategy,
			Note: row.HasNote, BattleLog: row.HasBattleLog,
			Favorite: row.Favorite, Label: row.FavoriteLabel,
		})
	}
	writeJSON(w, out)
}
