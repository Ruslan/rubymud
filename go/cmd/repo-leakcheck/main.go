//go:build walkextract

// Command repo-leakcheck looks for real game text in every text file of the
// repository that would be committed (tracked, or new and not ignored). It
// reads a mudhost database READ-ONLY (the recorded logs, the map rooms and the
// sent commands) and reports, per file and line, the phrases, real room/zone
// names and proper nouns the committed text shares with it; see package
// leakcheck for the rules and thresholds.
//
// The report quotes real text, so it is only written under the checkout's
// gitignored tmp/ or the system temp directory; stdout carries the same lines.
// Exit status 1 when anything is found.
//
// It cannot run in CI (there is no database there): `make leakcheck-repo`
// skips with a message when the default database is absent.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/e2e/walkfixture"
	"rubymud/go/internal/leakcheck"
)

func main() {
	dbPath := flag.String("db", "", "mudhost SQLite database with the recorded logs (opened read-only)")
	repo := flag.String("repo", "..", "a directory inside the checkout to scan")
	report := flag.String("report", "", "report file (must be under <repo>/tmp/ or the system temp directory)")
	flag.Parse()
	if *dbPath == "" || *report == "" {
		fatal(fmt.Errorf("--db and --report are required"))
	}
	root, err := repoRoot(*repo)
	if err != nil {
		fatal(err)
	}
	if !leakcheck.ReportPathAllowed(*report, root) {
		fatal(fmt.Errorf("--report %s: the report quotes real text and must be written under %s or the system temp directory", *report, filepath.Join(root, "tmp")))
	}
	started := time.Now()
	allow := leakcheck.DefaultAllow()
	files, skipped, err := trackedTextFiles(root, allow)
	if err != nil {
		fatal(err)
	}
	wanted := leakcheck.NewWanted(files)
	real := leakcheck.NewReal(wanted)

	db, err := openReadOnly(*dbPath)
	if err != nil {
		fatal(err)
	}
	lines, rooms, mapRooms, commands := 0, 0, 0, 0

	// 1. Every recorded log line, all sessions and sources; room blocks are
	// rebuilt with the rmud detector for their names.
	extractors := map[int64]*walkfixture.Extractor{}
	rows, err := db.Table("log_entries").Select("id, session_id, plain_text, source_type, window_name").Order("id").Rows()
	if err != nil {
		fatal(err)
	}
	for rows.Next() {
		var id, session int64
		var plain, source string
		var window *string
		if err := rows.Scan(&id, &session, &plain, &source, &window); err != nil {
			fatal(err)
		}
		lines++
		real.Add("log", plain)
		for _, m := range promptPartyName.FindAllStringSubmatch(plain, -1) {
			real.AddName("character", m[1])
		}
		if source == "mud" && (window == nil || *window == "main") {
			ex := extractors[session]
			if ex == nil {
				ex = walkfixture.NewExtractor()
				extractors[session] = ex
			}
			ex.FeedLine(walkfixture.Line{ID: id, Plain: plain})
			for _, e := range ex.Events() {
				if e.Room != nil && e.Room.Hint != "" {
					rooms++
					real.AddName("room", e.Room.Hint)
				}
			}
			ex.DropEvents()
		}
	}
	if err := rows.Err(); err != nil {
		fatal(err)
	}
	rows.Close()

	// 2. Map rooms: names, zones, descriptions.
	mrows, err := db.Raw("SELECT zone, hint, desc FROM rooms").Rows()
	if err != nil {
		fatal(err)
	}
	for mrows.Next() {
		var zone, hint, desc string
		if err := mrows.Scan(&zone, &hint, &desc); err != nil {
			fatal(err)
		}
		mapRooms++
		real.Add("map room desc", desc)
		real.Add("map room name", hint)
		real.Add("map zone", zone)
		real.AddName("room", hint)
		real.AddName("zone", zone)
	}
	mrows.Close()

	// 3. Sent commands.
	crows, err := db.Raw("SELECT payload_json FROM log_overlays").Rows()
	if err != nil {
		fatal(err)
	}
	for crows.Next() {
		var payload string
		if err := crows.Scan(&payload); err != nil {
			fatal(err)
		}
		commands++
		real.Add("command", payload)
	}
	crows.Close()

	findings := real.Findings(allow)
	var out bytes.Buffer
	fmt.Fprintf(&out, "repo leak check: %d text files, tracked or new and not ignored (%d skipped by the allowlist), %d three-word sequences, %d words against %d log lines, %d room blocks, %d map rooms, %d overlays, %d real names (%s)\n",
		len(files), skipped, len(wanted.Trigrams), len(wanted.Words), lines, rooms, mapRooms, commands, len(real.Names), time.Since(started).Round(time.Second))
	fmt.Fprintf(&out, "thresholds: phrase >= %d consecutive words with every 3-word window real; names of 2+ words standing alone; proper noun = capitalized mid-sentence >= %d times, <= 1 lower-case use per %d, never lower case in the repo, >= %d letters\n",
		leakcheck.MinRunWords, leakcheck.MinProperSeen, leakcheck.ProperRatio, leakcheck.MinWordLen)
	for _, f := range findings {
		fmt.Fprintf(&out, "LEAK %s:%d %s %q — %s\n", f.Path, f.Line, f.Kind, f.Match, f.Source)
	}
	if len(findings) == 0 {
		fmt.Fprintln(&out, "repo leak check: PASS — no real game text in the repository files")
	} else {
		fmt.Fprintf(&out, "repo leak check: FAIL — %d finding(s)\n", len(findings))
	}
	if err := os.MkdirAll(filepath.Dir(*report), 0o755); err != nil {
		fatal(err)
	}
	if err := os.WriteFile(*report, out.Bytes(), 0o600); err != nil {
		fatal(err)
	}
	os.Stdout.Write(out.Bytes())
	fmt.Printf("report: %s\n", *report)
	if len(findings) > 0 {
		os.Exit(1)
	}
}

// repoRoot is the top of the checkout that holds dir.
func repoRoot(dir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("rev-parse --show-toplevel: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// trackedTextFiles reads every file that would be committed — tracked, or
// untracked and not ignored (new test text is checked before its first
// commit) — that is valid UTF-8 text.
func trackedTextFiles(repo string, allow *leakcheck.Allow) (map[string]string, int, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = repo
	listing, err := cmd.Output()
	if err != nil {
		return nil, 0, fmt.Errorf("git ls-files: %w", err)
	}
	files := map[string]string{}
	skipped := 0
	for _, path := range strings.Split(string(listing), "\x00") {
		if path == "" {
			continue
		}
		if allow.SkipPath(path) {
			skipped++
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, path))
		if err != nil {
			if os.IsNotExist(err) {
				continue // deleted in the working tree
			}
			return nil, 0, err
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			continue
		}
		files[path] = string(data)
	}
	return files, skipped, nil
}

// promptPartyName matches the names a fight prompt shows ("[Name:state]").
var promptPartyName = regexp.MustCompile(`\[([^\]:]{2,40}):`)

func openReadOnly(path string) (*gorm.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, err
	}
	dsn := "file:" + abs + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	return gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
