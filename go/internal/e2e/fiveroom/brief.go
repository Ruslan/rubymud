package fiveroom

import (
	"fmt"
	"strings"
)

// The brief world plays RMUD's brief mode (краткий режим): a step prints only
// the room's name and its exits line, a look prints the whole room (name, the
// minimap column with the description, exits), and every answer ends with a
// blank line and a prompt closed by IAC GA, as on the live server. All text is
// invented.
//
// Its gallery holds two rooms with the same name and the same exits but
// different descriptions (2 and 3), so name and exits alone cannot tell them
// apart; the step taken can, and so can a look. Two invented recall items move
// the player without a step: the scroll into the twin room 3, the amulet into
// the gatehouse (1), whose name and exits are unique.
//
//	(0,0) 1 Сторожка шуврина — (0,1) 2 Жмыхорная галерея — (0,2) 3 Жмыхорная галерея — (0,3) 4 Жмыхорная галерея
//	                                                                                  |
//	                                                                          (1,3) 5 Зябринный двор
const (
	BriefZone          = "Шуврикова галерея"
	BriefGalleryHint   = "Жмыхорная галерея"
	BriefGateHint      = "Сторожка шуврина"
	BriefYardHint      = "Зябринный двор"
	BriefScrollCommand = "прочесть свиток"
	BriefAmuletCommand = "потереть амулет"
	// BriefTwinWest / BriefTwinEast are the two rooms that share name and exits.
	BriefTwinWest = 2
	BriefTwinEast = 3
)

var briefRooms = map[int]Room{
	1: {ID: 1, Hint: BriefGateHint, Desc: "Тесная сторожка пахнет жмыхорой и мокрой шерстью, у порога свалены обломки шуврьих копий.", Exits: "E"},
	2: {ID: 2, Hint: BriefGalleryHint, Desc: "Вдоль стены тянутся пустые рамы зябринного дерева, на полу лежит жмыхорная пыль.", Exits: "E W"},
	3: {ID: 3, Hint: BriefGalleryHint, Desc: "Под ногами хрустят осколки шуврьего витража, сквозняк гонит их к востоку.", Exits: "E W"},
	4: {ID: 4, Hint: BriefGalleryHint, Desc: "Галерея кончается узкой лестницей из зябрины, уходящей вниз во двор.", Exits: "W S"},
	5: {ID: 5, Hint: BriefYardHint, Desc: "Посреди двора темнеет сухой колодец, обвитый жмыхорой.", Exits: "N"},
}

var briefTransitions = map[int]map[string]int{
	1: {"E": 2},
	2: {"E": 3, "W": 1},
	3: {"E": 4, "W": 2},
	4: {"W": 3, "S": 5},
	5: {"N": 4},
}

// briefCoords is where the seeded map draws each room (x grows south, y east).
var briefCoords = map[int][3]int{1: {0, 0, 0}, 2: {0, 1, 0}, 3: {0, 2, 0}, 4: {0, 3, 0}, 5: {1, 3, 0}}

// briefNoise follows a room's exits line in brief mode (who is here), with no
// blank line between them: it stays in the block ring of the next room.
var briefNoise = map[int]string{2: "Хромой шуврин дремлет, привалившись к пустой раме."}

var briefRecalls = map[string]struct {
	to      int
	message string
}{
	BriefScrollCommand: {to: 3, message: "Свиток рассыпался жмыхорным пеплом, и галерея сомкнулась вокруг вас."},
	BriefAmuletCommand: {to: 1, message: "Амулет потеплел, и вас утянуло прочь сквозь шуврью хмарь."},
}

// BriefRoom returns a room of the brief world with the coordinates the seeded
// map gives it.
func BriefRoom(id int) (room Room, x, y, l int, ok bool) {
	room, ok = briefRooms[id]
	c := briefCoords[id]
	return room, c[0], c[1], c[2], ok
}

// BriefRoomIDs lists the brief world's rooms in id order.
func BriefRoomIDs() []int { return []int{1, 2, 3, 4, 5} }

// BriefRecall moves the player without a step when the command is one of the
// recall items; the message is printed before the room.
func (w *World) BriefRecall(command string) (Room, string, bool) {
	if !w.options.Brief {
		return Room{}, "", false
	}
	recall, ok := briefRecalls[strings.ToLower(strings.TrimSpace(command))]
	if !ok {
		return Room{}, "", false
	}
	w.current = recall.to
	return w.Current(), recall.message, true
}

// IsBriefLook reports a look command, which prints the full room in brief mode.
func IsBriefLook(command string) bool {
	switch strings.ToLower(strings.TrimSpace(command)) {
	case "см", "смотреть", "look":
		return true
	}
	return false
}

// BriefRoomLines is a room as a step shows it in brief mode: name and exits,
// then who is here.
func BriefRoomLines(room Room) []string {
	lines := []string{room.Hint, exitsLine(room.Exits)}
	if noise, ok := briefNoise[room.ID]; ok {
		lines = append(lines, noise)
	}
	return lines
}

// FullRoomLines is a room as a look shows it: the name, the description to the
// right of a minimap column, exits.
func FullRoomLines(room Room) []string {
	return []string{room.Hint, MinimapColumn + room.Desc, exitsLine(room.Exits)}
}

// MinimapColumn is the left column every full room block of this fake MUD
// prints before the description, the way RMUD's full mode prints its minimap.
const MinimapColumn = ".....[ ]-[*]-[ ]....      "

func exitsLine(exits string) string {
	if exits == "" {
		return "[ Exits: ]"
	}
	return "[ Exits: " + exits + " ]"
}

// BriefPrompt is an invented RMUD-shaped prompt (hit points, moves, experience,
// coins, exit letters), its numbers far from any real character's.
func BriefPrompt(room Room, tick int) string {
	letters := map[string]string{"N": "С", "E": "В", "S": "Ю", "W": "З", "U": "^", "D": "v"}
	var b strings.Builder
	for _, d := range strings.Fields(room.Exits) {
		b.WriteString(letters[strings.Trim(d, "()")])
	}
	return fmt.Sprintf("%dж %dб %dо %dм Выходы:%s> ", 9911-tick%5, 9822-tick%30, 9733000+tick*17, 98400+tick%7, b.String())
}
