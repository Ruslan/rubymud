//go:build walkextract

// Command e2e-walk-extract reads a recorded session from a mudhost SQLite
// database READ-ONLY and writes its raw walk (room observations, moves,
// refusals, relocations) as JSONL.
//
// PRIVATE TOOL. Its output contains real game text and must only ever be
// written under the gitignored tmp/ directory; it refuses any other output
// path. Committed fixtures are produced from that output by
// e2e-walk-anonymize, never copied from it.
//
//	go run -tags=walkextract ./cmd/e2e-walk-extract --db ../data/mudhost.db --session 1 --out ../tmp/walks/events.jsonl
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/e2e/walkfixture"
)

func main() {
	dbPath := flag.String("db", "", "mudhost SQLite database (opened read-only)")
	session := flag.Int64("session", 1, "session id")
	out := flag.String("out", "", "JSONL output path; must be inside the repository's tmp/ directory")
	fromID := flag.Int64("from", 0, "first log entry id")
	toID := flag.Int64("to", 0, "last log entry id (0 = all)")
	flag.Parse()
	if *dbPath == "" || *out == "" {
		fatal(fmt.Errorf("--db and --out are required"))
	}
	if err := requireTmpPath(*out); err != nil {
		fatal(err)
	}
	db, err := openReadOnly(*dbPath)
	if err != nil {
		fatal(err)
	}
	commands, err := loadCommands(db, *session)
	if err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		fatal(err)
	}
	file, err := os.OpenFile(*out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		fatal(err)
	}
	defer file.Close()

	ex := walkfixture.NewExtractor()
	query := db.Table("log_entries").Select("id, plain_text, raw_text").
		Where("session_id = ? AND source_type = 'mud' AND window_name = 'main'", *session)
	if *fromID > 0 {
		query = query.Where("id >= ?", *fromID)
	}
	if *toID > 0 {
		query = query.Where("id <= ?", *toID)
	}
	rows, err := query.Order("id").Rows()
	if err != nil {
		fatal(err)
	}
	defer rows.Close()
	next := sort.Search(len(commands), func(i int) bool { return commands[i].AnchorID >= *fromID })
	lines := 0
	for rows.Next() {
		var line walkfixture.Line
		if err := rows.Scan(&line.ID, &line.Plain, &line.Raw); err != nil {
			fatal(err)
		}
		// Commands anchored before this line were sent before it arrived.
		for next < len(commands) && commands[next].AnchorID < line.ID {
			ex.FeedCommand(commands[next])
			next++
		}
		ex.FeedLine(line)
		lines++
	}
	if err := rows.Err(); err != nil {
		fatal(err)
	}
	writer := bufio.NewWriter(file)
	enc := json.NewEncoder(writer)
	enc.SetEscapeHTML(false)
	for _, event := range ex.Events() {
		if err := enc.Encode(event); err != nil {
			fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		fatal(err)
	}
	fmt.Fprintf(os.Stderr, "lines=%d commands=%d events=%d -> %s\n", lines, len(commands), len(ex.Events()), *out)
}

func openReadOnly(path string) (*gorm.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, err
	}
	// mode=ro opens the file read-only; query_only refuses writes on top of it.
	dsn := "file:" + abs + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
}

func loadCommands(db *gorm.DB, session int64) ([]walkfixture.Command, error) {
	type row struct {
		AnchorID int64
		Type     string
		Command  string
	}
	var rows []row
	err := db.Raw(`SELECT o.log_entry_id AS anchor_id, o.overlay_type AS type,
		COALESCE(json_extract(o.payload_json, '$.command'), '') AS command
		FROM log_overlays o JOIN log_entries e ON e.id = o.log_entry_id
		WHERE e.session_id = ? AND o.overlay_type IN ('command_hint', 'command')
		ORDER BY o.log_entry_id, o.id`, session).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]walkfixture.Command, 0, len(rows))
	for _, r := range rows {
		source := "player"
		if r.Type == "command" {
			source = "trigger"
		}
		for _, part := range strings.Split(r.Command, ";") {
			out = append(out, walkfixture.Command{AnchorID: r.AnchorID, Text: strings.Trim(part, "{} "), Source: source})
		}
	}
	return out, nil
}

// requireTmpPath refuses to write raw (real) text anywhere but <repo>/tmp/.
func requireTmpPath(out string) error {
	abs, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	dir := filepath.Dir(abs)
	for d := dir; d != filepath.Dir(d); d = filepath.Dir(d) {
		if filepath.Base(d) == "tmp" {
			if _, err := os.Stat(filepath.Join(filepath.Dir(d), "go", "go.mod")); err == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("raw walk output must be inside the repository's tmp/ directory: %s", abs)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
