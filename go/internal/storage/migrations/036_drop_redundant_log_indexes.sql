-- Two of the log time/window indexes served one query each and are covered by
-- the indexes that stay (checked with EXPLAIN QUERY PLAN on a 2.86M-line log):
--   * log_entries_session_window_created_idx was used only by the per-buffer
--     scrollback restore, which now orders by id (insertion order, the order
--     the lines were shown) through log_entries_session_window_id_idx.
--   * log_entries_source_idx was used only by the colored HTML export, whose
--     time range now goes through log_entries_session_created_idx; almost every
--     row is source_type='mud', so the extra filter discards little.
-- Together they were about 270 MB of a 1.2 GB database and two B-tree writes
-- per game line.
DROP INDEX IF EXISTS log_entries_session_window_created_idx;
DROP INDEX IF EXISTS log_entries_source_idx;
