package walkfixture

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
)

// FixtureFormat is the version of the committed fixture JSON.
const FixtureFormat = 1

// Fixture is an anonymized walk: invented room text on real geometry. It is the
// only form of a walk that may be committed.
type Fixture struct {
	Format int    `json:"format"`
	Name   string `json:"name"`
	// Title and About describe the scenario (invented English, written by the
	// person selecting the walk; never game text).
	Title string `json:"title"`
	About string `json:"about"`
	// Zone is the invented zone the seeded start room lives in.
	Zone  string `json:"zone"`
	Start int    `json:"start"`
	Rooms []Room `json:"rooms"`
	Steps []Step `json:"steps"`
	// Expect is what the mapper should record when the steps are walked with
	// OBS on from the seeded start room, as computed by Expect (a mirror of the
	// tracker's reconcile order, not an independent specification).
	Expect *Expectation `json:"expect,omitempty"`
}

// Room is one physical room of the walk.
type Room struct {
	ID   int      `json:"id"`
	Hint string   `json:"hint"`
	Desc []string `json:"desc"`
	// Exits is the room's usual exits text, door parentheses kept ("N (E) S").
	Exits string `json:"exits"`
	// X/Y/L is the room's position in the walk's own dead-reckoned frame (the
	// mapper's axes: N = x-1, E = y+1, U = l+1), start room at 0/0/0. Rooms
	// reached only through a relocation to unseen ground sit in a separate frame,
	// offset by Frame*1000 on X.
	X     int `json:"x"`
	Y     int `json:"y"`
	L     int `json:"l"`
	Frame int `json:"frame,omitempty"`
	// Noise is invented non-room output printed after the exits line (creatures,
	// objects), which the room detector must ignore.
	Noise []string `json:"noise,omitempty"`
}

// Step kinds.
const (
	StepMove     = "move"     // a movement command answered by a room block
	StepRefused  = "refused"  // a movement command answered by a refusal line
	StepLook     = "look"     // a command answered by the current room's block again
	StepRelocate = "relocate" // the player ends up elsewhere without a movement command
	StepAction   = "action"   // a non-movement command answered by a message
)

// Refusal kinds; the server prints the line the rmud profile knows for each.
const (
	RefuseNoExit   = "no_exit"
	RefuseDoor     = "door_closed"
	RefuseFighting = "fighting"
	RefuseTired    = "tired"
	RefuseResting  = "resting"
	RefuseStanding = "standing"
	RefuseCrowded  = "crowded"
	RefuseWater    = "water"
)

// Step is one scripted exchange.
type Step struct {
	Kind string `json:"kind"`
	// Cmd is what the player types. Empty for a server push (a relocation the
	// server starts on its own, e.g. a summons): the server sends it right after
	// the previous step's answer.
	Cmd string `json:"cmd,omitempty"`
	Dir string `json:"dir,omitempty"`
	// To is the room whose block answers the step (move, look, relocate).
	To int `json:"to,omitempty"`
	// Refuse is the refusal kind of a refused move.
	Refuse string `json:"refuse,omitempty"`
	// Exits overrides the room's exits for this one observation (exits that
	// change: a door opened, a passage revealed).
	Exits string `json:"exits,omitempty"`
	// Dark shows the block as pitch dark (no name, no description).
	Dark bool `json:"dark,omitempty"`
	// Say is the message kind printed before the answer (door_opened, flee,
	// recall, death, summon, follow, teleport, other).
	Say string `json:"say,omitempty"`
}

// Coord is a fixture-frame coordinate.
type Coord struct {
	X int `json:"x"`
	Y int `json:"y"`
	L int `json:"l"`
}

// LoadFixture reads and validates a fixture.
func LoadFixture(path string) (*Fixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f Fixture
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := f.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &f, nil
}

// RoomByID returns the room with the given id.
func (f *Fixture) RoomByID(id int) (Room, bool) {
	for _, r := range f.Rooms {
		if r.ID == id {
			return r, true
		}
	}
	return Room{}, false
}

