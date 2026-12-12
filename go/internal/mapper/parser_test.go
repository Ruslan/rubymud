package mapper

import (
	"strings"
	"testing"
)

// fixtureStrip mimics the session's stripANSI (which processLine applies before
// handing plainText to the accumulator): removes ESC[...m sequences. It leaves CR
// for the accumulator's own TrimRight to handle.
func fixtureStrip(s string) string {
	var b strings.Builder
	data := []byte(s)
	in := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if c == 0x1b {
			in = true
			continue
		}
		if in {
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				in = false
			}
			continue
		}
		if c < 32 && c != '\t' && c != '\n' && c != '\r' {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// feedBlock feeds each line of a block through the accumulator and returns the
// single emitted RoomEvent (fails if none/multiple).
func feedBlock(t *testing.T, acc *Accumulator, block string) RoomEvent {
	t.Helper()
	var got *RoomEvent
	for _, line := range strings.Split(block, "\n") {
		if ev, ok := acc.Feed(line); ok {
			e := ev
			got = &e
		}
	}
	if got == nil {
		t.Fatalf("no room event emitted for block:\n%s", block)
	}
	return *got
}

// Fixture 1 — doors all directions + down (following, empty queue).
const fixture1 = `Вы последовали за Брамзелем на север.
Кормовая каюта
..|..................      Вы стоите в тесной, тускло освещенной каюте. Длинная
.[ ]-[ ]-[ ]......... скамья на восемь гребцов прибита к палубе вдоль борта,
..|...|...|.......... над ней на крюках покачиваются мотки смоленой веревки. Резкий
.[ ]-[ ]-[ ]......... запах дегтя щиплет Вам глаза.
..|...|...|..........
.[v].[ ]-[v]-[ ].....
..|...|...|...|......
.[ ]-[v].[ ]-[ ].....
......|.......|......
.....[ ]-[v]-[ ].....
.....................
[ Exits: (N) (E) S (W) (D) ]`

// Fixture 2 — dead end none, brief desc.
const fixture2 = `Шатёр
..|.......|...|......      Это легкий навес из жердей и шкур - стоянка пастухов,
-[ ].....[ ].[ ]..... перегоняющих отары. Шкуры туго стянуты ремнями, так что
..|...........|...... этому шатру не страшен и затяжной ливень. Несколько тюков
-[ ]-[ ]-[ ]-[ ]-[ ]- войлока на земле зовут Вас прилечь на них.
..............|...|..
.........[*].[ ]-[ ].
.....................
[ Exits: none ]`

// Fixture 3 — stairs up U, glyph [^].
const fixture3 = `Ночлежный дом "У Ольдриса"
..|..................      В общем зале ночлежного дома шумно и тесно. Вдоль
.[ ]................. закопченных стен тянутся длинные дубовые лавки, на которых
..|.................. усталые погонщики дремлют, завернувшись в плащи, и спорят
.[ ]-[ ]............. о ценах на соль и шерсть. Двое бродячих лудильщиков, по
..|.................. виду - братья, чинят котел у очага. Хозяин ночлежки, сам
.[ ].....[^]......... толстяк Ольдрис, пересчитывает медяки за стойкой. Из
..|.......|.......... погреба тянет кислым квасом. Узкая лестница ведет на
-[ ]-[ ]-[ ]-[ ]..... чердак, где хозяин сдает лежанки постояльцам.
..|...|...|..........
.[ ]-[ ]-[ ].........
..|...|...|..........
[ Exits: S U ]`

func TestParserFixture1_DoorsAndDown(t *testing.T) {
	acc := NewAccumulator(BuiltinRMUD())
	ev := feedBlock(t, acc, fixture1)
	if ev.Hint != "Кормовая каюта" {
		t.Errorf("hint = %q, want Кормовая каюта", ev.Hint)
	}
	if ev.Exits != "(N) (E) S (W) (D)" {
		t.Errorf("exits = %q, want (N) (E) S (W) (D)", ev.Exits)
	}
	if !strings.Contains(ev.Desc, "тускло освещенной каюте") {
		t.Errorf("desc missing prose start: %q", ev.Desc)
	}
	if !strings.Contains(ev.Desc, "щиплет Вам глаза") {
		t.Errorf("desc missing prose end: %q", ev.Desc)
	}
	if strings.Contains(ev.Desc, "[") || strings.Contains(ev.Desc, "|") {
		t.Errorf("desc still contains minimap glyphs: %q", ev.Desc)
	}
}

func TestParserFixture2_NoneBrief(t *testing.T) {
	acc := NewAccumulator(BuiltinRMUD())
	ev := feedBlock(t, acc, fixture2)
	if ev.Hint != "Шатёр" {
		t.Errorf("hint = %q, want Шатёр", ev.Hint)
	}
	if ev.Exits != "none" {
		t.Errorf("exits = %q, want none", ev.Exits)
	}
	if !strings.Contains(ev.Desc, "легкий навес из жердей") {
		t.Errorf("desc missing: %q", ev.Desc)
	}
}

func TestParserFixture3_StairsUp(t *testing.T) {
	acc := NewAccumulator(BuiltinRMUD())
	ev := feedBlock(t, acc, fixture3)
	if ev.Hint != `Ночлежный дом "У Ольдриса"` {
		t.Errorf("hint = %q", ev.Hint)
	}
	if ev.Exits != "S U" {
		t.Errorf("exits = %q, want S U", ev.Exits)
	}
	if !strings.Contains(ev.Desc, "ночлежного дома шумно и тесно") {
		t.Errorf("desc missing: %q", ev.Desc)
	}
}

func TestParserExitsGrammar(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"[ Exits: N E S W ]", "N E S W"},
		{"[ Exits: (N) E S W ]", "(N) E S W"},
		{"[ Exits: none ]", "none"},
		{"[ Exits: S U ]", "S U"},
		{"[ Exits: D ]", "D"},
		{"[ Exits: (N) (E) S (W) (D) ]", "(N) (E) S (W) (D)"},
	}
	for _, c := range cases {
		got, ok := ParseExits(c.line)
		if !ok {
			t.Errorf("ParseExits(%q) not recognized", c.line)
			continue
		}
		if got != c.want {
			t.Errorf("ParseExits(%q) = %q, want %q", c.line, got, c.want)
		}
	}
	// Non-exits lines must not match.
	for _, bad := range []string{"Кормовая каюта", "347ж 52б Выходы:ВЗ>", "[ Not exits ]"} {
		if _, ok := ParseExits(bad); ok {
			t.Errorf("ParseExits(%q) should not match", bad)
		}
	}
}

