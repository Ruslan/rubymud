package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

func postShift(t *testing.T, ts *httptest.Server, token string, sid int64, body string) addRoomReply {
	t.Helper()
	req, _ := newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-rooms-shift", ts.URL, sid), strings.NewReader(body), token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := addRoomReply{status: resp.StatusCode, code: resp.Header.Get("X-RubyMUD-Reason-Code"), body: string(raw)}
	_ = json.Unmarshal(raw, &out.json)
	return out
}

// The tracker set (seedTrackerSet) is a line south: (0,0) — (1,0) — (2,0); the
// player stands on (0,0).
func TestRESTShiftRoomsDryRunRefusalsWriteBroadcastAndUndo(t *testing.T) {
	s, sess, ts, sid, frozen := addRoomServer(t)
	var mu sync.Mutex
	var seen []string
	sess.AttachClient("shift observer", func(msg session.ServerMsg) error {
		mu.Lock()
		seen = append(seen, msg.Type)
		mu.Unlock()
		return nil
	})
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-rooms-shift", ts.URL, sid), strings.NewReader(`{"dry_run":true}`))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode < 400 {
		t.Fatalf("unauthenticated shift: status=%v err=%v", resp.StatusCode, err)
	}

	dry := postShift(t, ts, s.apiToken, sid, `{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2,"dry_run":true}`)
	if dry.status != http.StatusOK || dry.json["ok"] != true || dry.json["max_k"] != float64(30) ||
		fmt.Sprint(dry.json["moved"]) != "[map[l:0 x:1 y:0] map[l:0 x:2 y:0]]" || fmt.Sprint(dry.json["pipes"]) != "[map[l:0 x:1 y:0] map[l:0 x:2 y:0]]" {
		t.Fatalf("dry run = %+v", dry)
	}
	if ps := dry.json["passages"].([]any); len(ps) != 1 || fmt.Sprint(ps[0]) != "map[dir:S moved:map[l:0 x:1 y:0] stay:map[l:0 x:0 y:0]]" {
		t.Fatalf("passages = %v", dry.json["passages"])
	}
	revision := int64(dry.json["revision"].(float64))

	// A refused dry run is still 200: the plan as far as it got and the reason.
	for _, tc := range []struct {
		name, body, code, cells string
		moved                   int
	}{
		{"no passage", `{"zone":"Z","from":{"x":2,"y":0,"l":0},"dir":"S","k":1,"dry_run":true}`, "mapper.shift.no_passage", "[map[l:0 x:2 y:0]]", 0},
		{"sideways", `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"E","k":1,"dry_run":true}`, "mapper.shift.breaks", "[map[l:0 x:1 y:0]]", 1},
		{"distance", `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"S","k":40,"dry_run":true}`, "mapper.shift.distance", "[]", 0},
	} {
		got := postShift(t, ts, s.apiToken, sid, tc.body)
		refused, _ := got.json["refused"].(map[string]any)
		if got.status != http.StatusOK || got.json["ok"] != false || refused == nil || refused["reason_code"] != tc.code ||
			fmt.Sprint(refused["cells"]) != tc.cells || len(got.json["moved"].([]any)) != tc.moved || refused["reason"] == "" {
			t.Fatalf("%s: %+v", tc.name, got)
		}
	}

	for _, tc := range []struct {
		name, body, code string
		status           int
		contains         string
	}{
		{"unknown field", `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"S","k":1,"bogus":1}`, "mapper.invalid_body", http.StatusBadRequest, ""},
		{"diagonal", `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"NE","k":1}`, "mapper.shift.direction", http.StatusBadRequest, ""},
		{"distance", `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"S","k":31}`, "mapper.shift.distance", http.StatusBadRequest, "30"},
		{"empty", `{"zone":"Z","dir":"S","k":1}`, "mapper.shift.empty", http.StatusBadRequest, ""},
		{"missing", `{"zone":"Z","rooms":[{"x":9,"y":9,"l":0}],"dir":"S","k":1}`, "mapper.shift.room_missing", http.StatusNotFound, "(9, 9, 0)"},
		{"squeezed", `{"zone":"Z","rooms":[{"x":0,"y":0,"l":0}],"dir":"S","k":2}`, "mapper.shift.compresses", http.StatusConflict, "(0, 0, 0)"},
		{"no passage east", `{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"E","k":1}`, "mapper.shift.no_passage", http.StatusConflict, "E"},
		{"other map set", fmt.Sprintf(`{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2,"expected_revision":%d,"map_set_id":%d}`, revision, frozen+100), "mapper.knowledge.map_set_changed", http.StatusConflict, fmt.Sprint(frozen + 100)},
		{"stale", fmt.Sprintf(`{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2,"expected_revision":%d}`, revision+3), "mapper.shift.stale_revision", http.StatusConflict, ""},
	} {
		got := postShift(t, ts, s.apiToken, sid, tc.body)
		if got.status != tc.status || got.code != tc.code || !strings.Contains(got.body, tc.contains) {
			t.Fatalf("%s: status=%d code=%q body=%q", tc.name, got.status, got.code, got.body)
		}
	}
	if active, _, _ := s.store.GetActiveMapSetID(sid); active != frozen {
		t.Fatalf("a refusal forked the set: active=%d frozen=%d", active, frozen)
	}

	if dry.json["map_set_id"] != float64(frozen) {
		t.Fatalf("dry run map_set_id = %v, want %d", dry.json["map_set_id"], frozen)
	}
	ok := postShift(t, ts, s.apiToken, sid, fmt.Sprintf(`{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2,"expected_revision":%d,"map_set_id":%d}`, revision, frozen))
	if ok.status != http.StatusOK || ok.json["shifted"] != true || ok.json["forked_to"] == nil || ok.json["revision"] != float64(revision+1) {
		t.Fatalf("shift = %+v", ok)
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	for x, want := range map[int]string{3: "Вторая", 4: "Третья"} {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r == nil || r.H != want || r.P {
			t.Fatalf("x=%d after the shift = %+v", x, r)
		}
	}
	for x := 1; x <= 2; x++ {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r == nil || !r.P || r.Ch != 3 {
			t.Fatalf("pipe at x=%d = %+v", x, r)
		}
	}
	var pos mapper.Position
	sess.WithMapTracker(func(tr *mapper.Tracker) { pos = tr.Position() })
	if !pos.Valid || pos.Coord != (mapper.Coord{Zone: "Z"}) || pos.Confidence != mapper.Green {
		t.Fatalf("position after the shift = %+v", pos)
	}
	mu.Lock()
	broadcast := strings.Join(seen, ",")
	mu.Unlock()
	if !strings.Contains(broadcast, "rooms_changed") || !strings.Contains(broadcast, "map_sets_changed") {
		t.Fatalf("broadcast = %s", broadcast)
	}

	undo := postMapUndo(t, ts, s.apiToken, sid)
	if undo["applied"] != true || undo["x"] != float64(1) {
		t.Fatalf("undo = %v", undo)
	}
	for x, want := range map[int]string{1: "Вторая", 2: "Третья"} {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r == nil || r.H != want || r.P {
			t.Fatalf("x=%d after the undo = %+v", x, r)
		}
	}
	for x := 3; x <= 4; x++ {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r != nil {
			t.Fatalf("undo left x=%d: %+v", x, r)
		}
	}
}

