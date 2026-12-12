-- The FTS5 index over log_entries.plain_text was written on every game line
-- (one trigger insert per row) but never read: log search matches with a
-- case-insensitive GLOB over plain_text, because the unicode61 tokenizer finds
-- whole words only and search is a substring match. On a 2.86M-line log it was
-- about 65 MB. The rows themselves are untouched.
DROP TRIGGER IF EXISTS log_entries_ai;
DROP TRIGGER IF EXISTS log_entries_ad;
DROP TRIGGER IF EXISTS log_entries_au;
DROP TABLE IF EXISTS log_entries_fts;
