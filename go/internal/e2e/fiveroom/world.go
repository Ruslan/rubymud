// Package fiveroom implements the deterministic physical world used by the
// mapper reconciliation live E2E. It intentionally has no mapper/storage
// dependency: the emulator is the external truth the host must observe.
package fiveroom

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	RavineZone        = "Кривояр"
	RavineSourceHint  = "Над промоиной"
	RavineSourceDesc  = "Пологий склон, поросший цепким вереском, спускается от сосняка на севере к сухому руслу на юге. Дождевая вода прорезала в нём глубокие промоины, и самая широкая из них пересекает тропу. Перебраться через неё на восток не выйдет - стенки осыпаются от одного взгляда, так что тропа уходит только на запад."
	RavineSourceExits = "N W"
	RavineTargetHint  = "Сосновый уступ"
	RavineTargetDesc  = "Каменный уступ, усыпанный рыжей хвоей, нависает над промоиной. Спуститься обратно отсюда нельзя - край слишком крут, зато к северу и к югу тянутся узкие тропки, а на западе темнеет сосняк."
	RavineTargetExits = "N S W"
)

type Room struct {
	ID    int
	Hint  string
	Desc  string
	Exits string
}

var rooms = map[int]Room{
	1: {ID: 1, Hint: "Loop Room 1", Desc: "The first chamber has a brass compass rose.", Exits: "E"},
	2: {ID: 2, Hint: "Loop Room 2", Desc: "The second chamber is lined with blue tiles.", Exits: "E W"},
	3: {ID: 3, Hint: "Loop Room 3", Desc: "The third chamber has a narrow southern arch.", Exits: "S W"},
	4: {ID: 4, Hint: "Loop Room 4", Desc: "The fourth chamber begins a long western tunnel.", Exits: "N W"},
	5: {ID: 5, Hint: "Loop Room 5", Desc: "The fifth chamber lies below the first chamber.", Exits: "E N"},
}

var transitions = map[int]map[string]int{
	1: {"E": 2},
	2: {"E": 3, "W": 1},
	3: {"S": 4, "W": 2},
	4: {"N": 3, "W": 5},
	5: {"E": 4, "N": 1},
}

func RoomByID(id int) (Room, bool) {
	room, ok := rooms[id]
	return room, ok
}

// RoomByIDInDeathTrapWorld returns a room of the death-trap world (with its
// no-fly chasm) by id.
func RoomByIDInDeathTrapWorld(id int) (Room, bool) {
	room, ok := deathTrapRooms[id]
	return room, ok
}

type WorldOptions struct {
	// OneWayRavine is a one-way pair: «Над промоиной» leads west into «Сосновый
	// уступ», which has no reverse east exit (the shape of a field exception).
	OneWayRavine bool
	DynamicCrate bool
	HiddenHatch  bool
	HatchDelay   time.Duration
	// DoorCorridor is an invented two-room pair joined by one closed door. Both
	// rooms mark it in their exits as "(E)"/"(W)"; a move through it is refused
	// until the RMUD-template opener for that side is sent, and the door swings
	// shut again behind the player.
	DoorCorridor bool
	// DeathTrap is an invented two-room ledge whose north leads into a deadly
	// room: entering it kills the character (Dead), and the server closes the
	// connection after the death message. Its scan warns about the trap.
	DeathTrap bool
	// NoFly (with DeathTrap) opens the yard west onto a chasm: its middle cell
	// kills a character who walks in without flying, and lets a flying one pass.
	// FlightCommand answers the flight and affects commands.
	NoFly bool
	// Brief is the brief-mode gallery (brief.go): steps print name and exits
	// only, a look prints the full room, and two recall items move the player.
	Brief bool
}

type World struct {
	current      int
	options      WorldOptions
	crateMoved   bool
	hatchReadyAt time.Time
	doorOpen     bool
	flying       bool
}

func NewWorld() *World { return &World{current: 1} }

func NewWorldWithOptions(options WorldOptions) *World {
	return &World{current: 1, options: options}
}

func (w *World) Current() Room {
	if w.options.Brief {
		return briefRooms[w.current]
	}
	if w.options.DynamicCrate {
		room := crateRooms[w.current]
		if w.current == 1 && w.crateMoved {
			room.Exits = "N D"
		}
		return room
	}
	if w.options.HiddenHatch {
		return hatchRooms[w.current]
	}
	if w.options.OneWayRavine {
		return ravineRooms[w.current]
	}
	if w.options.DoorCorridor {
		return doorRooms[w.current]
	}
	if w.options.DeathTrap {
		room := deathTrapRooms[w.current]
		if w.options.NoFly && w.current == 1 {
			room.Exits = NoFlyYardExits
		}
		return room
	}
	return rooms[w.current]
}

