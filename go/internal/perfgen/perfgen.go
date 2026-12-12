// Package perfgen fills a database with a synthetic, realistically shaped
// workload for benchmarks: a long game log (with its FTS index, overlays and
// several buffers) and map sets of many zones on a room grid.
//
// Everything it writes is invented. Room names, descriptions, zone names, log
// text and commands come from a fixed made-up vocabulary and a seeded random
// source, so two runs with the same options produce the same database. Only
// the SHAPE follows a real installation: the share of lines per buffer, how
// often a line carries a command hint or a button, line lengths, zone sizes,
// rooms with up/down exits and narrow-tunnel cells.
package perfgen

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"rubymud/go/internal/storage"
)

var words = []string{
	"amber", "brook", "cinder", "dune", "ember", "fallow", "glimmer", "hollow",
	"ivory", "juniper", "kestrel", "lantern", "meadow", "nettle", "orchard",
	"pebble", "quill", "rowan", "sable", "thistle", "umber", "vale", "willow",
	"yarrow", "zephyr", "copper", "slate", "moss", "fern", "lichen", "gravel",
	"tallow", "barrow", "cairn", "hearth", "loom", "mire", "spindle", "trellis",
	"брусника", "вереск", "глина", "дымка", "ельник", "жёлудь", "закат",
	"ивняк", "камыш", "лунка", "мох", "осока", "пряжа", "роса", "сумрак",
}

var commands = []string{"look", "north", "south", "east", "west", "up", "down", "inventory", "score", "rest", "cast glow", "get lamp"}

// LogOptions sizes the generated log. Zero values take the defaults below.
type LogOptions struct {
	SessionID int64
	// Lines is the number of main-buffer-equivalent rows; the side buffers get
	// their real-world share of it (chat 0.4%, kills 0.65%, buffs 0.05%).
	Lines int
	Seed  int64
}

// MapOptions sizes one generated map set.
type MapOptions struct {
	Name    string
	Zones   int
	Rooms   int // total over all zones
	MaxZone int // rooms in the largest zone
	Seed    int64
}

// DefaultMapOptions is the shape of a real ~8k-room map set: 82 zones, the
// largest one about 440 rooms.
func DefaultMapOptions() MapOptions {
	return MapOptions{Name: "Synthetic Atlas", Zones: 82, Rooms: 8200, MaxZone: 440, Seed: 7}
}

