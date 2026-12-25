# RubyMUD Lua API (prototype)

Scripts are Lua 5.1 (gopher-lua). A session runs the scripts of all its active
profiles: scripts of the primary profile first, then lower-priority profiles,
each profile's scripts by name. Every script has its own Lua state: globals,
`state{}` and `store()` tables are private to it, and an error or a stop in one
script never affects another.

A script's top level runs once when it loads (session connect, `mud_lua_put`,
`mud_lua_set_mode`, `mud_lua_reload`, `#lua reload`). There it registers
handlers: triggers, aliases, watchers, panels, timers. Reloading resets all in-memory state and cancels
pending timers.

## Modes

| mode | what happens |
|---|---|
| `off`  | not loaded |
| `dry`  | runs on the live stream (triggers, aliases, timers), but `send()` and `setVar()` are only recorded as `dry_command` and printed as `[lua dry] <script> would send: cmd => expansion`. The expansion is what typed input would make of the command (aliases, `$variables`, `;` lists, speedwalk), computed without running anything: `#` client commands and script aliases in it are listed as "not run". `gag()` is recorded but the line stays visible. A dry `setVar` is seen only by the same script's `getVar` during the same handler run, never by other scripts or the VM. A dry alias never takes the typed statement: its would-be sends are recorded and the statement goes on to VM aliases and the MUD exactly as if the alias did not exist. Panels and `echo()` work. |
| `live` | acts |

A new script saved through MCP is `dry` unless a mode is given. Recommended
flow: `mud_lua_test` on recorded lines → `mud_lua_put` (dry) → watch
`mud_lua_status` on the live game → `mud_lua_set_mode live`.

## Triggers

```lua
createTrigger(pattern, function(v) ... end)
```

The handler runs for every MUD line the pattern matches (the plain text, ANSI
colours stripped). Lines hidden by a `#gag` rule never reach Lua. Lua runs
after the VM's triggers are matched and before the line is stored and shown,
so the VM trigger actions of the same line run after the Lua handler.

For example, with a VM trigger `#action {^HP %1} {#var hp %1}` and a script

```lua
createTrigger("^HP %1", function(v) echo("old " .. tostring(getVar("hp")) .. ", new " .. v[1]) end)
```

the line `HP 120` (after `HP 90`) prints `old 90, new 120`: the script sees the
line before the VM trigger stored the new value. Use the capture (`v[1]`), or
read `$hp` on a later line or in a timer.

`v[1]`, `v[2]`, … are the captures, `v[0]` the whole match, `v.line` the whole
line, and `v:getParameter(n)` is `v[n]`.

Pattern syntax:

- **Tortilla style** (default): `%0`…`%9` capture any text (non-greedy; a
  capture at the very end takes the rest of the line), everything else is
  literal (`.`, `(`, `*`, `[` are plain characters). A leading `^` anchors
  at the line start, a trailing `$` at the end. Without anchors the pattern may
  match anywhere in the line.
  `"^%1 hits %2."` matches `Grumbo hits Tilda.` with `v[1]="Grumbo"`,
  `v[2]="Tilda"`.
- **Regexp**: a pattern written `/like this/` is a Go RE2 regular expression
  (no backreferences or lookaround). Groups are the captures:
  `"/^HP (\\d+)\\/(\\d+)$/"` (in a Lua string a backslash is written twice).

Lua's own string patterns (`string.match`, `gmatch`, `gsub`) work inside
handlers as usual.

## Aliases

```lua
createAlias("mk", function(a) ... end)
```

Runs when the player types `mk goblin now` (or an agent sends it with
`mud_send_command`, or a VM alias, a trigger or a script `send()` produces it).
`a[1]`, `a[2]`, … are the words after the name (a `{…}` group is one
word, as for VM aliases), `a.all` all of them joined with spaces, `a.line` the whole
statement, `a.name` the alias name; `a:getParameter(n)` is `a[n]`. An alias may
be one word, not starting with `#`.

