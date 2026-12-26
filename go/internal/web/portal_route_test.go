package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// A portal into the grid cell next door: the target room's own exits line
// has the way back (west), so the map derives a plain grid edge east from the
// source as well (RoomsConnect trusts either side). Both lead to the same
// room at the same weight. The portal is what the player recorded; every
// route surface (Insert route, Start route, MCP mud_path) must take the
// passage by its command, not by "e", which in the game leads elsewhere or
// nowhere. Room names are invented.
func TestRoutesTakeAPortalIntoTheNeighbouringCellByItsCommand(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	id, err := s.store.CreateMapSet(storage.MapSetInput{Name: "portal next door", ZoneCount: 1, RoomCount: 3, Rooms: []storage.Room{
		{Zone: "Fern Hollow", X: 0, Y: 0, L: 0, Hint: "A mossy threshold", Desc: "moss", Exits: "N", EDirs: `["N"]`, Doors: `[]`},
		{Zone: "Fern Hollow", X: -1, Y: 0, L: 0, Hint: "A fern bank", Desc: "ferns", Exits: "S", EDirs: `["S"]`, Doors: `[]`},
		{Zone: "Fern Hollow", X: 0, Y: 1, L: 0, Hint: "A damp burrow", Desc: "earth", Exits: "W", EDirs: `["W"]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(sid, id); err != nil {
		t.Fatal(err)
	}
	sess.LoadActiveMapSet()
	// The portal as the editor (or kxwt) writes it.
	resp, out := portalRequest(t, ts, s.apiToken, sid, http.MethodPost,
		`{"zone":"Fern Hollow","x":0,"y":0,"l":0,"target":{"zone":"Fern Hollow","x":0,"y":1,"l":0},"command":"crawl burrow"}`)
	if resp.StatusCode != http.StatusOK || out["ok"] != true {
		t.Fatalf("create portal = %d %#v", resp.StatusCode, out)
	}
	// Precondition: the derived grid edge east really is there.
	edges, err := s.store.ListMapEdges(activeSetID(t, s, sid))
	if err != nil {
		t.Fatal(err)
	}
	derived := false
	for _, e := range edges {
		if e.Kind == storage.EdgeKindGrid && e.Dir == "E" && e.FromX == 0 && e.FromY == 0 && e.Passable {
			derived = true
		}
	}
	if !derived {
		t.Fatalf("precondition: no derived grid edge east from the threshold: %+v", edges)
	}
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Fern Hollow", X: 0, Y: 0, L: 0}); !ok || !exact {
		t.Fatalf("AnchorMapPosition = (%v, %v)", ok, exact)
	}

	// Insert route into chat.
	path := postJSON(t, ts, s.apiToken, sid, "map-path", `{"to":{"zone":"Fern Hollow","x":0,"y":1,"l":0}}`)
	dirs, _ := path["directions"].([]any)
	if path["reachable"] != true || len(dirs) != 1 || dirs[0] != "crawl burrow" {
		t.Fatalf("map-path = %#v, want the single hop \"crawl burrow\"", path)
	}

	// MCP mud_path shares the router.
	text := toolText(t, callTool(t, s, "mud_path", fmt.Sprintf(`{"session_id":%d,"to":{"zone":"Fern Hollow","x":0,"y":1,"l":0}}`, sid)))
	if !strings.Contains(text, "crawl burrow") || !strings.Contains(text, "[portal command, sent as typed]") || strings.Contains(text, "WARNING") {
		t.Fatalf("mud_path = %q, want the portal command labelled as such, without a warning", text)
	}
	look := toolText(t, callTool(t, s, "mud_look_map", fmt.Sprintf(`{"session_id":%d}`, sid)))
	if !strings.Contains(look, `command="crawl burrow"} source=manual direction=none(portal command)`) {
		t.Fatalf("mud_look_map = %q, want the portal labelled by its command", look)
	}
	// An imported seam whose command names no direction keeps the warning.
	imported, _ := formatPath("cell", mapper.PathResult{Reachable: true, Steps: []mapper.PathStep{
		{Seam: true, SeamUnparsed: true, SeamCommand: "wade", Command: "wade", ToZone: "Fern Hollow", Cells: 1}}})
	if !strings.Contains(imported, "WARNING seam command not a direction") {
		t.Fatalf("formatPath(imported) = %q, want the warning", imported)
	}

	// Start route: the walk sends the portal command as its first hop.
	conn := &mockConn{}
	setMcpUnexportedField(t, sess, "conn", conn)
	walk := postJSON(t, ts, s.apiToken, sid, "map-walk", `{"to":{"zone":"Fern Hollow","x":0,"y":1,"l":0}}`)
	if walk["active"] != true {
		t.Fatalf("map-walk = %#v", walk)
	}
	if got := conn.buf.String(); got != "crawl burrow\n" {
		t.Fatalf("walk sent %q, want \"crawl burrow\\n\"", got)
	}
}
