package mapper

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// ---------------------------------------------------------------------------
// kxwt — Alter Aeon's out-of-band client protocol.
//
// With `set kxwt on` (the server announces support with a `kxwt_supported`
// line on every login) the server prints lines starting with the unspoofable
// prefix "kxwt" — no player text can begin a line with it. The ones the
// mapper reads arrive right BEFORE the room text they describe, after the
// command's echo/prompt:
//
//	kxwt_rvnum <vnum> <xsize> <ysize> <x> <y> <z> <plane>
//	kxwt_terrain <n>
//	kxwt_rshort <room name>
//	kxwt_waypoint
//	kxwt_area <number> <area name>
//	kxwt_walkdir <n>            only after a walk: 0 north, 1 east, 2 south, 3 west
//	kxwt_audio move/recall      after the frame of a recall (no walkdir)
//
// then the room's name line, description, contents and `[Exits: … ]`. A look
// re-sends the frame without walkdir. Everything else the server sends under
// the prefix (prompt values, time, sky, music, group, experience) is hidden
// from the game window with the rest but means nothing to the mapper.
//
// The mapper uses the frame as room IDENTITY: a known vnum puts the player in
// its room whatever the text says, and recording keys rooms by vnum, zones by
// area number and placement by the coordinates. The text block still supplies
// the description and exits.
// ---------------------------------------------------------------------------

// KxwtSpec is a room format's opt-in to the kxwt protocol (ProfileSpec.Kxwt).
type KxwtSpec struct {
	// Enabled makes the session read kxwt lines: they are kept from the room
	// detector, hidden from the game window unless the session shows them, and
	// the frame before a room block identifies that room.
	Enabled bool `json:"enabled"`
	// AutoEnable sends EnableCommand once per connection when the server
	// prints `kxwt_supported`.
	AutoEnable bool `json:"auto_enable,omitempty"`
	// EnableCommand is what AutoEnable sends; empty means "set kxwt on".
	EnableCommand string `json:"enable_command,omitempty"`
	// TeleportCommands are the first words of commands that relocate the
	// player without a passage ("recall"): a room change answering one records
	// no portal edge.
	TeleportCommands []string `json:"teleport_commands,omitempty"`
}

// DefaultKxwtEnableCommand is what AutoEnable sends when the spec names none.
const DefaultKxwtEnableCommand = "set kxwt on"

const (
	maxKxwtEnableCommand    = 64
	maxKxwtTeleportCommands = 16
)

func (k *KxwtSpec) clone() *KxwtSpec {
	if k == nil {
		return nil
	}
	out := *k
	out.TeleportCommands = append([]string(nil), k.TeleportCommands...)
	return &out
}

func validateKxwtSpec(k *KxwtSpec) error {
	if k == nil {
		return nil
	}
	if len(k.EnableCommand) > maxKxwtEnableCommand {
		return fmt.Errorf("kxwt enable_command is longer than %d bytes", maxKxwtEnableCommand)
	}
	if strings.IndexFunc(k.EnableCommand, unicode.IsControl) >= 0 {
		return fmt.Errorf("kxwt enable_command must be one line")
	}
	if len(k.TeleportCommands) > maxKxwtTeleportCommands {
		return fmt.Errorf("at most %d kxwt teleport commands are allowed", maxKxwtTeleportCommands)
	}
	for _, c := range k.TeleportCommands {
		w := strings.TrimSpace(c)
		if w == "" || strings.ContainsAny(w, " \t") || strings.IndexFunc(w, unicode.IsControl) >= 0 {
			return fmt.Errorf("kxwt teleport command %q must be one word", c)
		}
	}
	return nil
}

// KxwtConfig is the compiled kxwt opt-in a session reads once per detector.
type KxwtConfig struct {
	AutoEnable    bool
	EnableCommand string
	teleports     map[string]bool
}

// IsTeleport reports whether a command's first word is a teleport command.
func (c KxwtConfig) IsTeleport(command string) bool {
	f := strings.Fields(strings.ToLower(command))
	return len(f) > 0 && c.teleports[f[0]]
}

func compileKxwt(k *KxwtSpec) *KxwtConfig {
	if k == nil || !k.Enabled {
		return nil
	}
	cfg := &KxwtConfig{AutoEnable: k.AutoEnable, EnableCommand: strings.TrimSpace(k.EnableCommand)}
	if cfg.EnableCommand == "" {
		cfg.EnableCommand = DefaultKxwtEnableCommand
	}
	for _, c := range k.TeleportCommands {
		if cfg.teleports == nil {
			cfg.teleports = make(map[string]bool)
		}
		cfg.teleports[strings.ToLower(strings.TrimSpace(c))] = true
	}
	return cfg
}

// Kxwt returns the format's compiled kxwt opt-in, nil when it has none.
func (p *Profile) Kxwt() *KxwtConfig { return p.kxwt }

// KxwtProvider is an OPTIONAL detector interface: the format reads the kxwt
// protocol. Declarative formats answer from ProfileSpec.Kxwt.
type KxwtProvider interface {
	KxwtConfig() *KxwtConfig
}

// DetectorKxwt returns a detector's kxwt opt-in, nil for one without it.
func DetectorKxwt(det RoomDetector) *KxwtConfig {
	if d, ok := det.(KxwtProvider); ok {
		return d.KxwtConfig()
	}
	return nil
}

