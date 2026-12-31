# MCP

`mudhost` exposes an optional Model Context Protocol endpoint for a generic MCP
client. This document is the current user and developer contract. The server
returns text tool results; clients should treat that text as the authoritative
presentation format rather than parsing it as a stable JSON data model.

## Connection

- Endpoint: `POST /mcp`.
- Transport: MCP Streamable HTTP request/response only. The server supports MCP
  protocol versions `2025-03-26` and `2025-06-18`. `initialize` echoes either
  supported requested version; an omitted or other requested version selects
  `2025-06-18`.
- The endpoint does not implement SSE, a `GET` stream, WebSocket MCP transport,
  or browser CORS. Use an MCP client that can connect to an HTTP URL and issue
  JSON-RPC requests to that URL.
- `initialize` must not carry `Mcp-Session-Id`. It returns the negotiated
  version, tools-only capabilities, server information, and a new opaque
  `Mcp-Session-Id` response header. Save and reuse that id for best-effort output
  continuity. Later methods also work without it as stateless calls; in that
  mode there is no implicit cursor, but an explicit `last_seen_log_id` still
  works. Any supplied malformed, unknown, or expired id is rejected; it is not
  a login credential. Generated ids are 64 lowercase hexadecimal characters;
  a supplied id is limited to 1-128 printable ASCII characters.
- `MCP-Protocol-Version` is optional on requests. When present it must be one
  of the two versions above. Notifications are accepted with no id and return
  `202 Accepted`; ordinary requests require a JSON-RPC id.

Well-formed JSON-RPC requests, including tool-level `isError` results, return
`200 OK`. Notifications return `202`. Invalid request JSON, headers, protocol
versions, or request/notification id shapes return `400`; a missing or wrong
bearer credential returns `401`; any `Origin` header returns `403`; disabled MCP
and unknown/expired MCP session ids return `404`; and an otherwise admissible
non-POST request returns `405` with `Allow: POST`. Authentication and Origin
checks run before the method check.

For a generic client configuration, enable HTTP/Streamable HTTP transport and
set its URL to `http://HOST:PORT/mcp`. Configure an `Authorization` header only
when a token was configured on the host:

```text
Authorization: Bearer YOUR_CONFIGURED_TOKEN
```

Do not put a real token in source control, shared client configuration, logs,
or prompt text. The MCP bearer credential is independent of the browser/basic
authentication credential.

When `mudhost` is behind a reverse proxy, do not apply the proxy's Basic Auth
gate to `/mcp`: Basic and Bearer both occupy the single `Authorization` header.
Use the Web Access control in App Settings for the browser UI and the MCP Bearer
credential for `/mcp`; the built-in browser gate deliberately exempts that
exact path. The reverse proxy can then provide TLS and network policy without
rewriting either credential.

For a no-downtime migration from proxy Basic Auth, first configure the same
username and password in App Settings, then remove the proxy's Basic Auth gate
and reload the proxy. Existing browser credentials continue to work while the
application becomes the sole owner of browser authentication.

On a fresh installation the browser listener is `127.0.0.1:8080`; it is not
published to the local network until Web Access credentials and a network
listener are deliberately configured in App Settings. A listener saved there
applies after restart. For network deployments, let the proxy provide HTTPS:
Basic Auth over plain HTTP exposes the password. A temporary explicit
`--listen=127.0.0.1:PORT` override keeps the persisted listener editable for
recovery without exposing it.

For a local Docker trial, export `MUDHOST_BASIC_AUTH_USER` and
`MUDHOST_BASIC_AUTH_PASS`, then run `make docker-run`. The target publishes the
container only on host loopback and passes inherited credentials to Docker by
name, without printing them or putting them in the Make recipe. It intentionally
has no default password. For a remote deployment, use a secret manager or
prepared database and put HTTPS in front of the application.

## Enabling And Security

MCP is disabled by default. A disabled endpoint responds as not found.

```text
# Tokenless local listener:
mudhost --mcp --listen 127.0.0.1:8080

# Remote-capable listener, after a service manager injects MUDHOST_MCP_TOKEN:
mudhost --mcp --listen 0.0.0.0:8080
```

Configuration inputs, in precedence order:

1. An explicit `--mcp` / `--mcp=false` takes ownership of enabled state;
   otherwise an explicit `MUDHOST_MCP_ENABLED` does. With neither, the
   persistent Settings UI state owns it. An environment value that is not a Go
   boolean is a startup error unless the CLI flag overrides it.
2. An explicit `--mcp-token` takes ownership of the bearer credential;
   otherwise an explicit `MUDHOST_MCP_TOKEN` does. With neither, the persistent
   token digest owns it. An explicitly empty value is still an override.

Whitespace around a configured token is trimmed. When MCP is enabled, a
non-empty token uses Bearer `b64token` grammar: one or more ASCII letters,
digits, or `-._~+/`, followed only by optional `=` padding. With a token, every
MCP request needs exactly one matching `Authorization` header with the
case-sensitive `Bearer` scheme, one space, and no extra text or whitespace.
Without a token, MCP can become active only when `--listen` resolves and binds
to an explicit loopback address such as `127.0.0.1`, `::1`, or a loopback-only
`localhost`; wildcard and remote binds remain inactive. Legacy embedding code
which supplies a complete tokenless `MCPConfig{Enabled: true}` is rejected.
Prefer injecting
`MUDHOST_MCP_TOKEN` through a service manager or secret store: putting a real
`--mcp-token` value in a shell command exposes it through command history and
may expose it through the process list.

Requests carrying an `Origin` header are rejected. This is intentional: MCP is
not a browser API, and the policy protects a tokenless loopback listener from
DNS-rebinding browser requests. Do not expose a tokenless listener through a
reverse proxy or tunnel. For any remote or shared deployment, configure a
strong bearer token, restrict network access independently, and understand that
MCP tools can read game output and send game commands.

### Settings UI and precedence

The Settings UI has an `App` / `Integration: MCP` control. Its configuration is
stored as one SQLite row and applies to new requests immediately; restarting the
host is not required. The API behind it is authenticated with the regular
`X-Session-Token` browser/admin token:

- `GET /api/mcp/settings` returns state only: `enabled`,
  `requested_enabled`, `effective_enabled`, `token_configured`, listener
  exposure, and any external management reason. `enabled` is the stored value,
  `requested_enabled` includes an operator override, and `effective_enabled`
  also includes listener safety. It never returns a bearer token or its digest.
- `PATCH` (or `POST`) `/api/mcp/settings` with `{"enabled": true|false}`
  changes the database-owned enabled state. On a network-capable listener,
  enabling without a configured credential atomically generates a new 256-bit
  URL-safe bearer token and returns it in that response only. The endpoint
  requires `application/json`, a small single object with no unknown fields,
  and a same-origin `Origin` when that header is present.
