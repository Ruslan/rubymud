-- The tile size the server reports with a room ("kxwt_rvnum vnum xsize ysize
-- x y z plane"): open country is 8×8 tiles on the same fine grid as 1×1
-- streets, so a step between such rooms moves the position by the size.
-- Placement steps in units of it (storage.TopoKxwtRecord). NULL for a room
-- recorded without it. Applied idempotently in Go (ensureRoomVnumColumns).
ALTER TABLE rooms ADD COLUMN kx_xsize INTEGER;
ALTER TABLE rooms ADD COLUMN kx_ysize INTEGER;
