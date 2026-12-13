# Engine & VM Guide

Use this when you need to understand or modify the MUD command processing engine, scripting logic (triggers, aliases, variables), or the custom VM.

## Core Philosophy

The engine aims for **TinTin++ compatibility** at the syntax level. This allows users to import legacy configurations from JMC, Tortilla, and TinTin++.

## Processing Pipeline

### Output (MUD to User)
1. **Normalization**: Transport layer handles charset conversion and line splitting.
2. **Canonical Storage**: Each line is stored as a `log_entry` in SQLite.
3. **Substitutions (`#sub`)**: Text replacement.
4. **Gag (`#gag`)**: Suppression of lines matching a pattern.
5. **Triggers (`#action`)**: Pattern matching with side effects (sending commands, echos).
6. **Highlights (`#highlight`)**: Adding color/style overlays.
7. **Overlay Layering**: Final set of `log_overlays` is sent to the UI.

### Input (User to MUD)
1. **Separator Split**: Split by `;` (respecting `{}` nesting and quotes).
2. **Variable Substitution**: `$varname` -> `value`, per statement, right before it runs
   (code-bearing commands `#if` and `#math` get variables as values instead).
3. **Prefix Check**: A statement starting with `#` is a system command
   (`dispatchCommand` in `commands.go`). An unknown `#name` is a visible local
   error (`unknownCommandResults`) and is **never** sent to the MUD; `#send {text}`
   is the way to send a line that starts with `#`. Past `maxExpandDepth`
   (`tooDeepResults`) plain statements are sent unexpanded but `#` statements
   are reported and dropped, never sent.
4. **Alias Expansion**: `name %1 %2` -> `template`.
5. **Speedwalk**, then **send** to the MUD.

Errors meant for the user (`errorResults` in `results.go`) stay visible even when
the command ran inside an alias or trigger; plain echoes from scripts are internal.

## Pattern Syntax

Pattern rules (`#action`, `#sub`, `#gag`, `#highlight`) store the pattern text
exactly as written plus `pattern_syntax` (`regex` or `pattern`, migration `038`;
rows from before it are `regex`). Translation lives in
`go/internal/rulepattern`:

- `pattern` (simple): `%0`-`%9` any text (lazy in the middle, greedy at the end),
  `%d` digits, `%w` a word, `%%` `%^` `%$` `%/` the literal character, `^`/`$`
  anchor only at the very start/end, everything else literal
  (`regexp.QuoteMeta`, with `$` written `\x24` so the VM's `$name` expansion
  never touches it), `$name` (name starting with a letter or `_`) kept as a
  variable token. `rulepattern.Compile` returns the regexp plus `Groups`, the
  `%N` each capture group binds (out-of-order `%2 ... %1`, `%d`/`%w` numbering).
- `regex`: a Go regexp (RE2, no lookaround) template.
- Console: `{text}` is `pattern`, `{/re/flags}` (flags from `imsU`) is `regex`
  (`rulepattern.ParseConsole`; `FormatConsole` for listings and `.tt` export,
  which writes a simple pattern that reads as `/re/` as `%/re/` so it pastes
  back as the same rule).
- A rule's identity is its pattern text **and** syntax: console
  `#highlight`/`#sub`/`#gag` upsert on both, so re-running an old bare-regexp
  command never flips a stored regexp to a simple pattern
  (`otherSyntaxNotice` tells the user). `#un*` take the braced argument
  verbatim (`unArgument`); `/re/` names the regex rule, bare text that text in
  either syntax (`storage.RuleRef`), and nothing removed is a visible
  `not found`.
- Triggers also have `priority` (migration `039`, default 5, lower first, JMC
  semantics); the VM sorts by priority, then profile layer, then position
  (`storage.SortTriggersByPriority`, stable).

The JMC argument order `#action {p} {c} {priority} {group} {button}` is parsed by
`storage.ActionArgs`: a 3rd argument of digits is the priority, otherwise it is
the group (old scripts keep working).

## Pattern Template Matchers

Pattern-based rules must store the user-authored pattern template and use the shared compiled matcher layer (`vm/pattern_matcher.go`).

- Do not expand `$var` when saving pattern rules.
- A simple pattern is translated to a regexp template when matchers are
  compiled (`compileMatcherTemplate`), then its `$var` tokens are expanded like
  a regex rule's; the stored text is never rewritten.
- Capture lookups go through `CompiledMatcher.captures` / `captureIndices`,
  which apply `Groups`; do not index regexp submatches directly.
- Pattern variables are resolved during matcher compilation, not on every incoming line.
- Variable values inside patterns must be treated as literals with `regexp.QuoteMeta`.
- Undefined `$var` in pattern templates expands to an empty string.
- Variable changes rebuild compiled matchers; do not add ad-hoc regex caches in individual consumers.
- Do not add a native non-regex matcher unless benchmarks show the compiled regex path is still a bottleneck.
- `vm.PreviewSubstitution` and `POST /api/patterns/preview` run a rule through
  this same matcher for the Settings editor; do not reimplement matching in the UI.

## Key Components

- **`go/internal/vm`**: Core parser and evaluator for commands and expressions.
- **`go/internal/session`**: Manages the lifecycle of MUD connections and state.
- **`go/internal/storage`**: Handles persistence of rules (aliases, triggers) and logs.

## Scripting Features

- **Variables**: Persistent by default in SQLite.
- **Aliases**: Support for recursion (max depth 10) and positional arguments.
- **Groups**: Rules can be grouped and enabled/disabled together via `#group {on|off} {name}`
  (`storage.SetGroupEnabledForProfiles` over every profile of the session, then a
  rule reload) or the Settings Groups tab.
- **Expressions**: `#if` and `#math` share `EvalExpression` (`vm/expr.go`, expr-lang
  behind a validator): variables and captures are values, numeric functions
  `int float round floor ceil abs min max` are whitelisted, ranges `..` and pipes
  `|` are rejected so an expression cannot allocate or loop. `#math` stores via
  `storeVariable` (same as `#var`); in `#math` only an unset or empty variable
  is 0 in arithmetic (`evalOptions.emptyVarsAreZero`; `#if` keeps it ""),
  integer overflow is caught by re-evaluating in floats (`checkIntOverflow`),
  and fractions are stored to 12 significant digits. `#strop` covers string
  operations by rune.

## Built-in Time Variables & Timezone

`$DATE`, `$TIME`, `$HOUR`, `$MINUTE`, `$SECOND` expand in the **session's
timezone**, not the host zone. The VM holds a `*time.Location` (default UTC);
`$TIMESTAMP` stays a zone-independent Unix epoch. See `builtinVarAt` in
`internal/vm/expand.go`.

The location is driven via `(*VM).SetLocation`:

- On connect, `Manager.Connect` seeds it from the session's stored `timezone`.
- The WS handler passes the browser zone (`tz` query param); a following session
  (`tz_follow=1`) persists it and pushes it to the VM, while a pinned session
  (`tz_follow=0`) is left untouched (`Session.ApplyClientTimezone`).
- A manual Settings edit re-syncs a live VM immediately via
  `Manager.UpdateSession` → `Session.SetTimezoneLocation`.

`SetLocation` is race-safe (`atomic.Pointer[time.Location]`); a nil location
resets to UTC. Time text already baked into a stored line is not reformatted.