Order: an enabled VM alias (`#alias`, Settings) with the same name wins; the
script alias runs only when no VM alias of that name exists (a warning is
printed at load when a VM alias hides one). Among scripts the first loaded
live one wins; dry scripts' aliases of that name before it also run, but only
record what they would send.
The alias replaces the typed statement: what it `send()`s is expanded like typed
input one level deeper, so `mk x;look` works, a script alias may call VM
aliases and VM aliases may call it. The VM's expansion depth limit (10) also
ends a loop (an alias that sends itself): the innermost statement is then sent
as is. `gag()` is not available in an alias.

## Client commands

- `#lua reload` — reload this session's scripts (state and timers reset); load
  errors are printed.
- `#lua status` — one line per script: mode, state, counters, aliases, last
  error.

They never reach the MUD and work from the input line, VM aliases, triggers
and `send()`.

## Acting

| function | effect |
|---|---|
| `send(cmd)` | send a command. It goes through the same pipeline as typed input: VM and script aliases, `$variables`, `;` lists, speedwalk and `#` client commands (`#var`, `#group off x`, `#lua status`, …). A text with newlines is several commands. Commands from a trigger handler are sent right after the line (like VM trigger commands, shown as a command hint on that line); commands from an alias replace the typed statement; commands from timers go through the session's command queue. |
| `echo(text)` | print a local line in the main window (ANSI allowed: `"\27[1;33mtext\27[0m"`) |
| `print(...)` | `echo` of the arguments joined with tabs |
| `gag()` | hide the current MUD line (only inside a trigger handler or a watcher it caused). The line is still stored in the log (hidden, as `#gag` does) and other triggers still see it. Use it so a status poll every few seconds does not flood the window. |

Every command, echo, gag, variable write and error is recorded in the session's
Lua activity log (`mud_lua_status`) with the script, the cause and the MUD line
that caused it. When two active profiles have a script of the same name, both
are shown as `name@profile`.

## Variables

| function | effect |
|---|---|
| `getVar(name)` | the session variable `$name` (the same layering as `#var`), or `nil` |
| `setVar(name, value)` | set `$name` like `#var {name} {value}` (persisted, shared with aliases and triggers). The value is converted to a string. In `dry` mode it is only recorded. |

A `setVar` is visible to `getVar` at once, in every script, for the rest of the
handler; the VM sees it right after the handler returns (in an alias: before the
alias's commands are expanded, so `send("kick $t1")` after `setVar("t1", …)`
uses the new value).

A death trap's safety-condition variable (see the map's death traps) can only
be changed by the player: a script's `setVar` or `send("#var …")` of it is
refused and reported, as for an agent's `mud_send_command`.

## Time and timers

Time comes from the engine clock: the real clock in a session, the recorded
lines' timestamps in `mud_lua_test`.

| function | returns |
|---|---|
| `now()` | seconds since the epoch, with fractions (sub-second precision) |
| `os.time()` | whole seconds since the epoch; `os.time{year=…}` converts a date table |
| `os.clock()` | seconds since the scripts loaded (with fractions) |
| `os.date(fmt [, t])` | formatted date of `t` (default: now); `"!%H:%M:%S"` is UTC |
| `after(sec, fn [, id])` | run `fn()` once after `sec` seconds (fractions allowed, 0…604800); returns the timer id (`id`, or a new number). `after` with the id of a pending timer replaces it (like TinTin `#delay {name}`). |
| `cancel(id)` | cancel a pending timer; returns `true` if one was pending |

Timers run one at a time with the line handlers (never in parallel with them),
under the same time limit, and are attributed as `timer <id>`. At most 256
pending timers per script.

```lua
-- retry a kick 3.9 s later unless the fight ended
after(3.9, function() if fight.on then send("kick " .. fight.target) end end, "kick")
```

## State

| function | returns |
|---|---|
| `state{...}` | the table you pass (or a new one): temporary state, lives until the script reloads |
| `store("name")` | a named table of the script; in this prototype it is in memory only (not yet saved to the database) |

## Watchers

```lua
watch(function() return party.tank_low end, function(new, old) ... end)
```

After every handler run (trigger, timer) of the script, `select()` is called;
when its value changed (compared as JSON) `fn(new, old)` runs. The first call
only remembers the value. `old` is the previous value as JSON text.

## Panels

