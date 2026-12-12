GO_DIR := go
UI_DIR := ui
BIN_DIR := bin
BIN_NAME := mudhost
MUD ?= 127.0.0.1:4000
# Empty means use the database-owned listener, or the loopback-only first-run
# default. Set LISTEN explicitly only for an operator override.
LISTEN ?=
DB_PATH ?= data/mudhost.db
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || printf 'dev')
GO_LDFLAGS ?= -X rubymud/go/internal/buildinfo.Version=$(VERSION)
# Live systemd --user service. It runs a deployed copy (DEPLOY_BIN), never
# bin/mudhost, so builds and E2E runs cannot change what the live server runs.
SERVICE ?= rubymud
DEPLOY_BIN ?= $(HOME)/.local/lib/rubymud/mudhost
SERVICE_UNIT := $(HOME)/.config/systemd/user/$(SERVICE).service

.PHONY: help run build go-build desktop desktop-windows test tidy db-init db-schema ui docker-build docker-run smoke-tzdata e2e-mapper-reconciliation e2e-demo e2e-fixture-leakcheck leakcheck-repo release-check bench perf-map-render service-install deploy service-logs

help:
	@printf "Targets:\n"
	@printf "  make run MUD=host:port [LISTEN=host:port] Build ui, build and run mudhost\n"
	@printf "  make build                               Build ui and $(BIN_DIR)/$(BIN_NAME)\n"
	@printf "  make ui-install                         Install frontend dependencies\n"
	@printf "  make ui                                  Build frontend assets\n"
	@printf "  make desktop                             Build the desktop app for this OS in dist/ (macOS zip, Linux tar.gz)\n"
	@printf "  make desktop-windows                     Cross-build dist/RubyMUD-windows.zip (no cgo)\n"
	@printf "  make test                                Run Go tests\n"
	@printf "  make tidy                                Run go mod tidy\n"
	@printf "  make db-init                             Initialize or update database schema\n"
	@printf "  make db-schema                           Print mudhost.db schema\n"
	@printf "  make docker-build                        Build Docker image\n"
	@printf "  make docker-run                          Run protected local Docker container (requires inherited MUDHOST_BASIC_AUTH_* env)\n"
	@printf "  make smoke-tzdata                        Verify timezones persist in the alpine runtime image\n"
	@printf "  make e2e-mapper-reconciliation           Run isolated live E2E (five-room mapper, field walks, desktop first run)\n"
	@printf "  make e2e-demo                            Record the from-scratch mapper demo to tmp/e2e-demo/mapper-demo.mp4\n"
	@printf "  make e2e-fixture-leakcheck               Prove walk fixtures hold no real game text (needs LEAKCHECK_DB)\n"
	@printf "  make leakcheck-repo                      Find real game text in every tracked or new text file (needs LEAKCHECK_DB)\n"
	@printf "  make release-check                       Every pre-tag gate: UI tests, Go vet/tests, build, live E2E\n"
	@printf "  make bench                               Storage/mapper benchmarks on a generated database\n"
	@printf "  make perf-map-render                     Map canvas frame timings in headless Chromium (synthetic data)\n"
	@printf "  make service-install                     Install and enable the systemd --user unit\n"
	@printf "  make deploy                              Build, install to DEPLOY_BIN, restart the live service\n"
	@printf "  make service-logs                        Follow the live service journal\n"

.PHONY: ui-install

ui-install:
	cd "$(UI_DIR)" && npm install

ui:
	cd "$(UI_DIR)" && npm run build
	$(MAKE) sync-styles

# sync-styles mirrors the theme/ANSI CSS (single source of truth in ui/src/styles)
# into the Go tree so it can be go:embed-ed for the server-side HTML log export.
# Unlike static/, this mirror is COMMITTED to git so `go build`/`go test` work
# from a clean checkout without a prior UI build; the drift guard test
# (TestEmbeddedStylesMatchSource) fails if it falls out of sync.
.PHONY: sync-styles
sync-styles:
	mkdir -p "$(GO_DIR)/internal/web/styles/ansi-themes"
	cp "$(UI_DIR)/src/styles/ansi-classes.css" "$(GO_DIR)/internal/web/styles/ansi-classes.css"
	cp "$(UI_DIR)/src/styles/export-base.css" "$(GO_DIR)/internal/web/styles/export-base.css"
	cp "$(UI_DIR)/src/styles/ansi-themes/"*.css "$(GO_DIR)/internal/web/styles/ansi-themes/"