// Validate checks the fixture's internal consistency.
// exitToken is one direction of an exits value: a direction letter, or one in
// parentheses for a closed door.
var exitToken = regexp.MustCompile(`^(?:[NSEWUD]|\([NSEWUD]\))$`)

// ValidExits reports whether s is a structural exits value: direction tokens
// (N S E W U D, a closed door in parentheses) separated by spaces, or "none".
// Nothing else may ride in an exits field (it is not scanned as text).
func ValidExits(s string) bool {
	fields := strings.Fields(s)
	if len(fields) == 0 || strings.Join(fields, " ") != s {
		return false
	}
	if len(fields) == 1 && fields[0] == "none" {
		return true
	}
	for _, t := range fields {
		if !exitToken.MatchString(t) {
			return false
		}
	}
	return true
}

// The closed vocabularies of a fixture's structural fields. The leak check does
// not scan these fields as text, so Validate holds them to exactly these values.
var (
	validDirs        = setOf("N", "S", "E", "W", "U", "D")
	validModes       = setOf("recording", "off", "conflict")
	validReasons     = setOf("", "position_lost", "position_unconfirmed", "room_obscured", "occupied_mismatch")
	validConfidences = setOf("green", "yellow", "red")
)

func setOf(values ...string) map[string]bool {
	out := map[string]bool{}
	for _, v := range values {
		out[v] = true
	}
	return out
}

// StructuralValueOK reports whether value is a valid value of the structural
// field key (exits, dir, kind, refuse, say, cmd, mode, reason, confidence);
// ok is false for any other key.
func StructuralValueOK(key, value string) (valid, ok bool) {
	switch key {
	case "exits":
		return ValidExits(value), true
	case "dir":
		return validDirs[value], true
	case "kind":
		return value == StepMove || value == StepRefused || value == StepLook || value == StepRelocate || value == StepAction, true
	case "refuse":
		return refusalLines[value] != "", true
	case "say":
		return sayLines[value] != nil, true
	case "cmd":
		return AllowedCommand(value), true
	case "mode":
		return validModes[value], true
	case "reason":
		return validReasons[value], true
	case "confidence":
		return validConfidences[value], true
	}
	return false, false
}

func (f *Fixture) Validate() error {
	if f.Format != FixtureFormat {
		return fmt.Errorf("unsupported fixture format %d", f.Format)
	}
	if strings.TrimSpace(f.Name) == "" || strings.TrimSpace(f.Zone) == "" {
		return fmt.Errorf("fixture needs a name and a zone")
	}
	ids := map[int]bool{}
	for _, r := range f.Rooms {
		if r.ID <= 0 || ids[r.ID] {
			return fmt.Errorf("room id %d is invalid or repeated", r.ID)
		}
		ids[r.ID] = true
		if strings.TrimSpace(r.Hint) == "" || len(r.Desc) == 0 || strings.TrimSpace(r.Exits) == "" {
			return fmt.Errorf("room %d is incomplete", r.ID)
		}
		if !ValidExits(r.Exits) {
			return fmt.Errorf("room %d exits %q are not direction tokens", r.ID, r.Exits)
		}
		if _, ok := mapper.ParseExits("[ Exits: " + exitsInner(r.Exits) + " ]"); !ok {
			return fmt.Errorf("room %d exits %q do not parse", r.ID, r.Exits)
		}
	}
	if !ids[f.Start] {
		return fmt.Errorf("start room %d is missing", f.Start)
	}
	for i, s := range f.Steps {
		if s.Exits != "" && !ValidExits(s.Exits) {
			return fmt.Errorf("step %d: exits %q are not direction tokens", i, s.Exits)
		}
		if s.Dir != "" && !validDirs[s.Dir] {
			return fmt.Errorf("step %d: unknown direction %q", i, s.Dir)
		}
		if s.Refuse != "" && s.Kind != StepRefused {
			return fmt.Errorf("step %d: only a refused step has a refusal", i)
		}
		switch s.Kind {
		case StepMove, StepRefused:
			if d, ok := mapper.MoveDir(s.Cmd); !ok || d != s.Dir {
				return fmt.Errorf("step %d: %q is not the movement command for %q", i, s.Cmd, s.Dir)
			}
			if s.Kind == StepMove && !ids[s.To] {
				return fmt.Errorf("step %d: unknown room %d", i, s.To)
			}
			if s.Kind == StepRefused && refusalLines[s.Refuse] == "" {
				return fmt.Errorf("step %d: unknown refusal %q", i, s.Refuse)
			}
		case StepLook, StepRelocate:
			if !ids[s.To] {
				return fmt.Errorf("step %d: unknown room %d", i, s.To)
			}
			if s.Cmd != "" {
				if _, ok := mapper.MoveDir(s.Cmd); ok {
					return fmt.Errorf("step %d: a %s must not be a movement command", i, s.Kind)
				}
			}
		case StepAction:
			if s.Cmd == "" {
				return fmt.Errorf("step %d: an action needs a command", i)
			}
		default:
			return fmt.Errorf("step %d: unknown kind %q", i, s.Kind)
		}
		if s.Cmd != "" && !AllowedCommand(s.Cmd) {
			return fmt.Errorf("step %d: command %q is not on the fixture command list", i, s.Cmd)
		}
		if s.Say != "" && sayLines[s.Say] == nil {
			return fmt.Errorf("step %d: unknown message %q", i, s.Say)
		}
	}
	if f.Expect == nil {
		return nil
	}
	return f.Expect.validate(ids, len(f.Steps))
}

