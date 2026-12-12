package walkfixture

import (
	"fmt"
	"hash/fnv"
	"strings"

	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
)

// Selection names one window of a raw walk to turn into a fixture. Title and
// About are written by the person choosing the window (invented English).
type Selection struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	About string `json:"about"`
	// From/To bound the window by log id (inclusive).
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// MaxSteps, when set, ends the fixture after that many steps.
	MaxSteps int `json:"max_steps,omitempty"`
}

type anonRoomKey struct {
	frame int
	c     Coord
	text  string // real text fingerprint ("" for a room only ever seen dark)
}

type anonymizer struct {
	f      *Fixture
	seed   int
	hints  map[string]string // normalized real hint -> invented hint
	descs  map[string]string // normalized real desc -> invented description
	used   map[string]bool
	nHint  int
	nDesc  int
	rooms  map[anonRoomKey]int
	byID   map[int]*Room
	nextID int
}

// Anonymize turns a window of a raw walk into a fixture: every distinct real
// name and description gets an invented one (equal real text stays equal,
// different real text stays different), exits and the walk's geometry are kept
// exactly, and everything else (creatures, objects, chat, prompt, names,
// times) is dropped or replaced by invented text. The result is deterministic
// for the same events and selection.
func Anonymize(events []Event, sel Selection) (*Fixture, error) {
	h := fnv.New32a()
	h.Write([]byte(sel.Name))
	a := &anonymizer{
		f:     &Fixture{Format: FixtureFormat, Name: sel.Name, Title: sel.Title, About: sel.About},
		seed:  int(h.Sum32() % 997),
		hints: map[string]string{}, descs: map[string]string{}, used: map[string]bool{},
		rooms: map[anonRoomKey]int{}, byID: map[int]*Room{},
	}
	a.f.Zone = zoneText(a.seed)

	frame, pos := 0, Coord{}
	current := 0
	var pendingOpen string
	for _, e := range events {
		if e.LogID < sel.From || e.LogID > sel.To {
			continue
		}
		if current == 0 {
			// The window starts at its first visible room block.
			if e.Room == nil || e.Room.Obscured || e.Room.Hint == "" {
				continue
			}
			current = a.room(frame, pos, e.Room)
			a.f.Start = current
			continue
		}
		switch e.Kind {
		case EventMove:
			pos = pos.step(e.Dir)
			step := Step{Kind: StepMove, Cmd: e.Command, Dir: e.Dir}
			if e.Room.Obscured || e.Room.Hint == "" {
				step.Dark = true
				step.To = a.darkRoom(frame, pos, e.Room.Exits)
				step.Exits = a.exitsOverride(step.To, e.Room.Exits)
			} else {
				step.To = a.room(frame, pos, e.Room)
				step.Exits = a.exitsOverride(step.To, e.Room.Exits)
			}
			if pendingOpen != "" {
				a.f.Steps = append(a.f.Steps, Step{Kind: StepAction, Cmd: pendingOpen, Say: "door_opened"})
				pendingOpen = ""
			}
			a.f.Steps = append(a.f.Steps, step)
			current = step.To
		case EventRefused:
			if pendingOpen != "" {
				a.f.Steps = append(a.f.Steps, Step{Kind: StepAction, Cmd: pendingOpen, Say: "door_opened"})
				pendingOpen = ""
			}
			a.f.Steps = append(a.f.Steps, Step{Kind: StepRefused, Cmd: e.Command, Dir: e.Dir, Refuse: refusalKind(e.Text)})
		case EventCommand:
			if opener, ok := doorOpener(e.Command); ok {
				pendingOpen = opener
			}
		case EventRelocated:
			if e.Room.Obscured || e.Room.Hint == "" {
				// Moved somewhere dark: the place is unknown, so it opens a new frame.
				kind, cmd := relocationCause(e.Context)
				frame++
				pos = Coord{}
				target := a.darkRoom(frame, pos, e.Room.Exits)
				a.f.Steps = append(a.f.Steps, Step{Kind: StepRelocate, Cmd: cmd, To: target, Say: kind, Dark: true, Exits: a.exitsOverride(target, e.Room.Exits)})
				current = target
				continue
			}
			cur := a.byID[current]
			if cur != nil && a.textKey(e.Room) == a.roomText(current) {
				// The same room again: a look, possibly with changed exits.
				a.f.Steps = append(a.f.Steps, Step{Kind: StepLook, Cmd: "см", To: current, Exits: a.exitsOverride(current, e.Room.Exits)})
				continue
			}
			kind, cmd := relocationCause(e.Context)
			target, ok := a.findUnique(e.Room)
			if !ok {
				frame++
				pos = Coord{}
				target = a.room(frame, pos, e.Room)
			} else {
				r := a.byID[target]
				frame, pos = r.Frame, Coord{r.X, r.Y, r.L}
			}
			a.f.Steps = append(a.f.Steps, Step{Kind: StepRelocate, Cmd: cmd, To: target, Say: kind, Exits: a.exitsOverride(target, e.Room.Exits)})
			current = target
		}
	}
	if current == 0 {
		return nil, fmt.Errorf("window %d..%d has no visible room", sel.From, sel.To)
	}
	used := map[int]bool{a.f.Start: true}
	if sel.MaxSteps > 0 && len(a.f.Steps) > sel.MaxSteps {
		a.f.Steps = a.f.Steps[:sel.MaxSteps]
	}
	for _, s := range a.f.Steps {
		used[s.To] = true
	}
	for id := 1; id < a.nextID+1; id++ {
		if r := a.byID[id]; r != nil && used[id] {
			a.f.Rooms = append(a.f.Rooms, *r)
		}
	}
	if err := a.f.Validate(); err != nil {
		return nil, err
	}
	return a.f, nil
}

