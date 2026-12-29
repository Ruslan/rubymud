package storage

import (
	"sort"
	"strings"
)

// Room knowledge search and bookmarks over the room_annotations overlay.
//
// The search runs in Go, not in SQL: SQLite's lower() and LIKE fold only
// ASCII, and the player writes notes, strategies and bookmark names in Russian.
// The overlay is small (what the player and agents wrote by hand), so reading a
// set's rows and folding them here is cheap.

// FoldSearchText folds text for a case-insensitive search: Unicode lower case,
// and ё read as е (Russian text is written both ways).
func FoldSearchText(s string) string {
	s = strings.ToLower(s)
	if strings.ContainsRune(s, 'ё') {
		s = strings.ReplaceAll(s, "ё", "е")
	}
	return s
}

// RoomKnowledge is one annotation row with the room recorded at its
// coordinate, if any.
type RoomKnowledge struct {
	RoomAnnotation
	// RoomName is the hint of the room at the coordinate ("" without a room).
	RoomName   string `json:"room_name"`
	RoomExists bool   `json:"room_exists"`
}

// DisplayName is the bookmark's name as the player sees it: its label, else
// the room's name.
func (k RoomKnowledge) DisplayName() string {
	if k.FavoriteLabel != "" {
		return k.FavoriteLabel
	}
	return k.RoomName
}

// Knowledge field names a match reports, in the order they are tried.
const (
	KnowledgeFieldBookmark  = "bookmark"
	KnowledgeFieldRoomName  = "room_name"
	KnowledgeFieldStrategy  = "strategy"
	KnowledgeFieldHazard    = "hazard"
	KnowledgeFieldNote      = "note"
	KnowledgeFieldBattleLog = "battle_log"
)

// KnowledgeMatch says which field of a cell matched a search and its text.
type KnowledgeMatch struct {
	Field string `json:"field"`
	Text  string `json:"text"`
}

// MatchKnowledge reports the first field of k whose folded text contains the
// folded query (see FoldSearchText): the bookmark label, the room name, then
// strategy, hazard, note and battle_log. A row with no knowledge never matches
// (a bare death-trap mark is no knowledge), and the label only while the cell is
// a bookmark.
func MatchKnowledge(k RoomKnowledge, foldedQuery string) (KnowledgeMatch, bool) {
	if foldedQuery == "" || !k.HasKnowledge() {
		return KnowledgeMatch{}, false
	}
	fields := []KnowledgeMatch{
		{KnowledgeFieldRoomName, k.RoomName},
		{KnowledgeFieldStrategy, k.Strategy},
		{KnowledgeFieldHazard, k.Hazard},
		{KnowledgeFieldNote, k.Note},
		{KnowledgeFieldBattleLog, k.BattleLog},
	}
	if k.Favorite {
		fields = append([]KnowledgeMatch{{KnowledgeFieldBookmark, k.FavoriteLabel}}, fields...)
	}
	for _, f := range fields {
		if f.Text != "" && strings.Contains(FoldSearchText(f.Text), foldedQuery) {
			return f, true
		}
	}
	return KnowledgeMatch{}, false
}

// ListRoomKnowledge returns every annotation row of a set with the name of the
// room at its coordinate, ordered by coordinate.
func (s *Store) ListRoomKnowledge(mapSetID int64) ([]RoomKnowledge, error) {
	return s.listRoomKnowledge(mapSetID, false)
}

// listRoomKnowledge is ListRoomKnowledge, or only the bookmarks, unordered,
// when favorites is set (read through idx_room_annotations_favorite).
func (s *Store) listRoomKnowledge(mapSetID int64, favorites bool) ([]RoomKnowledge, error) {
	type row struct {
		RoomAnnotation
		RoomName *string `gorm:"column:room_name"`
		RoomID   *int64  `gorm:"column:room_id"`
	}
	var rows []row
	q := s.db.Table("room_annotations AS a").
		Select("a.*, r.hint AS room_name, r.id AS room_id").
		Joins("LEFT JOIN rooms r ON r.map_set_id = a.map_set_id AND r.zone = a.zone AND r.x = a.x AND r.y = a.y AND r.l = a.l").
		Where("a.map_set_id = ?", mapSetID)
	if favorites {
		// No SQL order: the caller sorts bookmarks itself (SortBookmarks), and
		// an ORDER BY by coordinate makes SQLite read the coordinate index
		// instead of the partial bookmark index.
		q = q.Where("a.favorite = 1")
	} else {
		q = q.Order("a.zone ASC, a.l ASC, a.x ASC, a.y ASC")
	}
	err := q.Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]RoomKnowledge, 0, len(rows))
	for _, r := range rows {
		k := RoomKnowledge{RoomAnnotation: r.RoomAnnotation, RoomExists: r.RoomID != nil}
		if r.RoomName != nil {
			k.RoomName = *r.RoomName
		}
		out = append(out, k)
	}
	return out, nil
}