```lua
panel("Group", function()
  return grid{ columns = { "Name", "HP" }, rows = { { "Tilda", bar(120, 400) } } }
end)
```

`panel()` with a name the script already used replaces that panel (calling
it from a handler does not add one per line). `render()` returns one block or a list of blocks. The host re-renders a
script's panels after its handlers ran, at most every 100 ms, and sends the
browser a frame only when it changed. Panels of all scripts are shown together
in the `~panels` buffer, in script order; `mud_lua_status` returns the frame as
JSON. A frame is data, never HTML.

Blocks:

- `grid{ title = "…", columns = { … }, rows = { { cell, … }, … } }` — a table
- `flex{ title = "…", cell, cell, … }` — wrapped cards
- `lines{ title = "…", "text", "text", … }` — text rows

Cells (a plain string or number is a text cell):

| cell | meaning |
|---|---|
| `text(v [, level])` | text |
| `bar(value [, max=100 [, level [, label]]])` | a bar; without level: good > 60 %, warn > 30 %, else bad |
| `badge(text [, level])` | a tag |
| `button(text, command [, level])` | the player's click sends the command |
| `stat(value [, label [, level]])` | a big value with a caption |

Levels: `good`, `warn`, `bad`, `info` (the theme picks the colours).

## Limits

- **Time per call**: every call into Lua (a trigger handler, alias, timer,
  watcher, render) may run 50 ms, loading a script 500 ms; a call over it is
  aborted with `time limit exceeded`. This covers everything the call does:
  library functions (`table.sort` included), `__tostring` run by `print`,
  and turning a watch or panel value into data. The pattern functions also
  stop after 20 million matcher steps or 200 000 levels of backtracking
  (`pattern/input too complex`; `"^(.*)$"` still works on 200 000
  characters).
- **Time per batch**: a batch is one MUD line (its triggers, the watchers
  they wake, the panels they redraw), one typed line (all the script alias
  calls it causes, an alias that sends another included), one timer tick,
  or one panel redraw. In a batch each script may spend 100 ms, and all
  scripts together 200 ms (a timer tick: 100 ms). A call starts only if its
  whole 50 ms limit still fits, so a script can count on 50 to 100 ms per
  batch, depending on how its time splits between calls. A call that does
  not fit is skipped and reported as `busy`: a line's remaining handlers do
  not run; a typed alias that cannot run still takes the line (nothing is
  sent) and says so; a tick's remaining timers fire in the next tick, 20 ms
  later (in `mud_lua_test`: 20 ms later in recorded time, in order); a
  redraw keeps the last frame of the panels it did not reach and goes on
  from there soon; watchers it did not reach run with that redraw, so a
  change is reported late but not lost.
- **Stops**: running over a limit is a time hit, at most one per batch: a
  timeout, or the script's own 100 ms used up. When all scripts' time runs
  out while each stayed within its own share, that is only a notice. 3 batches in a row with a time hit, or 3
  memory-limit hits in a row, stop the script (`stopped` in the status, its
  handlers, timers and panels removed) until the next reload; a batch
  without one clears the count, so an occasional slow line is fine. A call
  that still has not returned 750 ms after its limit (stuck in a library
  call) is abandoned: the script is stopped as `hung` and the session goes
  on without waiting for it. A stopped or hung live script still answers its
  aliases until the next reload (`is stopped: … — #lua reload`), so the
  typed word is not sent to the MUD by accident. A script whose timers fire more than 1000
  times in one second (on the script clock: real time live, the recorded
  time in `mud_lua_test`) is stopped (`timer storm`).
- **Sizes**: no string can be longer than 16 MB (`..` refuses longer:
  `string length overflow`); `string.rep`, `string.gsub`, `string.format`,
  `table.concat` and `print` refuse results over 1 MB (`string.format`
  checks before it formats, and refuses widths or precisions over 99);
  `os.date` formats are at most 1024 bytes; `unpack` and `string.byte`
  return at most 8000 values. A watch value or a panel's render result may
  hold at most 100 000 values and 1 MB of text (a table that contains itself
  is shown as null). One script's panels may take 256 KB of the frame (a
  panel past that shows a notice instead) and the whole frame 1 MB (panels
  past that are left out, with an error).
