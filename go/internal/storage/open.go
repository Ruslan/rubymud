package storage

import (
	"embed"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

func Open(path string) (*Store, error) {
	dsn, dbPath, err := ResolveSQLitePath(path)
	if err != nil {
		return nil, err
	}
	db, err := gorm.Open(sqlite.Open(withConnectionPragmas(withImmediateTxLock(dsn))), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}

	// WAL is a property of the database file. synchronous and foreign_keys are
	// per connection and come from the DSN (withConnectionPragmas).
	if err := db.Exec("PRAGMA journal_mode=WAL;").Error; err != nil {
		return nil, fmt.Errorf("failed to enable WAL: %w", err)
	}

	// Run embedded migrations with version tracking
	if err := runMigrations(db); err != nil {
		return nil, fmt.Errorf("migrations failed: %w", err)
	}

	store := &Store{db: db, dbPath: dbPath, dsn: dsn}
	if err := store.BackfillMissingSessionProfiles(); err != nil {
		return nil, err
	}
	// The `door` column of migration 018 is the one edge attribute the DERIVATION
	// produces (from rooms.doors), so sets whose rows were materialized before that
	// migration carry door=0 everywhere and mapper.doorGrade — which now asks the
	// edge — would see no doors at all. Recomputing it in SQL inside the migration
	// would restate the derivation rule in a second place, which is exactly what
	// materializing the edges was meant to end, so the migration only adds the
	// columns and the one Go rule fills them in here.
	//
	// THE COMPLETION FLAG IS SEPARATE FROM THE MIGRATION. Keying this off "was 018
	// applied in THIS call" made a crash between the two — the migration commits in
	// its own transaction, the backfill runs after — permanent and invisible: 018
	// stays recorded for ever, the backfill never runs again, some faces silently
	// keep no door, and `--rematerialize-edges` cannot repair them because it does
	// not touch hand-drawn rows. The window is under a second; the failure is not.
	// So the flag records that the DATA step finished, and an unfinished run simply
	// happens again on the next start. Idempotent, so a repeat is free.
	done, err := store.GetSetting(edgeDoorsBackfilledKey)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", edgeDoorsBackfilledKey, err)
	}
	if done == "" {
		if _, err := store.BackfillEdgeDoors(); err != nil {
			return nil, fmt.Errorf("materializing edge doors: %w", err)
		}
		if err := store.SetSetting(edgeDoorsBackfilledKey, "1"); err != nil {
			return nil, fmt.Errorf("recording %s: %w", edgeDoorsBackfilledKey, err)
		}
	}

	// Before anything connects: after the first log rotation the file is
	// mostly free pages, and one VACUUM turns on incremental auto-vacuum.
	if err := store.convertToIncrementalVacuum(); err != nil {
		log.Printf("log archives: one-time VACUUM failed, the file keeps its size: %v", err)
	}
	if err := store.healReusedLogIDs(); err != nil {
		log.Printf("log archives: %v", err)
	}
	if err := store.seedSessionIDHighWater(); err != nil {
		return nil, fmt.Errorf("session id mark: %w", err)
	}

	if dbPath != "" {
		store.startWALCheckpointer()
	}
	return store, nil
}

// walCheckpointInterval is how often a disk-backed store checkpoints its WAL.
// A variable so a test can shorten it.
var walCheckpointInterval = time.Second

// walAutocheckpointFallback is the WAL size, in pages (about 40 MB), at which a
// committing connection still checkpoints on its own. It only matters if the
// background checkpointer cannot keep up; at SQLite's default of 1000 pages a
// game line commit regularly paid for the checkpoint.
const walAutocheckpointFallback = 10000