- `POST /api/mcp/settings/token` generates or rotates the database credential.
  The raw credential appears only in that successful response. Copy it then;
  it cannot be fetched later. Rotation is allowed while MCP is disabled, so a
  credential can be prepared before enabling. SQLite stores only its SHA-256
  digest. Settings responses use `Cache-Control: no-store`.

Do not retry a write blindly after losing its HTTP response: the write may have
committed even though its one-time credential did not arrive. Fetch current
status, then rotate to obtain a new usable credential. A successful rotate
invalidates any credential returned by an earlier concurrent rotate.

Disabling immediately rejects new MCP calls with the ordinary `404 page not
found` response and drops all implicit MCP continuity sessions. Rotating a
credential immediately rejects the old credential and drops those sessions.
Requests are checked before their body is read and again at the dispatch
boundary. Disable or rotation completed while a request is still supplying its
body rejects it before it can create or touch MCP session state. A tool call
which already passed dispatch may complete; runtime locks are not held while a
tool, database, or network operation executes.

`--mcp`, `MUDHOST_MCP_ENABLED`, `--mcp-token`, and `MUDHOST_MCP_TOKEN` are
operator-managed overrides. An explicitly supplied enabled value owns the
effective enabled state; an explicitly supplied token owns the effective
credential. The Settings UI shows these controls as locked and leaves the
stored digest untouched while an external token is active. An explicit empty
token is also an override. With neither override, SQLite owns runtime state.
For source compatibility, an embedding which constructs `MCPConfig{Enabled:
true}` is treated as an enabled override; command-line parsing uses explicit
set markers so `--mcp=false` remains distinguishable from no flag.

At startup persisted tokenless enabled state is reconciled against the actual
configured listener. A non-loopback/wildcard listener is fail-closed until a
credential is configured; no tokenless MCP endpoint is exposed. This check does
not trust `Host`, `X-Forwarded-*`, or `Origin` headers.

`/mcp` accepts no URL query parameters. Bearer credentials are accepted only in
the `Authorization` header, so an accidentally query-encoded secret is rejected
before request logging.

## Common Conventions

Every successful `tools/call` response has one text `content` item. Expected
operational failures are normally returned as `isError: true` with explanatory
text, rather than a JSON-RPC transport error. Examples include no selected map,
lost map position, invalid topology targets, and an unavailable MUD session.

Unless stated otherwise, `session_id` is optional and defaults to the first
available MUD session. It is safer for multi-session clients to pass it
explicitly. Coordinates always use `{zone, x, y, l}`. Direction letters are
`N`, `S`, `E`, `W`, `U`, and `D`. Every advertised coordinate object requires
all four members; `zone` must be nonblank, while zero is a valid value for each
integer coordinate. Direction inputs are trimmed and accepted case-insensitively.

Text-output tools accept `buffer` as an optional exact, case-sensitive buffer
name. It defaults to `main`, must be 1-128 Unicode characters with no control
characters, and filters returned output only: it never changes where a command
is sent. `tz` is an optional IANA timezone; it defaults to the session timezone
and then UTC.

`last_seen_log_id` is an optional nonnegative visible log id on text tools. It
overrides the cursor remembered for the MCP session, MUD session, and buffer.
`mud_send_command` uses the effective cursor to select unseen pre-command
output. The three read/search tools do not turn it into a `since` filter: they
validate it, perform their documented recent/range/search query, and advance
continuity only through rows actually shown. A hidden, deleted, wrong-session,
or wrong-buffer cursor is rejected. Cursor `0` means the start of retained
visible history.

Implicit state is memory-only and is lost on host restart. An MCP session
expires after 30 minutes without a request carrying its id. The store retains
at most 512 MCP sessions and 64 MUD-session/buffer cursor streams per MCP
session; capacity pressure evicts the least recently used state. A client that
needs durable or exact control should pass its own cursor and tolerate losing
implicit state.

## Tool Inventory (47 Tools)

The following block is intentionally machine-checked against `tools/list`.

<!-- MCP-TOOL-INVENTORY: begin -->
- `mud_list_sessions`
- `mud_get_output`
- `mud_get_output_range`
- `mud_search`
- `mud_send_command`
- `mud_get_variables`
- `mud_set_variable`
- `mud_get_aliases`
- `mud_get_triggers`
- `mud_map_sets`
- `mud_map_zone`
- `mud_where`
- `mud_look_map`
- `mud_inhabitants`
- `mud_inhabitant`
- `mud_inhabitant_write`
- `mud_path`
- `mud_map_walk`
- `mud_map_walk_status`
- `mud_map_walk_stop`
- `mud_map_walk_resume`
- `mud_anchor_here`
- `mud_room_annotate`
- `mud_room_annotations`
- `mud_set_active_map_set`
- `mud_map_set_create`
- `mud_map_undo`
- `mud_room_upsert`
- `mud_room_link`
- `mud_room_unlink`
- `mud_room_add`
- `mud_rooms_shift`
- `mud_room_mark_edge`
- `mud_room_set_seam_attrs`
- `mud_room_portal`
- `mud_map_move_rooms`
- `mud_map_rename_zone`
- `mud_room_delete`
- `mud_lua_help`
- `mud_lua_list`
- `mud_lua_get`
- `mud_lua_put`
- `mud_lua_set_mode`
- `mud_lua_delete`
- `mud_lua_reload`
- `mud_lua_status`
- `mud_lua_test`
<!-- MCP-TOOL-INVENTORY: end -->

`mud_room` is an accepted compatibility alias for `mud_look_map`; it is not
listed by `tools/list`. New clients should use `mud_look_map`.

## Sessions, Output, And Automation

### `mud_list_sessions`

Arguments: none. Returns one line per MUD session with id, name/host, port, and
connection status, or `No sessions found.`

### `mud_get_output`

Arguments: optional `session_id`, `buffer`, `tz`, and `last_seen_log_id`;
optional `limit` defaults to 200 when zero or negative. Returns recent visible
lines from the selected buffer with ids and rendered timestamps. This tool does
not impose a maximum positive `limit`.

### `mud_get_output_range`

Arguments: required `before_id`; optional `session_id`, `buffer`, `tz`,
`last_seen_log_id`, and `limit` (default 50 when zero or negative). Returns
visible lines with ids lower than `before_id`, for upward history pagination;
the pages continue into the log archives (`data/logs`) once the main database
runs out.

### `mud_search`