func TestMCPRoomsShift(t *testing.T) {
	s, sess, _, sid, _ := addRoomServer(t)
	// The player stands on the far side: the position moves with it.
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 2}); !ok || !exact {
		t.Fatal("anchor failed")
	}
	dry := toolText(t, callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":3,"dry_run":true}`, sid)))
	if !strings.Contains(dry, "Dry run") || !strings.Contains(dry, "Would move 2 room(s)") || !strings.Contains(dry, "3 pipe corridor cell(s)") ||
		!strings.Contains(dry, "expected_revision=") {
		t.Fatalf("dry run = %q", dry)
	}
	res := callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,"zone":"Z","rooms":[{"x":1,"y":0,"l":0}],"dir":"W","k":1}`, sid))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "would break") || !strings.Contains(toolText(t, res), "Nothing was written") {
		t.Fatalf("refused = %q", toolText(t, res))
	}
	res = callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":3}`, sid))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "Moved 2 room(s)") || !strings.Contains(text, "forked_to:") || !strings.Contains(text, "mud_map_undo") {
		t.Fatalf("shift = %q", text)
	}
	if where := toolText(t, callTool(t, s, "mud_where", fmt.Sprintf(`{"session_id":%d}`, sid))); !strings.Contains(where, "x=5 y=0 l=0") {
		t.Fatalf("mud_where after the shift = %q", where)
	}
	if undo := toolText(t, callTool(t, s, "mud_map_undo", fmt.Sprintf(`{"session_id":%d}`, sid))); !strings.Contains(undo, "Undid") || !strings.Contains(undo, "{Z 1,0,0}") {
		t.Fatalf("undo = %q", undo)
	}
	if where := toolText(t, callTool(t, s, "mud_where", fmt.Sprintf(`{"session_id":%d}`, sid))); !strings.Contains(where, "x=2 y=0 l=0") {
		t.Fatalf("mud_where after the undo = %q", where)
	}
}

