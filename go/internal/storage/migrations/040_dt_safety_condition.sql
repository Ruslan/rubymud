-- A death-trap mark may carry a safety condition: the cell is not deadly while
-- the session variable dt_safe_var equals dt_safe_value (strings, compared
-- exactly; an unset variable never matches). Both NULL means no condition. The
-- condition may also sit on a cell whose room is a native is_dt (dt = 0 here).
-- Existing rows get no condition, so every existing mark stays unconditional.
ALTER TABLE room_annotations ADD COLUMN dt_safe_var TEXT;
ALTER TABLE room_annotations ADD COLUMN dt_safe_value TEXT;