// Dead reports that the character walked into the death trap, or into the
// no-fly cell without flying.
func (w *World) Dead() bool {
	if w.options.DeathTrap && w.options.NoFly && w.current == NoFlyDeadlyRoom && !w.flying {
		return true
	}
	return w.options.DeathTrap && w.current == DeathTrapDeadlyRoom
}

// Flying reports whether the character is flying (NoFly world).
func (w *World) Flying() bool { return w.flying }

// FlightCommand answers the NoFly world's flight commands: take off, land, and
// the affects list that says whether the character is flying. ok is false for
// any other command.
func (w *World) FlightCommand(command string) (reply string, ok bool) {
	if !w.options.DeathTrap || !w.options.NoFly {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(command)) {
	case NoFlyTakeOff:
		if w.flying {
			return NoFlyAlreadyFlying, true
		}
		w.flying = true
		return NoFlyTookOff, true
	case NoFlyLand:
		if !w.flying {
			return NoFlyOnTheGround, true
		}
		w.flying = false
		return NoFlyLanded, true
	case NoFlyAffects:
		if w.flying {
			return NoFlyAffectFlying, true
		}
		return NoFlyAffectNone, true
	}
	return "", false
}

func (w *World) Apply(command string) (Room, bool) {
	command = strings.ToUpper(strings.TrimSpace(command))
	if w.options.DeathTrap {
		// This world also answers the movement words a player types.
		if dir, ok := deathTrapWords[command]; ok {
			command = dir
		}
	}
	if w.options.HiddenHatch && ((w.current == 2 && command == "D") || (w.current == 3 && command == "U")) {
		if w.hatchReadyAt.IsZero() || time.Now().Before(w.hatchReadyAt) {
			return w.Current(), false
		}
		w.hatchReadyAt = time.Time{}
	}
	if w.options.DoorCorridor && doorFaces[w.current] == command {
		if !w.doorOpen {
			return w.Current(), false
		}
		w.doorOpen = false
	}
	next, ok := w.transitions()[w.current][command]
	if w.options.DeathTrap && w.options.NoFly {
		if to, found := noFlyTransitions[w.current][command]; found {
			next, ok = to, true
		}
	}
	if !ok {
		return w.Current(), false
	}
	w.current = next
	return w.Current(), true
}

func (w *World) ApplyAction(command string) bool {
	if w.options.DynamicCrate && w.current == 1 && strings.EqualFold(strings.TrimSpace(command), "двигать ящик") {
		w.crateMoved = true
		return true
	}
	if w.options.HiddenHatch {
		trimmed := strings.TrimSpace(command)
		if (w.current == 2 && strings.EqualFold(trimmed, "повернуть рычаг")) ||
			(w.current == 3 && strings.EqualFold(trimmed, "нажать кнопку")) {
			delay := w.options.HatchDelay
			if delay <= 0 {
				delay = 2 * time.Second
			}
			w.hatchReadyAt = time.Now().Add(delay)
			return true
		}
	}
	if w.options.DoorCorridor && strings.TrimSpace(command) == doorOpeners[w.current] {
		w.doorOpen = true
		return true
	}
	return false
}

// ScanLines returns the RMUD-shaped surroundings response for the current room.
// It is presentation truth from the fake MUD, not mapper/storage data.
func (w *World) ScanLines() []string {
	if w.options.HiddenHatch || w.options.DoorCorridor || w.options.Brief {
		return nil // concealed passages / a closed door / the brief gallery: nothing to see beyond
	}
	if w.options.DeathTrap {
		return deathTrapScan[w.current]
	}
	prefix := map[string]string{
		"N": "На севере:", "E": "На востоке:", "S": "На юге:",
		"W": "На западе:", "U": "Наверху:", "D": "Внизу:",
	}
	dirs := []string{"N", "E", "S", "W", "U", "D"}
	transitions := w.transitions()
	lines := make([]string, 0, len(transitions[w.current]))
	for _, dir := range dirs {
		if target, ok := transitions[w.current][dir]; ok {
			if w.options.DynamicCrate && w.current == 1 && dir == "D" {
				lines = append(lines, "Внизу: "+CrateHoleDesc)
				continue
			}
			var room Room
			if w.options.DynamicCrate {
				room = crateRooms[target]
			} else if w.options.OneWayRavine {
				room = ravineRooms[target]
			} else {
				room = rooms[target]
			}
			lines = append(lines, prefix[dir]+" "+room.Hint+".")
		}
	}
	return lines
}

