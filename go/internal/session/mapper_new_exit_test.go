package session

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
)

// A room block that prints an exit the mapped cell does not store reaches the
// map pane as exits_new_live on room_position. It is display-only: the
// confidence stays whatever the tracker decided, and nothing is written.
func TestRoomPositionCarriesNewLiveExits(t *testing.T) {
	s, got, mu := trackerHarness(t)
	s.mapTracker.Anchor(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
	s.mapTracker.PushMove("S")

	for _, line := range []string{
		"Вторая",
		".[ ].....      two",
		"[ Exits: N E ]",
	} {
		s.observeIncomingLine(line, line)
	}

	mu.Lock()
	defer mu.Unlock()
	var last *ServerMsg
	for i := range *got {
		if (*got)[i].Type == "room_position" {
			last = &(*got)[i]
		}
	}
	if last == nil {
		t.Fatalf("no room_position broadcast: %+v", *got)
	}
	if !reflect.DeepEqual(last.ExitsNewLive, []string{"E"}) {
		t.Fatalf("exits_new_live = %v, want [E] (msg %+v)", last.ExitsNewLive, *last)
	}
	raw, err := json.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"exits_new_live":["E"]`) {
		t.Fatalf("wire message lacks exits_new_live: %s", raw)
	}
	if len(s.mapTracker.Index().Room(mapper.Coord{Zone: "Z", X: 1, Y: 0, L: 0}).EDirs) != 1 {
		t.Fatalf("a new live exit must not be written into the index")
	}
}