// startWALCheckpointer moves WAL checkpoints off the commit path. A checkpoint
// copies committed pages into the database file and fsyncs it; under SQLite's
// auto-checkpoint the commit that crossed 1000 WAL pages did that inline,
// which on a 1.2 GB database put a 5 ms to 350 ms stall on about one game line
// in seventy. PASSIVE never waits for readers or writers and never blocks
// them; frames it cannot copy yet (a reader still needs them) are copied on a
// later tick.
//
// Durability under synchronous=NORMAL (unchanged by this): a commit is
// written to the WAL without an fsync. It survives a crash of this process,
// but a power loss or OS crash can roll back the most recent commits that no
// checkpoint has synced yet; the database stays consistent either way. A
// checkpoint that has frames to copy syncs the WAL first, so with this
// goroutine that window is normally about a second, instead of however long
// 1000 pages took to accumulate.
func (s *Store) startWALCheckpointer() {
	s.walCheckpointStop = make(chan struct{})
	s.walCheckpointDone = make(chan struct{})
	go func() {
		defer close(s.walCheckpointDone)
		ticker := time.NewTicker(walCheckpointInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.walCheckpointStop:
				return
			case <-ticker.C:
				var busy, logFrames, checkpointed int
				if err := s.db.Raw("PRAGMA wal_checkpoint(PASSIVE)").Row().Scan(&busy, &logFrames, &checkpointed); err != nil {
					continue
				}
				if hook := s.walCheckpointHook.Load(); hook != nil {
					(*hook)(busy, logFrames, checkpointed)
				}
			}
		}
	}()
}

// ResolveSQLitePath returns the SQLite DSN unchanged where the driver needs it
// and, for a disk-backed database, its safe absolute filesystem path. Memory
// DSNs deliberately return an empty physical path. Callers that create sibling
// directories must use this instead of filepath.Dir(raw): a file: URI is not a
// filesystem path.
// withImmediateTxLock makes every transaction this store begins take the
// write lock up front (BEGIN IMMEDIATE). A deferred transaction that already
// holds a read snapshot cannot wait for the write lock: SQLite fails its
// upgrade with SQLITE_BUSY at once, busy_timeout notwithstanding, so a log
// line written while another write committed was dropped. BEGIN IMMEDIATE
// waits under busy_timeout instead. Plain reads run outside transactions and
// stay lock-free; read-only snapshots use readSnapshot. An explicit _txlock
// in the path is kept.
func withImmediateTxLock(dsn string) string {
	query := ""
	if i := strings.IndexByte(dsn, '?'); i >= 0 {
		query = dsn[i+1:]
	}
	if values, err := url.ParseQuery(query); err == nil && values.Has("_txlock") {
		return dsn
	}
	if query == "" {
		return strings.TrimSuffix(dsn, "?") + "?_txlock=immediate"
	}
	return dsn + "&_txlock=immediate"
}

// readSnapshot runs fn in a deferred, read-only transaction on one pinned
// connection: a consistent snapshot without the write lock that every
// Transaction takes (BEGIN IMMEDIATE, see withImmediateTxLock). The driver
// cannot begin a ReadOnly sql.Tx, hence the explicit BEGIN. fn must not
// write; whatever it does is rolled back.
func (s *Store) readSnapshot(fn func(tx *gorm.DB) error) error {
	return s.db.Connection(func(conn *gorm.DB) error {
		if err := conn.Exec("BEGIN DEFERRED").Error; err != nil {
			return err
		}
		defer conn.Exec("ROLLBACK")
		// NewDB, as Transaction does: chained conditions must not pile up
		// across fn's queries. The session keeps the pinned connection.
		return fn(conn.Session(&gorm.Session{NewDB: true}))
	})
}

// connectionPragmas are applied by the driver to EVERY connection it opens.
// PRAGMA synchronous and foreign_keys are per-connection settings, and
// database/sql opens another connection whenever two callers overlap (a log
// line during a map load, a web request during a write). Set once with db.Exec
// they reached only the connection that ran Open; the others stayed on the
// defaults: synchronous=FULL, an fsync on every committed log line (about four
// times the cost of NORMAL in WAL mode), and foreign_keys off, which skips the
// schema's ON DELETE CASCADE rules. journal_mode=WAL is stored in the database
// file, so Open sets it once.
var connectionPragmas = []struct{ name, value string }{
	{"synchronous", "synchronous(NORMAL)"},
	{"foreign_keys", "foreign_keys(1)"},
	{"wal_autocheckpoint", fmt.Sprintf("wal_autocheckpoint(%d)", walAutocheckpointFallback)},
}

