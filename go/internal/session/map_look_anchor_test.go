package session

import (
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// After "I'm here" on a cell the map does not have, the room block that
// answers one of the room format's look commands becomes that cell's room; a
// block that answers anything else (chat, an action — here pushed by the
// server while the player was following someone) does not. The session asks
// the format which commands are looks; nothing about RMUD's verbs is in the
// session.
func TestAnchoredUnmappedCellAdoptsOnlyTheReplyToTheFormatsLook(t *testing.T) {
	block := []string{
		"Комната у тестового колодца",
		".........|..........      Сырые камни вокруг сруба.",
		".........[*]........ Здесь тихо.",
		"[ Exits: N ]",
		"",
	}
	for _, tc := range []struct {
		command string
		adopted bool
	}{
		{"см", true},
		{"look", true},
		{"смо короб", false},
		{"гд всем привет", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			tr := mapper.NewTracker(buildTestMapIndex(7, []storage.Room{}))
			tr.Anchor(mapper.Coord{Zone: "Z"})
			conn := &recordingConn{}
			s := &Session{
				conn: conn, mapTracker: tr,
				mapDetector: mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{Key: "rmud"}),
				done:        make(chan struct{}),
			}
			if _, err := s.writeCommandPayload([]byte(tc.command + "\n")); err != nil {
				t.Fatal(err)
			}
			for _, line := range block {
				s.observeIncomingLine(line, line)
			}
			pos := s.mapTracker.Position()
			adopted := pos.Valid && pos.Confidence == mapper.Yellow && pos.EventDescribesCell && pos.Coord == (mapper.Coord{Zone: "Z"})
			if adopted != tc.adopted {
				t.Fatalf("after %q the block adopted=%v, want %v (position %+v)", tc.command, adopted, tc.adopted, pos)
			}
		})
	}
}