func (w *World) transitions() map[int]map[string]int {
	if w.options.Brief {
		return briefTransitions
	}
	if w.options.DynamicCrate {
		if w.crateMoved {
			return crateTransitionsRevealed
		}
		return crateTransitionsHidden
	}
	if w.options.HiddenHatch {
		return hatchTransitions
	}
	if w.options.OneWayRavine {
		return ravineTransitions
	}
	if w.options.DoorCorridor {
		return doorTransitions
	}
	if w.options.DeathTrap {
		return deathTrapTransitions
	}
	return transitions
}

const (
	CrateZone        = "Кривояр"
	CrateBoxHint     = "За штабелем ящиков"
	CrateBoxDesc     = "Тесный пятачок зажат штабелями ящиков, тюков и бочонков, и всё вокруг густо присыпано опилками. Пахнет смолой и сырой мешковиной. Протиснуться сюда оказалось проще, чем теперь выбраться: тронешь не тот ящик - и гора съедет вниз. Один ящик заметно выдвинут из штабеля, будто его уже кто-то пробовал сдвинуть, и на нём удобно сидеть, пока думаешь, как быть дальше."
	CratePassageHint = "Щель за штабелем"
	CratePassageDesc = "Опилки сыплются за шиворот при каждом движении. Фонарь выхватывает из темноты узкую щель между двумя штабелями, уходящую вглубь склада ещё на пару шагов. Товар сложен так плотно, что плечи задевают доски с обеих сторон. Дальше щель упирается в глухую стену бочонков, и пройти можно разве что обратно на юг, к выдвинутому ящику."
	CrateHoleDesc    = "Низкий лаз уходит под доски."
)

var crateRooms = map[int]Room{
	1: {ID: 1, Hint: CrateBoxHint, Desc: CrateBoxDesc, Exits: "N"},
	2: {ID: 2, Hint: CratePassageHint, Desc: CratePassageDesc, Exits: "S"},
	3: {ID: 3, Hint: "Под штабелем", Desc: CrateHoleDesc, Exits: "U"},
}

var crateTransitionsHidden = map[int]map[string]int{1: {"N": 2}, 2: {"S": 1}, 3: {"U": 1}}
var crateTransitionsRevealed = map[int]map[string]int{1: {"N": 2, "D": 3}, 2: {"S": 1}, 3: {"U": 1}}

var ravineRooms = map[int]Room{
	1: {ID: 1, Hint: RavineSourceHint, Desc: RavineSourceDesc, Exits: RavineSourceExits},
	2: {ID: 2, Hint: RavineTargetHint, Desc: RavineTargetDesc, Exits: RavineTargetExits},
}

var ravineTransitions = map[int]map[string]int{
	1: {"W": 2},
	2: {},
}

const (
	HatchZone        = "Кривояр"
	HatchTurnHint    = "Поворот"
	HatchGazeboHint  = "Беседка"
	HatchDeadEndHint = "Тупик"
)

var hatchRooms = map[int]Room{
	1: {ID: 1, Hint: HatchTurnHint, Desc: "Тропа огибает склон; скрытая дорожка уходит к беседке.", Exits: "N E S"},
	2: {ID: 2, Hint: HatchGazeboHint, Desc: "Старая беседка скрывает люк с рычагом.", Exits: ""},
	3: {ID: 3, Hint: HatchDeadEndHint, Desc: "Подземный тупик; рядом с люком спрятана кнопка.", Exits: ""},
	4: {ID: 4, Hint: "Узкий тоннель", Desc: "Прямой тесный тоннель ведёт строго к северу.", Exits: "N S"},
	5: {ID: 5, Hint: "Конец тоннеля", Desc: "Тоннель заканчивается небольшой площадкой.", Exits: "S"},
}

var hatchTransitions = map[int]map[string]int{
	1: {"W": 2, "N": 4},
	2: {"E": 1, "D": 3},
	3: {"U": 2},
	4: {"S": 1, "N": 5},
	5: {"S": 4},
}

const (
	DoorZone       = "Door Corridor Test"
	DoorCourtHint  = "Lantern Court"
	DoorCourtDesc  = "A paved court ringed with unlit lanterns ends at an oak door."
	DoorVaultHint  = "Archive Vestibule"
	DoorVaultDesc  = "Dusty shelves flank the back of the same oak door."
	DoorCourtExits = "(E)"
	DoorVaultExits = "(W)"
)

var doorRooms = map[int]Room{
	1: {ID: 1, Hint: DoorCourtHint, Desc: DoorCourtDesc, Exits: DoorCourtExits},
	2: {ID: 2, Hint: DoorVaultHint, Desc: DoorVaultDesc, Exits: DoorVaultExits},
}