// KnowledgeHit is one cell a knowledge search found.
type KnowledgeHit struct {
	RoomKnowledge
	Match KnowledgeMatch `json:"match"`
}

// SearchRoomKnowledge finds the cells of a set whose knowledge matches query
// (case-insensitive, Cyrillic folded; see MatchKnowledge), across every zone,
// in coordinate order. An empty query finds nothing.
func (s *Store) SearchRoomKnowledge(mapSetID int64, query string) ([]KnowledgeHit, error) {
	folded := FoldSearchText(strings.TrimSpace(query))
	if folded == "" {
		return nil, nil
	}
	rows, err := s.ListRoomKnowledge(mapSetID)
	if err != nil {
		return nil, err
	}
	var out []KnowledgeHit
	for _, k := range rows {
		if m, ok := MatchKnowledge(k, folded); ok {
			out = append(out, KnowledgeHit{RoomKnowledge: k, Match: m})
		}
	}
	return out, nil
}

// ListBookmarks returns the bookmarks of a set, filtered by query when it is
// not empty (its display name, label, room name or zone contains it; folded
// like the knowledge search). Order: favorite_order, then display name, then
// coordinate — stable without any manual sorting.
func (s *Store) ListBookmarks(mapSetID int64, query string) ([]RoomKnowledge, error) {
	rows, err := s.listRoomKnowledge(mapSetID, true)
	if err != nil {
		return nil, err
	}
	folded := FoldSearchText(strings.TrimSpace(query))
	out := make([]RoomKnowledge, 0)
	for _, k := range rows {
		if !k.Favorite {
			continue
		}
		if folded != "" && !BookmarkMatches(k, folded) {
			continue
		}
		out = append(out, k)
	}
	SortBookmarks(out)
	return out, nil
}

// BookmarkMatches reports whether a bookmark's label, room name or zone
// contains the folded query.
func BookmarkMatches(k RoomKnowledge, foldedQuery string) bool {
	for _, text := range []string{k.FavoriteLabel, k.RoomName, k.Zone} {
		if text != "" && strings.Contains(FoldSearchText(text), foldedQuery) {
			return true
		}
	}
	return false
}

// SortBookmarks orders bookmarks by favorite_order, display name (folded),
// zone, level and position.
func SortBookmarks(list []RoomKnowledge) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.FavoriteOrder != b.FavoriteOrder {
			return a.FavoriteOrder < b.FavoriteOrder
		}
		if na, nb := FoldSearchText(a.DisplayName()), FoldSearchText(b.DisplayName()); na != nb {
			return na < nb
		}
		if a.Zone != b.Zone {
			return a.Zone < b.Zone
		}
		if a.L != b.L {
			return a.L < b.L
		}
		if a.X != b.X {
			return a.X < b.X
		}
		return a.Y < b.Y
	})
}

// RoomNameAt returns the name (hint) of the room at a coordinate of a set,
// and whether there is one.
func (s *Store) RoomNameAt(mapSetID int64, zone string, x, y, l int) (string, bool, error) {
	zone, err := NormalizeZoneName(zone)
	if err != nil {
		return "", false, err
	}
	var names []string
	if err := s.db.Model(&Room{}).
		Where("map_set_id = ? AND zone = ? AND x = ? AND y = ? AND l = ?", mapSetID, zone, x, y, l).
		Limit(1).Pluck("hint", &names).Error; err != nil {
		return "", false, err
	}
	if len(names) == 0 {
		return "", false, nil
	}
	return names[0], true, nil
}
