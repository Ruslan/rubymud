package session

import (
	"fmt"
	"strings"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// gotoListLimit bounds the bookmarks #goto lists when several match.
const gotoListLimit = 10

// runGoto applies #goto {name}: it searches the bookmark names of the active
// map set (the label, or the room's name for a bookmark without one;
// case-insensitive, Cyrillic folded, ё as е). Whole-name matches win over
// partial ones. Exactly one match starts the map walk there, the same server
// walk POST /map-walk starts (death-trap targets and routes through traps are
// refused as always). Several matches are listed, none is
// said. It returns the lines to show in the game window.
func (s *Session) runGoto(query string) []string {
	locale := s.appLocale()
	query = strings.TrimSpace(query)
	if query == "" {
		return []string{appi18n.Message(locale, appi18n.MapperGotoUsage, nil)}
	}
	if s.store == nil {
		return []string{appi18n.Message(locale, appi18n.MapperGotoNoMapSet, nil)}
	}
	setID, ok, err := s.store.GetActiveMapSetID(s.sessionID)
	if err != nil || !ok || setID <= 0 {
		return []string{appi18n.Message(locale, appi18n.MapperGotoNoMapSet, nil)}
	}
	list, err := s.store.ListBookmarks(setID, "")
	if err != nil {
		return []string{appi18n.Message(locale, appi18n.MapperGotoFailed, map[string]string{"name": query, "place": "?", "reason": err.Error()})}
	}
	folded := storage.FoldSearchText(query)
	var matches, exact []storage.RoomKnowledge
	for _, b := range list {
		name := storage.FoldSearchText(b.DisplayName())
		if !strings.Contains(name, folded) {
			continue
		}
		matches = append(matches, b)
		if name == folded {
			exact = append(exact, b)
		}
	}
	if len(exact) > 0 {
		// A whole-name match wins: one walks, several are the list.
		matches = exact
	}
	switch {
	case len(matches) == 0:
		return []string{appi18n.Message(locale, appi18n.MapperGotoNone, map[string]string{"query": query})}
	case len(matches) > 1:
		out := []string{appi18n.Message(locale, appi18n.MapperGotoMany, map[string]string{"query": query, "count": fmt.Sprint(len(matches))})}
		for i, b := range matches {
			if i == gotoListLimit {
				out = append(out, appi18n.Message(locale, appi18n.MapperGotoMore, map[string]string{"count": fmt.Sprint(len(matches) - gotoListLimit)}))
				break
			}
			out = append(out, fmt.Sprintf("  %s — %s", b.DisplayName(), gotoPlace(b)))
		}
		return out
	}
	b := matches[0]
	values := map[string]string{"name": b.DisplayName(), "place": gotoPlace(b)}
	if !b.RoomExists {
		values["reason"] = appi18n.Message(locale, appi18n.MapperGotoNoRoom, nil)
		return []string{appi18n.Message(locale, appi18n.MapperGotoFailed, values)}
	}
	st := s.StartMapWalk(mapper.Coord{Zone: b.Zone, X: b.X, Y: b.Y, L: b.L})
	if st.Active && st.State != "paused" {
		return []string{appi18n.Message(locale, appi18n.MapperGotoStarted, values)}
	}
	values["reason"] = mapWalkReasonText(locale, st.Reason)
	return []string{appi18n.Message(locale, appi18n.MapperGotoFailed, values)}
}

// gotoPlace renders a bookmark's cell for the player: "Zone 3,4,0".
func gotoPlace(b storage.RoomKnowledge) string {
	return fmt.Sprintf("%s %d,%d,%d", b.Zone, b.X, b.Y, b.L)
}

// mapWalkReasonText renders a walk reason in the interface language.
func mapWalkReasonText(locale appi18n.Locale, reason string) string {
	key, args, _ := MapWalkReasonKey(reason)
	if key == "" {
		return reason
	}
	values := make(map[string]string, len(args))
	for name, value := range args {
		values[name] = fmt.Sprint(value)
	}
	return appi18n.Message(locale, key, values)
}
