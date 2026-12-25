package web

import (
	"fmt"
	"strings"
	"testing"
)

// Diagonal directions end to end through MCP on an empty editable set: a room
// written with word exits stores NE, mud_room_link accepts NE and pairs SW on
// the far room, the route prints the full word, and the look lists both.
func TestMCPDiagonalLinkPathAndLook(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	res := callTool(t, s, "mud_map_set_create", fmt.Sprintf(`{"session_id":%d,"name":"Marsh","activate":true}`, sid))
	if res["isError"] == true {
		t.Fatalf("create: %q", toolText(t, res))
	}
	setID := activeSetID(t, s, sid)
	for _, call := range []string{
		`{"session_id":%d,"zone":"Marsh","x":0,"y":0,"l":0,"hint":"Reed Bank","desc":"reeds","exits":"north"}`,
		`{"session_id":%d,"zone":"Marsh","x":-1,"y":1,"l":0,"hint":"Willow Hollow","desc":"willows","exits":"east"}`,
	} {
		if res := callTool(t, s, "mud_room_upsert", fmt.Sprintf(call, sid)); res["isError"] == true {
			t.Fatalf("upsert: %q", toolText(t, res))
		}
	}
	res = callTool(t, s, "mud_room_link", fmt.Sprintf(`{"session_id":%d,"zone":"Marsh","x":0,"y":0,"l":0,"dir":"ne"}`, sid))
	if res["isError"] == true {
		t.Fatalf("link NE: %q", toolText(t, res))
	}
	reed := slimRoomAt(t, s, setID, "Marsh", 0, 0, 0)
	willow := slimRoomAt(t, s, setID, "Marsh", -1, 1, 0)
	if !slimHasExit(reed, "NE") || !slimHasExit(willow, "SW") {
		t.Fatalf("link NE: reed exits %v, willow exits %v", reed.E, willow.E)
	}
	if res := callTool(t, s, "mud_room_link", fmt.Sprintf(`{"session_id":%d,"zone":"Marsh","x":0,"y":0,"l":0,"dir":"NNE"}`, sid)); res["isError"] != true {
		t.Fatalf("a non-direction must be refused: %q", toolText(t, res))
	}

	if res := callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Marsh","x":0,"y":0,"l":0}`, sid)); res["isError"] == true {
		t.Fatalf("anchor: %q", toolText(t, res))
	}
	res = callTool(t, s, "mud_path", fmt.Sprintf(`{"session_id":%d,"to":{"zone":"Marsh","x":-1,"y":1,"l":0}}`, sid))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "northeast") {
		t.Fatalf("path: %q, want the northeast step", text)
	}
	res = callTool(t, s, "mud_look_map", fmt.Sprintf(`{"session_id":%d}`, sid))
	if text := toolText(t, res); res["isError"] == true || !strings.Contains(text, "NE") {
		t.Fatalf("look: %q, want NE listed", text)
	}
}
