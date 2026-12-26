-- Room identity by the server's own room number (Alter Aeon's kxwt protocol:
-- "kxwt_rvnum <vnum> <xsize> <ysize> <x> <y> <z> <plane>", "kxwt_area <n> <name>").
-- vnum identifies a room within one map set: unique where present, NULL for
-- every room recorded from text alone (all rooms before this migration, every
-- RMUD room). kx_area is the server's area number (it keys the zone the area
-- was recorded into); kx_x/kx_y/kx_z/kx_plane are the coordinates the server
-- reported, kept so a later room of the same area is placed relative to one
-- already recorded. They never take part in the room's fingerprint.
ALTER TABLE rooms ADD COLUMN vnum INTEGER;
ALTER TABLE rooms ADD COLUMN kx_area INTEGER;
ALTER TABLE rooms ADD COLUMN kx_x INTEGER;
ALTER TABLE rooms ADD COLUMN kx_y INTEGER;
ALTER TABLE rooms ADD COLUMN kx_z INTEGER;
ALTER TABLE rooms ADD COLUMN kx_plane INTEGER;
CREATE UNIQUE INDEX IF NOT EXISTS idx_rooms_set_vnum ON rooms(map_set_id, vnum) WHERE vnum IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_rooms_set_kx_area ON rooms(map_set_id, kx_area) WHERE kx_area IS NOT NULL;
-- Show the server's kxwt lines in the game output (0 = hidden, the default;
-- they are stored in the log either way).
ALTER TABLE sessions ADD COLUMN show_kxwt INTEGER NOT NULL DEFAULT 0;