// A selection at the room cap (8000 cells, wide coordinates) fits the body:
// the answer is the storage verdict on those cells, not an invalid body.
func TestRESTShiftAcceptsASelectionAtTheRoomCap(t *testing.T) {
	s, _, ts, sid, _ := addRoomServer(t)
	parts := make([]string, 0, storage.ShiftMaxRooms)
	for i := 0; i < storage.ShiftMaxRooms; i++ {
		parts = append(parts, fmt.Sprintf(`{"x":%d,"y":%d,"l":-1}`, -900000+i/100, -900000+i%100))
	}
	body := `{"zone":"Z","rooms":[` + strings.Join(parts, ",") + `],"dir":"E","k":1,"dry_run":true}`
	got := postShift(t, ts, s.apiToken, sid, body)
	refused, _ := got.json["refused"].(map[string]any)
	if got.status != http.StatusOK || refused == nil || refused["reason_code"] != "mapper.shift.room_missing" {
		t.Fatalf("%d-byte selection: status=%d code=%q body=%.200s", len(body), got.status, got.code, got.body)
	}
}

// A square of four rooms: stretching one side east is a loop. The dry run
// (REST and MCP) proposes the whole zone beyond the line and says so; a write
// pushes it only when line_fallback is asked for.
func TestShiftRoomsLoopFallsBackToTheLine(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	t.Cleanup(ts.Close)
	sid := sess.SessionID()
	id, err := s.store.CreateMapSet(storage.MapSetInput{Name: "square", Rooms: []storage.Room{
		{Zone: "Z", X: 0, Y: 0, Tag: intPtr(1), Hint: "Gate", Exits: "E S", EDirs: `["E","S"]`, Doors: `[]`, Ch: 4 | 2},
		{Zone: "Z", X: 0, Y: 1, Tag: intPtr(2), Hint: "Hall", Exits: "W S", EDirs: `["W","S"]`, Doors: `[]`, Ch: 8 | 2},
		{Zone: "Z", X: 1, Y: 0, Tag: intPtr(3), Hint: "Yard", Exits: "N E", EDirs: `["N","E"]`, Doors: `[]`, Ch: 1 | 4},
		{Zone: "Z", X: 1, Y: 1, Tag: intPtr(4), Hint: "Shed", Exits: "N W", EDirs: `["N","W"]`, Doors: `[]`, Ch: 1 | 8},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(sid, id); err != nil {
		t.Fatal(err)
	}
	sess.LoadActiveMapSet()
	if ok, _ := sess.AnchorMapPosition(mapper.Coord{Zone: "Z"}); !ok {
		t.Fatal("anchor")
	}
	const quick = `"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"E","k":2`
	dry := postShift(t, ts, s.apiToken, sid, `{`+quick+`,"dry_run":true}`)
	if dry.status != http.StatusOK || dry.json["ok"] != true || dry.json["line_fallback"] != true ||
		len(dry.json["moved"].([]any)) != 2 || len(dry.json["passages"].([]any)) != 2 {
		t.Fatalf("dry run = %+v", dry)
	}
	text := toolText(t, callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,%s,"dry_run":true}`, sid, quick)))
	if !strings.Contains(text, "Loop:") || !strings.Contains(text, "WHOLE zone beyond the line — 2 room(s) (level 0: 2), 2 passage(s) stretched") ||
		!strings.Contains(text, "line_fallback=true") {
		t.Fatalf("MCP dry run = %q", text)
	}
	if got := postShift(t, ts, s.apiToken, sid, `{`+quick+`}`); got.status != http.StatusConflict || got.code != "mapper.shift.loop" {
		t.Fatalf("write without line_fallback = %+v", got)
	}
	res := callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,%s}`, sid, quick))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "line_fallback") {
		t.Fatalf("MCP write without line_fallback = %q", toolText(t, res))
	}
	got := postShift(t, ts, s.apiToken, sid, `{`+quick+`,"line_fallback":true}`)
	if got.status != http.StatusOK || got.json["shifted"] != true || got.json["line_fallback"] != true {
		t.Fatalf("write with line_fallback = %+v", got)
	}
	if undo := toolText(t, callTool(t, s, "mud_map_undo", fmt.Sprintf(`{"session_id":%d}`, sid))); !strings.Contains(undo, "Undid") {
		t.Fatalf("undo = %q", undo)
	}
	res = callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,%s,"line_fallback":true}`, sid, quick))
	if text := toolText(t, res); res["isError"] == true || !strings.Contains(text, "Moved 2 room(s)") || !strings.Contains(text, "Loop:") {
		t.Fatalf("MCP write with line_fallback = %q", text)
	}
}

// A shift that would take a step's death-trap guard away is refused, in the
// dry run (200, refused) and the write (409), with the trap's cell.
func TestShiftRoomsRefusesToDropADeathTrapGuard(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	t.Cleanup(ts.Close)
	sid := sess.SessionID()
	id, err := s.store.CreateMapSet(storage.MapSetInput{Name: "guard", Rooms: []storage.Room{
		{Zone: "Z", X: 0, Y: 2, Pipe: true, Ch: 3, Exits: "NS", EDirs: "[]", Doors: "[]"},
		{Zone: "Z", X: 0, Y: 3, Tag: intPtr(1), Hint: "Slate Hut", EDirs: `[]`, Doors: `[]`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(sid, id); err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := s.store.UpsertRoomAnnotation(id, "Z", 0, 1, 0, storage.AnnotationFields{DT: &yes}); err != nil {
		t.Fatal(err)
	}
	sess.LoadActiveMapSet()
	const body = `"zone":"Z","rooms":[{"x":0,"y":2,"l":0}],"dir":"W","k":2`
	dry := postShift(t, ts, s.apiToken, sid, `{`+body+`,"dry_run":true}`)
	refused, _ := dry.json["refused"].(map[string]any)
	if dry.status != http.StatusOK || dry.json["ok"] != false || refused["reason_code"] != "mapper.shift.dt_guard" || fmt.Sprint(refused["cells"]) != "[map[l:0 x:0 y:1]]" {
		t.Fatalf("dry run = %+v", dry)
	}
	if got := postShift(t, ts, s.apiToken, sid, `{`+body+`}`); got.status != http.StatusConflict || got.code != "mapper.shift.dt_guard" {
		t.Fatalf("write = %+v", got)
	}
	if rooms, _ := s.store.ListRooms(id); len(rooms) != 2 || rooms[0].Y != 2 {
		t.Fatalf("rooms after the refusal = %+v", rooms)
	}
}

// The undo report names a stretch, a shift and an added room in the UI's
// language.
func TestUndoLabelsOfTheNewOperationsAreLocalized(t *testing.T) {
	s, _, ts, sid, _ := addRoomServer(t)
	if err := s.store.SetSetting("language", "ru"); err != nil {
		t.Fatal(err)
	}
	s.setMapperLanguage(s.appLanguage())
	undo := func() string {
		t.Helper()
		got := postJSON(t, ts, s.apiToken, sid, "map-undo", `{}`)
		label, _ := got["label"].(string)
		return label
	}
	if got := postShift(t, ts, s.apiToken, sid, `{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2}`); got.status != http.StatusOK {
		t.Fatalf("stretch = %+v", got)
	}
	if label := undo(); label != "удлинение прохода S на 2 кл." {
		t.Fatalf("stretch undo label = %q", label)
	}
	if got := postShift(t, ts, s.apiToken, sid, `{"zone":"Z","rooms":[{"x":1,"y":0,"l":0},{"x":2,"y":0,"l":0}],"dir":"S","k":1}`); got.status != http.StatusOK {
		t.Fatalf("shift = %+v", got)
	}
	if label := undo(); label != "сдвиг комнат (2) S на 1 кл." {
		t.Fatalf("shift undo label = %q", label)
	}
	if got := postAddRoom(t, ts, s.apiToken, sid, `{"zone":"Z","x":0,"y":0,"l":0,"dir":"E","length":3}`); got.status != http.StatusOK {
		t.Fatalf("add room = %+v", got)
	}
	if label := undo(); label != "добавление комнаты E в конце прохода длиной 3 кл." {
		t.Fatalf("add room undo label = %q", label)
	}
}
