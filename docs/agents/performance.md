# Performance & Batching Guide

Use this when you need to understand how the system maintains low latency and high throughput during intense game activity.

## Low Latency Philosophy
MUDs are real-time games. Every millisecond counts, especially in combat. The system is designed to minimize the "time-to-glass" for every character received from the server.

## Backend Batching
To avoid overwhelming the WebSocket and the browser's DOM during high-frequency output, the Go backend implements **batching**:
- **Logic**: Located in `go/internal/session/session.go`.
- **Thresholds**: Small groups of lines are collected over a very short window (milliseconds) and sent as a single `batch` message.
- **Latency Tracking**: The system tracks "batch latency" to ensure that the batching itself doesn't introduce perceptible delay.
- **Command latency**: a command line (typed, key, button, timer, Lua `send()`, MCP) whose way from arrival to the MUD socket takes 50 ms or more is logged as `[latency] command source=… writes=… total=… to_first_write=…` with the time of each stage: `vm` (aliases, Lua aliases), `local` (#exec/#webfetch/#lua), `echo`, `history`, `dt_guard`, `hint` (command-hint anchor and overlay), `mapper`, `io_wait` (the socket gate held by a map scan or route write) and `write` (`session/command_latency.go`). Received lines have `[latency] line`, the browser flush `[latency] ws_flush`.

## SQLite Write Path
- `processLine` appends every game line in its own `BEGIN IMMEDIATE` transaction, and the commit finishes before the line is shown, so a crash of mudhost never loses a line already on screen. Keep it that way: no batching across lines.
- With `synchronous=NORMAL` in WAL mode a commit is not fsynced: it survives a process crash, but a power loss or OS crash can roll back the last commits that no checkpoint has synced yet (normally under about a second with the background checkpointer below). The database stays consistent; only that tail can be lost.
- Per-connection PRAGMAs (`synchronous=NORMAL`, `foreign_keys=ON`, the `wal_autocheckpoint` fallback) are driver `_pragma` DSN parameters (`storage.withConnectionPragmas`), because `database/sql` opens extra connections whenever callers overlap. A `db.Exec("PRAGMA ...")` reaches one connection only.
- A disk-backed `Store` checkpoints the WAL from its own goroutine once a second (`PRAGMA wal_checkpoint(PASSIVE)`); commits only checkpoint past 10000 WAL pages. The checkpoint's fsync used to stall the game line that crossed 1000 pages. Moving it changes no durability guarantee; a checkpoint with frames to copy syncs the WAL, which keeps the power-loss window above short.
- There is no `ANALYZE` data, so the planner guesses. Check hot queries with `EXPLAIN QUERY PLAN` on a large copy; a unary `+column` keeps a weak predicate out of index selection (see `displayOverlaysSQL`).
- Every command except a trigger's or a map walk's (typed, MCP, hotkey, button, timer, Lua `send()`) looks up its command-hint anchor (`LatestCommandHintAnchor`) before it is written to the MUD, so that lookup is on the command latency path. After a log rotation it excludes archived ids with `+id > floor`: as a plain `id > floor` (a rowid range) the planner sorted every line of the session since the rotation, about 600 ms per command on a 311k-line session (`TestCommandHintAnchorAfterARotationNeedsNoSort`, `BenchmarkCommandHintAnchorAfterRotation`). ANALYZE data does not change that choice, and it is not adopted: it made search slower.
- Main-database reads after a rotation choose the floor's form per query. Time-ordered reads (date pages, plain download, `mud_lua_test` replay) use `logSource.mainFilter`, `+id > ?`, so the floor cannot pull them onto a rowid range and a sort; a query with an id bound of its own folds the floor into it (`logSource.lowerIDBound`; `max(walk.id, floor)` in the search context walk), since two lower bounds on id let SQLite range on one and filter the other with the same plan text. Reads in id order or in no order with no other id bound (the search scans, the export) use `logSource.mainRangeFilter`, a plain `id > ?` they range on; under `+id` they read the whole session index. Guards: `TestTimeOrderedReadsAfterARotationNeedNoSort`, `TestIDBoundedReadsFoldTheFloorIntoTheirLowerBound`, `TestSearchAndExportRangeOnTheFloor`.
- A room shift («Удлинить проход» / «Сдвинуть…», `storage.TopoShiftRooms`) plans and runs its death-trap guard check outside any write transaction: `prepareShift` reads the zone on a read snapshot and judges the zone after the shift built in memory (`shiftAfterState`, held to the written rows by `TestShiftAfterStateMatchesTheWrite`). A preview takes no write lock at all; a write's `BEGIN IMMEDIATE` only re-reads the zone, applies the plan when the zone is exactly the one judged (else plans again) and writes the rows (`TestShiftGuardCheckHoldsNoWriteLock`).
- The tracker index is rebuilt from SQLite after every topology write. Room fingerprints are memoized across rebuilds (`mapper.fingerprintMemo`); the remaining cost is reading the rooms and edges.

## Benchmarks
- `make bench`: Go benchmarks of the storage/mapper hot paths (append, command-hint anchor, restore, paging, log search, index rebuild, zone load, room search, route) on a generated database (`go/internal/perfgen`, invented text only). `PERF_LOG_LINES` sizes the log.
- `make perf-map-render`: map canvas zone-switch and pan/zoom frame timings plus long tasks in headless Chromium, against a throwaway `bin/mudhost` serving a generated database (`scripts/perf/map_render`). `scripts/perf/map_render_bench.mjs <url>` can also be pointed at a stand on a database copy (never the live service).

## Profiling
- `mudhost --pprof 127.0.0.1:6060` serves `net/http/pprof` on its own listener and mux (off by default): loopback only, Host-checked. Only a loopback address is accepted (127.0.0.1, ::1 or localhost); `:6060`, `0.0.0.0` or a LAN address is refused at startup, since the pages have no authentication and goroutine stacks show command text. A request whose Host is not a loopback name on that port gets 421, as on the game's web server (DNS rebinding), and `/debug/pprof/cmdline` is not served (it would show an `--mcp-token` flag). The package's init also registers the pages on `http.DefaultServeMux`, which nothing serves (`TestGameServerDoesNotServeDefaultServeMux`).
- CPU profile while reproducing a slow path: `go tool pprof -http :0 'http://127.0.0.1:6060/debug/pprof/profile?seconds=20'`; blocked goroutines: `curl 'http://127.0.0.1:6060/debug/pprof/goroutine?debug=2'`; execution trace: `curl -o trace.out 'http://127.0.0.1:6060/debug/pprof/trace?seconds=5'` then `go tool trace trace.out`.
- Profile a throwaway instance on a database copy (`docs/agents/testing.md`), not the live service.

## UI Performance
- **DOM Pruning**: The UI maintains a maximum number of rendered lines (e.g., 5000). When this limit is reached, it prunes the oldest lines to keep the DOM light and responsive.
- **Direct DOM Updates**: The main log renderer uses Vanilla TS and direct DOM manipulation instead of a reactive framework to ensure maximum speed.

## Network
- **Keep-alive**: 30s TCP keep-alives to prevent silent connection drops.
- **WebSocket Auth**: Minimal overhead token-based authentication.
