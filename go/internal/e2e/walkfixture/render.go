package walkfixture

import (
	"fmt"
	"strings"

	"rubymud/go/internal/mapimport"
)

// Lines the server prints. The refusal lines and the darkness line are the
// rmud room format's own protocol (ProfileSpec.Refusals / ObscuredLines in
// mapper.RMUDSpec), so they must stay exactly as the profile expects; the
// rest is invented text.
var refusalLines = map[string]string{
	RefuseNoExit:   "Вы не можете идти в этом направлении.",
	RefuseDoor:     "Створка закрыта.",
	RefuseFighting: "Не получится, Вы сражаетесь за свою жизнь!",
	RefuseTired:    "Вы слишком устали.",
	RefuseResting:  "Вы слишком расслаблены, и Вам сейчас не до этого.",
	RefuseStanding: "Для этого необходимо встать на ноги.",
	RefuseCrowded:  "Там не хватает места для двоих.",
	RefuseWater:    "Чтобы передвигаться в этом направлении, нужен плот из жмыхоры.",
}

// DarkLine is the rmud profile's obscured-room line.
const DarkLine = "Здесь кромешная тьма."

var sayLines = map[string][]string{
	"door_opened": {"Створка с натугой подалась, скрипнув жмыхорой."},
	"flee":        {"Бросив всё, вы рванули наугад сквозь хмарь шуврика."},
	"recall":      {"Хмарь дрогнула, и своды зябрины сомкнулись вокруг."},
	"death":       {"Шуврик накрыл вас... и отступил у зябрины."},
	"summon":      {"Чья-то воля выдернула вас прочь, словно жмыхору."},
	"follow":      {"Вы шагаете следом за проводником-шуврином."},
	"teleport":    {"Воздух хлопнул жмыхорой, и вокруг стало иначе."},
	"other":       {"Вас куда-то унесло вместе с хмарью шуврика."},
	"rest":        {"Вы присели у зябрины перевести дух."},
	"stand":       {"Вы поднялись, отряхнув жмыхору."},
}

// UnknownCommandLine answers an unscripted command that is not a move.
const UnknownCommandLine = "Шуврик не понял ваших слов."

// ServerTexts lists every fixed line the replay server can print, for the leak
// check. Protocol lines are marked so the check can tell them apart.
func ServerTexts() (protocol []string, invented []string) {
	for _, line := range refusalLines {
		if strings.HasPrefix(line, "Чтобы передвигаться в этом направлении,") {
			protocol = append(protocol, "Чтобы передвигаться в этом направлении,")
			invented = append(invented, strings.TrimPrefix(line, "Чтобы передвигаться в этом направлении, "))
			continue
		}
		if line == refusalLines[RefuseDoor] {
			invented = append(invented, line)
			continue
		}
		protocol = append(protocol, line)
	}
	protocol = append(protocol, DarkLine)
	for _, lines := range sayLines {
		invented = append(invented, lines...)
	}
	invented = append(invented, UnknownCommandLine)
	return protocol, invented
}

// RefusalLine returns the line printed for a refusal kind.
func RefusalLine(kind string) string { return refusalLines[kind] }

// SayLines returns the message printed for a message kind.
func SayLines(kind string) []string { return sayLines[kind] }

const minimapWidth = 21

// RenderRoom returns the lines of one rmud room block: the name, the
// description to the right of a small exits minimap, the exits line and any
// noise lines. A dark block is the darkness line and the exits line only.
func RenderRoom(room Room, exits string, dark bool) []string {
	exitsLine := "[ Exits: " + exitsInner(exits) + " ]"
	if exitsInner(exits) == "" {
		exitsLine = "[ Exits: ]"
	}
	if dark {
		return []string{DarkLine, exitsLine}
	}
	lines := []string{room.Hint}
	art := minimap(exits)
	n := len(room.Desc)
	if len(art) > n {
		n = len(art)
	}
	for i := 0; i < n; i++ {
		column := strings.Repeat(".", minimapWidth)
		if i < len(art) {
			column = art[i]
		}
		switch {
		case i >= len(room.Desc):
			lines = append(lines, column)
		case i == 0:
			lines = append(lines, column+"      "+room.Desc[i])
		default:
			lines = append(lines, column+" "+room.Desc[i])
		}
	}
	lines = append(lines, exitsLine)
	return append(lines, room.Noise...)
}

// minimap draws the room and its exits the way rmud's minimap column looks:
// only minimap glyphs, fixed width, the player's cell as [*].
func minimap(exits string) []string {
	dirs, _ := mapimport.NormExits(exitsInner(exits))
	has := map[string]bool{}
	for _, d := range dirs {
		has[d] = true
	}
	row := func(cells string) string {
		return cells + strings.Repeat(".", minimapWidth-len(cells))
	}
	north, south := row(""), row("")
	if has["N"] {
		north = row(".........[ ]")
	}
	if has["S"] {
		south = row(".........[ ]")
	}
	link := func(on bool, glyph string) string {
		if on {
			return glyph
		}
		return "."
	}
	middle := "....." + map[bool]string{true: "[ ]", false: "..."}[has["W"]] + link(has["W"], "-") + "[*]" + link(has["E"], "-") + map[bool]string{true: "[ ]", false: "..."}[has["E"]]
	upper := ".........." + link(has["N"], "|") + "." + link(has["U"], "^")
	lower := ".........." + link(has["S"], "|") + "." + link(has["D"], "v")
	return []string{north, row(upper), row(middle), row(lower), south}
}

var promptLetters = map[string]string{"N": "С", "E": "В", "S": "Ю", "W": "З", "U": "^", "D": "v"}

// PromptCycle is how many different number sets the prompt cycles through, so
// the prompts the replay server can print form a finite list the leak check
// enumerates (CommittedTexts).
const PromptCycle = 60

// RenderPrompt is an invented prompt of the rmud shape (hit points, moves,
// experience, coins, exits). tick makes the numbers drift as a walk goes on,
// repeating every PromptCycle prompts.
func RenderPrompt(exits string, tick int) string {
	tick %= PromptCycle
	dirs, _ := mapimport.NormExits(exitsInner(exits))
	var letters strings.Builder
	for _, d := range []string{"N", "E", "S", "W", "U", "D"} {
		for _, have := range dirs {
			if have == d {
				letters.WriteString(promptLetters[d])
			}
		}
	}
	// Every number is far outside a real character's range (the leak check
	// caught a coin count that matched a real prompt), so no prompt can repeat
	// a recorded one.
	return fmt.Sprintf("%dж %dб %dо %dм Выходы:%s> ", 9917-tick%7, 9840-tick%40, 9777000+tick*13, 98100+tick%9, letters.String())
}