func (a *anonymizer) textKey(o *Observation) string { return o.TextFP }

func (a *anonymizer) roomText(id int) string {
	for k, v := range a.rooms {
		if v == id {
			return k.text
		}
	}
	return ""
}

// room returns the fixture room for a visible observation at a frame cell.
func (a *anonymizer) room(frame int, c Coord, o *Observation) int {
	key := anonRoomKey{frame, c, a.textKey(o)}
	if id, ok := a.rooms[key]; ok {
		return id
	}
	// A cell first seen dark gets its name once it is seen lit.
	if id, ok := a.rooms[anonRoomKey{frame, c, ""}]; ok {
		delete(a.rooms, anonRoomKey{frame, c, ""})
		a.rooms[key] = id
		r := a.byID[id]
		r.Hint, r.Desc = a.inventHint(o.Hint), wrapLines(a.inventDesc(o.Desc), 62)
		r.Exits = canonicalExits(o.Exits)
		return id
	}
	a.nextID++
	id := a.nextID
	a.rooms[key] = id
	r := &Room{ID: id, Hint: a.inventHint(o.Hint), Desc: wrapLines(a.inventDesc(o.Desc), 62), Exits: canonicalExits(o.Exits), X: c.X, Y: c.Y, L: c.L, Frame: frame}
	if (id+a.seed)%4 == 0 {
		r.Noise = []string{noiseText(a.seed*31 + id)}
	}
	a.byID[id] = r
	return id
}

// darkRoom returns the room for a dark observation: the lit room seen at the
// same cell, if any, else a placeholder whose text is invented outright.
func (a *anonymizer) darkRoom(frame int, c Coord, exits string) int {
	best := 0
	for k, id := range a.rooms {
		if k.frame == frame && k.c == c && (best == 0 || id < best) {
			best = id
		}
	}
	if best != 0 {
		return best
	}
	a.nextID++
	id := a.nextID
	a.rooms[anonRoomKey{frame, c, ""}] = id
	n := a.seed*3 + 500 + id
	a.byID[id] = &Room{ID: id, Hint: a.claim(hintText(n), func(i int) string { return hintText(n + i*1000) }),
		Desc: wrapLines(a.claim(descText(n, 120), func(i int) string { return descText(n+i*1000, 120) }), 62), Exits: canonicalExits(exits), X: c.X, Y: c.Y, L: c.L, Frame: frame}
	return id
}

func (a *anonymizer) exitsOverride(id int, exits string) string {
	if r := a.byID[id]; r != nil && canonicalExits(exits) != r.Exits {
		return canonicalExits(exits)
	}
	return ""
}

