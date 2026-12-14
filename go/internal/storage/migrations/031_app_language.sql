CREATE TABLE IF NOT EXISTS app_settings (
  "key" TEXT PRIMARY KEY,
  "value" TEXT
);

-- A new database follows the system language. Until 0.3.3 this seeded 'en';
-- a database that already ran this migration keeps its value, which is never
-- rewritten (an explicit en or ru stays as the user left it).
INSERT OR IGNORE INTO app_settings ("key", "value") VALUES ('language', 'auto');
