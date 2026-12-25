-- Lua scripts (prototype, branch proto/lua). One row per script of a profile;
-- a session runs the scripts of all its active profiles. mode: off (not
-- loaded), dry (runs on the live stream, its commands are only recorded) or
-- live.
CREATE TABLE IF NOT EXISTS lua_scripts (
  id INTEGER PRIMARY KEY,
  profile_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'dry' CHECK (mode IN ('off', 'dry', 'live')),
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE(profile_id, name),
  FOREIGN KEY (profile_id) REFERENCES profiles(id) ON DELETE CASCADE
);