run: build
	@if [ -n "$(LISTEN)" ]; then \
		"./$(BIN_DIR)/$(BIN_NAME)" --mud "$(MUD)" --listen "$(LISTEN)" --db "$(DB_PATH)"; \
	else \
		"./$(BIN_DIR)/$(BIN_NAME)" --mud "$(MUD)" --db "$(DB_PATH)"; \
	fi

build: ui
	$(MAKE) go-build

go-build:
	mkdir -p "$(BIN_DIR)"
	cd "$(GO_DIR)" && go build -ldflags "$(GO_LDFLAGS)" -o "../$(BIN_DIR)/$(BIN_NAME)" ./cmd/mudhost

# The RubyMUD desktop app (go/cmd/rubymud-desktop, its own Go module so the
# Wails/cgo dependency stays out of the server module). Not part of
# release-check: it needs a platform GUI toolchain; CI builds the releases.
#   macOS: Xcode Command Line Tools (xcode-select --install) and Go; writes
#          dist/RubyMUD.app and dist/RubyMUD-mac.zip (scripts/build_desktop_mac).
#   Linux: cgo with the GTK3 and WebKitGTK 4.1 dev packages
#          (libgtk-3-dev libwebkit2gtk-4.1-dev); writes dist/RubyMUD/ and
#          dist/RubyMUD-linux-<arch>.tar.gz (scripts/build_desktop_linux).
# desktop-windows cross-compiles from any OS (no cgo, only Go and zip) and
# writes dist/RubyMUD.exe and dist/RubyMUD-windows.zip
# (scripts/build_desktop_windows).
desktop: ui
	@case "$$(uname -s)" in \
		Darwin) VERSION="$(VERSION)" scripts/build_desktop_mac ;; \
		Linux) VERSION="$(VERSION)" scripts/build_desktop_linux ;; \
		*) echo "make desktop: unsupported OS $$(uname -s); for Windows use make desktop-windows" >&2; exit 1 ;; \
	esac

desktop-windows: ui
	VERSION="$(VERSION)" scripts/build_desktop_windows

test:
	cd "$(GO_DIR)" && go test ./...

tidy:
	cd "$(GO_DIR)" && go mod tidy

db-init: go-build
	"./$(BIN_DIR)/$(BIN_NAME)" --db "$(DB_PATH)" --migrate-only

db-schema:
	sqlite3 "$(DB_PATH)" ".schema"

docker-build:
	docker build -t rubymud .

docker-run:
	@test -n "$${MUDHOST_BASIC_AUTH_USER:-}" || (echo "MUDHOST_BASIC_AUTH_USER must be inherited from the environment" >&2; exit 2)
	@test -n "$${MUDHOST_BASIC_AUTH_PASS:-}" || (echo "MUDHOST_BASIC_AUTH_PASS must be inherited from the environment" >&2; exit 2)
	$(MAKE) docker-build
	docker run -it --rm -p 127.0.0.1:8080:8080 -v "$(PWD)/data:/data" \
		-e UI_LISTEN=0.0.0.0:8080 \
		-e MUDHOST_BASIC_AUTH_USER \
		-e MUDHOST_BASIC_AUTH_PASS \
		rubymud

# Build the real alpine runtime image and assert a non-UTC session timezone
# round-trips through the shipped binary — guards the `time/tzdata` embed against
# regressing and silently folding users' saved zones to UTC. See the script header.
smoke-tzdata:
	scripts/tzdata_smoke_test

# Build and run the loopback-only five-room MUD + isolated SQLite/mudhost +
# headless Chromium reconciliation scenario, plus the desktop first-run wizard
# (bin/e2e-desktop-host on a fresh temp data dir). The script owns process cleanup and
# never uses data/mudhost.db.
e2e-mapper-reconciliation:
	scripts/e2e_mapper_reconciliation

# Benchmarks of the storage and mapper hot paths (log append, restore, log
# search, index rebuild, zone load, route) on a generated synthetic database
# (go/internal/perfgen). PERF_LOG_LINES sizes the log, BENCH filters.
BENCH ?= .
bench:
	cd "$(GO_DIR)" && go test ./internal/perfgen -run '^$$' -bench '$(BENCH)' -benchmem

# Map renderer frame timings in headless Chromium against a throwaway mudhost
# serving a generated database on a loopback port (scripts/perf/map_render).
perf-map-render: build
	scripts/perf/map_render

