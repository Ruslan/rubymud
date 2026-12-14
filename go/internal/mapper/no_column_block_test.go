package mapper

import (
	"strings"
	"testing"
)

// A block with no minimap column is read by headerWithoutColumn. These pin the
// line it draws between a brief-mode room (name and exits only) and a room whose
// description is printed without a column, which must read exactly as before.
func TestNoColumnBlocks(t *testing.T) {
	prompt := "912ж 377б -4400123о 7310м Выходы:ВЗ>"
	cases := []struct {
		name  string
		lines []string
		want  RoomEvent
	}{
		{"name and prose keep the first-line rule", []string{"", "Глухая каморка", "Простая комната.", "[ Exits: N ]"},
			RoomEvent{Hint: "Глухая каморка", Desc: "Простая комната.", Exits: "N"}},
		{"name and an unpunctuated line keep the first-line rule", []string{"", "A", "a", "[ Exits: E U ]"},
			RoomEvent{Hint: "A", Desc: "a", Exits: "E U"}},
		{"a lone name is brief", []string{"", "Жмыхорная галерея", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true}},
		{"a prompt above the name", []string{prompt, "Жмыхорная галерея", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true}},
		{"a prompt above name and prose", []string{prompt, "Жмыхорная галерея", "Вдоль стены тянутся рамы из зябрины.", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Desc: "Вдоль стены тянутся рамы из зябрины.", Exits: "E W"}},
		{"a movement preamble above the name", []string{"", "Вы последовали за хромым шуврином на восток.", "Жмыхорная галерея", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true}},
		{"an unrecognised prompt above the name", []string{"", "<жизнь 91% бодрость 77%>", "Жмыхорная галерея", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Exits: "E W", Brief: true}},
		{"a quoted room name is still a name", []string{prompt, `Постоялый двор "Хромой шуврин"`, "[ Exits: S U ]"},
			RoomEvent{Hint: `Постоялый двор "Хромой шуврин"`, Exits: "S U", Brief: true}},
		{"only a prompt names nothing", []string{"", prompt, "[ Exits: N ]"},
			RoomEvent{Exits: "N"}},
		{"a minimap block is untouched by a prompt above it", []string{prompt, "Жмыхорная галерея", ".[ ]-[*]-[ ]....      Вдоль стены тянутся рамы из зябрины.", "[ Exits: E W ]"},
			RoomEvent{Hint: "Жмыхорная галерея", Desc: "Вдоль стены тянутся рамы из зябрины.", Exits: "E W"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := feedBlock(t, NewAccumulator(BuiltinRMUD()), strings.Join(tc.lines, "\n"))
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
