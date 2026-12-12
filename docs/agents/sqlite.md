# SQLite Extraction Guide

Use this when you need to inspect runtime data in SQLite.

## Database location

- Main DB: `data/mudhost.db`
- Side files may exist while running: `data/mudhost.db-wal`, `data/mudhost.db-shm`
- Query `mudhost.db` directly.

## Quick start

Interactive shell:

```bash
sqlite3 "data/mudhost.db"
```

One-shot query:

```bash
sqlite3 "data/mudhost.db" "SELECT 1;"
```

Executing query with dot-commands (e.g. formatting/mode options) in one-shot mode:

> [!IMPORTANT]
> Do NOT mix dot-commands (like `.mode line`) and SQL statements in a single string argument (e.g., `sqlite3 db ".mode line\nSELECT ..."`). SQLite treats the entire argument as a single SQL block and will fail on dot-commands.
> Instead, use one of the following:

```bash
# Option A: Use dedicated CLI flags (like -line, -column, -header)
sqlite3 -line "data/mudhost.db" "SELECT * FROM log_entries LIMIT 1;"

# Option B: Pipe dot-commands and SQL statements via stdin
echo -e ".mode line\nSELECT * FROM log_entries LIMIT 1;" | sqlite3 "data/mudhost.db"
```

## Useful tables

- `log_entries`
- `log_overlays`
- `highlight_rules`
- `substitute_rules`

Also commonly useful:

- `sessions`, `profiles`, `session_profiles`
- `trigger_rules`, `alias_rules`, `hotkey_rules`
- `variables`, `profile_variables`
- `timers`, `timer_subscriptions`, `profile_timers`, `profile_timer_subscriptions`
- `history_entries`, `events`, `clients`, `plugins`, `snapshots`

List tables:

```bash
sqlite3 "data/mudhost.db" ".tables"
```

## One-shot extraction template

```bash
sqlite3 "data/mudhost.db" "
SELECT id, stream, window_name, quote(raw_text), quote(plain_text),
       length(raw_text), length(plain_text), received_at
FROM log_entries
WHERE id IN (778712, 778713)
ORDER BY id;

SELECT id, log_entry_id, overlay_type, layer, start_offset, end_offset,
       quote(payload_json), source_type, source_id, created_at
FROM log_overlays
WHERE log_entry_id IN (778712, 778713)
ORDER BY log_entry_id, layer, id;

SELECT sp.session_id, sp.profile_id, sp.order_index,
       hr.id AS highlight_id, hr.position, hr.pattern, hr.fg, hr.bg,
       hr.bold, hr.faint, hr.italic, hr.underline, hr.strikethrough, hr.blink, hr.reverse,
       hr.enabled, hr.group_name, hr.updated_at
FROM session_profiles sp
JOIN highlight_rules hr ON hr.profile_id = sp.profile_id
WHERE sp.session_id = 1
ORDER BY sp.order_index, hr.position, hr.id;

SELECT sp.session_id, sp.profile_id, sp.order_index,
       sr.id AS sub_id, sr.position, sr.pattern, sr.replacement, sr.is_gag,
       sr.enabled, sr.group_name, sr.updated_at
FROM session_profiles sp
JOIN substitute_rules sr ON sr.profile_id = sp.profile_id
WHERE sp.session_id = 1
ORDER BY sp.order_index, sr.position, sr.id;
"
```

## Interpretation notes

- `storage.Open` adds `_txlock=immediate`: every transaction the app begins
  takes the write lock up front and waits under `busy_timeout`. A deferred one
  that already read could not upgrade (`SQLITE_BUSY` at once) and dropped log
  lines. Read-only snapshot transactions use `Store.readSnapshot` (pinned
  connection, `BEGIN DEFERRED`, rolled back) so they never take the write lock.

