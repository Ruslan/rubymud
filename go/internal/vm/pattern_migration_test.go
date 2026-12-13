package vm

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

// Rules stored before pattern syntaxes existed are regexps. After migrations
// 038/039 they must still match exactly as regexps, including patterns that
// would mean something else in the simple syntax (^, $, (.*), \., %1 in text).
func TestMigratedRulesKeepMatchingAsRegexps(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "old.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	fenced := []string{"038_rule_pattern_syntax.sql", "039_trigger_priority.sql"}
	if err := db.Exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	for _, f := range fenced {
		if err := db.Exec(`INSERT INTO schema_migrations (version) VALUES (?)`, f).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatalf("migrate through 037: %v", err)
	}
	if db.Migrator().HasColumn("trigger_rules", "pattern_syntax") {
		t.Fatal("fenced migration ran early")
	}

	// The schema as an older release wrote it.
	for _, stmt := range []string{
		`INSERT INTO sessions (id, name, mud_host, mud_port) VALUES (1, 'old', 'localhost', 4000)`,
		`INSERT INTO profiles (id, name) VALUES (1, 'old')`,
		`INSERT INTO session_profiles (session_id, profile_id, order_index) VALUES (1, 1, 0)`,
		`INSERT INTO trigger_rules (profile_id, position, name, pattern, command, enabled, group_name) VALUES
			(1, 1, 'wave', '^(\w+) waves at you\.$', 'wave %1', 1, 'default'),
			(1, 2, 'pct', 'HP %1 (.*)', 'say %1', 1, 'default'),
			(1, 3, 'tail', '^Done$', 'rest', 1, 'default')`,
		`INSERT INTO highlight_rules (profile_id, position, pattern, fg, enabled, group_name) VALUES (1, 1, 'Al.rm', 'red', 1, 'default')`,
		`INSERT INTO substitute_rules (profile_id, position, pattern, replacement, is_gag, enabled, group_name) VALUES
			(1, 1, '^(\w+) arrives\.$', '%1 comes in.', 0, 1, 'default'),
			(1, 2, '^A rat .*', '', 1, 1, 'default')`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	for _, f := range fenced {
		if err := db.Exec(`DELETE FROM schema_migrations WHERE version = ?`, f).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatalf("apply 038/039: %v", err)
	}

	store := storage.NewTestStore(db)
	triggers, _ := store.ListTriggers(1)
	if len(triggers) != 3 {
		t.Fatalf("triggers after migration = %+v", triggers)
	}
	for i, tr := range triggers {
		if tr.PatternSyntax != rulepattern.Regex || tr.Priority != storage.DefaultTriggerPriority || tr.Position != i+1 {
			t.Fatalf("migrated trigger = %+v, want regex at priority 5 in its old place", tr)
		}
	}
	highlights, _ := store.ListHighlights(1)
	subs, _ := store.ListSubstitutes(1)
	if highlights[0].PatternSyntax != rulepattern.Regex || subs[0].PatternSyntax != rulepattern.Regex || subs[1].PatternSyntax != rulepattern.Regex {
		t.Fatalf("migrated highlight %+v / subs %+v, want regex", highlights, subs)
	}

	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := firedCommands(v, "Ilsa waves at you."); len(got) != 1 || got[0] != "wave Ilsa" {
		t.Fatalf("regex trigger fired %q", got)
	}
	if got := firedCommands(v, "Then Ilsa waves at you."); len(got) != 0 {
		t.Fatalf("regex trigger near miss fired %q", got)
	}
	// "HP %1 (.*)" is a regexp: %1 is literal text there, (.*) a group.
	if got := firedCommands(v, "HP %1 full"); len(got) != 1 || got[0] != "say full" {
		t.Fatalf("regex with a literal %%1 fired %q", got)
	}
	if got := firedCommands(v, "HP 30 full"); len(got) != 0 {
		t.Fatalf("a regexp's %%1 acted as a wildcard: %q", got)
	}
	if got := firedCommands(v, "Done"); len(got) != 1 {
		t.Fatalf("anchored regex fired %q", got)
	}
	if got := v.ApplyHighlights("Alarm bell"); got == "Alarm bell" {
		t.Fatal("regex highlight Al.rm no longer matches Alarm")
	}
	_, plain, _ := v.ApplySubsAndCollectOverlays("Bram arrives.", "Bram arrives.")
	if plain != "Bram comes in." {
		t.Fatalf("regex substitution = %q", plain)
	}
	if _, gagged := v.CheckGag("A rat squeaks"); !gagged {
		t.Fatal("regex gag no longer hides its line")
	}

	// A rule made afterwards without a syntax (an older API client) is a regexp too.
	if err := store.CreateTrigger(storage.TriggerRule{ProfileID: 1, Pattern: `^x(\d)$`, Command: "y", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO trigger_rules (profile_id, position, name, pattern, command, enabled, group_name) VALUES (1, 9, 'raw', 'raw', 'z', 1, 'default')`).Error; err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Pattern       string
		PatternSyntax string
		Priority      int
	}
	db.Raw(`SELECT pattern, pattern_syntax, priority FROM trigger_rules WHERE pattern IN ('^x(\d)$', 'raw') ORDER BY id`).Scan(&rows)
	if len(rows) != 2 || rows[0].PatternSyntax != "regex" || rows[1].PatternSyntax != "regex" || rows[0].Priority != 5 || rows[1].Priority != 5 {
		t.Fatalf("new rows without a syntax = %+v", rows)
	}
	if err := db.Exec(`UPDATE trigger_rules SET pattern_syntax = 'simple' WHERE pattern = 'raw'`).Error; err == nil {
		t.Fatal("the CHECK constraint accepted an unknown syntax")
	}
}