func sentence(r *rand.Rand, minWords, maxWords int) string {
	n := minWords + r.Intn(maxWords-minWords+1)
	parts := make([]string, n)
	for i := range parts {
		parts[i] = words[r.Intn(len(words))]
	}
	s := strings.Join(parts, " ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// GenerateLog appends opts.Lines log rows to an existing session through the
// real schema, so the FTS triggers index every row as production does. Rows
// are written in large transactions with multi-row INSERTs; it is a fixture
// builder, not the per-line path under test.
func GenerateLog(st *storage.Store, opts LogOptions) error {
	if opts.Lines <= 0 {
		return fmt.Errorf("perfgen: Lines must be positive")
	}
	if opts.SessionID == 0 {
		return fmt.Errorf("perfgen: SessionID is required")
	}
	r := rand.New(rand.NewSource(opts.Seed + 1))
	db := st.DB()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const batch = 400
	type row struct {
		buffer, raw, plain, created string
	}
	type overlay struct {
		n           int // index into the batch
		typ, source string
		payload     string
	}
	rows := make([]row, 0, batch)
	var overlays []overlay
	flush := func() error {
		if len(rows) == 0 {
			return nil
		}
		return db.Transaction(func(tx *gorm.DB) error {
			var sb strings.Builder
			args := make([]any, 0, len(rows)*6)
			sb.WriteString("INSERT INTO log_entries (session_id, stream, window_name, raw_text, plain_text, source_type, received_at, created_at) VALUES ")
			for i, rw := range rows {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString("(?, 'mud', ?, ?, ?, 'mud', ?, ?)")
				args = append(args, opts.SessionID, rw.buffer, rw.raw, rw.plain, rw.created, rw.created)
			}
			if err := tx.Exec(sb.String(), args...).Error; err != nil {
				return err
			}
			var last int64
			if err := tx.Raw("SELECT last_insert_rowid()").Scan(&last).Error; err != nil {
				return err
			}
			first := last - int64(len(rows)) + 1
			for _, o := range overlays {
				if err := tx.Exec(`INSERT INTO log_overlays (log_entry_id, overlay_type, payload_json, source_type, created_at) VALUES (?, ?, ?, ?, ?)`,
					first+int64(o.n), o.typ, o.payload, o.source, rows[o.n].created).Error; err != nil {
					return err
				}
			}
			return nil
		})
	}
	for i := 0; i < opts.Lines; i++ {
		buffer := "main"
		switch p := r.Float64(); {
		case p < 0.004:
			buffer = "chat"
		case p < 0.0105:
			buffer = "kills"
		case p < 0.011:
			buffer = "buffs"
		}
		plain := ""
		if r.Float64() > 0.12 { // about one line in eight is blank
			plain = sentence(r, 2, 9)
		}
		raw := plain
		if plain != "" && r.Float64() < 0.35 {
			raw = fmt.Sprintf("\x1b[1;3%dm%s\x1b[0m", 1+r.Intn(6), plain)
		}
		created := base.Add(time.Duration(i) * 700 * time.Millisecond).Format(time.RFC3339Nano)
		n := len(rows)
		rows = append(rows, row{buffer, raw, plain, created})
		switch p := r.Float64(); {
		case p < 0.045:
			payload, _ := json.Marshal(map[string]string{"command": commands[r.Intn(len(commands))]})
			overlays = append(overlays, overlay{n, "command_hint", "client", string(payload)})
		case p < 0.062:
			payload, _ := json.Marshal(map[string]string{"command": commands[r.Intn(len(commands))]})
			overlays = append(overlays, overlay{n, "command", "", string(payload)})
		case p < 0.065:
			payload, _ := json.Marshal(map[string]string{"label": "take", "command": "get " + words[r.Intn(len(words))]})
			overlays = append(overlays, overlay{n, "button", "trigger", string(payload)})
		}
		if len(rows) == batch {
			if err := flush(); err != nil {
				return err
			}
			rows = rows[:0]
			overlays = overlays[:0]
		}
	}
	return flush()
}

var chBit = map[string]int{"N": 0, "S": 1, "E": 2, "W": 3, "U": 4, "D": 5}

type cell struct{ x, y, l int }

var gridSteps = []struct {
	dir   string
	delta cell
}{
	{"N", cell{-1, 0, 0}}, {"S", cell{1, 0, 0}}, {"W", cell{0, -1, 0}}, {"E", cell{0, 1, 0}},
	{"U", cell{0, 0, 1}}, {"D", cell{0, 0, -1}},
}

func zoneSizes(r *rand.Rand, opts MapOptions) []int {
	sizes := make([]int, opts.Zones)
	sizes[0] = opts.MaxZone
	if opts.Zones == 1 {
		return sizes
	}
	rest := opts.Rooms - opts.MaxZone
	weights := make([]float64, opts.Zones-1)
	var total float64
	for i := range weights {
		weights[i] = 0.4 + r.Float64()*r.Float64()*3
		total += weights[i]
	}
	for i, w := range weights {
		n := int(float64(rest) * w / total)
		if n > opts.MaxZone {
			n = opts.MaxZone
		}
		if n < 4 {
			n = 4
		}
		sizes[i+1] = n
	}
	return sizes
}

// GenerateMapSet imports one synthetic map set through CreateMapSet (the
// import path), which derives and stores its edges, and returns its id.
func GenerateMapSet(st *storage.Store, opts MapOptions) (int64, error) {
	if opts.Zones <= 0 || opts.Rooms <= 0 || opts.MaxZone <= 0 {
		return 0, fmt.Errorf("perfgen: Zones, Rooms and MaxZone must be positive")
	}
	r := rand.New(rand.NewSource(opts.Seed + 2))
	var rooms []storage.Room
	tag := 0
	for zi, size := range zoneSizes(r, opts) {
		zone := fmt.Sprintf("Synthetic Zone %03d", zi+1)
		levels := 1
		if size > 120 && r.Float64() < 0.5 {
			levels = 2 + r.Intn(3)
		}
		// Grow a connected blob of cells by random walk from the origin.
		cells := map[cell]bool{{0, 0, 0}: true}
		order := []cell{{0, 0, 0}}
		for len(order) < size {
			from := order[r.Intn(len(order))]
			step := gridSteps[r.Intn(4)]
			if levels > 1 && r.Float64() < 0.03 {
				step = gridSteps[4+r.Intn(2)]
			}
			next := cell{from.x + step.delta.x, from.y + step.delta.y, from.l + step.delta.l}
			if next.l < 0 || next.l >= levels || cells[next] {
				continue
			}
			cells[next] = true
			order = append(order, next)
		}
		sort.Slice(order, func(i, j int) bool {
			a, b := order[i], order[j]
			if a.l != b.l {
				return a.l < b.l
			}
			if a.x != b.x {
				return a.x < b.x
			}
			return a.y < b.y
		})
		for _, c := range order {
			var dirs []string
			ch := 0
			for _, s := range gridSteps {
				n := cell{c.x + s.delta.x, c.y + s.delta.y, c.l + s.delta.l}
				if !cells[n] {
					continue
				}
				// Most neighbouring cells are joined; a pair stays apart now and
				// then, the same way on both sides (seeded by the pair, not the side).
				a, b := c, n
				if b.x < a.x || (b.x == a.x && (b.y < a.y || (b.y == a.y && b.l < a.l))) {
					a, b = b, a
				}
				if (a.x*31+a.y*17+a.l*7+b.x*13+b.y*5+b.l*3+zi)%9 == 0 {
					continue
				}
				dirs = append(dirs, s.dir)
				ch |= 1 << chBit[s.dir]
			}
			edirs, _ := json.Marshal(append([]string{}, dirs...))
			pipe := r.Float64() < 0.09 && len(dirs) == 2
			room := storage.Room{
				Zone: zone, X: c.x, Y: c.y, L: c.l,
				Hint:  strings.TrimSuffix(sentence(r, 1, 2), "."),
				Desc:  sentence(r, 14, 30) + " " + sentence(r, 6, 14),
				Exits: strings.Join(dirs, " "), EDirs: string(edirs), Doors: "[]", MutableExits: "[]",
				Ch: ch, Pipe: pipe,
				VerificationState: "verified", RecordSource: "import",
			}
			if pipe {
				room.Hint, room.Desc, room.EDirs = "", "", "[]"
			}
			if r.Float64() < 0.89 {
				t := tag
				room.Tag = &t
				tag++
			}
			rooms = append(rooms, room)
		}
	}
	return st.CreateMapSet(storage.MapSetInput{
		Name: opts.Name, SourceArchive: "perfgen", ZoneCount: opts.Zones, RoomCount: len(rooms), Rooms: rooms,
	})
}