// RMUD prints this exact replacement for the whole room body when the player
// cannot see. The prompt immediately before it belongs to the previous room;
// treating that prompt as the new title creates a false OBS conflict.
func TestBuiltinRMUDObscuredRoomDoesNotInventTitleOrDescription(t *testing.T) {
	acc := NewAccumulator(BuiltinRMUD())
	var got RoomEvent
	var ok bool
	for _, line := range []string{
		"482ж 137б 64810253о 2915м Выходы:СЮ>",
		"Здесь кромешная тьма.",
		"[ Exits: N E S W ]",
	} {
		if ev, emitted := acc.Feed(line); emitted {
			got, ok = ev, true
		}
	}
	if !ok {
		t.Fatal("dark room did not emit movement evidence")
	}
	if got.Hint != "" || got.Desc != "" || got.Exits != "N E S W" || !got.Obscured {
		t.Fatalf("obscured room was parsed as visible content: %+v", got)
	}
}

func TestBuiltinRMUDObscuredPhraseInEarlierOutputDoesNotHideVisibleRoom(t *testing.T) {
	acc := NewAccumulator(BuiltinRMUD())
	var got RoomEvent
	for _, line := range []string{
		"Здесь кромешная тьма.",
		"Освещённая комната",
		".[ ].....      Теперь всё видно.",
		"[ Exits: S ]",
	} {
		if ev, ok := acc.Feed(line); ok {
			got = ev
		}
	}
	if got.Obscured || got.Hint != "Освещённая комната" || got.Desc != "Теперь всё видно." {
		t.Fatalf("earlier marker suppressed visible room: %+v", got)
	}
}

func TestParserANSIAndCRStripping(t *testing.T) {
	// The accumulator consumes ALREADY-stripped lines (processLine strips once and
	// hands plainText in). So we pre-strip each line with fixtureStrip — mirroring
	// the pipeline — and confirm the exits line's CR is trimmed by the accumulator.
	acc := NewAccumulator(BuiltinRMUD())
	rawLines := []string{
		"Глухая каморка",
		".[ ].....      Простая комната.",
		"\x1b[0;36m[ Exits: N E S W ]\x1b[0;0m\r",
	}
	var ev RoomEvent
	var got bool
	for _, raw := range rawLines {
		if e, ok := acc.Feed(fixtureStrip(raw)); ok {
			ev, got = e, true
		}
	}
	if !got {
		t.Fatal("no room event emitted")
	}
	if ev.Hint != "Глухая каморка" {
		t.Errorf("hint = %q", ev.Hint)
	}
	if ev.Exits != "N E S W" {
		t.Errorf("exits = %q, want N E S W (ANSI/CR stripped)", ev.Exits)
	}
}

func TestDirDeltas(t *testing.T) {
	cases := []struct {
		dir        string
		dx, dy, dl int
	}{
		{"N", -1, 0, 0},
		{"S", 1, 0, 0},
		{"E", 0, 1, 0},
		{"W", 0, -1, 0},
		{"U", 0, 0, 1},
		{"D", 0, 0, -1},
	}
	for _, c := range cases {
		d, ok := DirDelta(c.dir)
		if !ok {
			t.Fatalf("DirDelta(%q) missing", c.dir)
		}
		if d.DX != c.dx || d.DY != c.dy || d.DL != c.dl {
			t.Errorf("DirDelta(%q) = %+v, want {%d %d %d}", c.dir, d, c.dx, c.dy, c.dl)
		}
	}
}

func TestMoveDir(t *testing.T) {
	cases := map[string]string{
		"с": "N", "север": "N", "n": "N",
		"ю": "S", "юг": "S", "s": "S",
		"в": "E", "восток": "E", "e": "E",
		"з": "W", "запад": "W", "w": "W",
		"вв": "U", "вверх": "U", "подняться": "U", "u": "U",
		"вн": "D", "вниз": "D", "опуститься": "D", "d": "D",
	}
	rmud := BuiltinRMUD()
	for name, moves := range map[string]*MoveTable{"default": DefaultMoves(), "rmud": rmud.Moves()} {
		for cmd, want := range cases {
			if d, ok := moves.MoveDir(cmd); !ok || d != want {
				t.Errorf("%s MoveDir(%q) = %q,%v, want %q", name, cmd, d, ok, want)
			}
		}
		for _, bad := range []string{"", "look", "открыть дверь", "смотреть на север"} {
			if _, ok := moves.MoveDir(bad); ok {
				t.Errorf("%s MoveDir(%q) should be false", name, bad)
			}
		}
	}
}