// IsKxwtLine reports a protocol line: one that starts with "kxwt" (a leading
// "\r" of a "\n\r" line ending aside). One prefix compare on the hot path.
func IsKxwtLine(stripped string) bool {
	if len(stripped) > 0 && stripped[0] == '\r' {
		stripped = stripped[1:]
	}
	return strings.HasPrefix(stripped, "kxwt")
}

// KxwtRoom is one frame: what the server said about the room whose text
// follows it.
type KxwtRoom struct {
	Vnum       int64  `json:"vnum"`
	XSize      int    `json:"xsize,omitempty"`
	YSize      int    `json:"ysize,omitempty"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Z          int    `json:"z"`
	Plane      int    `json:"plane"`
	HasPos     bool   `json:"has_pos"`
	Area       int64  `json:"area,omitempty"`
	AreaName   string `json:"area_name,omitempty"`
	Short      string `json:"short,omitempty"`
	Terrain    int    `json:"terrain,omitempty"`
	Waypoint   bool   `json:"waypoint,omitempty"`
	Walkdir    int    `json:"walkdir,omitempty"`
	HasWalkdir bool   `json:"has_walkdir,omitempty"`
	Recall     bool   `json:"recall,omitempty"`
}

// PositionTrusted reports coordinates the help calls consistent: a frame on a
// negative plane may change plans at any time and is placed by steps instead.
func (r *KxwtRoom) PositionTrusted() bool { return r != nil && r.HasPos && r.Plane >= 0 }

// kxwtWalkDirs are the walkdir values verified on the live server. Up, down
// and the diagonals have not been observed; a frame carrying another value is
// read through the command that was typed.
var kxwtWalkDirs = map[int]string{0: "N", 1: "E", 2: "S", 3: "W"}

// KxwtWalkDir returns the canonical direction of a verified walkdir value.
func KxwtWalkDir(n int) (string, bool) {
	d, ok := kxwtWalkDirs[n]
	return d, ok
}

// maxKxwtText bounds a name taken from a kxwt line.
const maxKxwtText = 512

// KxwtFrames assembles frames from the protocol lines of one connection.
// Not safe for concurrent use; the session holds it under its map lock.
type KxwtFrames struct {
	pending *KxwtRoom
	// recallSeen: "kxwt_audio move/recall" arrived before the frame it
	// belongs to started.
	recallSeen bool
	// Seen reports at least one rvnum on this connection: the server is in
	// kxwt mode, so a room block without a frame did not change rooms.
	Seen bool
}

// Feed reads one protocol line (IsKxwtLine already true). supported reports
// the `kxwt_supported` announcement.
func (f *KxwtFrames) Feed(stripped string) (supported bool) {
	line := strings.TrimRight(strings.TrimLeft(stripped, "\r"), "\r\n ")
	key, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	switch key {
	case "kxwt_supported":
		return true
	case "kxwt_rvnum":
		fields := strings.Fields(rest)
		if len(fields) < 1 {
			return false
		}
		vnum, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || vnum <= 0 {
			return false
		}
		room := &KxwtRoom{Vnum: vnum, Recall: f.recallSeen}
		f.recallSeen = false
		if len(fields) >= 7 {
			nums := make([]int, 6)
			ok := true
			for i := range nums {
				n, err := strconv.Atoi(fields[i+1])
				if err != nil {
					ok = false
					break
				}
				nums[i] = n
			}
			if ok {
				room.XSize, room.YSize = nums[0], nums[1]
				room.X, room.Y, room.Z, room.Plane = nums[2], nums[3], nums[4], nums[5]
				room.HasPos = true
			}
		}
		f.pending = room
		f.Seen = true
	case "kxwt_area":
		if f.pending == nil {
			return false
		}
		num, name, _ := strings.Cut(rest, " ")
		if n, err := strconv.ParseInt(num, 10, 64); err == nil && n > 0 {
			f.pending.Area = n
			f.pending.AreaName = boundText(strings.TrimSpace(name))
		}
	case "kxwt_rshort":
		if f.pending != nil {
			f.pending.Short = boundText(rest)
		}
	case "kxwt_terrain":
		if f.pending != nil {
			if n, err := strconv.Atoi(rest); err == nil {
				f.pending.Terrain = n
			}
		}
	case "kxwt_waypoint":
		if f.pending != nil {
			f.pending.Waypoint = true
		}
	case "kxwt_walkdir":
		if f.pending != nil {
			if n, err := strconv.Atoi(rest); err == nil {
				f.pending.Walkdir, f.pending.HasWalkdir = n, true
			}
		}
	case "kxwt_audio":
		if strings.HasPrefix(rest, "move/recall") {
			if f.pending != nil {
				f.pending.Recall = true
			} else {
				f.recallSeen = true
			}
		}
	}
	return false
}

func boundText(s string) string {
	r := []rune(s)
	if len(r) > maxKxwtText {
		return string(r[:maxKxwtText])
	}
	return s
}

// Pending reports a frame waiting for its room block.
func (f *KxwtFrames) Pending() bool { return f.pending != nil }

// Take hands the pending frame to the room block that just completed.
func (f *KxwtFrames) Take() *KxwtRoom {
	r := f.pending
	f.pending = nil
	return r
}

// Reset forgets everything (a new connection).
func (f *KxwtFrames) Reset() { *f = KxwtFrames{} }