- **Counts**: a script may have 256 triggers, 256 aliases, 256 watchers, 64
  panels and 256 pending timers.
- **Memory**: the server cancels a call during which more than 256 MB is
  allocated (`memory limit exceeded`; the watchdog sees the whole server, so
  a single hit may be someone else's and only repeats stop the script).
  What a script keeps between calls (globals, `state{}`/`store()` tables,
  handlers) is counted every few seconds, from the script's time; over
  1 000 000 values or 64 MB the script is stopped. A count that runs out of
  time is retried with more time; three in a row that cannot finish stop it
  too.
- **Commands**: at most 10 `send()` per second per script, bursts up to 20;
  the excess is dropped and reported as an error. `echo()`: 20 per second,
  bursts up to 50. A command or a `setVar` value may be at most 4096 bytes; an
  echo over 16 KB is cut, an error message over 2 KB. Activity log entries
  keep 2 KB of text.
- Recursion depth is limited (deep recursion is an error, not a crash).
- Repeated identical errors are printed at most once every 2 seconds per
  script (all are still in the activity log).

## Sandbox

Available: the base library (`pairs`, `ipairs`, `pcall`, `error`, `type`,
`tostring`, `tonumber`, `select`, `setmetatable`, `rawget`, …), `string`,
`table`, `math`, and `os.time`, `os.clock`, `os.date`, `os.difftime`.
Lua 5.1 string patterns work as in the reference manual, the frontier
pattern `%f[set]` included (and, as in 5.1, `gmatch` treats a leading `^` as
a plain character).

Not available: `io`, `os.execute`/`remove`/`rename`/`exit`/`getenv`/…,
`require`, `package`, `module`, `dofile`, `loadfile`, `load`, `loadstring`
(no code or bytecode loading at run time), `debug`, `coroutine`,
`collectgarbage`, `getfenv`/`setfenv`. There is no network or file access.

## Testing

`mud_lua_test` runs a script in an isolated engine with no MUD: `send()` is only
captured, time is virtual and follows the input lines' timestamps (so "retry
after 8 s" or "poll at most every 3 s" behave as in the recorded fight), and due
timers fire between lines. Input: `lines` (invented lines, optionally with
`at`), `log` (stored MUD output between two times) or `output` (a range of log
entry ids; only server output, never your own commands or echoes). Lines with
`input: true` are typed by the player and run script aliases (in a test there
is no VM: an alias's `send()` is captured as written, not expanded). The result lists
every line or timer that made the script do something, totals, errors, final
variables and the final panels frame. `vars` seeds `getVar()`. The whole run
may take `time_limit` seconds of wall-clock time (default 20, max 120); a run
cut short says how far it got.

## Worked example

```lua
-- Polls the group status every 5 s while fighting, hides the poll's reply,
-- heals the tank below 35 % once per drop and shows a panel.
local cfg  = { tank = "Tilda", heal_at = 0.35 }
local s    = state{ fighting = false, hp = {}, healing = false, polled = 0 }

createTrigger("^You attack %1", function(v)
  s.fighting = true
  after(0, function() poll() end, "poll")
end)
createTrigger("^%1 is dead!", function() s.fighting = false ; cancel("poll") end)

function poll()
  if not s.fighting then return end
  s.polled = now()
  send("group")
  after(5, poll, "poll")
end

-- "Group: Tilda 120/400" — the reply to our poll: remember it, hide it
createTrigger("^Group: %1 %2/%3$", function(v)
  s.hp[v[1]] = { hp = tonumber(v[2]), max = tonumber(v[3]) }
  if now() - s.polled < 2 then gag() end
end)

watch(function()
  local t = s.hp[cfg.tank]
  return t ~= nil and t.hp / t.max < cfg.heal_at
end, function(low)
  if low then send("cast heal " .. cfg.tank) end
end)

panel("Group", function()
  local rows = {}
  for name, m in pairs(s.hp) do rows[#rows + 1] = { name, bar(m.hp, m.max) } end
  return grid{ columns = { "Name", "HP" }, rows = rows }
end)
```