# Opt-in demo, NOT part of release-check: an empty map set, OBS on and a long
# anonymized walk replayed at a watchable pace (DEMO_STEP_MS, default 280),
# recorded by Playwright at 1440x900 and converted to tmp/e2e-demo/mapper-demo.mp4.
e2e-demo:
	scripts/e2e_demo

# Proves the committed walk fixtures (e2e/fixtures) carry no real game text by
# reading the recorded logs READ-ONLY from LEAKCHECK_DB. Local only: with the
# default path it skips with a message when that database is absent (CI has
# none); a LEAKCHECK_DB given explicitly must exist, or the check fails.
LEAKCHECK_DB ?= data/mudhost.db
LEAKCHECK_DB_ORIGIN := $(origin LEAKCHECK_DB)
e2e-fixture-leakcheck:
	@if [ ! -f "$(LEAKCHECK_DB)" ] && [ "$(LEAKCHECK_DB_ORIGIN)" != "file" ]; then \
		echo "e2e-fixture-leakcheck: FAILED — LEAKCHECK_DB=$(LEAKCHECK_DB) does not exist" >&2; \
		exit 1; \
	elif [ ! -f "$(LEAKCHECK_DB)" ]; then \
		echo "e2e-fixture-leakcheck: SKIPPED — no recorded logs at the default $(LEAKCHECK_DB) (set LEAKCHECK_DB=...)"; \
	else \
		cd "$(GO_DIR)" && go run -tags=walkextract ./cmd/e2e-fixture-leakcheck --db "$(abspath $(LEAKCHECK_DB))" \
			--fixtures ../e2e/fixtures/walks --fixtures ../e2e/fixtures/demo; \
	fi

# The same database check over every tracked or new, not ignored, text file
# (code, tests, docs):
# phrases, real room/zone names and proper nouns shared with the recorded logs.
# The report quotes real text and goes to the gitignored tmp/.
leakcheck-repo:
	@if [ ! -f "$(LEAKCHECK_DB)" ] && [ "$(LEAKCHECK_DB_ORIGIN)" != "file" ]; then \
		echo "leakcheck-repo: FAILED — LEAKCHECK_DB=$(LEAKCHECK_DB) does not exist" >&2; \
		exit 1; \
	elif [ ! -f "$(LEAKCHECK_DB)" ]; then \
		echo "leakcheck-repo: SKIPPED — no recorded logs at the default $(LEAKCHECK_DB) (set LEAKCHECK_DB=...)"; \
	else \
		cd "$(GO_DIR)" && go run -tags=walkextract ./cmd/repo-leakcheck --db "$(abspath $(LEAKCHECK_DB))" \
			--repo "$(CURDIR)" --report "$(CURDIR)/tmp/leakcheck-repo/report.txt"; \
	fi

# Every gate a release tag needs, in one command. The live E2E is not in CI, so
# this target is what keeps it from being skipped: tag only after it passes on
# the commit being tagged. It never touches the live service or data/mudhost.db
# (scripts/smoke_test is deliberately absent: it talks to a running server).
# The UI is built first: the Go web package embeds its output, so go vet and
# go test fail on a fresh checkout without it.
release-check: ui
	cd "$(UI_DIR)" && npm test
	cd "$(GO_DIR)" && go vet ./...
	cd "$(GO_DIR)" && go test ./...
	scripts/e2e_mapper_reconciliation
	@printf "release-check passed for %s\n" "$$(git describe --tags --always --dirty)"

# Writes the systemd --user unit for this checkout and enables it. Does not
# start or restart anything; `make deploy` ships the binary and (re)starts it.
service-install:
	mkdir -p "$(dir $(SERVICE_UNIT))"
	sed -e 's|@WORKDIR@|$(CURDIR)|g' -e 's|@BIN@|$(DEPLOY_BIN)|g' \
		scripts/systemd/rubymud.service.in > "$(SERVICE_UNIT)"
	systemctl --user daemon-reload
	systemctl --user enable "$(SERVICE)"

# The only target that touches the live server. The copy is atomic (install to
# a temp name, then rename) so a crash restart never sees a half-written binary.
deploy: build
	mkdir -p "$(dir $(DEPLOY_BIN))"
	install -m 0755 "$(BIN_DIR)/$(BIN_NAME)" "$(DEPLOY_BIN).new"
	mv -f "$(DEPLOY_BIN).new" "$(DEPLOY_BIN)"
	systemctl --user restart "$(SERVICE)"
	@"$(DEPLOY_BIN)" --version
	@systemctl --user --no-pager --lines=5 status "$(SERVICE)"

service-logs:
	journalctl --user -u "$(SERVICE)" -f
