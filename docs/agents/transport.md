# Transport Layer Guide

Use this when you need to understand how `rubymud` communicates with MUD servers and browser clients, including protocols, compression, and session lifecycle.

## 1. MUD Transport (Backend to MUD)

- **Protocol**: Standard TCP with a Telnet state machine implementation.
- **Location**: `go/internal/session/telnet.go` and `io.go`.

### Telnet & MCCP
- **Telnet Implementation**: A custom state machine handles IAC (Interpret As Command) sequences, SB (Subnegotiation), and GA (Go Ahead).
- **MCCP2 (MUD Client Compression Protocol)**: Supports zlib-based compression. When the MUD server sends the MCCP2 subnegotiation, the engine transparently switches to decompressing the stream using `compress/zlib`.
- **Charset**: Normalization of incoming text is handled at the transport edge.

### Connection Lifecycle
- **Keep-alive**: Dialers use a 30-second TCP Keep-alive.
- **Persistence**: Connection parameters (host, port) are stored in the `sessions` table.

## 2. Web Transport (Backend to Browser)

- **Protocol**: WebSockets (via Gorilla WebSocket).
- **Location**: `go/internal/web/server.go`.

### Authentication
- **Token Protection**: Every WebSocket and API request must include a valid session token.
- **Token Delivery**: The token is either sent in the `X-Session-Token` header or as a `token` query parameter.
- **Browser hand-off**: a same-origin URL the desktop app sends to the system
  browser (`POST /api/desktop/open`, target `browser`) never keeps `token`; an
  `/api/` URL gets `dl=<nonce>` instead, good for one GET of exactly that path
  and query within 60s (`go/internal/web/download_links.go`).
- **Storage**: The token is generated on the first run and stored in the `settings` table of the database.
- **Web Access**: A first run binds `127.0.0.1:8080` with browser Basic Auth
  disabled. App Settings stores credentials as a bcrypt hash and the desired
  next-start listener. Network access can be saved only while Web Access is
  active; listener changes require a restart and cannot remove protection until
  both current and saved listeners are loopback. `MUDHOST_BASIC_AUTH_USER` and
  `MUDHOST_BASIC_AUTH_PASS` are a paired credential override, but do not lock
  repair of the saved listener. `--listen` owns the running address only.
  Browser Basic Auth over a network listener requires a TLS reverse proxy:
  plain HTTP exposes the password.
- **Host guard (DNS rebinding)**: while the bound listener is loopback and the
  Basic Auth gate is off (the desktop app; `mudhost` without Web Access), every
  request whose `Host` is not a loopback IP literal, `localhost` or `[::1]` on
  the listening port gets `421` before any handler (`go/internal/web/host_guard.go`).
  With Web Access on (every network listener, and a TLS proxy in front of a
  loopback listener) the guard stands aside: a rebinding page has no Basic Auth
  credentials. `/mcp` with a bearer token likewise keeps only its own guard.
- **MCP Separation**: Exact path `/mcp` bypasses browser Basic Auth and uses its
  own Bearer credential. Public PWA assets also bypass Basic Auth; application
  HTML, API routes, and WebSocket upgrades do not.

### Message Format
- **Outgoing (Server -> Client)**: JSON objects with a `type` field (e.g., `log`, `status`, `tick`, `variables`).
- **Incoming (Client -> Server)**: JSON objects with a `method` field (e.g., `command`, `history`, `toggle_group`).

## 3. Session & Client Management

- **Manager**: `go/internal/session/manager.go` tracks all active MUD sessions.
- **Multi-client Support**: Multiple browser clients can attach to the same MUD session. The backend broadcasts logs to all attached clients.
- **Per-connection outbox**: every frame to one WebSocket goes through its `session.Outbox` (`go/internal/session/outbox.go`): `Send` only queues and one writer goroutine per connection writes with a 10s deadline. The queue is bounded by messages (`DefaultOutboxLimit`, 4096), encoded bytes (`DefaultOutboxMaxBytes`, 16 MiB) and the age of the oldest waiting message (`DefaultOutboxMaxAge`, 30s); crossing one, or a failed write, closes that socket and detaches it, and the tab reconnects and restores. The handler reads a client's next request only once its backlog is small (`Outbox.WaitBelow`), so a client that stops reading cannot pile up restores. Never write to the socket directly, and never block inside a send passed to `AttachClient`/`AddListener`: it runs on the MUD read loop.
- **App events without a connection**: A tab keeps its WebSocket open while its session is disconnected (never connected, or closed). App-level events (`map_sets_changed`, including a switch of that session's active map set, `app_language_changed` and `update_notice`) still reach it through a per-socket listener in `session.Manager` (`go/internal/session/listeners.go`); a tab attached to a live session gets them through the session only, so each tab receives each event once.
- **Restore Logic**: When a browser client connects, the server performs a "restore" process, sending the most recent N lines of history from SQLite to the client so the UI can rebuild its buffer.
- **Batching**: To improve performance during high-frequency output (e.g., combat), the server batches log entries and sends them as a single WebSocket message.
