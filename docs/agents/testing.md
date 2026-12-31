# Testing & Quality Guide

Use this when you need to write tests, debug issues, or understand the project's quality standards.

## TDD (Test-Driven Development)
We prefer TDD for core logic, especially in the `vm` and `storage` layers. 

## The "Repro-First" Rule
When fixing a bug:
1. **Identify the bug**.
2. **Write a reproduction test case** that fails due to this bug.
3. **Verify the failure**.
4. **Fix the code**.
5. **Verify the test now passes**.

This ensures that the bug is truly understood and will not regress.

## Test Layers

### 1. Go Unit Tests
- Most logic in `go/internal/` has corresponding `_test.go` files.
- Run with: `go test ./...` or `make test`.

### 2. UI Tests (Vitest)
- Located in `ui/src/`.
- Run with: `npm run test` inside the `ui/` directory.
- Focused on ANSI parsing, history management, and rendering logic.

### 3. Smoke Tests
- Located in `scripts/smoke_test`.
- Used to verify that the server starts and basic functions (like DB opening) work in a real environment.

### 4. Live E2E
- `make e2e-mapper-reconciliation`: loopback-only fake MUD, its own temp SQLite and a random port. It also runs `e2e/update-notice.spec.ts`, which points mudhost at a loopback fake release feed (`MUDHOST_TEST_UPDATE_CHECK_URL`) and answers github.com links with a Playwright route; tests never reach GitHub.
- The same target runs `e2e/log-archive.spec.ts`: old invented log lines are seeded before mudhost starts (`LiveStack` `beforeMudhost`), the loopback-only `MUDHOST_TEST_LOG_ARCHIVE_MIN_BYTES` hook lets the archiver rotate them at once, Settings → Logs search must find them in the archive, and after the archive file is deleted search and download must work without that period and without errors.
- The same target runs `e2e/mapper-walks.spec.ts`: anonymized excerpts of a real RMUD session (`e2e/fixtures/walks`, served by `bin/e2e-walk-mud`) walked with OBS on and checked step by step against the expected outcome stored in each fixture. That outcome comes from `walkfixture.Expect`, a small mirror of the tracker's reconcile order and the autorecord rules, not an independent specification. After an intended mapper change, update `Expect` and rewrite the stored outcomes from the fixtures alone with `cd go && go test ./internal/e2e/walkfixture -run TestCommittedFixturesMatchTheirExpectation -update`. How fixtures are made and checked: `docs/dev/planned/mapper-reconciliation-live-e2e.md` («Полевые прогулки»).
- It also runs `e2e/mapper-brief.spec.ts`: RMUD's brief mode against `bin/e2e-five-room-mud --brief` (`go/internal/e2e/fiveroom/brief.go`, `LiveStack` `brief`). A step answers with the room's name and exits only, a look with the full room, and every answer ends with a prompt closed by IAC GA; the seeded gallery holds two rooms with the same name and exits. The map must follow brief steps (the twins by the step taken), stay green through a look, stop OBS at the first brief block without a conflict or a write, refuse «Записать комнату» on a brief room, stay red (not jump to a twin) after a recall into the twins until a look relocates it, and hold a recall into a room unique by name and exits at yellow until the look confirms it.
- It also runs `e2e/map-knowledge.spec.ts` on the default five-room loop: the «Knowledge» popup's Notes tab (a hazard and a strategy for Loop Room 3, the unsaved-close guard, the save), the hazard marker and hover tip, «☆ Add bookmark», the ★ bookmark list with its search, the route card's step-numbered hazard warning, «Go» with «Stop before a hazard cell» stopping on Loop Room 2 with the ahead notice (also after a reload), an MCP note appearing on the open map, an agent's long strategy on the paused walk (shown with its author; on a short window the text scrolls and Continue/Stop stay in view), and Continue into Loop Room 3. Run it alone: `cd e2e && npx playwright test map-knowledge.spec.ts`.
- And `e2e/mapper-add-room.spec.ts`: «Add room…» from Loop Room 1 three cells west (direction list with a disabled taken direction, the canvas preview, Ctrl+Enter, the dashed placeholder and the legacy pipe rows in the database, a second tab redrawn by the broadcast, the placeholder tip, one undo taking it all back), and on the door corridor world a placeholder east of Lantern Court filled by «I'm here» and «Update room from live data» after the player walks in. Run it alone: `cd e2e && npx playwright test mapper-add-room.spec.ts`.
- And `e2e/mapper-stretch.spec.ts` on the five-room loop: «Stretch passage…» from Loop Room 1 east by two (one passage offered, the canvas preview, the corridor rows in the database, a second tab redrawn), the player stepping east across the corridor in one green step; then Loop Rooms 4 and 5 selected and «Shift…» south by two (north refused with the cells ringed, the marker moving with the room the player stands in, the step north across the new corridor green), and two undos restoring the loop with the marker following. `STRETCH_SCREENSHOT_DIR` saves screenshots. Run it alone: `cd e2e && npx playwright test mapper-stretch.spec.ts`.
- It also runs `e2e/map-pane-live-room.spec.ts`, which holds the page's WebSocket `attach` (Playwright `routeWebSocket`) until mudhost has parsed the start room, so the map pane must learn that room from the attach restore.
- It also runs `e2e/scripting.spec.ts`, scripting as a player uses it, against `bin/e2e-script-mud` (`go/internal/e2e/scriptmud`, `LiveStack` `scriptMud`): a loopback MUD that greets each connection and never answers, plus a loopback HTTP control side the test drives through `stack.pushLines(...)` (lines to the client, ANSI allowed) and `stack.receivedCommands(after)` (every command line the client sent, exactly as received). Rules are made only by typing into `#input` or clicking in Settings; the API and the database only assert. Covered: `#alias` with `%0`/`%1`/`%2`, a Cyrillic alias, `#var`/`$var`, `;` lists, an alias expanding into another alias and a variable read at run time, `#N`, speedwalk, `#if`; `#action`/`#act` with captures, a trigger storing a capture in a variable, near-miss lines that must not fire, a button trigger; `#highlight` (computed DOM style), `#sub` with captures, `#gag`; `$var` pattern templates following a variable change; `#unalias`, `#unaction`, `#unhighlight`, `#unsub`, `#unvar`; the same alias, trigger, variable, highlight, substitution and gag made in Settings, working live, edited, switched off and deleted there; console rules listed in Settings; simple `%1`/`%w`/`%d` patterns typed in the console (unanchored, literal dots) and one made in Settings in pattern mode with its regexp preview, while console regexps are written `/re/`; `#group off` silencing a trigger and a highlight live and in the Settings Groups tab, `#group on` restoring them; a `#math` counter kept by a trigger and used in the command it sends; an unknown `#command` (typed or from an alias) shown as a local error and never received by the MUD, and `#send` delivering a literal `#` line; and everything again after a page reload and a mudhost restart. Run it alone (after the wrapper has built `bin/`): `cd e2e && npx playwright test scripting.spec.ts`.
- It also runs `e2e/hotkeys.spec.ts` against the same scripting MUD: hotkey rows stored with JMC key names (`NUM8`, `ADD`, `MIN`, seeded with `beforeMudhost` as an older import left them) must fire on the numpad as they are, with NumLock on (real key presses) and off (a synthetic `ArrowUp` keydown with code `Numpad8`), without typing a digit or walking the history in `#input`, and an older `home` row must still fire from a NumLock-off Numpad7; the Settings shortcut field must record numpad keys, leave Ctrl combinations to edit typed text and record them over selected text, flag `num_8` as a duplicate of `NUM8`, and a key bound there must fire in the game. Run it alone: `cd e2e && npx playwright test hotkeys.spec.ts`.
- Walk fixtures must never carry real game text (room names, descriptions, zones, creatures, chat, prompts, character names, times). Run `make e2e-fixture-leakcheck LEAKCHECK_DB=<recorded db>` before committing any fixture; it reads the logs read-only and skips when the database is absent. Raw extractions stay in gitignored `tmp/`.
- **No real game text anywhere in the repo.** Every test, fixture, mock and doc example uses an invented "test location": invented room names, descriptions, zones, creatures, character names, chat, prompts and stats, keeping only the SHAPE a test needs (exits, doors, geometry, twins, format quirks, digit counts). Before committing any fixture or test text, run `make leakcheck-repo LEAKCHECK_DB=<recorded db>`. It scans every tracked text file, and every new one that is not gitignored, against the recorded logs, map rooms and sent commands, opened read-only. It reports runs of 5+ words whose every three-word window occurs in real text, real room/zone names standing alone (quoted, a whole line, between punctuation), and proper nouns (words the logs write capitalized mid-sentence at least 20 times per lower-case use, and that the repo never writes in lower case). The report quotes real text, so it goes to the gitignored `tmp/leakcheck-repo/report.txt`. The target skips with a message when the default `data/mudhost.db` is absent and fails when an explicitly given `LEAKCHECK_DB` is missing. Protocol lines the rmud profile must recognise (refusals, darkness, scan prefixes) are the only exceptions, listed in the reviewed `go/internal/leakcheck/allowlist.txt`. Never add a room, zone, creature or character name there; invent one instead, and rerun the check, because dictionary-looking names are often real too.
- `make e2e-demo` (opt-in, not in release-check) records the "map written from scratch" demo video to `tmp/e2e-demo/mapper-demo.mp4`.
- Any throwaway mudhost runs from `bin/mudhost` on a non-live port against a DB **copy**. Never restart or stop the live `rubymud` systemd unit for a test; that is `make deploy`'s job only (see `AGENTS.md`, Live Service).

## Best Practices
- **Mocking**: Use interfaces to mock external dependencies like the database or network.
- **Table-driven tests**: Preferred for complex logic like command parsing or expression evaluation.
- **Coverage**: Aim for high coverage in core engine components.