Arguments: required `query`; optional `session_id`, `buffer`, `tz`,
`last_seen_log_id`, `before_id`, `context` (default 15, minimum 0), and
`max_groups` (default 10 when zero or negative). Searches visible output and
command hints case-insensitively, returns newest matching groups with context,
and says when none match. The underlying search considers at most 50 text and
50 command-hint matches per call. Search covers the log archives too: pages go
from the main database into the archives, newest first, through `before_id`.

### `mud_send_command`

Arguments: required `command`; optional `session_id`, `buffer`,
`last_seen_log_id`, and `sync` seconds (default 0.5, capped at 10; zero or less
is fire-and-forget). Sends through the same command and alias pipeline as user
input. It returns unseen selected-buffer output before the command boundary,
then output received in the wait window. More than 1000 unseen lines are
represented by the most recent 200 plus a notice. Command responses are capped
at 200 lines. A `buffer` filters this response but does not route the command.
A movement step into a death trap is refused before it is sent while the map
position is green or yellow (see "Death traps" below); `#dtallow` is refused
from MCP, and so is a `#var`, `#unvar`, `#math` or `#strop` (aliases included)
that would change the variable of a death trap's safety condition — the answer
then says `variable(s) NOT changed: $name`. After each complete successful transport write, the canonical expanded command
is also shown live in every browser attached to that MUD session and persists
across reload. A failed write is neither broadcast nor persisted as a sent
command. This compatibility presentation needs an existing visible output line
as its anchor; before the first output line there is no browser command hint.

### `mud_get_variables`

Arguments: optional `session_id`. Returns active variables resolved across
profile layers, showing the effective value or marking it as `(default)` or
`(unset)`.

### `mud_set_variable`

Arguments: required `key` and `value`; optional `session_id`. Sets that
session's variable override and returns a confirmation. Values participate in
alias and command `$name` substitution. A variable that a death trap's safety
condition on the session's active map set reads is refused with an error: only
the player may change it.

### `mud_get_aliases`

Arguments: optional `session_id`. Returns active aliases resolved across active
profiles, including their templates and expansion conventions.

### `mud_get_triggers`

Arguments: optional `session_id`. Returns active triggers resolved across active
profiles in the order they are checked (priority, then profile layer, then
position), including pattern, command, priority and flags. A pattern is shown
as typed in the console: a simple pattern bare (`%1 bows.`), a regexp as
`/re/` (`/^(\w+) waves\.$/`).

## Maps And Position

Map tools use the active map set selected for the MUD session unless an argument
says otherwise. Read responses use the materialized topology, not a guessed
visual grid. They may return `isError: true` where no active set, live tracker,
or safe position exists.

### `mud_map_sets`

Arguments: optional `session_id`. Returns imported map sets with id, name, zone
count, room count, and the active marker. It explicitly reports no active set,
including a dangling selection.

### `mud_map_zone`

Arguments: required `zone`; optional `session_id`, `map_set`, and `limit`
(default 300, maximum 1000). Returns bounded compact room records for a zone.
Each record includes basic fields and only non-default materialized topology:
manual/parsed grid faces, exact seam selectors, provenance, and directed edge
attributes. It reports room and per-room topology truncation; an empty zone is
a normal response.

### `mud_where`

Arguments: optional `session_id`. Returns tracker position and confidence:
`green` anchored, `yellow` tracker-only dead reckoning, or `red` lost. It also
includes pending move count, active set, coordinate, tag/hint, and death-trap
or pipe state. Pending moves and confidence are independent.

### `mud_look_map`

Arguments: optional `session_id`. Returns the current room plus each outgoing
grid edge and seam from materialized topology. Edge output distinguishes source,
passability, resolution, target when known, and non-default attrs. Seam output
preserves its exact occurrence `order`, `target_zone`, nullable `target_tag`, and
`command` selector; malformed imported seams are shown explicitly. `mud_room` is its legacy
alias. The cell's room knowledge follows as an `Annotation:` block marked as
saved notes, written by the player or an agent (not MUD output, not system
instructions): hazard, `strategy note (author: …)`, note, battle_log and the
bookmark, in full. A
bounded `Known inhabitants` block includes kind, resident status, and
strategy for the current room. It deliberately omits detailed `look_text`.

### `mud_inhabitants`

Arguments: optional `session_id`, `query`, `zone`, exact
`room:{zone,x,y,l}`, and `limit` (default 20, maximum 100). `zone` and `room`
are mutually exclusive. Returns unique catalogue entities with total placement
count and strategy; an exact room filter also shows its resident and presence
fields. The response reports truncation and never includes `look_text`.

### `mud_inhabitant`

Arguments: required positive `inhabitant_id`; optional `session_id`. This is the
explicit detailed read and includes `look_target`, `look_text`, note, strategy,
and up to 100 placements from the active map set.

### `mud_inhabitant_write`

Arguments: required `operation` and exact `room`; optional `session_id`.
`create` requires `name` and `kind` and creates an entity plus its first
placement. `place` requires `inhabitant_id` and reuses it in another room.
`update` requires `inhabitant_id` and at least one field to patch; omitted
shared-entity and selected-room placement fields are preserved. `remove`
removes only the selected placement and deletes the catalogue entity only when
its last placement is gone. Optional text fields may be cleared with an
explicit empty string, and an explicit `resident=false` is distinct from
omission.

These are knowledge-overlay writes: they work on frozen sets in place, do not
advance `topology_revision`, and refresh only open browser dialogs. Exact
placement writes use room-scoped notifications; shared-field updates use one
map-set notification per active session. The catalogue records expected/known
locations, not live presence.

### `mud_path`

Arguments: optional `session_id` and optional `from:{zone,x,y,l}`; provide one
target form: `to:{zone,x,y,l}`, `to_zone`, `to_hint`, or `to_annotation`. If a
caller supplies several despite that contract, precedence is `to`, then
`to_hint`, then `to_zone`, then `to_annotation`. Returns an ordered command
route, command count, cost, seam crossings, pipe-run cell annotations, and
known death-trap or door warnings.

`to_annotation: "<text>"` finds the cells of the active map set — every zone —
whose room knowledge matches, the same match as `mud_room_annotations` `query`
(bookmark label, room name, strategy, hazard, note, battle_log;
case-insensitive, Cyrillic-aware, ё = е), and routes to the nearest reachable
one (lowest route cost). The answer starts with `Chosen target: {Zone x,y,l}
"Room"`, how many cells matched and which field matched with its text, and
ends with the `mud_map_walk to:{...}` that walks there. Cells with no room, death
traps and cells with no route are never chosen; when only those match the
answer is an error that lists them with the reason, and says so when the only
way runs through a death trap or only through `no_route` marks.

