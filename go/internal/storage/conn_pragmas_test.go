package storage

import (
	"context"
	"database/sql"
	"testing"
)

// Open's durability and integrity PRAGMAs are per connection, and database/sql
// opens a new connection whenever two callers overlap (a log line during a map
// load, a web request during a write). Every connection must carry them, not
// only the one that happened to run Open: a connection left on the default
// synchronous=FULL fsyncs the WAL on every committed log line (about four times
// the cost of NORMAL), and one with foreign_keys off silently skips the ON
// DELETE CASCADE rules the schema relies on.
func TestEveryPooledConnectionCarriesOpenPragmas(t *testing.T) {
	st, _, _ := openFileStore(t)
	sqlDB, err := st.db.DB()
	if err != nil {
		t.Fatalf("DB: %v", err)
	}
	ctx := context.Background()
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for i := 0; i < 4; i++ {
		conn, err := sqlDB.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn %d: %v", i, err)
		}
		conns = append(conns, conn)
	}
	if open := sqlDB.Stats().OpenConnections; open < 4 {
		t.Fatalf("expected 4 distinct pooled connections, got %d", open)
	}
	for i, conn := range conns {
		var synchronous, foreignKeys int
		var journal string
		if err := conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
			t.Fatalf("conn %d synchronous: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
			t.Fatalf("conn %d journal_mode: %v", i, err)
		}
		if synchronous != 1 {
			t.Errorf("conn %d: synchronous = %d, want 1 (NORMAL)", i, synchronous)
		}
		if foreignKeys != 1 {
			t.Errorf("conn %d: foreign_keys = %d, want 1", i, foreignKeys)
		}
		if journal != "wal" {
			t.Errorf("conn %d: journal_mode = %q, want wal", i, journal)
		}
		var autocheckpoint int
		if err := conn.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&autocheckpoint); err != nil {
			t.Fatalf("conn %d wal_autocheckpoint: %v", i, err)
		}
		if autocheckpoint != walAutocheckpointFallback {
			t.Errorf("conn %d: wal_autocheckpoint = %d, want the %d-page fallback", i, autocheckpoint, walAutocheckpointFallback)
		}
	}
}

func TestWithConnectionPragmasKeepsExplicitSettings(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/tmp/a.db", "/tmp/a.db?_pragma=synchronous%28NORMAL%29&_pragma=foreign_keys%281%29&_pragma=wal_autocheckpoint%2810000%29"},
		{"/tmp/a.db?_txlock=immediate", "/tmp/a.db?_txlock=immediate&_pragma=synchronous%28NORMAL%29&_pragma=foreign_keys%281%29&_pragma=wal_autocheckpoint%2810000%29"},
		{"file:/tmp/a.db?mode=rwc", "file:/tmp/a.db?mode=rwc&_pragma=synchronous%28NORMAL%29&_pragma=foreign_keys%281%29&_pragma=wal_autocheckpoint%2810000%29"},
		// An operator's own synchronous/foreign_keys pragma wins; the other is still added.
		{"/tmp/a.db?_pragma=synchronous(FULL)", "/tmp/a.db?_pragma=synchronous(FULL)&_pragma=foreign_keys%281%29&_pragma=wal_autocheckpoint%2810000%29"},
		{"/tmp/a.db?_pragma=foreign_keys(0)", "/tmp/a.db?_pragma=foreign_keys(0)&_pragma=synchronous%28NORMAL%29&_pragma=wal_autocheckpoint%2810000%29"},
	}
	for _, tc := range cases {
		if got := withConnectionPragmas(tc.in); got != tc.want {
			t.Errorf("withConnectionPragmas(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
