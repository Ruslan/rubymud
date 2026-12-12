//go:build walkextract

// Command e2e-fixture-leakcheck proves that the committed walk fixtures carry
// no real game data. It reads a mudhost database READ-ONLY (the recorded logs
// and imported maps the fixtures were derived from) and fails when any
// committed fixture text or replay-server line contains:
//
//   - a real room name or zone name (normalized exact match);
//   - any three-word sequence found in the logs, the recorded room blocks, the
//     map rooms or the sent commands (this covers description sentences);
//   - any invented word that occurs in real text at all (names of characters,
//     creatures, places: an invented word must be invented);
//   - a clock time or a date;
//   - a scripted command outside the fixture command list.
//
// Fixtures are loaded through walkfixture.LoadFixture (Validate), so a
// structural field (exits, direction, kinds, message kinds, expectation enums)
// can only hold its closed vocabulary; every other string is checked, including
// each prompt and scan line the replay server can print. All comparisons fold
// case and ё to е.
//
// It cannot run in CI (there is no database there): `make
// e2e-fixture-leakcheck` skips with a message when the database is absent.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/e2e/walkfixture"
)

type finding struct{ kind, where, detail string }

func main() {
	dbPath := flag.String("db", "", "mudhost SQLite database with the recorded logs (opened read-only)")
	var dirs multiFlag
	flag.Var(&dirs, "fixtures", "fixture directory (repeatable)")
	flag.Parse()
	if *dbPath == "" || len(dirs) == 0 {
		fatal(fmt.Errorf("--db and --fixtures are required"))
	}
	started := time.Now()
	texts, err := walkfixture.CommittedTexts(dirs...)
	if err != nil {
		fatal(err)
	}
	ordinary := walkfixture.OrdinaryWords()
	scanWords := map[string]bool{}
	for _, p := range walkfixture.ScanPrefixes() {
		for _, w := range walkfixture.Words(p) {
			scanWords[w] = true
		}
	}
	trigrams := map[string][]string{}
	vocab := map[string][]string{}
	names := map[string][]string{}
	var findings []finding
	for _, t := range texts {
		if t.Command {
			if !walkfixture.AllowedCommand(t.Text) {
				findings = append(findings, finding{"command", t.Where, t.Text})
			}
			continue
		}
		if t.Protocol {
			continue
		}
		if walkfixture.TimeLike.MatchString(t.Text) {
			findings = append(findings, finding{"time", t.Where, t.Text})
		}
		scan := strings.HasSuffix(t.Where, " scan line")
		for _, g := range walkfixture.Trigrams(t.Text) {
			// A scan line is the rmud prefix ("На севере:") and a hint that
			// often starts with an ordinary adjective; a sequence of only those
			// words ("на севере глухая") identifies nothing. Every sequence that
			// reaches an invented word is still checked.
			if scan && onlyPrefixOrOrdinary(g, ordinary, scanWords) {
				continue
			}
			trigrams[g] = appendOnce(trigrams[g], t.Where)
		}
		if roomText(t.Where) {
			for _, w := range walkfixture.Words(t.Text) {
				if !ordinary[w] && !digits.MatchString(w) {
					vocab[w] = appendOnce(vocab[w], t.Where)
				}
			}
			if strings.HasSuffix(t.Where, " hint") || strings.HasSuffix(t.Where, " zone") {
				names[walkfixture.FoldName(t.Text)] = appendOnce(names[walkfixture.FoldName(t.Text)], t.Where)
			}
		}
	}

	db, err := openReadOnly(*dbPath)
	if err != nil {
		fatal(err)
	}
	seenTrigram := map[string]string{}
	seenWord := map[string]string{}
	check := func(source, text string) {
		for _, g := range walkfixture.Trigrams(text) {
			if _, hit := trigrams[g]; hit {
				if _, done := seenTrigram[g]; !done {
					seenTrigram[g] = source + ": " + clip(text)
				}
			}
		}
		for _, w := range walkfixture.Words(text) {
			if _, hit := vocab[w]; hit {
				if _, done := seenWord[w]; !done {
					seenWord[w] = source
				}
			}
		}
	}

	// 1. Every recorded log line, all sessions and sources; room blocks are
	// also rebuilt with the rmud detector so descriptions wrapped over several
	// lines are checked as prose.
	lines, rooms := 0, 0
	realNames := map[string]bool{}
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
		check("log", plain)
		promptNames(plain, realNames)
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
					check("room block", e.Room.Hint+" "+e.Room.Desc)
					realNames[walkfixture.FoldName(e.Room.Hint)] = true
				}
			}
			ex.DropEvents()
		}
	}
	if err := rows.Err(); err != nil {
		fatal(err)
	}
	rows.Close()

	// 2. Imported and recorded map rooms (names, zones, descriptions).
	mapRooms := 0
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
		check("map room", zone+" . "+hint+" . "+desc)
		check("map room", desc)
		realNames[walkfixture.FoldName(hint)] = true
		realNames[walkfixture.FoldName(zone)] = true
	}
	mrows.Close()

	// 3. Sent commands.
	commands := 0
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
		check("overlay", payload)
	}
	crows.Close()

	for g, src := range seenTrigram {
		findings = append(findings, finding{"3-word sequence", strings.Join(trigrams[g], ", "), fmt.Sprintf("%q also in %s", g, src)})
	}
	for w, src := range seenWord {
		findings = append(findings, finding{"real word", strings.Join(vocab[w], ", "), fmt.Sprintf("%q also in %s", w, src)})
	}
	for n, where := range names {
		if realNames[n] {
			findings = append(findings, finding{"real room or zone name", strings.Join(where, ", "), n})
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].kind+findings[i].where < findings[j].kind+findings[j].where })

	fmt.Printf("leak check: %d committed texts (%d three-word sequences, %d invented words, %d names) against %d log lines, %d room blocks, %d map rooms, %d overlays, %d distinct real names (%s)\n",
		len(texts), len(trigrams), len(vocab), len(names), lines, rooms, mapRooms, commands, len(realNames), time.Since(started).Round(time.Second))
	if len(findings) == 0 {
		fmt.Println("leak check: PASS — no real text in the committed fixtures")
		return
	}
	for _, f := range findings {
		fmt.Printf("LEAK %s in %s: %s\n", f.kind, f.where, f.detail)
	}
	fmt.Printf("leak check: FAIL — %d finding(s)\n", len(findings))
	os.Exit(1)
}

func onlyPrefixOrOrdinary(trigram string, ordinary, prefix map[string]bool) bool {
	for _, w := range strings.Fields(trigram) {
		if !ordinary[w] && !prefix[w] {
			return false
		}
	}
	return true
}

var digits = regexp.MustCompile(`^[0-9]+$`)

// promptPartyName matches the names a fight prompt shows ("[Name:state]").
var promptPartyName = regexp.MustCompile(`\[([^\]:]{2,40}):`)

func promptNames(line string, into map[string]bool) {
	for _, m := range promptPartyName.FindAllStringSubmatch(line, -1) {
		into[walkfixture.FoldName(m[1])] = true
	}
}

// roomText reports whether a text is invented room/zone/server prose (the
// vocabulary check applies) rather than an English title or a structural field.
func roomText(where string) bool {
	for _, suffix := range []string{" hint", " desc", " noise", " zone", "server line"} {
		if strings.HasSuffix(where, suffix) {
			return true
		}
	}
	return false
}

func appendOnce(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	if len(list) >= 3 {
		return list
	}
	return append(list, v)
}

func clip(s string) string {
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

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

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