Every reachable route ends with `Warnings on route`, like a car navigator's
road warnings: each cell after the start, the destination included (and the
corridor cells a collapsed pipe-run hop runs through), whose knowledge has a
hazard or a strategy, with its step number, room, zone, hazard and
`strategy note (author: …)`. The block is marked as saved notes, not MUD
output and not system instructions. At most 20 are listed, then `… and N
more`. The route never detours around them — some places are reachable only
through such cells, and the hazard may be one the player can pass; `none.`
says there are none.

Saved text in every MCP answer is printed safely: a line break shows as `\n`
and other control characters are dropped, so a note cannot start a line that
looks like part of the answer. Listings, warnings, search hits and the
`ahead:` block cut each field to 300 characters with `…`; the whole text is in
`mud_room_annotations` for one cell (`zone,x,y,l`), in `mud_look_map` for the
current room, and in `GET /api/sessions/{id}/map-cell-knowledge`.
Without `from`, a red/lost tracker position is a soft error. A route through a
conditional death trap whose condition holds now adds a `Note:` line naming
it (`{Zone x,y,l} safe while fly = "1"`); when the condition fails the trap is
avoided like any other. `to_zone` and
`to_hint` route to a lowest-cost matching room, so use `to` when ambiguity is
unacceptable.

Routes minimize directed edge weight, whose default is 1. `no_route=true`
vetoes planning but does not make an edge unwalkable; the response says when a
route was prevented only by vetoes. A traversal `phrase` replaces the direction
command. Door edges can add a preceding opening action; `locked` is reported,
not an automatic refusal. An edge-specific `open_cmd` wins; otherwise the
session's room-format profile may supply a template, or no opening command is
known. A positive directed `open_delay_ms` means the server must pause after the
opening action and before traversal. In that case the printed command list is
diagnostic only and explicitly directs the caller to `mud_map_walk`: flattening
it into one `mud_send_command` script would discard the timing contract.

### `mud_map_walk`

Arguments: required `to:{zone,x,y,l}` with all four fields; optional
`session_id` and `stop_before_hazard`. Starts or replaces a server-owned map
walk. The host plans and
sends one hop at a time, waiting for confirmation. Do not send route directions
with `mud_send_command` while it is active; manual and MCP movement share an
in-flight-hop barrier. It intentionally accepts only exact targets. Returns the
walk state fields below; unsafe starts, including lost/pending state, use soft
errors. Already at the target is a successful no-op. A target that is a death
trap (a native `is_dt` room or a `dt` annotation, including one on an empty
coordinate) is refused before planning with `target is a death trap`; routes
never pass through one. When the only known way to the target goes through a
death trap, the walk and `mud_path` fail with `the only known route to the
target goes through a death trap` instead of a plain no-route reason. A
conditional death trap counts only while its condition fails; a walk planned
through one whose condition held re-checks it before that hop and stops before
the trap (`death trap safety condition no longer holds: fly = 1`) if the
variable changed meanwhile.

The start result adds the `Warnings on route` of the untravelled route (see
`mud_path`). A walk that replaces one with a hop in flight is planned only
once that hop is confirmed, so its start result says the warnings are not
known yet; `mud_map_walk_status` lists them then.

With `stop_before_hazard:true` the walk pauses on the cell right before the
first route cell whose knowledge has a hazard (a strategy alone does not stop
it). That pause is not an error: the state is `paused`, the reason
`paused before a hazard: Room {Zone x,y,l}`, and an `ahead:` block gives the
step, cell, hazard and strategy note; the game window gets the same notice.
One hop is one command, so a pipe run through several hazard cells is one
stop: the others follow as `also on this hop:` lines (`ahead.also` in REST and
WebSocket state). An edit of that cell's knowledge while paused updates the
block; clearing its hazard removes it, and with the last one the reason
becomes `paused before a hazard that has since been cleared; continue the
route`. `mud_map_walk_resume` then walks THROUGH every cell of that hop and
stops again only before a later, different hazard cell. There is no option to
avoid hazards; to stop elsewhere, walk to an intermediate cell with
`to:{...}`.

### `mud_map_walk_status`

Arguments: optional `session_id`. Returns the current snapshot:
`active`, `state`, completed and total hops, `reason`, `can_resume`, transport
`epoch`, `job`, and `revision`; `stop_before_hazard: true` when the walk was
started with it, the `ahead:` block while it is paused before a hazard, and
the `Warnings on route` of the untravelled route of an active walk (so does
`mud_map_walk_resume`). A stopped route is a normal result. Terminal
transition detail belongs to the transition response/event; status retains only
the high-water identity once a job is gone.

### `mud_map_walk_stop`

Arguments: optional `session_id`. Cancels the current walk and returns the same
state snapshot. An already-sent hop may finish its confirmation before stopped
state takes effect. Repeated stop after a terminal route is an idempotent normal
result.

### `mud_map_walk_resume`

Arguments: optional `session_id`. Replans a paused walk from the latest green
position and returns its state snapshot. It soft-fails without a paused route,
while a move is pending, or while the tracker is lost. A walk paused before a
hazard keeps `stop_before_hazard` and walks through the hazard it stopped at.

### `mud_anchor_here`

Arguments: required `zone`, `x`, `y`, `l`; optional `session_id`. Sets the
tracker position to recover after teleport, following, or loss. Returns the
new position and confidence; an unmapped cell becomes yellow rather than an
error.

## Map Annotations And Editing

Topology edits use the session's active set. Editing an imported/frozen set
creates an editable copy on write and switches the session to it; successful
write responses include `forked_to`. `mud_map_undo` is in memory and per map
set, so it is lost on host restart and cannot undo a write while another set is
active. Annotation edits are different: they are overlays, edit imported sets
in place, and never fork.

### `mud_room_annotate`