var doorTransitions = map[int]map[string]int{1: {"E": 2}, 2: {"W": 1}}

// doorFaces is the door's direction from each room; doorOpeners is the RMUD
// room-format opener ("откр две {dir}") the route sends for that side.
var doorFaces = map[int]string{1: "E", 2: "W"}
var doorOpeners = map[int]string{1: "откр две восток", 2: "откр две запад"}

// The death-trap world. All text is invented.
const (
	DeathTrapZone       = "Death Trap Test"
	DeathTrapYardHint   = "Двор с медным флюгером"
	DeathTrapYardDesc   = "Медный флюгер в виде рыбы скрипит над пустым мощёным двором."
	DeathTrapLedgeHint  = "Карниз над расселиной"
	DeathTrapLedgeDesc  = "Узкий карниз тянется вдоль скалы, а к северу чернеет бездонная расселина."
	DeathTrapWarning    = "На севере вас ожидает смертельная ловушка."
	DeathTrapFallLine   = "Вы шагнули в темноту и сорвались в бездонную расселину."
	DeathTrapDeathLine  = "Вы погибли. Игра окончена."
	DeathTrapDeadlyRoom = 3
	// The target lies just north of the deadly cell; the only other way to it is
	// the detour, DeathTrapDetourLen rooms east, north, west and south around.
	DeathTrapYardExits   = "N E"
	DeathTrapTargetRoom  = 4
	DeathTrapTargetHint  = "Сторожка за расселиной"
	DeathTrapTargetDesc  = "Заброшенная сторожка стоит по ту сторону расселины, дверь сорвана с петель."
	DeathTrapTargetExits = "N S"
	DeathTrapDetourLen   = 20
	// DeathTrapMarker is a command that is not a step: the MUD traces it and
	// answers, so a test that waits for its trace line knows every earlier
	// command has been traced.
	DeathTrapMarker      = "зарубка"
	DeathTrapMarkerReply = "Вы делаете зарубку на камне."
)

// Map coordinates (N = x-1, E = y+1): yard (0,0), ledge (-1,0), deadly cell
// (-2,0), target (-3,0). The detour leaves the yard east: six rooms east along
// row 0, six north up column 6, six west along row -6 and two south down column
// 0, whose last room (-4,0) opens south onto the target.
var deathTrapDetourMoves = []string{
	"E", "E", "E", "E", "E", "E",
	"N", "N", "N", "N", "N", "N",
	"W", "W", "W", "W", "W", "W",
	"S", "S", "S",
}

var deathTrapRooms = map[int]Room{
	1: {ID: 1, Hint: DeathTrapYardHint, Desc: DeathTrapYardDesc, Exits: DeathTrapYardExits},
	2: {ID: 2, Hint: DeathTrapLedgeHint, Desc: DeathTrapLedgeDesc, Exits: "N S"},
	3: {ID: 3, Hint: "Дно расселины", Desc: "Здесь не выживает никто.", Exits: ""},
	4: {ID: 4, Hint: DeathTrapTargetHint, Desc: DeathTrapTargetDesc, Exits: DeathTrapTargetExits},
}

var deathTrapTransitions = map[int]map[string]int{
	1: {"N": 2},
	2: {"N": 3, "S": 1},
	3: {},
	4: {"S": 3},
}

// DeathTrapDetourRoom is the n-th detour room (1-based): its id, text and the
// map coordinate the yard's walk reaches it at.
type DeathTrapDetourRoom struct {
	Room
	X, Y int
}

// DeathTrapDetour lists the detour rooms in walking order from the yard.
func DeathTrapDetour() []DeathTrapDetourRoom {
	out := make([]DeathTrapDetourRoom, 0, DeathTrapDetourLen)
	x, y := 0, 0
	for i, move := range deathTrapDetourMoves[:DeathTrapDetourLen] {
		x, y = x+detourDelta[move][0], y+detourDelta[move][1]
		out = append(out, DeathTrapDetourRoom{Room: deathTrapRooms[5+i], X: x, Y: y})
	}
	return out
}

// DeathTrapDetourMoves is the yard-to-target walk round the detour.
func DeathTrapDetourMoves() []string { return append([]string(nil), deathTrapDetourMoves...) }

var detourDelta = map[string][2]int{"N": {-1, 0}, "S": {1, 0}, "E": {0, 1}, "W": {0, -1}}

var detourBack = map[string]string{"N": "S", "S": "N", "E": "W", "W": "E"}