// withConnectionPragmas adds connectionPragmas as driver _pragma parameters.
// A pragma the DSN already names is left to the operator's value.
func withConnectionPragmas(dsn string) string {
	query := ""
	if i := strings.IndexByte(dsn, '?'); i >= 0 {
		query = dsn[i+1:]
	}
	named := map[string]bool{}
	if values, err := url.ParseQuery(query); err == nil {
		for _, p := range values["_pragma"] {
			name := strings.ToLower(strings.TrimSpace(p))
			if i := strings.IndexAny(name, "(= "); i >= 0 {
				name = name[:i]
			}
			named[name] = true
		}
	}
	for _, p := range connectionPragmas {
		if named[p.name] {
			continue
		}
		sep := "&"
		if !strings.Contains(dsn, "?") {
			sep = "?"
		} else if strings.HasSuffix(dsn, "?") || strings.HasSuffix(dsn, "&") {
			sep = ""
		}
		dsn += sep + "_pragma=" + url.QueryEscape(p.value)
	}
	return dsn
}

func ResolveSQLitePath(raw string) (dsn, dbPath string, err error) {
	if raw == ":memory:" {
		return raw, "", nil
	}
	if !strings.HasPrefix(strings.ToLower(raw), "file:") {
		clean, err := filepath.Abs(filepath.Clean(raw))
		if err != nil {
			return "", "", fmt.Errorf("resolve database path: %w", err)
		}
		return clean, clean, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("parse SQLite file URI: %w", err)
	}
	if u.Scheme != "file" {
		return "", "", fmt.Errorf("unsupported SQLite URI scheme %q", u.Scheme)
	}
	mode := u.Query().Get("mode")
	if mode == "memory" || u.Opaque == ":memory:" || u.Path == ":memory:" {
		return raw, "", nil
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", "", fmt.Errorf("SQLite file URI host %q is not a local filesystem path", u.Host)
	}
	path := u.Path
	if path == "" {
		path, err = url.PathUnescape(u.Opaque)
		if err != nil {
			return "", "", fmt.Errorf("unescape SQLite file URI path: %w", err)
		}
	}
	if path == ":memory:" {
		return raw, "", nil
	}
	if path == "" {
		return "", "", fmt.Errorf("SQLite file URI has no disk path")
	}
	clean, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", "", fmt.Errorf("resolve SQLite file URI path: %w", err)
	}
	return raw, clean, nil
}

// RoomImagesRoot is the filesystem root paired with this SQLite database. It is
// deliberately derived from the database path, not Server.configDir: --config-dir
// is allowed to point at an unrelated profile-export directory.
//
// A test store backed by an in-memory DB has no filesystem root and returns an
// empty string. Callers must treat that as "no managed image directory".
func (s *Store) RoomImagesRoot() string {
	if s == nil || s.dbPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.dbPath), "room_images")
}

// edgeDoorsBackfilledKey marks that migration 018's DATA half (rooms.doors moved
// onto the edge rows) has completed. Its absence — not the absence of the
// migration — is what schedules the work, so an interrupted run is retried instead
// of being lost. On a fresh database the backfill finds no map sets, writes the
// flag, and never runs again.
const edgeDoorsBackfilledKey = "mapper.edge_doors_backfilled"

// MigrateForTest applies the embedded SQL migrations to db. It exists so tests
// in other packages can build a schema identical to production (unique indexes,
// FK cascades, ALTERed columns) instead of a GORM AutoMigrate approximation.
// Not for production use — production goes through Open.
func MigrateForTest(db *gorm.DB) error {
	return runMigrations(db)
}

