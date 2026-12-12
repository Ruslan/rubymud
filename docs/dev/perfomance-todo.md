# Performance And Reliability Todo

This document tracks issues that were not fully resolved by the current server-side fix for WebSocket broadcast hangs.

## 1. Per-client WebSocket write queue — done

Each WebSocket connection owns a `session.Outbox` (`go/internal/session/outbox.go`),
created in `handleWebSocket` (`go/internal/web/server.go`). Session broadcasts,
app-level listener events, and the handler's own replies and restore all call
its `Send`, which encodes the message and appends it to a bounded queue without
waiting; one writer goroutine per connection does every frame write with a 10s
deadline, so per-connection order is the order of `Send` calls. The queue is
bounded three ways, with the reasoning in the comments there:
`DefaultOutboxLimit` = 4096 messages, `DefaultOutboxMaxBytes` = 16 MiB of
encoded JSON, and `DefaultOutboxMaxAge` = 30s for the oldest waiting message.
Crossing a bound, a write error or a write deadline closes that socket and
detaches the client at once; it reconnects and restores history from SQLite.
The handler reads the next client request only while that client's backlog is
under 64 messages and 1 MiB (`Outbox.WaitBelow`), so a client that stops
reading cannot make the server run restores for it without end.
`broadcastMsg` never waits on a socket, so one stalled client no longer delays
the MUD read loop or the other clients. Tests: `go/internal/session/outbox_test.go`
and `go/internal/web/ws_slow_client_test.go` (real WebSocket endpoint).

## 2. VM reload synchronization

Current state:

- `NotifySettingsChanged` calls `s.vm.ReloadFromStore()`.
- The read loop concurrently calls `CheckGag`, `MatchTriggers`, `ApplySubsAndCollectOverlays`, `ApplyHighlights`, and `ApplyEffects`.
- VM currently has no internal mutex, so data races are possible when reload and MUD-line processing run at the same time.

What to do:

- Add synchronization inside VM: use `sync.RWMutex` around rules, variables, and compiled caches.
- Reload should acquire the write lock.
- VM runtime methods should acquire the read lock.
- After that, run `go test -race ./...`.

Expected result:

- UI setting changes can be applied without race risk against live processing of incoming MUD traffic.

## 3. Panic recovery while locks are held

Current state:

- Background goroutines are protected via `recoverGoroutine`.
- On panic, `s.Close()` is called.
- If panic happens in code that already holds `s.mu`, `Close()` can block on the same mutex.

What to do:

- Review critical sections for potential `panic` while holding `s.mu`.
- Minimize the amount of code under `s.mu` and avoid calling external operations while locked.
- Consider a separate safe-close path for panic recovery that does not require immediately acquiring `s.mu`, or closes `done/conn` via an idempotent atomic mechanism.
- Add a test/stress test for panic in the read loop and timer loop.

Expected result:

- Panic recovery reliably transitions the session into a closed state and does not hang on a lock.

## 4. Additional diagnostics

What to do:

- Add metrics or structured logs for:
  - WS write duration per client;
  - detach count by write error;
  - per-client backlog (`Outbox.Backlog`);
  - DB write duration in the read loop;
  - VM reload duration.
- Add a health/debug endpoint for active sessions:
  - read loop status;
  - number of clients;
  - timestamp of the last MUD packet;
  - timestamp of the last successful WS broadcast.

Expected result:

- If the server looks "alive" again but stops sending data, it should be possible to quickly identify exactly where the pipeline is stuck.
