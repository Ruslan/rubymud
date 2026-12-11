-- Room deletion in 0.3.0 left the room's sparse screen position behind. Such a
-- row belongs to no room: it is never drawn, still reserves its display cell in
-- idx_room_layouts_display, and would be inherited by any later room created at
-- the same logical coordinate. The undo journal that could have restored its
-- room is in-memory and gone after a restart, so nothing can claim it again.
-- Live rooms' positions are untouched: no room is moved.
DELETE FROM room_layouts
WHERE NOT EXISTS (
    SELECT 1 FROM rooms r
    WHERE r.map_set_id = room_layouts.map_set_id
      AND r.zone = room_layouts.zone
      AND r.x = room_layouts.x
      AND r.y = room_layouts.y
      AND r.l = room_layouts.l
);
