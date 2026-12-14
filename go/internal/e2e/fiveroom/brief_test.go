package fiveroom

import (
	"bufio"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rubymud/go/internal/mapper"
)

// readAnswer reads one brief-world answer: every line up to and including the
// prompt that IAC GA closes, split as the session splits them (at \n, and at
// GA for the prompt).
func readAnswer(t *testing.T, conn net.Conn, reader *bufio.Reader) []string {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var lines []string
	var current strings.Builder
	for {
		b, err := reader.ReadByte()
		if err != nil {
			t.Fatalf("read answer: %v (so far %q)", err, lines)
		}
		switch b {
		case '\n':
			lines = append(lines, strings.TrimRight(current.String(), "\r"))
			current.Reset()
		case 0xff:
			if next, err := reader.ReadByte(); err != nil || next != 0xf9 {
				t.Fatalf("IAC not followed by GA: %v %v", next, err)
			}
			return append(lines, current.String())
		default:
			current.WriteByte(b)
		}
	}
}

// The brief world's output, read by the real rmud detector: steps are brief
// events named after the room (not the prompt), a look is the full room, and a
// recall's message does not name the room either.
func TestBriefWorldAnswersParseAsBriefAndFullRooms(t *testing.T) {
	server, err := ListenWithOptions("127.0.0.1:0", filepath.Join(t.TempDir(), "trace.jsonl"), Options{Brief: true})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	conn, err := net.Dial("tcp", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	acc := mapper.NewAccumulator(mapper.BuiltinRMUD())
	feed := func(lines []string) []mapper.RoomEvent {
		var events []mapper.RoomEvent
		for _, line := range lines {
			if ev, ok := acc.Feed(line); ok {
				events = append(events, ev)
			}
		}
		return events
	}
	send := func(command string) []mapper.RoomEvent {
		t.Helper()
		if _, err := conn.Write([]byte(command + "\r\n")); err != nil {
			t.Fatal(err)
		}
		return feed(readAnswer(t, conn, reader))
	}

	gate, _, _, _, _ := BriefRoom(1)
	if got := feed(readAnswer(t, conn, reader)); len(got) != 1 || got[0] != (mapper.RoomEvent{Hint: gate.Hint, Desc: gate.Desc, Exits: gate.Exits}) {
		t.Fatalf("start room = %+v", got)
	}
	for _, step := range []struct {
		command string
		room    int
	}{{"E", 2}, {"E", 3}, {"E", 4}, {"S", 5}, {"N", 4}, {"W", 3}, {"W", 2}} {
		room, _, _, _, _ := BriefRoom(step.room)
		if got := send(step.command); len(got) != 1 || got[0] != (mapper.RoomEvent{Hint: room.Hint, Exits: room.Exits, Brief: true, NoColumn: true}) {
			t.Fatalf("step %s into %d = %+v", step.command, step.room, got)
		}
	}
	twin, _, _, _, _ := BriefRoom(BriefTwinWest)
	if got := send("см"); len(got) != 1 || got[0] != (mapper.RoomEvent{Hint: twin.Hint, Desc: twin.Desc, Exits: twin.Exits}) {
		t.Fatalf("look = %+v", got)
	}
	east, _, _, _, _ := BriefRoom(BriefTwinEast)
	if got := send(BriefScrollCommand); len(got) != 1 || got[0] != (mapper.RoomEvent{Hint: east.Hint, Exits: east.Exits, Brief: true, NoColumn: true}) {
		t.Fatalf("scroll recall = %+v", got)
	}
	if got := send(BriefAmuletCommand); len(got) != 1 || got[0] != (mapper.RoomEvent{Hint: gate.Hint, Exits: gate.Exits, Brief: true, NoColumn: true}) {
		t.Fatalf("amulet recall = %+v", got)
	}
	if got := send("W"); len(got) != 0 {
		t.Fatalf("a refused step produced %+v", got)
	}
}