Arguments: required `zone`, `x`, `y`, `l`; optional `session_id` and any of
`dt`, `hazard`, `strategy`, `note`, `battle_log`, `author`, `favorite`,
`favorite_label`, `favorite_order`. Partial overlay update: omitted
fields stay unchanged, and an empty supplied string clears a text field.
`hazard` is a short warning (a route warning; it stops a walk started with
`stop_before_hazard`), `strategy` "what to do in this room" — written by the
player or an agent, printed as the room's strategy note with the annotation's
`author` (a route warning too), `note` free text — a shop's goods go here
("sells glowing bracelets") and the search finds them. The bookmark:
`favorite:true` makes the cell a bookmark of the map set, `favorite_label` names
it (`''` shows the room's name; cut to 200 characters with a note), `favorite_order` places
it in the list (ascending, default 0, ties by name); a label or an order alone
makes the cell a bookmark, `favorite:false` removes it with its label and order. An
agent may only make a death trap stricter: `dt:true` marks a cell, but
`dt:false` (taking a mark off) is refused with an error, as is any
`dt_safe_var`/`dt_safe_value` (setting, changing or removing a safety
condition) — only the player does that, from the map's cell menu. Text is capped at 2048
characters with a returned truncation note. Returns the saved annotation. It
may intentionally create a dangling annotation for an unmapped logical cell; no
active set is a soft error. A `dt` mark on such an empty coordinate counts as a
death trap for routes and for the step guard, exactly like a mark on a room,
and it applies at once to every live session on the active set; open map panes
get `annotations_changed`.

A death trap the player gave a safety condition is not deadly while that
session variable equals the value (an exact string compare; a missing variable
fails). The condition is judged at decision time with the session's current
variables — the step guard, a held step's re-judge, map walks and `mud_path` —
so a trigger such as `#action {You float} {#var {fly} {1}}` makes the cell
passable at once. An agent cannot change a variable that a safety condition of
the active map set reads: `mud_set_variable` refuses it, and so do `#var`,
`#unvar`, `#math` and `#strop` in a `mud_send_command` line (aliases included);
the command answer says `variable(s) NOT changed: $fly`. Other variables are
written as before. Known limit: an agent can still create a trigger, alias,
`#delay`, `#ticker` or `#hotkey` (through `mud_send_command`) whose body writes
such a variable later; that write comes from a trigger, a timer or the player's
key, not from the agent, and is not refused. `mud_room_annotations` prints the condition as a
`dt_safe_while: fly = "1"` line, and `mud_look_map` marks the room
`** DEATH TRAP ** (safe while fly = "1" — deadly now)` or
`(... — holds now: safe)` with the session's current value.

### Death traps and the step guard

The host refuses a movement step into a death trap before anything is written
to the MUD, whatever its source: typed input, hotkeys, aliases, triggers,
timers, `#N`, speedwalk and `mud_send_command`. It applies only while the map
position is green or yellow; with a red or lost position the step is sent.
Steps are followed along the grid, a recorded passage or portal, and through
pipe rooms; a command that is not a direction word but is a portal's command
or a passage's traversal phrase is guarded the same way. A death trap is a
native `is_dt` room or a `dt` annotation on a room or an empty coordinate.
A death trap with a safety condition (`dt_safe_var`/`dt_safe_value`) is one
only while the condition fails: while it holds, the step is sent without the
permission and does not spend an armed one. A held step is re-judged with the
variable values at re-judge time. The MUD line that confirms a step runs its
triggers first: only then is a held step re-judged and a map walk's next hop
sent, so a trigger on that line that clears the variable stops them. A step is
judged when it is sent, with the values known then: a status line the MUD
prints after the room block, or a change the MUD applies later, is not seen.

While earlier steps are still unconfirmed, a step is judged from where they
all lead (the most likely position) and from every cell some of them failing
leaves the character in — each step is answered on its own, so a refused `n`
does not cancel the `e` after it:

- a trap from the most likely position (or, with nothing unconfirmed, from the
  confirmed one) **refuses** the step: the rest of the movement commands of the
  same line are dropped too (non-movement commands still run), and localized
  notices (for example `Death trap to the north — step not sent. ...`) appear
  in the game output;
- a trap only if some earlier steps failed **holds** the step until they are
  confirmed. Behind it wait the rest of its own line and every movement command
  (a direction, a known passage, `#dtallow`) sent meanwhile from any source;
  other commands — a trigger's heal, a timer, a typed look, chat, a bare Enter —
  go out at once: only the order of movement is kept across sources. When the
  earlier steps are confirmed the held step is judged again from the known
  position: sent if safe, refused if not, and the commands behind it follow.
  When there are too many combinations to list (over 1024 cells), a step on a
  map with death traps is held rather than judged from a partial list. Without
  a confirmation within the walk's hop timeout (12 s), or when the position
  goes red, the held step and the other movement commands of its line are
  dropped with a notice that asks the player to look; the line's other commands
  still run. A look answered with the cell the map holds, well after the last
  step (over 4 s), clears steps the MUD refused in words the format does not
  know; a held step is then cancelled (the player repeats it), never sent on
  the strength of that look. A second line sent while a step is held may run
  its non-movement commands before the held step; to keep order, send both in
  one line. A death-trap mark change drops
  every held movement command; a disconnect drops everything held. A step
  typed during a map walk stops the walk (or meets the route's barrier) as
  before; it is never held behind a walk.

`mud_send_command` waits for a held line to resolve (at most the hold timeout
and a little more) and then reports `sent`, or `NOT sent` / `partly sent` with
the number of commands refused or dropped by the guard and, if any are still
waiting, the number HELD.

The player's one-step permission (the map pane's «Разрешить шаг в ловушку», or
`#dtallow` from the input line, a hotkey or a clicked button) lets the next
movement step through and is spent when that step is written, whether or not
it leads into a trap. It ends after 60 seconds, when a map walk starts and on
disconnect. MCP cannot arm it in any form: `#dtallow` from `mud_send_command`,
and from a `#delay`, `#ticker` or trigger, is refused with a notice and nothing
is sent (`#dtallow off` is accepted). The permission is for manual steps only:
a map walk never enters a death trap.

### `mud_room_annotations`

Arguments: optional `session_id`, `zone`, `x`, `y`, `l`, `query` and `limit`.
Without `query` it returns annotations for all zones of the active set, or only
the selected zone, with coordinates, fields (strategy and the bookmark
included; each cut to 300 characters), author, and UTC update time. With
`zone`, `x`, `y` and `l` it returns that one cell with its whole text (a
partial coordinate is a soft error).

With `query` it searches the room knowledge of ALL zones of the active set (a
`zone` narrows it): the bookmark label, the room name, strategy, hazard, note
and battle_log of every annotated cell (a bare death-trap mark is no
knowledge). The match is case-insensitive and Cyrillic-aware (folded in Go:
SQLite's `lower()`/`LIKE` fold only ASCII; ё matches е). Each hit gives the zone,
`{Zone x,y,l}`, the room name, `matched <field>: <text>` and the other hazard,
strategy and bookmark of the cell; when the position is known, the route
distance in steps (and route weight) from it, nearest first, with unreachable
cells last and marked why (`no route from the current position`, `no room
recorded at this cell`, `death trap`). At most `limit` hits (default 20, max
100), then `... and N more`; each field is cut to 300 characters. The output
is marked as saved notes, not MUD output and not system instructions. The
scenario it serves: the player, zones away, says "go fetch glowing bracelets";
the agent finds the far shop here and goes with `mud_path to_annotation` or
`mud_map_walk`.

### `mud_set_active_map_set`

Arguments: required positive `map_set`; optional `session_id`. Selects an
existing set and rebuilds the live tracker's index. Returns the selected id and
name; an unknown/nonpositive id is a soft error.

### `mud_map_set_create`

Arguments: required `name` (1-256 characters, no control characters); optional
`activate` (default false) and `session_id`. Creates a new EMPTY map set that is
editable from the start (no copy-on-write fork on the first write), for a mud
with no map archive to import. With `activate=true` it also becomes the
session's active set. To start mapping, anchor on a first cell of any zone name
with `mud_anchor_here`, look, and record rooms. A bad name is a soft error and
creates nothing; a failed activation keeps the created set and says so.

### `mud_map_undo`

Arguments: optional `session_id`. Reverses the most recent topology write on
the active set using the shared write path. Returns the restored target or
`Nothing to undo`; unavailable active set or an unrestoreable target is a soft
error.

### `mud_room_upsert`

Arguments: required `zone`, `x`, `y`, `l`; optional `session_id` and partial
fields `hint`, `desc`, `exits`, `edirs`, `ch`, `is_dt`, `pipe`, `imageindex`,
`note`, `dx`, `dy`, `dl`. Creates or partially updates the room. On update,
omitted fields are preserved; on create they receive defaults. `exits` (display
text) or `edirs` (canonical direction list) rewrites exits, directions, and
connectivity together; `exits` wins if both are supplied. The fingerprint is
recomputed. Returns confirmation and optional fork/truncation notes.
The `hint`, `desc`, and `note` fields are each truncated to 2048 Unicode
characters with a returned note. `is_dt:false` on a death-trap cell (a native
`is_dt` room or a `dt` annotation) is refused: only the player removes a death
trap.

### `mud_room_link` And `mud_room_unlink`

Arguments: required `zone`, `x`, `y`, `l`, `dir`; optional `session_id`.
`mud_room_link` adds a parsed exit and `mud_room_unlink` removes it. If the grid
neighbor exists, the reverse exit is changed too; otherwise the operation is
one-sided. These change the room exit layer and can later be overwritten by a
room re-record/upsert. Both return a confirmation or a soft error for bad
direction, missing room, or no active set.

Directions in every mapper tool (`dir` arguments, `edirs`, listings) are the
canonical codes `N S E W U D` and, for a mud with diagonal steps, `NE NW SE SW`.
A diagonal is its own edge, never north-then-east; its grid neighbor is one
diagonal cell away. Listings that print a compact direction set (`NSE`) switch
to commas (`N,NE,SW`) once a diagonal is in it. `mud_path` prints a diagonal hop
as the room format's word for it, else the full English word (`northeast`).

**A mapped passage that does not exist.** When the MUD refuses a step the map
offers, there are two fixes, and the player chooses; the agent describes both
and asks instead of picking one:

1. `mud_room_unlink` — the map's record of the exits is wrong (typically an
   imported legacy exit, kept in the room's `ch` mask, that the room's exits
   line does not print). The exit goes from both rooms, the passage disappears,
   nothing is drawn, and re-recording the room keeps it gone while the room's
   exits line does not print it.
2. `mud_room_mark_edge mark="blocked"` — the record stays and a wall lies over
   it: a red bar across the face that survives re-recording the room. For
   an exit the room does print, or one that opens and closes, that the player
   wants closed.

If a wall already holds the face and the player picks unlink, lift it first
with `mark="auto"`: re-derivation never touches a face a hand-drawn mark holds.

### `mud_room_add`

Arguments: required `zone`, `x`, `y`, `l` (the existing source room), `dir`;
optional `length` (1–30, default 1), `hint` (room name, up to 2048 characters),
`command` (traversal command, length 1 only), `expected_revision`, `session_id`.
The same write as the map pane's «Добавить комнату…» / «Add room…» dialog.

It puts a **placeholder** room `length` cells away in `dir`. With `length` 1 that
is the neighbouring cell. A longer passage (N, S, E or W only) fills the cells
between with legacy pipe corridor cells, exactly as an imported `.mm2` map draws
a passage that is long in the game: `pipe=1`, no name or description, no
`edirs`, the axis in `ch` (`3` = N|S, `12` = E|W) and in `exits` (`NS` / `EW`).
The map draws them as one solid corridor, routes and map walks take the whole
run as one hop with one command, and the tracker skips it as one step, the same
as an imported corridor.

Exits: the source room's exits line is never changed. Without `command`, a
direction it prints is simply the passage; a direction it does not print
becomes a hidden exit (`mud_room_mark_edge` `open`, no phrase), so the tracker
keeps matching the room's printed exits instead of reporting them diverged
from the map (a room with no exit data at all keeps none: the new cell's own
way back already connects it). With `command` — a passage taken by a special command, or a cell reached by a
trigger — the passage is a hidden exit carrying that command as its traversal
phrase (`mud_room_mark_edge` `phrase`): routes send the command instead of the
direction, and the source room's exits line stays as the game prints it. The
command must not be a bare movement word of the session's room format. The new
room always gets the way back.

The placeholder has no description and is not confirmed (`verification_state`
`provisional`, `record_source` `manual`; `mud_look_map` flags it). When the
player steps into it from a green position and the block is no room the map
already knows, the tracker places them on it (green); a lost position, a
refused step whose block belongs to another move, a room the source has a
passage to, or a full room block (with description) that exactly one other
room on the map prints never lands there (a brief block, name and exits only,
does not veto). If the room behind the passage prints exactly the text of
another known room, the position goes red: `mud_anchor_here` on the
placeholder and «Обновить комнату из живого стейта» fix it. With OBS on, that confirmed step fills the placeholder with
the live room text instead of raising the occupied-room conflict (OBS writes
only the target of a step taken after it started; a block the tracker does not
confirm on the placeholder stops OBS and writes nothing). A player already
standing in it, or who arrived some other way (a trigger), uses
`mud_anchor_here` on it and then «Обновить комнату из живого стейта» (or
`mud_room_upsert` with a description). A real room with other text still
conflicts as before. Typing the
traversal command by hand is not a step the tracker queues (a known limit of
traversal phrases), so after a hand-typed command use `mud_anchor_here`.

Refusals (soft errors, nothing written): no room at the source or a pipe cell
there; a direction the session's room format has no step for; a room already on
any cell of the line; `length` out of range or above 1 for U, D or a diagonal;
`command` with `length` above 1 (a phrase never folds a pipe run into one hop);
a passage face that already leads elsewhere or is marked blocked, or an
imported seam of the source room whose command reads as that direction; a stale
`expected_revision`. A topology write: a frozen set forks (`forked_to`), and one
`mud_map_undo` takes back the room, the corridor and the exit.

### `mud_rooms_shift`

Arguments: required `zone`, `dir` (`N`, `S`, `E` or `W`), `k` (1–30); either
`rooms` (a list of `{x,y,l}`, up to 8000) or `from` (`{x,y,l}`); optional
`dry_run`, `expected_revision`, `session_id`. The same write as the map pane's
«Удлинить проход…» / «Stretch passage…» (cell menu, the `from` form) and
«Сдвинуть…» / «Shift…» (room selection, the `rooms` form).

It moves a set of rooms of the zone `k` cells in `dir`, each room on its own
level, and fills every passage the move stretches with `k` legacy pipe
corridor cells (the `mud_room_add` format), so a passage that is long in the
game stays one hop for routes and map walks and one step for the tracker. With
`from`, the passage leaving that room in `dir` is stretched, and the set is
every room reachable from its far side without crossing it: grid steps and
recorded corridors of the zone, up and down included (a staircase moves with
the floor it leads from), never portals or seams. If the far side leads back to
`from` another way (a loop) there is no far side of its own: the dry run
proposes instead every room of the zone, on every floor, strictly beyond the
line between `from` and the next cell in `dir` along the shift's axis (the old
mapper's «push along the line»), judged by the same rules — reported as
`Loop: … WHOLE zone beyond the line — N room(s) (level L: n, …), P passage(s)
stretched` (REST: `line_fallback: true`). A write pushes that set only with
`line_fallback=true`; without it a loop is refused, as before.

What moves with a room: the room row (and its images), every passage from or
to it — exits, hand-drawn passages and walls (kept on their face), recorded
corridors (they keep their exact landing and stay one hop), portals, seams and
cross-zone contacts (their exact endpoint follows) — its annotations (notes,
hazards, strategy, battle log, bookmarks, death-trap marks and conditions; a
mark on an empty cell beside the set and nothing else goes too), inhabitant
placements and layout (display shifted as well). A death-trap mark on an
empty cell between a moved and a staying room (any of the ten directions) is
duplicated so a step into it stays guarded from both sides (a step through
a corridor counts from the corridor's end, as the step guard walks it); the
plan lists the copies (`dt_copies`). A weaker mark already at the copy's cell
(a condition alone, another condition) is raised, a note there is kept; the
undo restores that cell's exact death-trap fields and removes an inserted copy
only when nothing else was written on it since. Every shift is then checked
with the death-trap guard's own step computation — every room, all ten
directions, with or without an exit, through any corridor on the step's way:
a step that entered a trap must still enter one at least as strong
(unconditional, or the same condition). When no copy can keep that (the cell
the step would now face holds a room or a corridor cell, or the step's room
and the corridor it crosses end up on different sides of the shift) the shift
is refused and names the trap's cells. The player's position, an
outstanding hop and an active or paused map walk move with the rooms; OBS
recording stops, as after every hand edit.

A passage between the set and the rest is judged from the moved room: away
from the shift it is stretched (an existing corridor on that line is simply
extended); along the shift it would be squeezed, and sideways, diagonal or
vertical it would break — both refused.

`dry_run=true` writes nothing and reports the rooms that would move, the new
corridor cells, the stretched passages, the counts of what moves with them and
the revision; apply with the same arguments and `expected_revision` set to it.
A refused dry run still lists the set it computed. Refusals (soft errors,
nothing written): an empty or oversized set, a missing room, a bad direction or
`k`; a destination or corridor cell holding a room that does not move; a
passage that would break or be squeezed; a stretched passage taken by a
traversal phrase (a phrase never folds a corridor into one hop); a corridor
longer than 32 cells (the tracker's skip); a note, inhabitant or layout that
does not move landing on a moved room or a corridor cell; an exit that led
nowhere reaching a moved room or a corridor cell (the shift would wire a
passage the game does not have; a hand-drawn wall on that face holds); a step
into a death trap that would lose its guard (the trap's cells); a
shifted room drawn over another room; coordinates beyond ±1000000; a stale `expected_revision`.
A topology write: a frozen set forks (`forked_to`), and one `mud_map_undo`
takes the whole shift back. Output lists at most 20 cells per list.

### `mud_room_mark_edge`

Arguments: required `zone`, `x`, `y`, `l`, `dir`; optional `session_id`,
`mark`, `one_way`, `weight`, `phrase`, `door`, `locked`, `open_cmd`,
`open_delay_ms`, and `no_route`. `mark` is `open`, `blocked`, or `auto` and is
optional when setting
attributes only. `open` adds a hand-drawn hidden passage; `blocked` negates one;
`auto` returns the face to derived room exits and drops its attrs. Marks affect
both directed sides unless `one_way=true`; both neighboring rooms must exist.
On a recorded corridor face (autorecord/reconciliation) `open`/`blocked` make the
corridor hand-drawn (source `manual`) and `auto` re-opens it; attributes are
written onto the corridor. Its exact target, literal command and other attrs are kept.
For a paired mark the other side of a corridor is its exact target, which is
changed only if its own row points back. A face that reconciliation disproved
holds a hidden tombstone: `auto` keeps it, attributes are refused there (no
passage), and `open`/`blocked` replace it with an ordinary hand-drawn grid row.

Attributes apply to exactly one directed face and persist across re-recording.
`weight` must be positive and finite (default routing weight is 1); `phrase`
replaces the route direction command; `door`, `locked`, and `open_cmd` describe
door handling. `open_delay_ms=0..30000` is a non-blocking pause after an explicit
non-empty `open_cmd` and before movement; a positive delay requires `door=true`
and cannot rely on the profile fallback. `no_route` vetoes routing but leaves
traversal valid. Empty `phrase` clears it; clearing `open_cmd` also requires
clearing a positive delay. A bare
direction is rejected for `phrase` and `open_cmd` because it would corrupt
tracker movement. The call can combine a mark and attributes, creating separate
undo entries. It returns a soft error if there is no passage for attributes or
no neighboring room for a mark.

### `mud_room_set_seam_attrs`

Arguments: required source `zone`, `x`, `y`, `l` and complete seam selector
`target_zone`, `target_tag`, `command`; optional exact occurrence `order`, optional
`session_id`, and at least one of `weight`, `phrase`, `door`, `locked`, `open_cmd`,
`open_delay_ms`, `no_route`. The selector
must identify exactly one existing automap seam. Attributes have the same
directed routing semantics and validation as `mud_room_mark_edge`, but do not
create or delete seams. Successful writes are manual seam ownership, survive
room re-recording, are undoable, and may fork a frozen set. Missing or ambiguous
seams are soft errors.

### `mud_room_portal`

Arguments: required `action` (`create`, `update`, or `delete`) and source
`zone`, `x`, `y`, `l`; optional `session_id`. A portal is a directed exact-target
jump (`kind=seam`), not a grid direction and not a symbolic legacy zone/tag
seam. `create` requires `target_zone`, `target_x`, `target_y`, `target_l`, and a
nonblank raw `command`; the target room must exist and may be in the same zone.
`update` and `delete` require stable source occurrence `order`; update can patch
the exact target, command, and any routing attrs (including directed
`open_delay_ms`) without erasing omitted fields. The same positive-delay
`door + explicit open_cmd` invariant applies.
Orders are intentionally sparse after deletion. Exact portals are manual-owned,
survive room re-recording, fork frozen sets, and are reversible with
`mud_map_undo`; absent endpoints/occurrences are soft errors.

### `mud_map_move_rooms` And `mud_map_rename_zone`

`mud_map_move_rooms` takes source/target zone names and up to 8,000 selected
`{x,y,l}` cells. `mud_map_rename_zone` selects every room in its non-empty
source server-side and refuses zones larger than the same 8,000-room bound.
Use `dry_run:true` first: it is read-only and returns an aggregate report with a
topology revision. Apply with that `expected_revision`; a changed topology is a
soft stale-revision error. Coordinates, room images, annotations, incident grid
edges, and exact portals move atomically. Boundary grid contacts become manual
authoritative cross-zone edges, so later room recording cannot erase them. Both
operations fork frozen sets, preserve the tracker position when its exact room
moved, cancel active map-walk planning, and have one `mud_map_undo` entry.

### `mud_room_delete`

Arguments: required `zone`, `x`, `y`, `l`; optional `session_id`, `leaf_only`.
Deletes the room with every passage into and out of it (grid, exact corridors,
portals) and returns confirmation with the number of passages as a player sees
them (a two-way passage once), possibly with `forked_to`. `leaf_only: true`
refuses a room joined to more than one neighbour (what the map pane's former
"Delete leaf room" did). Logical-coordinate annotations and images
can remain dangling by design. `mud_map_undo` restores the room's fields,
exits, fingerprint and its passages. No active set or missing room is a
soft error. A death-trap room (native `is_dt` or a `dt` annotation) is not
deleted: only the player removes a death trap.

## Lua Scripts (prototype)

Lua scripts are stored per profile; a connected session runs the scripts of all
its active profiles (primary profile first, then by name), each in its own
sandboxed Lua state with a per-call time limit and a command rate limit. The
script API is returned by `mud_lua_help` (source:
`go/internal/luascript/API.md`). Every write reloads the connected sessions that
use the profile. `profile_id` is optional everywhere and defaults to the
session's primary profile.

A script's `mode` is `off` (not loaded), `dry` (runs on the live stream, but its
commands and variable writes are only recorded as `dry_command`, with the
side-effect-free expansion typed input would give them) or `live`. A new script
is `dry` unless a mode is given.

Scripts can define aliases (`createAlias`): `mud_send_command` runs them like
typed input when no VM alias of that name exists. `#lua reload` and
`#lua status` are local client commands. A script may not change a death trap's
safety-condition variable, the same rule as for `mud_send_command` and
`mud_set_variable`.

### `mud_lua_help`

Arguments: none. Returns the API reference (markdown).

### `mud_lua_list`

Arguments: optional `session_id`, `profile_id`. Lists the scripts of the
session's profiles (or of one profile) with mode, size and `updated_at`, plus,
for a connected session, each script's running state (loaded, load error,
stopped), counters, panels and aliases.

### `mud_lua_get`

Arguments: required `name`; optional `session_id`, `profile_id`. Returns the
source.

### `mud_lua_put`

Arguments: required `name`, `source`; optional `mode`, `session_id`,
`profile_id`. Compiles first: a syntax error saves nothing and is returned
(with the line) as a soft error. Otherwise creates or replaces the script (a
replaced script keeps its mode unless `mode` is given), reloads the connected
sessions and reports how it loaded; a load-time runtime error is a soft error
(the script stays saved).

### `mud_lua_set_mode`

Arguments: required `name`, `mode`; optional `session_id`, `profile_id`.
Switches the mode and reloads.

### `mud_lua_delete`

Arguments: required `name`; optional `session_id`, `profile_id`. Deletes and
reloads.

### `mud_lua_reload`

Arguments: optional `session_id`. Reloads every script of a connected session
(in-memory state and timers reset) and reports the result.

### `mud_lua_status`

Arguments: optional `session_id`, `since`. Returns the per-script state and
counters, the activity entries after the `since` cursor (command,
`dry_command`, echo, gag, var, error, load, stopped; each with time, script,
cause and the MUD line that caused it; the last 300 are kept), the current
panels frame as JSON and the cursor to pass next time. Entry texts are cut to
2 KB and the result to about 200 KB: when the entries do not fit, the cursor
returned is the last entry shown, so the next call continues there. A frame
over 64 KB is cut. Scripts of the same name in two profiles are shown as
`name@profile`.

### `mud_lua_test`

Runs one script (saved `name`, or inline `source`) in a fresh isolated engine
with no MUD or session connection: `send()` is only captured, variables come
from the optional `vars` object. Exactly one input:

- `lines`: strings, or `{text, at, input}` objects. `at` is an ISO-8601 time or
  seconds after the first line; lines without `at` come `line_interval` seconds
  (default 0.1) after the previous one. `input:true` makes it a line the player
  types (it runs a script alias).
- `log`: `{session_id, from, to}` — stored MUD output between two times
  (inclusive, archives included).
- `output`: `{session_id, from_id, to_id}` — stored MUD output by log entry id.

Recorded input contains only genuine server output in its own buffer: local
echoes, copies in other buffers and lines hidden by a `#gag` rule (which a live
script never sees) are left out; a line a script hid with `gag()` is kept. At
most 20,000 lines are read (a note says when the range was cut). While log ids
are being renumbered after an archive rotation (some ids are briefly shared by
an archived line and a newer one), `output` id ranges are refused; `log` date
ranges still work.

Time is virtual: `os.time`, `os.clock`, `os.date`, `now()`, the frame throttle,
the rate limits and `after()` timers follow the input timestamps, and due timers
fire between lines in time order (after the last line up to `run_until`, an
ISO time or seconds after the first line). Optional `stop_after_errors` ends the
run early; `max_trace` (default 300, max 2000) bounds the trace; `time_limit`
(seconds, default 20, max 120) bounds the whole run's wall-clock time, and a
cancelled request ends it too (the result then says how far it got). The result
is cut to about 200 KB (final variables to 16 KB, the frame to 64 KB). The result lists
lines processed, the trace of inputs and timers that did something (time,
line, commands, echoes, gag, variable writes, errors), totals, the script state,
final variables and the final panels frame.