func init() {
	// Rooms 5..24 in walking order; room k's exits lead back to the previous
	// room and on to the next (the yard before the first, the target after the
	// last).
	prev := 1
	for i := 0; i < DeathTrapDetourLen; i++ {
		id := 5 + i
		in, out := deathTrapDetourMoves[i], deathTrapDetourMoves[i+1]
		exits := []string{detourBack[in], out}
		sort.Strings(exits)
		deathTrapRooms[id] = Room{
			ID:    id,
			Hint:  fmt.Sprintf("Обходная тропа, поворот %d", i+1),
			Desc:  fmt.Sprintf("Тропа петляет между валунами; на плоском камне выбита метка %d.", i+1),
			Exits: strings.Join(exits, " "),
		}
		deathTrapTransitions[prev][in] = id
		deathTrapTransitions[id] = map[string]int{detourBack[in]: prev}
		prev = id
	}
	last := deathTrapDetourMoves[DeathTrapDetourLen]
	deathTrapTransitions[prev][last] = DeathTrapTargetRoom
	deathTrapTransitions[DeathTrapTargetRoom][detourBack[last]] = prev
}

var deathTrapWords = map[string]string{
	"NORTH": "N", "С": "N", "СЕВЕР": "N",
	"SOUTH": "S", "Ю": "S", "ЮГ": "S",
	"EAST": "E", "В": "E", "ВОСТОК": "E",
	"WEST": "W", "З": "W", "ЗАПАД": "W",
}

var deathTrapScan = map[int][]string{
	1: {"На севере: " + DeathTrapLedgeHint + "."},
	2: {DeathTrapWarning, "На юге: " + DeathTrapYardHint + "."},
}

// The no-fly chasm west of the death-trap yard (WorldOptions.NoFly). All text
// is invented. Map coordinates (N = x-1, E = y+1): the yard (0,0), the chasm's
// edge (0,-1), the no-fly cell over the chasm (0,-2), the far ledge (0,-3);
// the way round goes south of the chasm: (1,-1), (1,-2), (1,-3).
const (
	NoFlyYardExits     = "N E W"
	NoFlyEdgeRoom      = 30
	NoFlyEdgeHint      = "Край провала"
	NoFlyDeadlyRoom    = 31
	NoFlyCellHint      = "Над провалом"
	NoFlyFarRoom       = 32
	NoFlyFarHint       = "Дальний уступ за провалом"
	NoFlyTakeOff       = "взлететь"
	NoFlyLand          = "приземлиться"
	NoFlyAffects       = "аффекты"
	NoFlyTookOff       = "Вы оттолкнулись от земли и поднялись в воздух."
	NoFlyAlreadyFlying = "Вы и так в воздухе."
	NoFlyLanded        = "Вы больше не парите над землёй."
	NoFlyOnTheGround   = "Вы и так стоите на земле."
	NoFlyAffectFlying  = "Вы парите над землёй."
	NoFlyAffectNone    = "Особых эффектов на вас нет."
	NoFlyFallLine      = "Под ногами не оказалось опоры, и вы рухнули в провал."
)

func init() {
	deathTrapRooms[30] = Room{ID: 30, Hint: NoFlyEdgeHint, Desc: "Тропа обрывается у края провала; дальше на запад тянется только пустота, а к югу уходит осыпь.", Exits: "E W S"}
	deathTrapRooms[31] = Room{ID: 31, Hint: NoFlyCellHint, Desc: "Под вами зияет провал без дна; держаться здесь можно только в воздухе.", Exits: "E W"}
	deathTrapRooms[32] = Room{ID: 32, Hint: NoFlyFarHint, Desc: "Узкий уступ по ту сторону провала, заросший жёстким мхом.", Exits: "E S"}
	deathTrapRooms[33] = Room{ID: 33, Hint: "Осыпь под краем провала", Desc: "Мелкие камни шуршат под ногами на крутой осыпи.", Exits: "N W"}
	deathTrapRooms[34] = Room{ID: 34, Hint: "Дно расщелины", Desc: "Узкое дно расщелины лежит под самым провалом, проходы открыты в обе стороны вдоль неё.", Exits: "E W"}
	deathTrapRooms[35] = Room{ID: 35, Hint: "Подъём к уступу", Desc: "Вырубленные в скале ступени поднимаются к дальнему уступу, он севернее.", Exits: "E N"}
}

// noFlyTransitions are the chasm's ways, added to the death-trap world's.
var noFlyTransitions = map[int]map[string]int{
	1:  {"W": 30},
	30: {"E": 1, "W": 31, "S": 33},
	31: {"E": 30, "W": 32},
	32: {"E": 31, "S": 35},
	33: {"N": 30, "W": 34},
	34: {"E": 33, "W": 35},
	35: {"E": 34, "N": 32},
}
