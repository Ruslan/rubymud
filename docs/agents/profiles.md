# Profiles & Layering Guide

Use this when you need to understand how configuration rules (aliases, triggers, variables, timers) are resolved across multiple profiles.

## Not to be confused with: mapper profiles (room formats)

`mapper_profiles` is a **different entity** that merely shares the word. It describes one server's ROOM TEXT FORMAT for the mapper (exits regex, block boundaries, left-column strip, header rule, and optional server-specific scan command/prefixes) and is **not layered**: a session selects exactly one via `sessions.mapper_format`, the same deliberate exception the mapper's `active_map_set_id` makes. The rationale is identical — a room format is a property of the MUD you are connected to, not of the user's alias/trigger stack, so there is nothing sensible to merge across layers. See `go/internal/mapper/profile.go` and `docs/agents/sqlite.md`.

The optional mapper `scan` contract is intentionally narrow. During active
single-step recording, a confirmed frontier room may send the configured command
once per visit and capture only the configured direction line prefixes (the
six letters and the diagonals; Alter Aeon's probe is `exits`, whose lines name
the room behind each exit; an optional `hint_pattern` keeps one capture group
of a line as its hint; an optional `hint_ignore` list of whole-hint patterns
drops answers that are not a room name, such as Alter Aeon's night-time
"Too dark to tell.", and the session then keeps a name it already learned
for that exit on this connection),
bounded by the format's existing block limit/boundaries and a short timeout.
Results are ephemeral UI hints: they are never persisted and never participate
in room fingerprints or reconciliation. The bounded response is isolated from
the room detector; any later game command cancels publication and the remaining
response is discarded through its boundary. A missing `scan` object disables the feature.

Other optional room-format fields, all `omitempty` so a format without them
(RMUD, diku-en) keeps its stored JSON and its fingerprints byte for byte:

- `header.skip`: whole-line patterns (at most 16) of lines that may stand
  between the block's start and the name line and are never the name (Alter
  Aeon's "You have left/entered <town>.").
- `block.ignore_lines`: whole-line patterns of lines inside the body that are
  never description (ambient lines a server mixes into the room).
- `block.paren_asides`: a paragraph in parentheses (a newbie hint) is not
  description.
- `exits.pattern` may have a second capture group: a separate doors segment
  (`[Exits: north ] [Doors: east ]`); its words are recorded as door exits.
  With `exits.known_tokens`, short plain words in the exits line (`tree`) are
  kept in the exits text instead of rejecting the block.
- `kxwt` — Alter Aeon's out-of-band protocol (`go/internal/mapper/kxwt.go`,
  `go/internal/session/kxwt.go`): `{enabled, auto_enable, enable_command,
  teleport_commands}`. When enabled, lines starting with `kxwt` are kept from
  the detector and the scan window and hidden from the game window unless the
  session shows them (`sessions.show_kxwt`; stored with a `gag` overlay,
  `source_type` `kxwt`); the frame before a room block (`kxwt_rvnum vnum xsize
  ysize x y z plane`, `kxwt_rshort`, `kxwt_area n name`, `kxwt_walkdir`,
  `kxwt_audio move/recall`) identifies that room: a known vnum is 🟢 whatever
  the text, `kxwt_rshort` is the name. During OBS each frame goes to a serial
  per-session worker and `storage.TopoKxwtRecord` (zone by `rooms.kx_area`,
  placement by the game coordinates — north is y+1 there and x−1 on the grid,
  east is x+1 there and y+1 on the grid, one xsize×ysize tile per cell,
  anchored only on rooms of the same tile size — with a step/nearest-free
  fallback,
  passage by verified walkdir 0..3 = N E S W, a portal for a non-step command
  answered without walkdir, nothing for recall/teleports). Which command a
  frame answers is the response-window model of `session/kxwt.go`: every
  line written to the server (player, trigger, MCP, Lua, route hop, scan
  probe) enters a FIFO, the format's prompt ends the head's response, and a
  frame belongs to the head. A step whose response ends without a frame was
  refused; an unverified walkdir is read only when exactly one step is
  outstanding; a portal is recorded only for a command the player typed
  (sources `input`, `key`, `button`; an alias they typed counts), sent within
  the last 5 s, the oldest such recent command with only steps after it, and
  only for the first frame after it (a pager answers without a prompt and
  leaves older commands outstanding; the 5 s window keeps them out). Known
  limit: a server move (a summon) arriving while such a typed command is
  still unanswered is recorded as its portal; delete it on the map. `auto_enable` sends
  `enable_command` (default `set kxwt on`) once per connection on
  `kxwt_supported`. Only the builtin `alter-aeon` format enables it.

Everything below is about the layered configuration profiles only.

## Layering Logic

A session in `rubymud` can have multiple active profiles. This is a "layered" system where rules from higher-priority profiles can override or augment rules from lower-priority ones.

- **Primary Profile**: The main profile attached to the session (highest priority).
- **Base Profiles**: Additional profiles (e.g., shared macros, global settings) attached to the session with a specific order.

### Resolution Order
The system resolves rules by iterating through profile IDs in a specific order (usually from highest priority to lowest, or vice versa depending on the context).
- **Variables**: The value in the primary profile wins.
- **Aliases/Triggers**: All active rules from all layers are checked. If there's a conflict, the one from the higher-priority profile usually takes precedence.
- **Timers**: Scalar fields (icon, cycle) are resolved by "later profile wins" (highest priority).

## Critical Implementation Rule
When adding any new entity or logic that depends on configuration, **always consider layering**. Never assume there is only one profile. Use `GetOrderedProfileIDs` from the storage layer to get the correct stack of profiles.
