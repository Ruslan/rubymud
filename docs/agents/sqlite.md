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
- **Id ranges, not time ranges.** An archive takes the lines with ids in
  `(after, through]` that predate its window end. Committed state lives in
  `app_settings`: `logs.archive.committed` (JSON list of `{name, min_id,
  max_id, after_id, through_id, window_to, redo}`), `logs.archive.boundary_id`
  (largest id any range covers; never goes down), `logs.archive.through`
  (newest window end), `logs.archive.last_rotation_at`,
  `logs.archive.pending` / `logs.archive.pending_through` (the archive being
  written and the top of its window, from before the build until the commit)
  and `logs.archive.failures` / `logs.archive.last_failure_at` (backoff).
- **What readers trust.** Only files named in the committed list (not redo)
  are read, and only if their `archive_meta` ids match the list; anything
  else in `logs/` is ignored. The main database is read without the rows an
  archive holds: a row inside an archive's id range and older than that
  archive's own window end (`logSource.mainFilter`); any other row is shown.
  When the ranges run gap-free from id 1 and no other row sits inside one,
  that is just `id > boundary`, which keeps the id index bounded while
  archived rows wait for deletion; otherwise the filter lists every range.
- **New ids stay above the archives.** `appendLogEntry` inserts with one
  statement whose id is `NULL` (SQLite's `max(id)+1`) unless that would fall
  at or below `max(boundary_id, pending_through)`, then that + 1: deleting the
  session that held the newest lines, or a second process, cannot put a new
  line inside an archive or the window being archived. Cost on a disk store:
  about 208 µs per append against 187 µs without the check
  (`BenchmarkAppendLogEntryWithArchives`). The build copies only lines older
  than the window end, so a line that got in anyway stays in the main
  database. Lines inside a range that the archive does not hold (written by
  an older build) are renumbered above all ids in one transaction
  (`healReusedLogIDs`: copy, move overlays and events, delete; at `Open` and
  at the start and commit of every rotation), with one log line. The newest
  line is never archived (`ThroughID < max(id)`), so the table never
  empties. A command hint never anchors on a line at or below that floor
  (checked again inside its write transaction): a session whose newest line
  is archived gets no hint, as one with no output yet.
- **Session ids are never reused.** `sessions.id` has no `AUTOINCREMENT`, so
  a `BeforeCreate` hook gives each new session an id above
  `app_settings` `sessions.max_id` (seeded at `Open`): a deleted session's
  archived lines must not show up under a new session.
- **Rotation steps** (all under an exclusive lock on `logs/.rotate.lock`,
  `flock` / `LockFileEx`; a second process on the same data dir skips):
  sort out leftovers (below); renumber stray lines; stop if backing off;
  delete what earlier archives left (below); plan; check free space in
  `logs/` (2.5x the window estimate); record `pending` / `pending_through`;
  `ATTACH` `.building-<name>` in `logs/` on a connection of its own, create
  the schema and indexes, `INSERT ... SELECT` the window's lines older than
  its end in id order (autocommit, writes only the attached file; no sort
  spills into temp files), `VACUUM logarch INTO` a compact copy next to it
  (116 MB instead of 131 MB on the real-size copy, 2 s more); compress to
  `<name>.tmp` (`O_EXCL`), fsync, rename without replacing (`MoveFileEx`
  with `MOVEFILE_WRITE_THROUGH` on Windows); reopen it through the VFS and
  check metadata, `quick_check` and a content fingerprint against the main
  database (row count, `sum(id)`, text lengths, overlay count, over the same
  lines); commit; delete the rows in adaptive batches (100 rows, 20 ms
  pauses, each write kept near 20 ms; overlays go by `ON DELETE CASCADE`);
  then `PRAGMA incremental_vacuum` steps that start at 64 pages and double or
  halve to stay near 20 ms. Build, compression and verify follow the
  context, so closing the store stops a rotation quickly; only files this
  run created are removed on failure. Measured on a real-size copy (2.82M
  lines, 1.2 GB): build 45-51 s, verify 6-15 s, delete 10.5 min with the
  longest batch 22 ms; later one- and three-day rotations 0.8 s and 1.5 s,
  incremental vacuum steps 2-3.5 ms (a fixed 1024-page step: 22 ms).
- **Deleting archived lines** (`deleteArchivedLines`): per archive, only rows
  inside its own range older than its own window end, and only after its
  file passed the metadata check and `quick_check` (skipped for the archive
  this run just verified). An unreadable file stops the deletes and the run
  backs off. A missing file only gets a `missing_since` mark and keeps its
  lines; if it is still missing on a run at least an hour later
  (`logArchiveMissingGrace`; an unmounted or moved directory must not shrink
  an archive), or a committed file is found damaged under its `.tmp` name
  (quarantined), the entry turns into redo: its lines left in the main
  database stay visible and the next run archives them again under the same
  name, whatever the size and interval (a redo entry with no lines left is
  dropped). The ids the lost file alone held (already deleted from the main
  database) are logged. So deleting an archive by hand before its lines have
  left the main database brings them back in a later archive.
- **Leftovers** (`recoverArchiveDir`, start of every run): `.building-*` is
  removed; a `.tmp` whose name is committed but whose final file is missing
  is renamed into place and checked (damaged: quarantine and redo); any other
  `.tmp` is removed (its lines are still in the main database); an archive
  file not in the committed list (half-written, or from a database restored
  from backup) is moved to `logs/quarantine/` with one log line saying why.
  Nothing in `quarantine/` is ever deleted automatically; the archiver logs
  its file count and size when it starts. `pending` is cleared only after
  that succeeded.
- **Failures** (build, verify, commit, free space, an unreadable archive
  before its delete) are counted; the next run waits 1 h, then 2 h, 4 h ...
  up to 24 h. A cancelled run (shutdown) is not a failure.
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
- **Who reads archives:** search (`SearchLogsPage`: sources newest first,
  pages merged by id, so the `before_id` cursor never skips a source that
  can still hold newer matches; a source page cut at the match limit keeps
  everything above its floor), the
  date-range view (`LogRangeByDate`), both exports (`StreamExportLog`,
  `StreamPlainLog`), search context (`LogContext`, crosses file edges) and MCP
  `mud_search` / `mud_get_output_range`. Restore, paging, the game loop and
  everything else read only the main database.
- **Discovery:** the directory is listed per request and intersected with the
  committed list; names prune by date. A deleted file just removes its period,
  silently. A committed file that cannot be read (corrupt, metadata disagrees
  with its name or the committed ids, overlapping) is skipped with one log
  line and retried after 5 minutes (`archiveRetryAfter`), and the reader says
  so: `LogSearchPage.Incomplete` (`incomplete` in the search JSON),
  `LogRangeByDateReport` (`incomplete` in the date view JSON; both show a
  note in Settings -> Logs), `ArchiveReadReport` from the exports and the MCP
  range.
  The .txt and HTML exports end with an "Export incomplete" line (the status
  is sent already when the stream reaches an archive), MCP results end with a
  note.
- **Shrinking the main file:** after the first rotation, the next `Open`
  (before any session connects) runs `PRAGMA auto_vacuum=INCREMENTAL; VACUUM`
  once, if the deletes are finished and the live content is at most 400 MB
  (1.2 GB file with 32 MB live: about 0.6 s), with the pragma and the
  `VACUUM` on one connection. Later rotations free pages with adaptive
  `incremental_vacuum` steps (see above).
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
  - `mapper_format` (TEXT): which ROOM FORMAT this session parses rooms with. Three forms: `NULL` (the default) = the default compiled-in detector (`rmud`); `builtin:<key>` = any registered detector, declarative builtin *or* contributed Go; `db:<id>` = a `mapper_profiles` row. The builtins are deliberately not rows, so they cannot be deleted or corrupted. Parsed by `mapref.ParseFormatRef`, and every write path re-renders the canonical form (`db:7`, never `db:007`) because the delete/re-apply queries match this column by exact string. Replaced the INTEGER FK `mapper_profile_id` in migration `015`; an FK cannot name a format that is not a row. A new session for a host in `mapref`'s host table (`go/internal/mapref/hosts.go`: `alteraeon.com` → `builtin:alter-aeon`) starts with that reference instead of `NULL`, and editing a session onto such a host sets it only while the column is still `NULL` (`storage.SetSessionMapperFormatIfUnset`).
- `profiles`: named configuration profiles; linked to sessions through `session_profiles(order_index)`.
- `mapper_profiles`: room-text-format descriptions for the mapper (`name`, `spec` = `mapper.ProfileSpec` JSON, `version` = spec shape version). **Not** related to `profiles` above despite the word — these describe how to parse a room block (exits regex, block boundaries, left-column strip, header rule). Every write is compile-checked through `mapper.Compile`, so a row here always loads; a session whose profile fails to load falls back to the builtin and says so.
- `map_inhabitants`: normalized NPC/monster/other knowledge scoped to a map set (`name`, `kind`, `look_target`, `look_text`, `note`, `strategy`).
- Canonical directions are `N S E W U D` plus the optional diagonals `NE NW SE
  SW` (in that order everywhere: `edirs`, display `exits`, iteration). The `ch`
  bitmask is `N=1 S=2 E=4 W=8 U=16 D=32`, then `NE=64 NW=128 SE=256 SW=512`; no
  imported `.mm2` sets a diagonal bit, so six-direction values are unchanged.
  `map_edges.dir` holds the same codes. A diagonal is derived only from a
  room's own data (no permissive grid fallback) and is never N-then-E.
- `rooms.mutable_exits`: JSON array of canonical directions (`N/S/E/W/U/D`, diagonals allowed) that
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
- `rooms.vnum` (migration `042`, nullable INTEGER): the server's own room
  number, set only by the kxwt mode of a room format (Alter Aeon,
  `kxwt_rvnum`). Unique per map set where present (partial UNIQUE index
  `idx_rooms_set_vnum ON rooms(map_set_id, vnum) WHERE vnum IS NOT NULL`); any
  number of rooms have none (every text-recorded and imported room). A fork
  copies it. `rooms.kx_area` (the server's area number, indexed where present:
  `idx_rooms_set_kx_area`) keys the zone an area was recorded into: the next
  unknown room of that area goes to the zone holding most rooms of it, so a
  renamed zone keeps receiving its area. `rooms.kx_x`, `kx_y`, `kx_z`,
  `kx_plane` are the coordinates the server reported, kept so a later room of
  the same area is placed relative to one already recorded. None of these is
  part of the fingerprint; undo restores them with the rest of the room row.
- `rooms.kx_xsize`, `rooms.kx_ysize` (migration `042`, nullable): the tile
  size the server reports with the room (`kxwt_rvnum vnum xsize ysize …`;
  8×8 in open country, 1×1 in streets). Positions are tile corners on one fine
  grid, so placement steps in units of the size and only between rooms of the
  same size; NULL reads as 1×1.
- Migration `042` also runs `DELETE FROM history_entries WHERE kind =
  'connect'` (startup commands are no longer history).
- `sessions.show_kxwt` (migration `042`, `0` default): show the server's
  `kxwt…` protocol lines in the game output. Hidden lines are still stored in
  `log_entries`, with a `gag` overlay (`source_type` `kxwt`), so search and
  export find them while the game window and a restore do not show them.
- `room_annotations`: per-map-set overlay keyed by (`map_set_id`, `zone`, `x`, `y`, `l`); a row may name a cell with no room. `dt` marks a death trap; `dt_safe_var` / `dt_safe_value` (migration `040`, both nullable TEXT) make it safe while the session variable equals the value (exact string). A condition exists only with `dt=1` or over a native `rooms.is_dt` room; clearing `dt` clears it. Writes are overlay-only and do not fork a frozen set. Migration `043` adds `strategy` (TEXT NOT NULL '', the player's "what to do in this room") and the bookmark: `favorite` (0/1), `favorite_label` (TEXT, '' shows the room's hint), `favorite_order` (INTEGER, list order ascending, ties by name), with the partial index `idx_room_annotations_favorite` on `map_set_id WHERE favorite = 1` (the bookmark list reads through it; that query has no ORDER BY, which would make SQLite pick the coordinate index — the list is sorted in Go). A row that is no bookmark keeps no label or order (storage clears them). Knowledge search and the bookmark filter fold case in Go (`storage.FoldSearchText`: Unicode lower case, ё as е): SQLite `lower()`/`LIKE` fold only ASCII. `043` is applied idempotently by `ensureRoomKnowledgeColumns` (like `042`).
- `room_inhabitants`: room-specific placements (`zone,x,y,l`, `presence_text`, `resident`). The composite FK keeps the entity in the same map set, but there is intentionally no FK to `rooms`: knowledge can survive a temporary room delete/undo. Writes are overlay-only and do not fork a frozen set or advance `topology_revision`.
  Catalogue search keeps ASCII queries in SQLite. SQLite `NOCASE` is
  ASCII-only, so non-ASCII queries stream the ordered compact projection through
  Go's Unicode case folder and stop at `limit+1` matches. A no-match search is
  linear in catalogue size, but memory remains bounded by the result limit.
- `trigger_rules`: triggers with `command`, `enabled`, optional buffer routing.
  - `pattern` is the text exactly as the user wrote it; `pattern_syntax`
    (migration `038`, `CHECK IN ('regex','pattern')`, default `regex`) says how
    to read it: a Go regexp, or a simple `%1` pattern translated to a regexp
    only when the VM compiles its matchers (`go/internal/rulepattern`). Rows
    from before `038` are `regex`. Never infer the syntax from the text.
  - `priority` (migration `039`, INTEGER NOT NULL DEFAULT 5): lower is checked
    first (JMC); the VM orders by `priority`, then profile layer, then
    `position`.
- `highlight_rules`, `substitute_rules` (substitutions and gags, `is_gag`):
  the same `pattern` + `pattern_syntax` pair as `trigger_rules`, no priority.
  A console `#highlight`/`#sub`/`#gag` replaces the row with the same
  `pattern` **and** `pattern_syntax`, so the same text in both syntaxes is two
  rows.
- `alias_rules`: command templates by profile (`template`, `group_name`, `enabled`).
- `hotkey_rules`: key shortcut bindings, including mobile layout fields (`mobile_row`, `mobile_order`).
- `variables`: runtime session variables keyed by (`session_id`, `scope`, `key`).
- `profile_variables`: profile-level variable definitions (`default_value`, `description`).
- `timers` and `timer_subscriptions`: runtime timer state and per-second command hooks.
- `profile_timers` and `profile_timer_subscriptions`: profile-level timer defaults and hooks.
- `history_entries`: command/input history by session/client and `kind`.
  Connect-sourced commands (the session's startup commands, which may carry
  a password, and the client's own `set kxwt on`) are never stored; migration
  `042` deletes the rows with kind `connect` kept before.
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
