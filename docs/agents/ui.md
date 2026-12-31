# UI & Frontend Guide

Use this when you need to understand the browser-based interface, its rendering logic, or its communication with the Go backend.

## Architecture

The frontend is split into two main parts:

### 1. Main Game UI (`ui/src/main.ts`, `render.ts`)
- **Tech**: Vanilla TypeScript + Direct DOM manipulation.
- **Reason**: High-performance requirements for rendering thousands of lines of MUD output with low latency.
- **Features**:
    - **Multi-pane layout**: Users can split the screen into columns and panes.
    - **Buffer Routing**: Different types of logs (chat, combat, main) can be routed to specific panes.
    - **History & Hotkeys**: Client-side command history and key bindings.
    - **Overlays**: Renders buttons and highlights layered on top of canonical text.
    - **Desktop app** (`window.APP_DESKTOP` in the boot data): new windows, links and downloads go through `ui/src/desktopOpen.ts` (POST `/api/desktop/open`), because the app's WebView would mishandle `window.open`/`target=_blank` (WebKit on macOS and Linux ignores them, WebView2 on Windows would open a bare popup window); with no stored layout the map gets a right-hand column (`ui/src/defaultLayout.ts`).
    - **First-run wizard** (`ui/src/firstRunWizard.ts`): on a fresh database (no sessions, no profiles, no `desktop.first_run_preset` marker) a server with the wizard enabled sets `window.APP_FIRST_RUN_WIZARD`, and the main page shows a modal over the inert app: a live Русский/English switch (starting from `window.APP_SYSTEM_LANGUAGE`, the server-detected system language, else `navigator.languages`, ru* → ru; finishing in the system language sends `language: "auto"`, the other one pins it) and a choice of RMUD, own server (name, host, port, commands after connecting, MCCP, builtin room format: the generic `builtin:diku-en` by default, since a session cannot go without one and an empty reference means RMUD's; a host listed in a format's `hosts` (the server's host table, `go/internal/mapref/hosts.go`, e.g. `alteraeon.com` → `builtin:alter-aeon`) selects that format instead until the player picks one by hand) or empty profile; a field's error clears as soon as it changes. Finish is one `POST /api/first-run` (`{preset, language, server?}`; 204, 400 `{error, field}`, 409 once a marker exists, 404 when the wizard is not enabled); the server applies it in one transaction (`go/internal/firstrun`, `storage.ApplyFirstRun`) and the page reloads into the app. Only the desktop app enables it (`hostapp.Options.FirstRunWizard` → `web.Server.EnableFirstRunWizard`); mudhost could opt in the same way. Presets are data: `go/internal/firstrun/presets/<name>.json`; adding one is a JSON file plus an entry in the wizard's `presetChoices` and two catalog lines. The copy lives in `uiI18n.ts`. The E2E (`e2e/desktop-first-run.spec.ts`) runs `bin/e2e-desktop-host`, the desktop server without Wails (`go/cmd/e2e-desktop-host`, e2e build tag).
    - **First-run hint**: `window.APP_FIRST_RUN_HINT` / `APP_FIRST_RUN_KEY_MAP` (saved by a first-run preset, `go/internal/firstrun/presets/`) show a closable key hint above the input (`ui/src/firstRunHint.ts`). `ui/public/rmud-keys-mac.svg` is a copy of `docs/images/rmud-keys-mac.svg`: edit the docs file and copy it over (`ui/src/keyMapAsset.test.ts` fails when they differ).
    - **First-connect prompt** (`ui/src/firstConnectCoach.ts`): while the page's session has `last_connected_at: null` in `/api/sessions` (a DB fact, not localStorage) and is disconnected, the status pill reads "▶ connect", pulses a finite number of times (none under `prefers-reduced-motion`) and a closable bubble left of it names the game. The first WS `status: connected` ends it for good; closing the bubble (localStorage, per session) hides only the bubble. `app_language_changed` reaches only connected sessions, so a never-connected page picks up a new language on reload.
    - **New-version notice** (`ui/src/updateNotice.ts`): `go/internal/updatecheck` asks the GitHub API for the latest release (Settings → App → Check for updates; default on in the desktop app, off for mudhost; 24h cadence cached in `app_settings`). A newer, not dismissed release reaches the page as `window.APP_UPDATE` and live as the `update_notice` WS app event (no `update` field: hide). It is a pill first in the toolbar's status row (hidden while the first-run wizard is open); × posts `/api/app/update/dismiss` (stored server-side, survives WebView restarts). Tests point mudhost or the desktop server (`desktop.Start`, `bin/e2e-desktop-host`) at a fake feed with the loopback-only `MUDHOST_TEST_UPDATE_CHECK_URL`; a test binary refuses the real API.

## 2. Settings App (`ui/src/SettingsApp.svelte`)
- **Tech**: Svelte 5 + Vite.
- **Reason**: Easier management of complex state and forms for configuration.
- **Features**: Profile management, rule editing (aliases, triggers), and session settings.

## Communication

- **WebSocket**: Used for real-time bidirectional communication.
    - Incoming: `LogEntry` objects, status updates, event notifications, and the
      instance-wide `app_language_changed` event.
    - Outgoing: Commands, input history requests.
- **REST API**: Used for static data and settings.
    - `/api/variables`, `/api/profiles`, etc.
- **Auth**: Uses a `%TOKEN%` injection during build or a shared secret.

## Mapper Cross-Zone Navigation

The room payload exposes two distinct kinds of sparse cross-zone topology. Keep
them distinct in the canvas and cell menu:

- `se` contains directed seams and exact portals. Their menu actions use the
  resolved `to` endpoint when present; unresolved legacy seams remain visible
  but disabled so they can be inspected or repaired.
- `xz` contains directed grid edges whose exact endpoint is `z,x,y,l`. An `xz`
  contact gets its own amber navigation action even when the same room also has
  a dead `se` entry. The reverse direction exists only when the backend returns
  a separate reverse contact.

Grid navigation must match the target zone exactly after NFC normalization; it
must not use the fuzzy zone-name lookup intended for legacy seam selectors.
Blocked contacts and contacts whose exact zone or room no longer exists are not
treated as successful jumps. Async jumps use the pane load generation guard so
a late response cannot replace a newer zone selection.

Materialized grid faces in `g` that are absent from the room's printed `e` exits
are concealed-but-known passages. The canvas draws their adjacent half-stubs in
dashed green; manual `m` passages remain dashed amber, preserving provenance.
Legacy narrow-tunnel (`pipe`) cells are not concealed merely because `e` is
empty: their ordinary directions live in the `ch` bitmask and remain solid.
A face the player walled by hand is a red bar across that face and suppresses
the ordinary stub, whether it is a grid negation (`mb`) or an exact corridor
marked blocked (a `co` row with `r: "manual", p: false`); `blockedFaceDirs`
is the one rule, and U/D walls count in the corner badge. An impassable
reconciled/autorecord corridor is reconciliation's tombstone and stays hidden,
as in the edge editor. Doors do not change the wall.

Two rooms on one display cell get a dashed red ring and a `×N` count. The
server refuses an explicit placement onto an occupied cell
(`mapper.layout.display_collision`), but never a room written at its logical
coordinate, and it never moves rooms, so the marker is how an overlap shows.
`MapRenderer.paintRecord()` returns the walls and overlaps the last paint drew;
when a page defines `window.__rubymudMapProbe` (only the live E2E does), each
paint copies that record into it.
Directed door attributes may include `open_delay_ms=0..30000` beside an explicit
`open_cmd`. Map-walk sends the opener, waits on a generation-fenced Go timer
without blocking the game loop, then sends movement. Cancellation/replacement
stops the tail. A flattened chat script cannot encode the pause, so the route
insert action refuses delayed routes and directs the player to **Start route**.

## Mapper Scan Frontier

During active room recording the server may emit an ephemeral `room_scan` for
the exact confirmed position. `MapPaneController` accepts it only for the active
map set and a `valid + green + eventDescribesCell` current coordinate; movement,
confidence loss, recording stop, reconnect reset, and stale coordinates clear
it. `MapRenderer` draws cardinal results as an extended corridor ending in only
the near half of an unknown room outline, and vertical `U/D` results as compact
arrows. This layer is canvas-only presentation: it must never enter `SlimRoom`,
hit-testing, routing, selection, or map persistence. The raw server hint is
displayed without translation.

For a scan scheduled by a newly parsed room, the server reserves the probe on
the exits event but writes the command only after that room format's trailing
blank or prompt boundary. Otherwise RMUD's blank after `[ Exits: ... ]` can race
the detached writer and be mistaken for an empty scan response. When OBS must
first commit a new room, that SQLite commit and the trailing boundary may finish
in either order; a small `mapMu` rendezvous records which won and either writes
immediately or leaves the scan reserved for the boundary. Scans started later
from an already settled anchor do not need this boundary gate.

An exact player-entered scan command is captured by the same bounded parser while
OBS is active, so a command-triggered exit can become a frontier hint before the
stored room text changes. Room identity remains strict by default. A room may
persist a small `mutable_exits` direction set; only differences wholly contained
in that set may keep the exact current/predicted room green. When name and cleaned
description match but an unmarked exit differs, OBS pauses and offers the differing
directions for confirmation, never automatic mutation. The cell menu exposes the
same six-direction property editor. `U/D` scan hints use the same green frontier
color as cardinal half-room hints.

When Follow receives a position on a level absent from the browser's cached
zone (the normal autorecord order is `room_position` before `rooms_changed`),
the renderer retains that prospective level. The subsequent bounded zone reload
preserves it and exposes the new floor immediately; it must not require a page
reload or snap back to the old level.

Rare/destructive room actions live under the cell menu's collapsed **Room
properties** section. **Delete leaf room** is intentionally narrower than the MCP
room-delete tool: the server refuses the player's current coordinate and, in the
same topology transaction as deletion, refuses any room with more than one unique
existing graph neighbour (incoming and outgoing faces both count). A successful
delete stops OBS, refreshes every session sharing the set, and uses the normal
topology journal, so the visible Undo action recreates the exact room and edges.

## Mapper Newly Opened Exit

`room_position.exits_new_live` (`Position.ExitsNewLive`) lists the directions
the current room block prints that the mapped current cell does not store.

The block must BE the cell: its exact fingerprint, or the same name and
description with only the exits differing. Step 5a's name-only 🟡 guess also
"describes the cell" for recording purposes, but its exits may belong to a
same-named room elsewhere, so it never yields a new exit.

A direction is **stored on this cell** (never reported) when it is:

- in the cell's printed exits (`edirs`) or its own `ch` bits;
- in its declared `mutable_exits` (known to open and close);
- on the cell's own outgoing face, ANY impassable row whatever its source (the
  player's negation, a reconciled/autorecord tombstone): the tracker refuses to
  step through it, so an arrow there would lead into a 🔴;
- on that face, a passable row with source `manual`, `reconciled` or
  `autorecord`, of kind grid or corridor (hand-drawn, or walked and recorded).

Not stored, and therefore reported (passable rows only): a `parsed` row on a
face missing from `edirs`/`ch` (derivation added it only because the neighbour
prints the reverse direction, or a legacy import entry did; the dashed concealed
passage), and a `grid` fallback row (bare adjacency).

The tracker fills the field after every reconcile, recomputes it on a
preserving index rebuild, and keeps it in the change snapshot; it never affects
confidence and is never written. `MapPaneController` shows it only for the
player's mapped cell: a cased cyan arrow (U/D as corner arrows) over that face,
and one `.map-pane__new-exit` status box naming the directions. The box takes no
pointer input; only its small icon carries the tooltip. The canvas layer is
static; the box's glow pulse is a CSS opacity animation that stops after a few
cycles and is off under `prefers-reduced-motion`. The client re-filters against
the slim fields it can tell apart (`e`, `ch`, `me`, `m`, `mb`, `co`); the server
is authoritative for reconciled/autorecord grid rows, which arrive in `g`.
Recording is an explicit action: the cell menu on the player's own cell offers
"Add exit to this cell", which posts only those directions as `add_exits` to
`map-cell-patch`. The item re-derives at click time and writes only directions
still new on the cell the player still stands in; a stale offer does nothing.

## Obscured Mapper Rooms

A declarative room format may list exact `obscured_lines`: server phrases that
replace the room name and description when the player cannot see. A completed
block carrying one of these lines is movement evidence, not room identity. The
tracker consumes the step at yellow confidence, room recording stops without a
topology write or reconciliation conflict, and the next visible reverse step can
restore green normally. The Room Formats editor manages the markers one exact
line per row. Do not broaden them into regexes or feed them into fingerprints.

## Brief-Mode Mapper Rooms

RMUD's brief mode prints a step's room as its name and exits only; a look still
prints it in full. The `last_before_stripped` header rule reads a block with no
minimap column as brief when it is one line after the last prompt-looking line,
or its first line reads as chatter (a sentence, a `>` prompt) and its last does
not close a sentence: the last line is the name and the event carries
`brief: true` (`RoomEvent.Brief`, `room_brief` on the `room` message, `brief` in
`map-live-room`). Its empty description is unknown: the tracker matches it by
name and exits (`IndexRoom.BriefFingerprint`) plus the step taken, puts a brief
block that is unique in the map without movement context at yellow until a look
confirms it, and leaves an ambiguous one red/unknown with a "look to relocate"
reason. Nothing records from it: OBS stops (`mapper.recording.brief_room`, shown
as a sticky status like the obscured stop) and does not start on it
(`brief_live_room`), and «Записать комнату» is disabled in the cell menu and
refused by the server (`mapper.record.brief_room`). Any block read without the
column is marked `no_column` (`RoomEvent.NoColumn`, `room_no_column`,
`no_column` in `map-live-room`) and is not recordable either: RMUD's full mode
always prints the minimap, so OBS stops on it (`mapper.recording.no_column_room`)
and «Записать комнату» is disabled with `recordNoColumnRoom` / refused with
`mapper.record.no_column_room`. Full blocks are unchanged.

## Mapper Look Commands

A declarative room format may list `look_commands`: whole player commands
(case-insensitive, no arguments) that make the server reprint the current room
(builtin RMUD: «см», «смо» … «смотреть», `look`; diku-en: `look`, `l`). The
session asks the format for every command it writes. After "I'm here" on a cell
the map does not have, only the block that answers such a command becomes that
cell's room for «Записать комнату»; chat or an action answered by a pushed room
does not. An empty list means no look is known: the anchored cell then gets its
room only by walking into it. The Room Formats editor manages the list one
command per row. A look is also awaited longer than other commands (up to 15 s
from the look itself instead of 3 s from the latest command): a server still
processing earlier commands answers it late, and the late reply is still the
look's. Later chat does not extend a look's window, and an anchor forgets every
command sent before it.

## Mapper Movement Commands

`move_commands` maps each canonical direction (`N`, `S`, `E`, `W`, `U`, `D`) to
the format's one-word step commands; the first word of each is what a route
sends. The session reads the vocabulary from its format (lock-free, swapped
with the format) to decide which written commands are steps, and validates edge
phrases and opening commands against it; a format validates its look and scan
commands against its own words. Absent means the default vocabulary in
`mapper/dirs.go` (Russian and English), the only list of movement commands in
the Go code (`dirWordRU` in `path.go` only renders the `{dir}` argument of a
door command). The Room Formats editor shows six inputs, words separated by spaces; all
six blank leaves the field absent. The map pane's `SEAM_MOVE_WORDS` mirrors only
the seam-command reading of imported `.mm2` maps (`mapper.SeamDir`), which
always uses the default vocabulary.

The reconciliation dialog keeps Cancel/Escape as a non-mutating close, and also
offers an explicit “Discard observation and stop OBS” action. It uses the normal
recording-stop endpoint; a failed stop leaves the immutable conflict visible.

## Mapper Room Knowledge

The cell menu action `Knowledge…` opens a room-scoped dialog. Its `Inhabitants` tab
loads lazily from `/api/map-sets/{id}/inhabitants`; the full catalogue must not
be added to the hot slim-room/zone payload. Cards and forms use DOM `textContent`
and native controls rather than HTML interpolation.
The same lazy response carries the persisted room `hint`, cleaned `desc`, and
`exits`, which Knowledge renders above the tab; full descriptions still never
ride on the hot zone payload. The room list response is a bounded
`{room, items, truncated, next_cursor}` envelope:
the UI pages through 20 entries at a time with an opaque versioned (v2)
inhabitant-id keyset cursor (the server query follows the covering room index;
the UI sorts each page for display), keeping only the current page in the DOM
while `Load more`/`Previous page` make every placement reachable. An
unversioned historical positive-id cursor (including both the old name+id
shape and the short-lived id-only shape) is rejected with
`legacy_room_inhabitant_cursor`; the UI resets its page boundary and offers a
first-page retry rather than silently changing order and skipping entries.
During rolling upgrades it also accepts the historical bare array response
(which has no continuation page).

Knowledge writes are overlays: they do not reload the zone or tracker. The
server broadcasts `room_knowledge_changed`, and only an open dialog for the
affected room refetches. Abort/generation guards preserve unsaved forms across
late GET responses and discard responses after closing or switching rooms.
Shared entity updates use one `map_knowledge_changed` event per active session;
each mapper pane refetches only its open dialog in that map set, without an
unbounded per-placement WebSocket fanout.
Entity fields are shared across placements, while `presence_text` and
`resident` belong to one room. `Place existing` searches a bounded catalogue
endpoint and attaches the selected entity by id, so shared fields are not
duplicated; entities already attached to the room are excluded. Live NPC
detection remains intentionally out of scope.
Catalog-to-placement transitions abort any in-flight room refresh and keep its
generation stale, preserving the unsaved placement form. Back completes a
pending refresh; automatic catalog closure restores focus to `Place existing`.

The dialog opens on a **Notes** tab (`ui/src/map/knowledgeNotes.ts`), before
Inhabitants: the coordinate's hazard, strategy, note and battle log over
`GET`/`PATCH /api/sessions/{id}/map-cell-knowledge` (the session's active set).
Save is explicit (button or Ctrl+Enter; every field is a textarea, the hazard a
one-row one, so plain Enter is a line break) and sends only the changed fields;
an emptied field is sent as `""` and clears. A field's base is the control's
value after assignment (the browser's newline form, `normalizeText`), so agent
text with `\r\n` never looks edited. `author: ""` goes only with a save that
rewrites every field that has text. Every write sends `map_set_id`, the set the
text was typed for; the server answers 409 (`mapper.knowledge.map_set_changed`)
when the session's active set is another one, and the tab keeps the text. On an
active-set change the pane suspends the notes, reads `/api/map-sets` and either
rebinds the dialog to a copy-on-write fork of its set (`forked_from_id`) or —
a real switch — keeps unsaved text marked unsaveable (`markStale`) and closes a
clean dialog; the pane's own COW reply rebinds directly. A save keeps the dialog open; a close
the player asks for (Close, Esc, a click outside) with unsaved notes shows a
guard (save and close / discard / keep editing) instead, and a zone switch of
the view (`closeForView`) keeps a dialog with unsaved notes. On an empty
coordinate the menu offers «Knowledge…» where it already offers the death-trap
mark (next to the player, a marked cell, a cell with knowledge) and the dialog
has the Notes tab only; a room that disappears under unsaved notes drops the
Inhabitants tab instead of closing. `annotations_changed` carries the cell:
an open Notes tab of that cell refetches, untouched fields take the new text,
edited ones stay and the tab says which ones changed elsewhere. The pane drops
its caches at once but refetches (marks, the open notes, bookmark list, route
card) once per burst: a trailing `ANNOTATIONS_DEBOUNCE_MS` (200 ms) debounce,
capped at 1 s after the burst's first event.

Map markers, the hover tip's knowledge rows and the cell menu's bookmark star
read one light per-zone list, `GET /api/map-sets/{id}/knowledge?zone=`
(`[{x,y,l,hazard,strategy,note:bool,battle_log:bool,favorite,label}]`, like
`/death-traps`; notes and battle logs are flags only, computed in SQL). An
empty coordinate with knowledge gets its own hover tip
(`onKnowledgeCellHover`). The renderer keeps them
by logical key (`setKnowledge`) and walks only those cells per paint: a hazard
triangle or an info dot in the top-left corner and a star top-right; the paint
record lists them (`zone:x,y,l:hazard|info|bookmark`). The bookmark list (★ on
the bar, `ui/src/map/bookmarks.ts`) fetches `GET map-bookmarks` once per
opening and on `annotations_changed`, and filters locally (every word in name,
room name or zone, a number also matches the floor; ё = е). A pick shows the
room (zone, floor, centred, a dashed ring) and opens its **route card**
(`ui/src/map/routeCard.ts`, also «Route card…» in every route section of the
cell menu): `POST map-path`'s steps, zones, portals, doors, opening delays and
warnings with step numbers; a refusal (death-trap target, `no_room`, no route,
no position, already here) disables «Go» with the reason. «Go» is the normal
`POST map-walk`, with `stop_before_hazard` from the card's checkbox (checked by
default when the route has a hazard); the status line then follows that job's
`map_walk` messages (`walkStatusLine`: hop N/M, a hazard pause with its step,
stopping, arrival or the end reason), and the toolbar counter splits its label
around the first `N/M` so only the words shrink on a narrow bar. The card refetches when the player's cell
or confidence changes, on `annotations_changed` and after a settled
`refreshRooms`; «Go» is disabled while its start is in flight, and closing the
card returns the focus to its opener when the focus was in the card. A walk
paused before a hazard (`ahead` in REST, `walk_ahead` on `map_walk` and the
attach restore: the first hazard cell at the top level, the hop's other ones in
`also`, each with an optional `author`) shows `.map-pane__walk-ahead` in the
bottom dock: every cell with its hazard and strategy (with the author when an
agent wrote it), and the walk's own Continue and Stop. A pause whose hazards
were cleared since (`ahead` gone, `reason_code` `mapper.walk.hazard_cleared`)
keeps the box with a "cleared, continue" line. The text scrolls inside the box
(the dock is capped at the stage's height) and the buttons stay in view. The box
is no live region; a separate assertive announcer speaks once per pause. There is no "avoid hazards"
routing by the player's decision.

Cross-zone room search matches NFC/case-folded `hint + desc` on the server and
returns at most the requested bound. Results show logical coordinates and a
bounded visual excerpt of the raw persisted description so same-named rooms
remain distinguishable; the description is not translated.

## Mapper «Add room…»

The cell menu of a real (non-pipe) room has «Add room…» (`ui/src/map/addRoom.ts`,
kept out of `pane.ts`). The dialog asks the server first with
`POST /api/sessions/{id}/map-room-add` `{zone,x,y,l,dry_run:true}`: the
answer lists the directions of the session's room format (only those are
offered; one whose next cell is taken is a disabled option with the reason)
the map revision and the map set id, which the write sends back as
`expected_revision` and `map_set_id` (`mapper.add_room.stale_revision` → the
dialog fetches the new revision and says so; another active set → 409
`mapper.knowledge.map_set_changed`). A change of floor, zone, map set or
language closes the dialog, like the zone dialogs. Length 1..30, more than 1 only for N/S/E/W; the traversal command
field is for a one-cell passage only. `checkAddRoom` mirrors the server's
refusals against the loaded zone so the reason shows before the click; the
server stays authoritative and its text is shown inline. While the dialog is
open the renderer draws the cells the write would create
(`MapRenderer.setAddRoomPreview`: a dashed square for the room, a dashed bar
per corridor cell, red while blocked). The dialog is not `showModal`: the top
layer would cover those cells; its backdrop takes the pane's clicks and Tab
stays inside. The preview line also names the floor of a U/D room (nothing is
drawn on the shown floor) and the exit the source room gains
(`sourceGainsExit`, mirroring `RoomHasExplicitExits`/`RoomExitsInDir`).
Enter / Ctrl+Enter submit, Escape cancels. Success sets a
sticky status line; the topology broadcast redraws every open pane.

A placeholder (`ph: true` in the slim room = `storage.Room.IsPlaceholder()`:
not a pipe, `verification_state = provisional`, `record_source = manual`) is
drawn with a dashed light outline, and its tip says it is not confirmed yet
and how to fill it (walk in with OBS on, or stand in it / «I'm here» and
«Update room from live data»). `paintRecord().placeholders` / `previews`
feed the E2E probe. `e2e/mapper-add-room.spec.ts` covers both flows.

## Mapper «Stretch passage…» / «Shift…»

`ui/src/map/stretch.ts` (kept out of `pane.ts`) is one dialog for two entry
points of `POST /api/sessions/{id}/map-rooms-shift` (`storage.TopoShiftRooms`):
the cell menu of a real room has «Stretch passage…» (`{zone, from, dir, k}`;
the directions offered are the room's N/S/E/W passages into a neighbouring
room as the loaded zone shows them, `passageDirections`; without one the item
is disabled with the reason), and the zone manager has «Shift…» next to «Move
to zone…» for the selected rooms (`{zone, rooms, dir, k}`, any of N/S/E/W).
The server computes the set for the quick form. Every change asks for a dry run
(debounced; a change event that leaves the request as it was — the distance
field's change on blur when Apply is clicked — keeps the preview). A refused
dry run is still 200 with `refused {reason, reason_code, cells, dir}` and the
set as far as it got. The canvas shows the plan through
`MapRenderer.setShiftPreview`: dashed squares where the moved rooms land (the
plan lists them by their cells now), dashed bars for the new corridor cells,
both red while refused, red rings on the cells the refusal names, and a
dashed trap marker (square and cross) on each death-trap mark copy
(`dt_copies`, recorded as `x,y,l:dt`). Apply
sends the dry run's `revision` as `expected_revision` and its `map_set_id`
(another active set: 409 `mapper.knowledge.map_set_changed`);
`mapper.shift.stale_revision` previews again and says so. The dialog follows
the add-room dialog (not `showModal`, Tab trapped, Escape, Ctrl+Enter, focus
back to the opener) and shares its lifecycle: `closeMapEditDialogs` closes
both on a floor, zone, map-set or language change, without moving the focus;
a 409 `mapper.knowledge.map_set_changed` previews again like a stale revision.
The summary counts rooms on the floor on screen and then each other floor
(`level` option), and names death-trap mark copies (`dt_copies`). When the
quick form's passage is part of a loop the server plans every room of the zone
beyond the line and says `line_fallback: true`: the dialog shows the
`.map-shift__loop` alert (`shiftLoopText`: rooms per floor, passages), Apply
becomes «Push the zone beyond the line», and only then does the write send
`line_fallback: true` (a write without it refuses the loop). After any
`refreshRooms` the route card closes when its target cell no longer holds the
room it opened on (`routeCardRoom`), the Knowledge window closes when its room
is no longer the one at its cell (both with a status note), and an open
bookmark list reloads. Both tell rooms apart by `SlimRoom.id` (a rename by
«Обновить комнату» keeps it); a fork renumbers rooms, so the Knowledge window
that follows one judges by name until `bindKnowledgeRoomID` takes the id again. Success sets a sticky status line with the Undo hint; a
selection shift leaves selection mode (its cells are stale). The topology
broadcast redraws every pane. `paintRecord().shifts` and the probe's `marker`
(the player's cell) feed `e2e/mapper-stretch.spec.ts`.

## Mapper localization

The canvas mapper uses the typed, dependency-free catalog in `ui/src/map/i18n.ts`.
Construct `MapPaneController` with the server-injected boot locale; do not fetch a
locale from the game loop. RubyMUD-authored labels, statuses, tooltips, ARIA copy,
and client-side validation belong in that catalog. Room/zone names, commands,
raw MUD output, parser direction vocabulary, and server/game values passed as
interpolation parameters must never be translated.

Keep English wording backward-compatible. Add both en/ru entries with matching
placeholders, and use the catalog plural API for counts. The room Knowledge
surface has its own typed catalogue in `ui/src/map/inhabitantsI18n.ts`; it updates
marked authored nodes in place so a language change preserves focus, unsaved
form values, the current catalogue query, and pending async work. NPC fields and
other MUD data remain raw interpolation values.

The rest of the interface has two more catalogs of the same shape. The game
window chrome (input bar, bottom toolbar, status/ticker pills, pane header and
menu, buffer search, side-panel empty states, reverse history search, first-run
hint) uses `ui/src/uiI18n.ts`: static nodes carry their keys in `data-i18n`,
`data-i18n-title`, `data-i18n-aria-label`, `data-i18n-placeholder` or
`data-i18n-alt` (set with `bindUiText`, or written in `index.html`), and
`applyUiLocale` relabels them in place. Copy drawn per update reads `uiI18n()`.
Settings outside the mapper tabs uses `ui/src/settings/settingsI18n.ts`; each
section takes a `locale` prop (default: boot locale), like the mapper sections.
`uiI18n.test.ts` and `settings/settingsI18n.test.ts` check en/ru parity and audit
markup and UI sinks for English literals against small allowlists.

The instance language is the app setting `language`: `auto`, `en` or `ru`
(unset or empty is `auto`; a new database seeds `auto`). One resolver,
`appi18n.ResolveLanguage` (`go/internal/i18n/language.go`), turns it into the
effective `en`/`ru` for the page boot (`window.APP_LANGUAGE`), the mapper copy,
the desktop window title and the session's game-log notices. `auto` resolves to
the system locale detected once at startup by the binaries
(`appi18n.InitSystemLocale`: `LC_ALL`, `LC_MESSAGES`, `LANG`, then the
`LANGUAGE` list, then AppleLanguages on macOS; the preferred UI languages,
then the variables, on Windows; `C`/`POSIX` name no language; a list gives its
first `en`/`ru` entry, matched as a whole subtag) and cached; until then, and in tests,
it is English (`appi18n.SetSystemLocale` stands in). `GET /api/app/settings`
returns the stored `language` plus `language_effective` and `language_system`;
Settings → App offers System (labelled with `language_system`), English and
Русский. The E2E stacks pin `LC_ALL=en_US.UTF-8` for their hosts.

Saving the instance language reloads the Settings page. After the database
commit, if the effective locale changed (auto may resolve to the one already in
use), the server also sends one `app_language_changed` event to each active
session and to each tab whose session is not connected. The game client accepts
only a supported locale, relabels the chrome, applies it to all active mapper
controllers and degraded-pane notices, retains it for panes mounted later, and
only then updates `window.APP_LANGUAGE`. Invalid live values are a
strict no-op. This path does not reconnect the game, reload a VM, or fetch locale
data at runtime.

`MapPaneController.setLocale` closes locale-bound overlays before rebuilding
static copy. Cached server-authored recording, walk, and tracker reasons cannot
be safely replayed in their old language: controls use a localized fallback,
terminal status is cleared, and cached `position_reason` is omitted until a fresh
`room_position` event restores it in the new locale. `i18nExtraction.test.ts` and
the Knowledge extraction test guard authored literals; parser direction tokens
remain on their narrow allowlists.

## Development

- **Build**: Vite compiles everything into `go/internal/web/static/`.
- **Dev Mode**: `npm run dev` in the `ui/` directory.
- **CSS**: Custom CSS variables for theme and font size.