// validate holds the stored expectation to the closed vocabularies; an empty
// expectation (not computed yet) is valid.
func (e Expectation) validate(ids map[int]bool, steps int) error {
	if len(e.Steps) != 0 && len(e.Steps) != steps {
		return fmt.Errorf("expect has %d steps for %d fixture steps", len(e.Steps), steps)
	}
	for i, s := range e.Steps {
		if !validModes[s.Mode] || !validReasons[s.Reason] || !validConfidences[s.Confidence] {
			return fmt.Errorf("expect step %d: unknown mode/reason/confidence %q/%q/%q", i, s.Mode, s.Reason, s.Confidence)
		}
	}
	for _, r := range e.Rooms {
		if !ids[r.Room] {
			return fmt.Errorf("expect room %d is not a fixture room", r.Room)
		}
	}
	for _, g := range e.Edges {
		if !validDirs[g.Dir] {
			return fmt.Errorf("expect edge %v -%s-> %v has an unknown direction", g.From, g.Dir, g.To)
		}
	}
	return nil
}

// ObservedExits is the exits text a step shows for room r.
func (s Step) ObservedExits(r Room) string {
	if s.Exits != "" {
		return s.Exits
	}
	return r.Exits
}

// Fingerprint is the mapper fingerprint the room shows with the given exits.
func (r Room) Fingerprint(exits string) string {
	return mapimport.Fingerprint(r.Hint, strings.Join(r.Desc, " "), exitsInner(exits))
}

func exitsInner(exits string) string {
	if strings.TrimSpace(exits) == "none" {
		return ""
	}
	return exits
}

// fixtureCommands are the only commands a fixture may contain: the mapper's
// own movement words and a few generic verbs that carry no game text. The
// leak check relies on this list instead of scanning commands for real text.
var fixtureVerbs = map[string]bool{
	"см": true, "смотреть": true, "look": true,
	"беж": true, "бежать": true, "flee": true,
	"возврат": true, "recall": true,
	"встать": true, "вст": true, "отдых": true,
}

// AllowedCommand reports whether a fixture may script this command.
func AllowedCommand(cmd string) bool {
	if _, ok := mapper.MoveDir(cmd); ok {
		return true
	}
	if fixtureVerbs[strings.ToLower(cmd)] {
		return true
	}
	// The rmud door opener, "откр две {dir}" (profile DoorOpen template).
	const opener = "откр две"
	if cmd == opener {
		return true
	}
	if rest, ok := strings.CutPrefix(cmd, opener+" "); ok {
		_, isDir := mapper.MoveDir(rest)
		return isDir
	}
	return false
}
