-- Applied by ensureRoomKnowledgeColumns (open.go), idempotently; this file
-- documents the shape.
-- Room knowledge and bookmarks: more fields on the room_annotations overlay
-- (keyed by map_set_id + zone,x,y,l; never part of the topology, never forks a
-- frozen set).
--   strategy        the player's explicit instruction "what to do in this
--                   room", for the player and for an agent. note stays the
--                   free comment, hazard the short warning, battle_log the
--                   fight observations.
--   favorite        the cell is a bookmark of the map set.
--   favorite_label  the bookmark's name; '' shows the room's name.
--   favorite_order  manual order of the bookmark list (ascending); 0 for all
--                   by default, ties sorted by name.
-- Existing rows get no strategy and no bookmark.
ALTER TABLE room_annotations ADD COLUMN strategy TEXT NOT NULL DEFAULT '';
ALTER TABLE room_annotations ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0;
ALTER TABLE room_annotations ADD COLUMN favorite_label TEXT NOT NULL DEFAULT '';
ALTER TABLE room_annotations ADD COLUMN favorite_order INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_room_annotations_favorite ON room_annotations (map_set_id) WHERE favorite = 1;
