# rubymud

Local-first MUD host and browser client.

## Which File To Download

Each [release](../../releases) has two kinds of download:

| File | What it is |
| --- | --- |
| `RubyMUD-mac.zip` | **Desktop app for macOS** (Apple Silicon and Intel). Unzip and run `RubyMUD.app`: the game opens in its own window. It only runs on this computer and does not open network access. |
| `RubyMUD-windows.zip` | **Desktop app for Windows** 10 and 11 (x64). Unzip and run `RubyMUD.exe`. Same app as on macOS. |
| `RubyMUD-linux-x86_64.tar.gz` | **Desktop app for Linux** (x86_64; Ubuntu 22.04, Debian 12, Fedora 36 or newer). Unpack and run `RubyMUD/rubymud`; needs WebKitGTK 4.1 (see below). Same app as on macOS. |
| `mudhost.exe`, `mudhost-mac-arm`, `mudhost-mac-intel`, `mudhost-linux-amd64` | **Server** for your own machine or server (Windows, macOS, Linux). Run it and open it in a browser, including from a phone or another computer (see [Using A Downloaded Binary](#using-a-downloaded-binary)). |

**macOS:** the app is not signed by Apple, so macOS blocks its first launch. Right-click `RubyMUD.app` → Open → Open (on macOS 15 and later: System Settings → Privacy & Security → Open Anyway), or run this in Terminal, in the folder that contains `RubyMUD.app`:

```sh
xattr -dr com.apple.quarantine RubyMUD.app
```

If macOS says that `RubyMUD.app` "is damaged and can't be opened", the download is fine: that is how macOS reports the quarantine flag on an unsigned app, and the same `xattr` command fixes it.

**Windows:** the app is not code-signed, so on the first launch SmartScreen may say "Windows protected your PC". Click "More info" → "Run anyway" (in Russian: «Подробнее» → «Выполнить в любом случае»). The window needs the Microsoft Edge WebView2 Runtime, which Windows 10 and 11 normally have; if it is missing, RubyMUD says so and offers to download Microsoft's installer.

**Linux:** install the WebKitGTK 4.1 runtime once: `sudo apt install libwebkit2gtk-4.1-0` (Ubuntu, Debian, Mint) or `sudo dnf install webkit2gtk4.1` (Fedora). Then run `./rubymud` in the unpacked `RubyMUD` folder, or run `./install.sh` there to put it in your applications menu (it copies the program to `~/.local/bin` and adds a menu entry and icon under `~/.local/share`, no sudo).

The desktop app keeps its data in a per-user folder: `~/Library/Application Support/RubyMUD` on macOS, `%AppData%\RubyMUD` on Windows and `~/.config/RubyMUD` on Linux. It holds `mudhost.db`, the `config/` folder for `.tt` profile files (import them from Settings → Profiles), the log `rubymud.log` (it records the commands you send, so only you can read it), and `desktop-port`. The window's own settings (font size, layout, command history) are kept by the system web view, separately for each local address: in `~/Library/WebKit/com.rubymud.desktop` on macOS, in `%LocalAppData%\RubyMUD\WebView2` on Windows (not in the roaming profile) and in `~/.local/share/rubymud` on Linux; `desktop-port` is the local port the app reuses so the window finds them again on the next launch. Settings opens in a second window; links and log downloads open in your browser. Closing the main window stops the app and disconnects its game sessions. To play from a phone or another computer, use the server build instead.

**First launch.** With a fresh data folder the window opens with a short setup: pick the interface language (Русский / English; it starts in your system's language, and finishing in it keeps the app following the system, while picking the other one fixes it) and how to start:

- **RMUD (rmud.org)**: a session "RMUD" (`rmud.org:4000`, the builtin `rmud` room format) with the profile "RMUD" and walking hotkeys, shown in a hint above the command input.
- **Your own server**: a session for any MUD: name, host and port, optionally commands to send after connecting (one per line; anything written there, a password too, is stored in plain text in `mudhost.db`), MCCP compression (on by default) and the room format for the map (for `alteraeon.com` it switches to `alter-aeon` by itself, unless you picked one).
- **Empty profile**: no session yet; add one later in Settings → Sessions.

Press Finish and the app opens, the game on the left and the map on the right. It does not connect by itself: press the connect button at the bottom right when you are ready. The setup runs once; a data folder already in use (including one from RubyMUD 0.3.0) never shows it. Everything chosen there can be changed later in Settings. Maps are not included: import a ZIP of `.mm2` files in Settings → Map Sets (the empty map pane has a button for it), or create an empty map set there and map the game as you play (see [Mapping a MUD without ready maps](#mapping-a-mud-without-ready-maps-example-alter-aeon)).

**Interface language.** Settings → App → Interface Language offers System, English and Русский. System follows the language of the computer RubyMUD runs on, read once at startup. For the desktop app that is your computer: the macOS preferred languages, the Windows display languages, the locale variables on Linux. For the `mudhost` server it is the server's locale: `LC_ALL`, `LC_MESSAGES`, `LANG`, then the `LANGUAGE` list; on macOS, when none of them names a language, the system's preferred languages. From a list (`LANGUAGE`, the macOS or Windows preferences) the first English or Russian entry counts, so `uk:ru` means Russian. Russian (`ru`, `ru_RU`, `ru-RU`…) means Russian, anything else English. A server with no locale, or with `C`, `C.UTF-8` or `POSIX`, resolves System to English. For the systemd service below, add `LANG=ru_RU.UTF-8` to `~/.config/rubymud/env` (the unit's `EnvironmentFile`; `LC_ALL` or `LC_MESSAGES`, if set, win over `LANG`) and restart it; for Docker pass `-e LANG=ru_RU.UTF-8`; or pick the language explicitly in Settings. New data folders start on System. A database that already has a stored language keeps it (for one created by 0.3.0–0.3.2 that is English unless you changed it; one from before 0.3.0 stored none and gets System): choose System in Settings to follow the computer.

**New versions.** The app does not update itself. Once a day it asks the public GitHub API (`api.github.com`) for the latest release of this repository and, when a newer one is out, shows "Version X is out — download" next to the connection status; × hides that version. The request carries only the app version in its User-Agent: no cookies, no identifiers, nothing about your games. Turn it off in Settings → App → Check for updates (Check now is there too); when it is off no request is made. The check is on by default in the desktop app and off in the `mudhost` server build.

The hotkeys of the RMUD profile, also shown in a hint above the command input:

| Keys (Mac) | Command |
| --- | --- |
| fn + ⇧ + ↑ / ↓ / ← / → | север / юг / запад / восток (north / south / west / east) |
| ⌃O / ⌃L | вверх / вниз (up / down) |
| ⌃I | смотреть (look) |
| ⌃P | оглянуться (look around) |

On a Mac, fn + arrows are PageUp / PageDown / Home / End, so the walking keys are stored as `shift+pageup`, `shift+pagedown`, `shift+home` and `shift+end`; on another keyboard press Shift with those keys. Change or add hotkeys in Settings → Hotkeys, profile RMUD.

![RMUD hotkeys on a Mac keyboard](docs/images/rmud-keys-mac.svg)

If you downloaded a ready-made binary (`mudhost.exe` on Windows), the most important folders are:

- `data/mudhost.db` - your local database
- `data/config/` - import/export folder for `.tt` profile files

If you already have your own `.tt` file, put it into `data/config/`, start `mudhost`, open `http://localhost:8080/settings#profiles`, and import it from the `Files in config/` section.

The current runtime is Go-based. The browser UI source of truth lives in `ui/` and is built with Vite into Go-embedded static assets under `go/internal/web/static/`.

## Source Of Truth

- Frontend source of truth: `ui/`
- Generated frontend assets: `go/internal/web/static/`
- Generated assets are not committed on purpose
- Anyone who clones the repo is expected to build the UI locally

`make run` and `make build` already rebuild the frontend before starting or compiling the Go server.

## Requirements

- Go
- Node.js + npm
- `sqlite3`

## First-Time Setup

## Using A Downloaded Binary

If you are not building from source and just want to run the app:

1. Put `mudhost.exe` in any folder you like.
2. Create a `data/` folder next to it if it does not exist yet.
3. Put your `.tt` profile files into `data/config/`.
4. Start `mudhost.exe`.
5. Open `http://localhost:8080/settings#profiles`.
6. In `Files in config/`, click `Import` for your `.tt` file.
7. Open the `Sessions` tab and make sure the imported profile is attached to your session.

Expected layout:

```text
mudhost.exe
data/
  mudhost.db
  config/
    my-profile.tt
    healer.tt
```

Notes:

- `data/mudhost.db` is created automatically on first start
- `data/config/` is created automatically on first start
- exported profiles are also written back into `data/config/`

### Maps

The map pane works with `.mm2` maps. Import them in Settings → Map Sets as a ZIP archive. The repository ships no maps. The RMUD maps come from the `rmud.rar` archive (81 zones, 565 KB) posted in the RMUD chat on 2021-08-30: https://t.me/rmudchat/66454. Repack it as a ZIP before you import it. Any zipper will do, including Windows' "Compressed (zipped) folder": Russian file names in the DOS (CP866) or Windows-1251 code page are recognised. A `.mm2` without rooms, an identical copy of a zone's file, or a `Zone .mm2` next to `Zone.mm2` in the same folder is skipped and listed in the import summary, and the rest of the archive is imported. Two different files for one zone that the names cannot tell apart, such as `Zone.mm2` and `old/Zone.mm2`, still stop the import: remove the one you do not want.

The map follows the player by the room blocks the MUD prints. On RMUD the `rmud` room format reads both modes on its own, with nothing to set: in full mode a room is found by its name, description and exits; in brief mode (name and exits only, no description) by its name and exits and the step taken. A look prints the full room even in brief mode, so after a recall into a room whose name and exits the map holds more than once, look to let the map find you by the description. Rooms are recorded only from full room blocks with the minimap: OBS stops at the first brief room (or any room block without the minimap), and «Записать комнату» asks for a look first.

### Mapping a MUD without ready maps (example: Alter Aeon)

With no map archive to import you can build the map yourself while you play. Alter Aeon (`alteraeon.com`) is the example here; another MUD works the same way once its room format is set.

**Recommended on Alter Aeon: kxwt.** Alter Aeon has a client protocol, kxwt (`help kxwt` in the game): with `set kxwt on` the server sends, before every room, lines starting with `kxwt_` that carry the room's number, its area (number and name) and its coordinates. The `alter-aeon` format turns it on by itself: when the server prints `kxwt_supported` at login it sends `set kxwt on` once per connection. With kxwt:

- a room the map already has is found by its number, so your position is green at once even when a line of its description changed (no conflict dialog), and `look` only confirms where you are;
- OBS can start on an empty map set or after the position was lost, with no first cell to set up: the room you stand in is recorded at once;
- each new area of the game opens a zone of its own, named after the area as the server prints it (a trailing period dropped). Rename the zone as you like: the area's next rooms still go there;
- rooms are placed by the game's coordinates (north is up; a large open-country tile is one cell, like a street room). If the coordinates point at a cell another room holds, the room's tile size differs from its zone's, or the server marks them unreliable, the room is placed one step from the room you came from (or at the nearest free cell) and the map pane says so;
- a step records a passage in its direction; going in by a command you typed (`enter tree`, a portal word; the input line including your aliases, a hotkey or a button) records a portal with that command when the room comes in answer to that very command (within 5 seconds); `recall`, other teleports, a summon and commands sent by triggers, MCP or Lua record no passage. One known limit: if the server moves you (a summon) while a command you typed is still unanswered, that command is recorded as a portal; delete it on the map. A recorded portal is listed in its room's cell menu like one drawn by hand: ⚙ edits its command and target, ✕ deletes it, Undo brings it back;
- rooms recorded from their text before kxwt was on get their number on your next visit during OBS instead of being recorded twice.

The `kxwt_…` lines are hidden from the game window; they are kept in the log (search and export see them) and triggers still see them. Like your own gags, a line hidden when it arrived stays hidden in the scrollback after a reload, even once you show them. To show them, tick "Show kxwt protocol lines in the game output" (Показывать строки протокола kxwt в окне игры) in the session's edit row in Settings → Sessions. Settings → Room Formats → "kxwt protocol (Alter Aeon)" turns the protocol on or off for a format, sets the enable command and the teleport command words (`recall` in `alter-aeon`). Without kxwt (turned off in the game or in the format) everything below works as before, by the room's text.

1. **Room format.** A session for `alteraeon.com` (any case, with or without `www.`) gets the builtin `alter-aeon` room format by itself, when you create it in Settings → Sessions, point an existing session at that host, or choose "Your own server" in the first-run setup. To check it, open Settings → Sessions (Сессии), press View on the session's row and look at "Room Format for …" (Формат комнат для …): the selected entry ends in `builtin:alter-aeon`, and while the session is connected the line below says "Currently using: Alter Aeon — starter". You can pick another format there at any time, and a specific format you picked is never replaced. "Default" is not stored as a choice, though: a session left on Default (or set back to it) gets `alter-aeon` again whenever its address is changed to `alteraeon.com` from another server.
2. **Empty map set.** In Settings → Map Sets (Наборы карт), leave "Make it active for session" (Сделать активным для сессии) ticked with your session chosen next to it (Settings opened from a game window starts on that window's session), type a name under "New empty map set" (Новый пустой набор карт) and press "Create empty map set" (Создать пустой набор).
3. **First room.** With kxwt, skip this and step 4: press OBS (step 5) after a `look`. Without kxwt: connect, stand in a room and type `look`. The map pane (on the right in the desktop app, the `~map` buffer otherwise) says the set is empty and offers a zone name field and "Start mapping here" (Начать картографию здесь). Enter a zone name and press it: your position becomes the first cell of that zone.
4. **Record it.** Click the cell of your position to open its menu and choose "Record room here" (Записать комнату сюда); the `look` from step 3 is enough. If you changed the room format after that look, type `look` once more.
5. **Walk with OBS.** Press OBS (НАБЛ) in the map pane and walk. Each new room is recorded as you enter it; wait for the new cell to turn green before the next step (the button reads "STOP OBS" while recording). Walking back into a room the map already has finds it again instead of adding a copy. Diagonal exits (`northeast`, `ne`…) are passages of their own, so `ne` may lead somewhere other than `n` then `e`. While OBS is on, `exits` (sent after a new room, or typed by you) names the room behind each exit the map does not have yet, and that name is shown at the edge of the map; Alter Aeon's own `scan` lists only creatures, so the format uses `exits` instead.
6. **Known limits.**
   - With the game's autodoor off, a closed door hides its exit from `[Exits: … ]`. When the exit shows up again, OBS pauses and offers "Mark … mutable and continue OBS" (Пометить … мутирующими и продолжить НАБЛ) instead of adding a second room; a cell's "Room properties…" → "Mutable exits…" edits the same list later.
   - Diagonal passages cannot be edited in the map pane yet. Use the MCP tools (`mud_room_mark_edge`, `mud_room_link`, `mud_room_unlink` with `NE`, `NW`, `SE`, `SW`).
   - `alter-aeon` is a starter format, so far checked only on the starting island. If rooms are cut wrongly elsewhere, press "Make a copy" (Создать копию) next to it in Settings → Room Formats, adjust the copy and pick it for the session.

### Lua scripts (experimental)

Profiles can hold Lua 5.1 scripts that run next to triggers: triggers, aliases, timers, variables and panels in the `~panels` buffer. This is experimental. Settings has no script editor yet, so an AI agent writes and manages scripts over MCP; the `mud_lua_help` tool describes the API. A new script starts in `dry` mode, which only shows what it would send. In the command input, `#lua status` shows the scripts' state and `#lua reload` reloads them.

Install frontend dependencies once after cloning:

```bash
make ui-install
```

Or manually:

```bash
cd ui && npm install
```

## Running

Start the app against a MUD server:

```bash
make run MUD=127.0.0.1:4000
```

This will:

1. initialize the SQLite database
2. build the UI from `ui/`
3. start the Go server

Open `http://localhost:8080` in your browser.

## Running As A systemd Service

On a Linux host you can keep mudhost running as a systemd **user** service, so it starts at boot and restarts after a crash:

```bash
loginctl enable-linger "$USER"   # once, so user services run without a login session
make service-install             # write ~/.config/systemd/user/rubymud.service and enable it
make deploy                      # build, install the binary, (re)start the service
make service-logs                # follow the journal
```

- The service runs a deployed copy of the binary (`DEPLOY_BIN`, default `~/.local/lib/rubymud/mudhost`), not `bin/mudhost`. `make build`, tests and E2E runs rebuild `bin/mudhost` without affecting the running server; only `make deploy` ships a new version.
- It uses `data/mudhost.db` in the checkout and the listener saved in Settings → Web Access (first-run default is loopback-only).
- Optional `MUDHOST_*` variables (MCP, basic auth) go in `~/.config/rubymud/env`, one `KEY=value` per line; run `systemctl --user restart rubymud` after editing it. The service often runs with `LANG=C.UTF-8`, so the System interface language is English there; add `LANG=ru_RU.UTF-8` to the same file for Russian.
- Like `make run`, startup connects the `default` session, so every `make deploy` reconnects the game session.
- Stop the service (`systemctl --user stop rubymud`) before using `make run`: both want the same listener and database.
- `SERVICE` and `DEPLOY_BIN` can be overridden on the `make` command line.

## Docker

You can also run the application using Docker. A multi-stage `Dockerfile` is provided which builds the Go backend and Node.js frontend into a lightweight Alpine image.

To build the Docker image:

```bash
make docker-build
```

To run the container with the default settings (exposing port 8080 and mounting the local `./data` folder to persist your database and profiles):

```bash
make docker-run
```

Alternatively, you can run the container manually and pass environment variables to configure it:

```bash
docker run -it --rm \
  -p 8080:8080 \
  -v "$(pwd)/data:/data" \
  -e MUD_HOST="rmud.org:4000" \
  rubymud
```

### Docker Volumes

It is important to map the `/data` volume to a local folder (as shown with `-v "$(pwd)/data:/data"`) so that your local SQLite database (`mudhost.db`) and `.tt` profiles in `data/config/` are not lost when the container stops.

#### Using an Existing Database

If you already have an existing database file (for example, you downloaded a ready `mudhost.db`), you should place it inside your mapped local directory before starting the container:

```bash
# Example layout on your host machine:
data/
  mudhost.db
```

When the container starts, it will automatically find and use the `./data/mudhost.db` file instead of creating a new empty one.

## Building

Build the frontend assets and the Go binary:

```bash
make build
```

This writes the compiled binary to `bin/mudhost`.

Build the desktop app (`go/cmd/rubymud-desktop`, a separate Go module using [Wails](https://wails.io) v3):

```bash
make desktop          # the app for this OS (macOS or Linux)
make desktop-windows  # RubyMUD.exe, cross-compiled from any OS
```

On macOS `make desktop` needs the Xcode Command Line Tools (`xcode-select --install`) and writes `dist/RubyMUD.app` and `dist/RubyMUD-mac.zip`. On Linux it needs a C compiler and the GTK3 and WebKitGTK 4.1 development packages (`libgtk-3-dev libwebkit2gtk-4.1-dev`) and writes `dist/RubyMUD/` and `dist/RubyMUD-linux-x86_64.tar.gz`. `make desktop-windows` needs only Go and `zip` (Wails talks to WebView2 without cgo) and writes `dist/RubyMUD.exe` and `dist/RubyMUD-windows.zip`, with the app icon and version information built in. `scripts/smoke_desktop_linux` launches the Linux build under Xvfb with scratch data folders and checks startup, the second-launch handover and a clean shutdown; the release workflow runs it and the macOS and Windows counterparts.

Build only the frontend assets:

```bash
make ui
```

Run the Go server directly without `make`:

```bash
cd go && go run ./cmd/mudhost --mud "rmud.org:4000" --listen ":8080" --db "../data/mudhost.db" --config-dir "../data/config"
```

To profile a slow path, add `--pprof 127.0.0.1:6060`: it serves Go's `net/http/pprof` on that address (loopback only, Host-checked, off by default). See `docs/agents/performance.md`.

## Testing

Run Go tests:

```bash
make test
```

Tests and E2E runs never touch a running service: the mapper E2E (`make e2e-mapper-reconciliation`) uses its own loopback fake MUD, a temporary database and a random port.

## Notes

- The generated Vite assets in `go/internal/web/static/` are derived artifacts, not the frontend source of truth
- If the browser UI looks stale after frontend changes, rebuild with `make ui` or `make run` and hard-refresh the page

## Troubleshooting

### `vite: command not found`

The frontend dependencies have not been installed yet.

```bash
make ui-install
```

Then rerun `make ui`, `make build`, or `make run`.

### `go run ./cmd/mudhost`: directory not found

The Go entrypoint lives at `go/cmd/mudhost/main.go` and should be run as a package from the `go/` module root:

```bash
cd go && go run ./cmd/mudhost
```

Compiled binaries are written to `bin/`, not next to the source package.

## License

RubyMUD is licensed under the [Apache License 2.0](LICENSE).