// findUnique returns the one already-seen room with this text, if exactly one.
func (a *anonymizer) findUnique(o *Observation) (int, bool) {
	found := 0
	for k, id := range a.rooms {
		if k.text == a.textKey(o) {
			if found != 0 && found != id {
				return 0, false
			}
			found = id
		}
	}
	return found, found != 0
}

func (a *anonymizer) inventHint(real string) string {
	key := mapimport.NormText(real)
	if v, ok := a.hints[key]; ok {
		return v
	}
	a.nHint++
	n := a.seed*5 + a.nHint
	v := a.claim(hintText(n), func(i int) string { return hintText(n + i*1000) })
	a.hints[key] = v
	return v
}

func (a *anonymizer) inventDesc(real string) string {
	key := mapimport.NormText(real)
	if v, ok := a.descs[key]; ok {
		return v
	}
	a.nDesc++
	n := a.seed*7 + a.nDesc
	runes := len([]rune(real))
	v := a.claim(descText(n, runes), func(i int) string { return descText(n+i*1000, runes) })
	a.descs[key] = v
	return v
}

// claim keeps invented strings distinct: distinct real text must never map to
// equal invented text.
func (a *anonymizer) claim(first string, next func(int) string) string {
	v := first
	for i := 1; a.used[mapimport.NormText(v)]; i++ {
		v = next(i)
	}
	a.used[mapimport.NormText(v)] = true
	return v
}

func canonicalExits(exits string) string {
	if strings.TrimSpace(exits) == "" {
		return "none"
	}
	return strings.TrimSpace(exits)
}

func refusalKind(line string) string {
	switch {
	case strings.Contains(line, "не можете идти"):
		return RefuseNoExit
	case strings.Contains(line, "закрыт"):
		return RefuseDoor
	case strings.Contains(line, "сражаетесь"):
		return RefuseFighting
	case strings.Contains(line, "устали"):
		return RefuseTired
	case strings.Contains(line, "расслаблены"), strings.Contains(line, "во сне"):
		return RefuseResting
	case strings.Contains(line, "встать на ноги"):
		return RefuseStanding
	case strings.Contains(line, "места для двоих"):
		return RefuseCrowded
	default:
		return RefuseWater
	}
}

// doorOpener maps a real door command to the rmud opener template. Only the
// opener verb and a direction word survive; any door keyword is dropped.
func doorOpener(cmd string) (string, bool) {
	fields := strings.Fields(strings.ToLower(cmd))
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "откр") {
		return "", false
	}
	for _, f := range fields[1:] {
		if _, ok := mapper.MoveDir(f); ok && len([]rune(f)) > 1 {
			return "откр две " + f, true
		}
	}
	return "откр две", true
}

// relocationCause reads the private context of a relocation (commands sent and
// notable server lines since the previous room) and keeps only the cause kind
// and, for a typed flee/recall, the generic verb.
func relocationCause(context []string) (kind, cmd string) {
	text := strings.ToLower(strings.Join(context, "\n"))
	typed := func(verbs ...string) bool {
		for _, line := range context {
			if !strings.HasPrefix(line, "> ") {
				continue
			}
			for _, v := range verbs {
				if strings.HasPrefix(strings.ToLower(strings.TrimPrefix(line, "> ")), v) {
					return true
				}
			}
		}
		return false
	}
	switch {
	case typed("беж", "flee"):
		return "flee", "беж"
	case typed("возв", "recall"):
		return "recall", "возврат"
	case strings.Contains(text, "мертв") || strings.Contains(text, "умерл") || strings.Contains(text, "погибл"):
		return "death", ""
	case strings.Contains(text, "сбежал") || strings.Contains(text, "убежал") || strings.Contains(text, "паник"):
		return "flee", ""
	case strings.Contains(text, "призвал"):
		return "summon", ""
	case strings.Contains(text, "последовал") || strings.Contains(text, "следуете") || strings.Contains(text, "следом"):
		return "follow", ""
	case strings.Contains(text, "возврат") || strings.Contains(text, "молитв"):
		return "recall", ""
	case strings.Contains(text, "телепорт") || strings.Contains(text, "портал") || strings.Contains(text, "перенес") || strings.Contains(text, "переместил"):
		return "teleport", ""
	default:
		return "other", ""
	}
}
