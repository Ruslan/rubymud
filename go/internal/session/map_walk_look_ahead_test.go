package session

import (
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// A row of word-for-word identical cells on an invented pier: (0,0) and (1,0)
// are the same room, (2,0) is the pier's end.
func pierRowRooms() []storage.Room {
	room := func(x, tag int, hint, desc string, dirs ...string) storage.Room {
		r := editRoom(x, 0, tag, hint, dirs...)
		r.Desc = desc
		return r
	}
	const desc = "Мокрые доски настила уходят вдаль над водой."
	return []storage.Room{
		room(0, 1, "Длинный настил", desc, "N", "S"),
		room(1, 2, "Длинный настил", desc, "N", "S"),
		room(2, 3, "Конец настила", "Дальше только вода и туман.", "N"),
	}
}

// feedFullRoom feeds an RMUD full block (the minimap column and the
// description), what a look prints even in brief mode.
func feedFullRoom(s *Session, name, desc, exits string) {
	for _, line := range []string{
		"", "912ж 377б -4400123о 7310м Выходы:С>", name,
		"..........|..........      " + desc,
		".........[*].........",
		"..........|..........",
		"[ Exits: " + exits + " ]",
	} {
		s.observeIncomingLine(line, line)
	}
}

// The player looks ("см") and a walk's step goes before the room comes back.
// The look's reply comes first: it must not be taken for the step, which on
// identical cells put the position one cell ahead and then, with the step's
// own block, back on the cell it left — green on the wrong cell, and the walk
// "arriving" before it had moved.
func TestMapWalkStepSentBeforeALooksReplyIsNotConfirmedByIt(t *testing.T) {
	s, conn := storedMapSession(t, pierRowRooms())
	s.LoadMapperProfile() // the room format names "см" as a look
	s.noteMapCommandSent("см", true)
	if st := s.StartMapWalk(mapper.Coord{Zone: "Z", X: 1}); !st.Active || conn.String() != "s\n" {
		t.Fatalf("walk start = %+v writes=%q", st, conn.String())
	}
	feedFullRoom(s, "Длинный настил", "Мокрые доски настила уходят вдаль над водой.", "N S")
	pos, pending := trackerState(s)
	if pos.Coord != (mapper.Coord{Zone: "Z"}) || pos.Confidence != mapper.Green || pending != 1 {
		t.Fatalf("after the look's reply = %+v pending=%d, want green where we stood, the step queued", pos, pending)
	}
	if _, active := s.MapWalkSnapshot(); !active {
		t.Fatal("the look's reply completed the walk")
	}
	feedBriefRoom(s, "Длинный настил", "N S")
	pos, _ = trackerState(s)
	if pos.Coord != (mapper.Coord{Zone: "Z", X: 1}) || pos.Confidence != mapper.Green {
		t.Fatalf("after the step's block = %+v, want green on the cell stepped into", pos)
	}
	if st, active := s.MapWalkSnapshot(); active {
		t.Fatalf("walk did not complete on the step's block: %+v", st)
	}
}