- `log_entries.raw_text` is stored incoming text.
- `log_overlays` stores metadata (substitutions/gag/overlays), not final rendered highlight output.
- Final client-visible text may differ after highlight/render pipeline.
- `created_at` is always stored as UTC `RFC3339Nano` and is never rewritten. Only *presentation* is zoned: export (`/logs/download`), `/logs/search`, `/logs/{id}/context`, and the MCP log tools accept a `tz` request param and render `created_at.In(loc)` with an explicit offset. The web UI (Settings log viewer, search, export) sends the **viewer's browser** zone as `tz`, so results are presented in the reader's local time rather than the session's zone. Missing/invalid `tz` falls back to the session's `timezone`, then UTC.

## Log archives

Old log lines move out of `mudhost.db` into compressed, read-only SQLite files
in `logs/` next to the database (`data/logs/`; the desktop app's data dir).
Code: `go/internal/storage/log_archive*.go`, `go/internal/logarchive` (names,
`fs.FS`, VFS), `go/internal/zstdseek` (seekable zstd).

- **Rules** (constants in `log_archive_rotate.go`, injectable through
  `LogArchiveConfig`): only lines older than 7 days, cut at the last UTC
  midnight at least 7 days ago; a rotation runs only when that rotatable window
  is estimated above 300 MB and the last rotation is more than 24 h ago. One
  rotation writes everything from the previous window's end up to the cutoff
  into one file `logs-YYYY-MM-DD_YYYY-MM-DD.sqlite.zst` (inclusive UTC days).
  The archiver checks 2 minutes after start and then hourly
  (`hostapp/logarchive.go`).
- **Size estimate** (no dbstat, no table scan): the window is the id range
  `(boundary, first id at/after the cutoff - 1]`, found per session through
  `log_entries_session_created_idx`; its bytes are its row count times the
  main database's live bytes per row, `(page_count - freelist_count) *
  page_size / (max(id) - min(id) + 1)`. That share includes indexes and
  overlays, and slightly overcounts by the non-log tables (map etc.).
- **Id ranges, not time ranges.** An archive holds exactly the ids
  `(previous boundary, boundary]`, all older than its window end. The committed
  boundary is `app_settings` `logs.archive.boundary_id` (also
  `logs.archive.through` = window end, `logs.archive.last_rotation_at`,
  `logs.archive.pending` = file being written). Readers ignore an archive whose
  ids go past the boundary (uncommitted) and read the main database with
  `id > boundary`, so a crash between writing an archive and deleting its rows
  never shows a line twice. The newest line is never deleted: SQLite numbers a
  new row `max(id)+1`, so an emptied table would reuse archived ids.
- **Rotation steps:** `ATTACH` a temp file on one main connection, `INSERT ...
  SELECT` the window (autocommit, writes only the attached file), indexes,
  `archive_meta`, `VACUUM`; compress to `<name>.tmp`, fsync, rename; reopen it
  through the VFS and check metadata, `quick_check` and row counts against the
  main database; commit the boundary; delete the rows in batches of 100 with
  20 ms pauses (each its own short write; overlays go by `ON DELETE CASCADE`);
  then `PRAGMA incremental_vacuum` steps. Any interruption is finished or
  undone by the next run (`cleanUncommittedArchive`, `deleteArchivedLines`).
- **Archive file:** plain SQLite (`log_entries`, `log_overlays`,
  `archive_meta`; indexes on session/id, session/created_at,
  session/window/id, overlays by entry and by type; no FTS) compressed in the
  zstd seekable format: 256 KiB frames, level 11, seek table at the end. It is
  a standard `.zst`: `zstd -d logs-….sqlite.zst` gives the `.sqlite`.
- **Reading:** `logarchive.RegisterVFS` registers modernc's read-only VFS over
  the directory; each open file decompresses frames on demand with a 12-frame
  cache. DSN `file:<name>?vfs=…&mode=ro&immutable=1&_pragma=temp_store(2)`: no
  WAL pragma, no writes, and temp b-trees/sorts stay in memory because the VFS
  cannot create temporary files (a query that needs one fails with `disk I/O
  error`). Keep archive queries index-ordered or small (the HTML export runs
  one UTC day per query on an archive). Up to 4 archives stay open (LRU, idle
  close after 2 min); on Windows files are opened with `FILE_SHARE_DELETE` so
  the user can delete one while it is open.
- **Who reads archives:** search (`SearchLogsDetailed*`, main first, then
  archives newest first; the `before_id` cursor carries into older files), the
  date-range view (`LogRangeByDate`), both exports (`StreamExportLog`,
  `StreamPlainLog`), search context (`LogContext`, crosses file edges) and MCP
  `mud_search` / `mud_get_output_range`. Restore, paging, the game loop and
  everything else read only the main database.
- **Discovery:** the directory is listed per request; names prune by date,
  `archive_meta` is the authority once opened. A missing, unreadable,
  corrupt, renamed (metadata disagrees with the name) or overlapping file is
  skipped with one log line, never an error to the user. Deleting a file just
  removes its period.
- **Shrinking the main file:** after the first rotation, the next `Open`
  (before any session connects) runs `PRAGMA auto_vacuum=INCREMENTAL; VACUUM`
  once, if the deletes are finished and the live content is at most 400 MB
  (1.2 GB file with 32 MB live: about 0.6 s). Later rotations free pages with
  `incremental_vacuum(1024)` steps.
- **Test hook:** `MUDHOST_TEST_LOG_ARCHIVE_NOW` (RFC3339) and
  `MUDHOST_TEST_LOG_ARCHIVE_MIN_BYTES` override the clock and the threshold
  and make the archiver check at once and every second; only on a loopback
  listener (`e2e/log-archive.spec.ts`).
- **Not built:** an FTS5 `trigram` index inside each archive. Measured on a
  real month (887k lines): substring search 60-70x faster (1.2 s to ~17 ms per
  month, same matches, Cyrillic case folding works in modernc), but the
  compressed archive grows by ~77% (45.9 MB to 81.1 MB). Worth revisiting if
  archive search becomes slow.

## Current database snapshot (observed)

The following row counts were observed in the current `data/mudhost.db` at inspection time and can change as runtime continues.

- `sessions`: 1
- `profiles`: 1
- `session_profiles`: 1
- `log_entries`: 779240
- `log_overlays`: 67471
- `history_entries`: 59959
- `trigger_rules`: 72
- `highlight_rules`: 8
- `substitute_rules`: 1
- `alias_rules`: 16
- `hotkey_rules`: 26
- `variables`: 16
- `profile_variables`: 15
- `timers`: 3
- `profile_timers`: 2
- `timer_subscriptions`: 3
- `profile_timer_subscriptions`: 1
- `events`: 0
- `clients`: 0
- `snapshots`: 0
- `plugins`: 0

## Operational schema quick map (observed)

- `sessions`: connection target and lifecycle (`mud_host`, `mud_port`, `status`, `last_connected_at`, `mccp_enabled`, `ansi_theme`, `timezone`, `tz_follow`).
  - `timezone` is a concrete IANA name (default `UTC`) used for `$TIME`/`$DATE` and to present exported/searched timestamps.
  - `tz_follow` (default `1`): `1` = adopt the browser's zone on each connect; `0` = pinned to a manually chosen zone (see `docs/agents/vm.md`).
  - `mapper_format` (TEXT): which ROOM FORMAT this session parses rooms with. Three forms: `NULL` (the default) = the default compiled-in detector (`rmud`); `builtin:<key>` = any registered detector, declarative builtin *or* contributed Go; `db:<id>` = a `mapper_profiles` row. The builtins are deliberately not rows, so they cannot be deleted or corrupted. Parsed by `mapref.ParseFormatRef`, and every write path re-renders the canonical form (`db:7`, never `db:007`) because the delete/re-apply queries match this column by exact string. Replaced the INTEGER FK `mapper_profile_id` in migration `015`; an FK cannot name a format that is not a row.
- `profiles`: named configuration profiles; linked to sessions through `session_profiles(order_index)`.
- `mapper_profiles`: room-text-format descriptions for the mapper (`name`, `spec` = `mapper.ProfileSpec` JSON, `version` = spec shape version). **Not** related to `profiles` above despite the word — these describe how to parse a room block (exits regex, block boundaries, left-column strip, header rule). Every write is compile-checked through `mapper.Compile`, so a row here always loads; a session whose profile fails to load falls back to the builtin and says so.
- `map_inhabitants`: normalized NPC/monster/other knowledge scoped to a map set (`name`, `kind`, `look_target`, `look_text`, `note`, `strategy`).
- `rooms.mutable_exits`: JSON array of canonical directions (`N/S/E/W/U/D`) that
  may appear or disappear without changing this exact room's identity. Empty is
  the safe default; this is room+direction metadata, not an edge and not a global
  permission to ignore exits in fingerprints.
- `map_edges`: authoritative directed topology. `open_delay_ms` is bounded by a
  SQLite CHECK to `0..30000` and is meaningful only with a directed
  `door + open_cmd` at the storage boundary. Migration
  `025b_map_edge_open_delay.sql` intentionally sorts before legacy
  rematerialization 026.
- Imported narrow-tunnel rooms commonly have `pipe=1`, `edirs='[]'`, and keep
  ordinary N/S/E/W connectivity only in the `ch` bitmask (`1/2/4/8`; U/D are
  `16/32`). An empty `edirs` therefore does **not** prove a hidden passage for a
  pipe cell. The canvas keeps CH-backed pipe faces solid; only additional graph
  faces absent from both `edirs` and `ch` receive concealed styling.
- `room_inhabitants`: room-specific placements (`zone,x,y,l`, `presence_text`, `resident`). The composite FK keeps the entity in the same map set, but there is intentionally no FK to `rooms`: knowledge can survive a temporary room delete/undo. Writes are overlay-only and do not fork a frozen set or advance `topology_revision`.
  Catalogue search keeps ASCII queries in SQLite. SQLite `NOCASE` is
  ASCII-only, so non-ASCII queries stream the ordered compact projection through
  Go's Unicode case folder and stop at `limit+1` matches. A no-match search is
  linear in catalogue size, but memory remains bounded by the result limit.
- `trigger_rules`: regex/pattern triggers with `command`, `enabled`, optional buffer routing.
- `alias_rules`: command templates by profile (`template`, `group_name`, `enabled`).
- `hotkey_rules`: key shortcut bindings, including mobile layout fields (`mobile_row`, `mobile_order`).
- `variables`: runtime session variables keyed by (`session_id`, `scope`, `key`).
- `profile_variables`: profile-level variable definitions (`default_value`, `description`).
- `timers` and `timer_subscriptions`: runtime timer state and per-second command hooks.
- `profile_timers` and `profile_timer_subscriptions`: profile-level timer defaults and hooks.
- `history_entries`: command/input history by session/client and `kind`.
- `events`: structured event stream with optional links to `log_entries`/`clients` and JSON payload.
- `clients`: connected client identity and activity (`client_uid`, `mode`, `last_seen_at`).
- `plugins`: plugin runtime registration (`runtime`, `status`, `capabilities_json`).
- `snapshots`: persisted JSON snapshots by `kind`.

## Useful introspection commands

Show all tables:

```bash
sqlite3 "data/mudhost.db" ".tables"
```

Show indexes and triggers:

```bash
sqlite3 "data/mudhost.db" "
SELECT name, type
FROM sqlite_master
WHERE type IN ('index', 'trigger')
ORDER BY type, name;
"
```

Inspect a table schema:

```bash
sqlite3 "data/mudhost.db" "PRAGMA table_info(trigger_rules);"
```

Get quick row counts for major tables:

```bash
sqlite3 "data/mudhost.db" "
SELECT 'log_entries', count(*) FROM log_entries
UNION ALL SELECT 'log_overlays', count(*) FROM log_overlays
UNION ALL SELECT 'history_entries', count(*) FROM history_entries
UNION ALL SELECT 'trigger_rules', count(*) FROM trigger_rules;
"
```