func runMigrations(db *gorm.DB) error {
	// Ensure migration tracking table exists
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY);`).Error; err != nil {
		return err
	}

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}

	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".sql" {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)

	for _, file := range files {
		var count int64
		if err := db.Raw("SELECT count(*) FROM schema_migrations WHERE version = ?", file).Scan(&count).Error; err != nil {
			return err
		}

		if count > 0 {
			continue // Already applied
		}

		content, err := migrationsFS.ReadFile("migrations/" + file)
		if err != nil {
			return err
		}

		// Apply migration in a transaction
		err = db.Transaction(func(tx *gorm.DB) error {
			skipSQL := false
			if file == "030_exact_corridors.sql" || file == "033_autorecord_bidirectional.sql" {
				var edgesTable int64
				if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='map_edges'`).Scan(&edgesTable).Error; err != nil {
					return err
				}
				// Historical migration probes may intentionally stop before 016.
				// A production upgrade can only reach either migration after map_edges exists.
				skipSQL = edgesTable == 0
			}
			// 026 is intentionally a Go-assisted SQL migration. Its source data is
			// JSON text and seam resolution uses the one storage derivation rule, so
			// SQL cannot safely restate it. The audit, marker removal and DROP all
			// share this transaction; a mismatch leaves both legacy data and the
			// migration ledger untouched.
			if file == "026_drop_rooms_automaps.sql" {
				var roomsTable int64
				if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'rooms'`).Scan(&roomsTable).Error; err != nil {
					return err
				}
				// A few focused historical migration tests deliberately build only
				// their owning tables. There is no mapper schema to retire there.
				if roomsTable == 0 {
					skipSQL = true
				} else if err := prepareAutomapsDrop(tx); err != nil {
					return err
				}
			}
			if file == "027_canonical_zone_names.sql" {
				var mapperTables int64
				if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('rooms', 'map_edges', 'room_annotations')`).Scan(&mapperTables).Error; err != nil {
					return err
				}
				// Historical migration probes can deliberately fence 016 and build
				// only the pre-edge schema. A real database reaches 027 only after
				// all three mapper tables exist.
				if mapperTables != 3 {
					skipSQL = true
				} else if err := canonicalizePersistedZoneKeys(tx); err != nil {
					return err
				}
			}
			if file == "032_autorecord_provenance.sql" {
				// This migration is intentionally idempotent for historical upgrade
				// probes that may have applied the mapper tail, removed its ledger
				// entries, and then replayed it. SQLite has no ADD COLUMN IF NOT EXISTS,
				// so inspect the live table and add only missing provenance columns.
				if err := ensureAutorecordProvenance(tx); err != nil {
					return err
				}
				skipSQL = true
			}
			if file == "042_room_vnum_kxwt.sql" {
				// Same reason as 032: historical probes replay the mapper tail or
				// build no rooms/sessions table at all. The SQL file documents the
				// shape; ensureRoomVnumColumns applies it idempotently.
				if err := ensureRoomVnumColumns(tx); err != nil {
					return err
				}
				skipSQL = true
			}
			if file == "043_room_knowledge_bookmarks.sql" {
				// Same reason as 042: the SQL file documents the shape;
				// ensureRoomKnowledgeColumns applies it idempotently, and not at
				// all on a probe that built no room_annotations table.
				if err := ensureRoomKnowledgeColumns(tx); err != nil {
					return err
				}
				skipSQL = true
			}
			if !skipSQL {
				if err := tx.Exec(string(content)).Error; err != nil {
					return err
				}
			}
			if err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", file).Error; err != nil {
				return err
			}
			return nil
		})

		if err != nil {
			return fmt.Errorf("file %s: %w", file, err)
		}
	}

	return nil
}

