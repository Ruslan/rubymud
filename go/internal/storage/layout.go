package storage

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// RoomLayout is a sparse presentation override keyed by a room's immutable
// logical coordinate. It is never consulted by routing or tracker code.
type RoomLayout struct {
	MapSetID  int64      `gorm:"column:map_set_id;primaryKey" json:"map_set_id"`
	Zone      string     `gorm:"primaryKey" json:"zone"`
	X         int        `gorm:"primaryKey" json:"x"`
	Y         int        `gorm:"primaryKey" json:"y"`
	L         int        `gorm:"primaryKey" json:"l"`
	DisplayX  int        `gorm:"column:display_x" json:"display_x"`
	DisplayY  int        `gorm:"column:display_y" json:"display_y"`
	DisplayL  int        `gorm:"column:display_l" json:"display_l"`
	Pinned    bool       `json:"pinned"`
	UpdatedAt SQLiteTime `gorm:"column:updated_at" json:"updated_at"`
}

func (RoomLayout) TableName() string { return "room_layouts" }

// DisplayCollisionError refuses an explicit screen placement that would put a
// room on a display cell another room already shows on. Display carries the
// zone and the display coordinate; Occupant is the logical cell of the room
// already shown there, and OccupantHint its name (an opaque value for messages).
type DisplayCollisionError struct {
	Display      EdgeCell
	Room         EdgeCell
	Occupant     EdgeCell
	OccupantHint string
}

func (e *DisplayCollisionError) Error() string {
	return fmt.Sprintf("display collision at (%d, %d, %d) with room at (%d, %d, %d)",
		e.Display.X, e.Display.Y, e.Display.L, e.Occupant.X, e.Occupant.Y, e.Occupant.L)
}

// findDisplayCollision checks the rooms whose placement a write CHANGES against
// the effective display of every room in the set (a layout row, else the
// logical cell). Only changed rooms are judged: a room recorded at its logical
// coordinate is never refused because something is drawn there (presentation
// must not stop mapping), so a set can already contain an overlap, and that
// overlap must not block an unrelated placement elsewhere. The canvas marks it.
func findDisplayCollision(rooms []Room, effective map[EdgeCell]RoomLayout, changed map[EdgeCell]bool) *DisplayCollisionError {
	if len(changed) == 0 {
		return nil
	}
	displays := make([]EdgeCell, len(rooms))
	owners := make(map[EdgeCell][]int, len(rooms))
	for i, r := range rooms {
		logical := EdgeCell{r.Zone, r.X, r.Y, r.L}
		display := logical
		if l, ok := effective[logical]; ok {
			display = EdgeCell{r.Zone, l.DisplayX, l.DisplayY, l.DisplayL}
		}
		displays[i] = display
		owners[display] = append(owners[display], i)
	}
	for i, r := range rooms {
		logical := EdgeCell{r.Zone, r.X, r.Y, r.L}
		if !changed[logical] {
			continue
		}
		var hit *DisplayCollisionError
		for _, j := range owners[displays[i]] {
			if j == i {
				continue
			}
			other := rooms[j]
			otherCell := EdgeCell{other.Zone, other.X, other.Y, other.L}
			candidate := &DisplayCollisionError{Display: displays[i], Room: logical, Occupant: otherCell, OccupantHint: other.Hint}
			// Name the room that is already there rather than another room moved by
			// the same batch, when there is one.
			if hit == nil || (changed[hit.Occupant] && !changed[otherCell]) {
				hit = candidate
			}
		}
		if hit != nil {
			return hit
		}
	}
	return nil
}

func (s *Store) ListRoomLayouts(mapSetID int64, zone string) ([]RoomLayout, error) {
	var out []RoomLayout
	q := s.db.Where("map_set_id = ?", mapSetID)
	if zone != "" {
		var err error
		zone, err = NormalizeZoneName(zone)
		if err != nil {
			return nil, err
		}
		q = q.Where("zone = ?", zone)
	}
	err := q.Order("zone,l,x,y").Find(&out).Error
	if out == nil {
		out = []RoomLayout{}
	}
	return out, err
}

// UpsertRoomLayouts validates and writes a bounded preview as one transaction.
// A collision or missing logical room rolls the whole batch back.
func (s *Store) UpsertRoomLayouts(mapSetID int64, layouts []RoomLayout) error {
	if len(layouts) > 8000 {
		return fmt.Errorf("too many layout changes")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		logicalKey := func(zone string, x, y, l int) string { return fmt.Sprintf("%s\x00%d\x00%d\x00%d", zone, x, y, l) }
		var rooms []Room
		if err := tx.Where("map_set_id=?", mapSetID).Find(&rooms).Error; err != nil {
			return err
		}
		roomKeys := make(map[string]struct{}, len(rooms))
		for _, room := range rooms {
			roomKeys[logicalKey(room.Zone, room.X, room.Y, room.L)] = struct{}{}
		}
		proposed := make(map[string]RoomLayout, len(layouts))
		for i := range layouts {
			l := &layouts[i]
			var err error
			l.Zone, err = NormalizeZoneName(l.Zone)
			if err != nil {
				return err
			}
			if l.MapSetID != 0 && l.MapSetID != mapSetID {
				return fmt.Errorf("layout belongs to another map set")
			}
			l.MapSetID = mapSetID
			key := logicalKey(l.Zone, l.X, l.Y, l.L)
			if _, ok := proposed[key]; ok {
				return fmt.Errorf("duplicate logical room")
			}
			proposed[key] = *l
			if _, ok := roomKeys[key]; !ok {
				return fmt.Errorf("logical room not found")
			}
			l.UpdatedAt = *nowSQLiteTimePtr()
			proposed[key] = *l
		}
		var existing []RoomLayout
		if err := tx.Where("map_set_id=?", mapSetID).Find(&existing).Error; err != nil {
			return err
		}
		effective := make(map[EdgeCell]RoomLayout, len(existing)+len(proposed))
		for _, l := range existing {
			effective[EdgeCell{l.Zone, l.X, l.Y, l.L}] = l
		}
		changed := make(map[EdgeCell]bool, len(proposed))
		for _, l := range proposed {
			cell := EdgeCell{l.Zone, l.X, l.Y, l.L}
			effective[cell] = l
			changed[cell] = true
		}
		if hit := findDisplayCollision(rooms, effective, changed); hit != nil {
			return hit
		}
		for start := 0; start < len(layouts); start += 500 {
			end := start + 500
			if end > len(layouts) {
				end = len(layouts)
			}
			parts := make([]string, 0, end-start)
			args := make([]any, 0, 1+(end-start)*4)
			args = append(args, mapSetID)
			for _, l := range layouts[start:end] {
				parts = append(parts, "(?,?,?,?)")
				args = append(args, l.Zone, l.X, l.Y, l.L)
			}
			if err := tx.Exec("DELETE FROM room_layouts WHERE map_set_id=? AND (zone,x,y,l) IN ("+strings.Join(parts, ",")+")", args...).Error; err != nil {
				return err
			}
		}
		if len(layouts) == 0 {
			return nil
		}
		if err := tx.CreateInBatches(layouts, 500).Error; err != nil {
			if err == gorm.ErrDuplicatedKey {
				return fmt.Errorf("display collision")
			}
			return err
		}
		return nil
	})
}