func ensureAutorecordProvenance(tx *gorm.DB) error {
	var roomsTable int64
	if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='rooms'`).Scan(&roomsTable).Error; err != nil {
		return err
	}
	if roomsTable == 0 {
		return nil
	}
	type columnInfo struct {
		Name string `gorm:"column:name"`
	}
	var columns []columnInfo
	if err := tx.Raw(`PRAGMA table_info('rooms')`).Scan(&columns).Error; err != nil {
		return err
	}
	present := make(map[string]bool, len(columns))
	for _, c := range columns {
		present[c.Name] = true
	}
	for _, ddl := range []struct {
		name string
		sql  string
	}{
		{"verification_state", `ALTER TABLE rooms ADD COLUMN verification_state TEXT NOT NULL DEFAULT 'verified'`},
		{"record_source", `ALTER TABLE rooms ADD COLUMN record_source TEXT NOT NULL DEFAULT 'import'`},
		{"record_batch_id", `ALTER TABLE rooms ADD COLUMN record_batch_id TEXT NOT NULL DEFAULT ''`},
		{"recorded_at", `ALTER TABLE rooms ADD COLUMN recorded_at DATETIME`},
		{"record_origin", `ALTER TABLE rooms ADD COLUMN record_origin TEXT NOT NULL DEFAULT ''`},
	} {
		if !present[ddl.name] {
			if err := tx.Exec(ddl.sql).Error; err != nil {
				return err
			}
		}
	}
	return tx.Exec(`CREATE INDEX IF NOT EXISTS idx_rooms_record_batch ON rooms(map_set_id,record_batch_id) WHERE record_batch_id <> ''`).Error
}

// ensureRoomVnumColumns applies migration 042 (see its SQL file) adding only
// what is missing, to whichever of rooms and sessions exists.
func ensureRoomVnumColumns(tx *gorm.DB) error {
	type columnInfo struct {
		Name string `gorm:"column:name"`
	}
	columnsOf := func(table string) (map[string]bool, bool, error) {
		var n int64
		if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n).Error; err != nil || n == 0 {
			return nil, false, err
		}
		var columns []columnInfo
		if err := tx.Raw(`PRAGMA table_info('` + table + `')`).Scan(&columns).Error; err != nil {
			return nil, false, err
		}
		present := make(map[string]bool, len(columns))
		for _, c := range columns {
			present[c.Name] = true
		}
		return present, true, nil
	}
	rooms, ok, err := columnsOf("rooms")
	if err != nil {
		return err
	}
	if ok {
		for _, col := range []string{"vnum", "kx_area", "kx_x", "kx_y", "kx_z", "kx_plane", "kx_xsize", "kx_ysize"} {
			if !rooms[col] {
				if err := tx.Exec(`ALTER TABLE rooms ADD COLUMN ` + col + ` INTEGER`).Error; err != nil {
					return err
				}
			}
		}
		for _, ddl := range []string{
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_rooms_set_vnum ON rooms(map_set_id, vnum) WHERE vnum IS NOT NULL`,
			`CREATE INDEX IF NOT EXISTS idx_rooms_set_kx_area ON rooms(map_set_id, kx_area) WHERE kx_area IS NOT NULL`,
		} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
	}
	sessions, ok, err := columnsOf("sessions")
	if err != nil {
		return err
	}
	if ok && !sessions["show_kxwt"] {
		if err := tx.Exec(`ALTER TABLE sessions ADD COLUMN show_kxwt INTEGER NOT NULL DEFAULT 0`).Error; err != nil {
			return err
		}
	}
	// Startup commands (auto-login lines, which may carry a password) are no
	// longer kept in the command history; remove the ones it kept.
	if _, ok, err := columnsOf("history_entries"); err != nil {
		return err
	} else if ok {
		return tx.Exec(`DELETE FROM history_entries WHERE kind = 'connect'`).Error
	}
	return nil
}

// ensureRoomKnowledgeColumns applies migration 043: strategy and the bookmark
// columns of room_annotations, and the partial index of bookmarks. Columns that
// exist already are left alone; without the table there is nothing to do.
func ensureRoomKnowledgeColumns(tx *gorm.DB) error {
	var n int64
	if err := tx.Raw(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='room_annotations'`).Scan(&n).Error; err != nil || n == 0 {
		return err
	}
	type columnInfo struct {
		Name string `gorm:"column:name"`
	}
	var columns []columnInfo
	if err := tx.Raw(`PRAGMA table_info('room_annotations')`).Scan(&columns).Error; err != nil {
		return err
	}
	present := make(map[string]bool, len(columns))
	for _, c := range columns {
		present[c.Name] = true
	}
	for _, col := range []struct{ name, ddl string }{
		{"strategy", `ALTER TABLE room_annotations ADD COLUMN strategy TEXT NOT NULL DEFAULT ''`},
		{"favorite", `ALTER TABLE room_annotations ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0`},
		{"favorite_label", `ALTER TABLE room_annotations ADD COLUMN favorite_label TEXT NOT NULL DEFAULT ''`},
		{"favorite_order", `ALTER TABLE room_annotations ADD COLUMN favorite_order INTEGER NOT NULL DEFAULT 0`},
	} {
		if !present[col.name] {
			if err := tx.Exec(col.ddl).Error; err != nil {
				return err
			}
		}
	}
	return tx.Exec(`CREATE INDEX IF NOT EXISTS idx_room_annotations_favorite ON room_annotations (map_set_id) WHERE favorite = 1`).Error
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.stopLogArchiver()
		if s.walCheckpointStop != nil {
			close(s.walCheckpointStop)
			<-s.walCheckpointDone
		}
		s.archives.closeAll()
	})
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
