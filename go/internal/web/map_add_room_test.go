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

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapimport"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

type addRoomReply struct {
	status int
	code   string
	body   string
	json   map[string]any
}

func postAddRoom(t *testing.T, ts *httptest.Server, token string, sid int64, body string) addRoomReply {
	t.Helper()
	req, _ := newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-room-add", ts.URL, sid), strings.NewReader(body), token)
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

func addRoomServer(t *testing.T) (*Server, *session.Session, *httptest.Server, int64, int64) {
	t.Helper()
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	t.Cleanup(ts.Close)
	sid := sess.SessionID()
	frozen := seedTrackerSet(t, s, sid)
	sess.LoadActiveMapSet()
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 0}); !ok || !exact {
		t.Fatalf("anchor ok=%v exact=%v", ok, exact)
	}
	return s, sess, ts, sid, frozen
}

func TestRESTAddRoomDryRunRefusalsWriteBroadcastAndUndo(t *testing.T) {
	s, sess, ts, sid, frozen := addRoomServer(t)
	var mu sync.Mutex
	var seen []string
	sess.AttachClient("add-room observer", func(msg session.ServerMsg) error {
		mu.Lock()
		seen = append(seen, msg.Type)
		mu.Unlock()
		return nil
	})

	// Token auth: the endpoint is behind the API token like every map write.
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-room-add", ts.URL, sid), strings.NewReader(`{"dry_run":true}`))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode < 400 {
		t.Fatalf("unauthenticated add: status=%v err=%v", resp.StatusCode, err)
	}

	dry := postAddRoom(t, ts, s.apiToken, sid, `{"zone":"Z","x":2,"y":0,"l":0,"dry_run":true}`)
	if dry.status != http.StatusOK || fmt.Sprint(dry.json["directions"]) != "[N S E W U D]" || dry.json["max_length"] != float64(30) {
		t.Fatalf("dry run = %+v", dry)
	}
	revision := int64(dry.json["revision"].(float64))

	for _, tc := range []struct {
		name, body, code string
		status           int
		contains         string
	}{
		{"unknown field", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","bogus":1}`, "mapper.invalid_body", http.StatusBadRequest, ""},
		{"occupied", `{"zone":"Z","x":0,"y":0,"l":0,"dir":"S","length":1}`, "mapper.add_room.occupied", http.StatusConflict, "Z (1, 0, 0)"},
		{"occupied far", `{"zone":"Z","x":1,"y":0,"l":0,"dir":"S","length":3}`, "mapper.add_room.occupied", http.StatusConflict, "Z (2, 0, 0)"},
		{"no diagonals in this format", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"NE"}`, "mapper.add_room.direction", http.StatusBadRequest, "NE"},
		{"too long", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","length":31}`, "mapper.add_room.length", http.StatusBadRequest, "30"},
		{"long vertical", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"D","length":2}`, "mapper.add_room.long_not_flat", http.StatusBadRequest, ""},
		{"command on long passage", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","length":2,"command":"swim"}`, "mapper.add_room.long_command", http.StatusBadRequest, ""},
		{"command is a step", `{"zone":"Z","x":2,"y":0,"l":0,"dir":"D","command":"s"}`, "mapper.edge.movement_command", http.StatusBadRequest, "\"s\""},
		{"missing source", `{"zone":"Z","x":9,"y":9,"l":0,"dir":"S"}`, "mapper.add_room.source_missing", http.StatusNotFound, "Z (9, 9, 0)"},
		{"stale revision", fmt.Sprintf(`{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","expected_revision":%d}`, revision+5), "mapper.add_room.stale_revision", http.StatusConflict, ""},
		// The dialog was opened on another set: a revision does not tell sets apart.
		{"other map set", fmt.Sprintf(`{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","expected_revision":%d,"map_set_id":%d}`, revision, frozen+100), "mapper.knowledge.map_set_changed", http.StatusConflict, fmt.Sprint(frozen + 100)},
	} {
		got := postAddRoom(t, ts, s.apiToken, sid, tc.body)
		if got.status != tc.status || got.code != tc.code || !strings.Contains(got.body, tc.contains) {
			t.Fatalf("%s: status=%d code=%q body=%q", tc.name, got.status, got.code, got.body)
		}
	}
	if active, _, _ := s.store.GetActiveMapSetID(sid); active != frozen {
		t.Fatalf("a refusal forked the set: active=%d frozen=%d", active, frozen)
	}

	ok := postAddRoom(t, ts, s.apiToken, sid, fmt.Sprintf(`{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","length":4,"hint":"Echo Room","expected_revision":%d,"map_set_id":%d}`, revision, frozen))
	if ok.status != http.StatusOK || ok.json["created"] != true || ok.json["forked_to"] == nil || ok.json["source_exit_added"] != false || ok.json["hidden_exit"] != true {
		t.Fatalf("add = %+v", ok)
	}
	if target := ok.json["target"].(map[string]any); target["x"] != float64(6) || target["zone"] != "Z" {
		t.Fatalf("target = %v", target)
	}
	if pipes := ok.json["pipes"].([]any); len(pipes) != 3 {
		t.Fatalf("pipes = %v", pipes)
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	if setID == frozen {
		t.Fatal("the frozen set was written instead of forked")
	}
	if r := slimRoomAt(t, s, setID, "Z", 6, 0, 0); r == nil || !r.PH || r.H != "Echo Room" || r.P {
		t.Fatalf("placeholder slim = %+v", r)
	}
	for x := 3; x <= 5; x++ {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r == nil || !r.P || r.Ch != 3 || r.PH || len(r.E) != 0 {
			t.Fatalf("pipe slim at x=%d = %+v", x, r)
		}
	}
	mu.Lock()
	broadcast := strings.Join(seen, ",")
	mu.Unlock()
	if !strings.Contains(broadcast, "rooms_changed") {
		t.Fatalf("no rooms_changed broadcast to the open panes: %s", broadcast)
	}

	undo := postMapUndo(t, ts, s.apiToken, sid)
	if undo["applied"] != true {
		t.Fatalf("undo = %v", undo)
	}
	for x := 3; x <= 6; x++ {
		if r := slimRoomAt(t, s, setID, "Z", x, 0, 0); r != nil {
			t.Fatalf("undo left x=%d: %+v", x, r)
		}
	}
}

// The player reaches a cell by a trigger: the passage is added with its
// command, the player arrives (no step), says «Я здесь» on the placeholder and
// «Обновить комнату из живого стейта» fills and confirms it.
func TestRESTAddRoomByCommandThenAnchorAndRecordFillsThePlaceholder(t *testing.T) {
	s, sess, ts, sid, _ := addRoomServer(t)
	ok := postAddRoom(t, ts, s.apiToken, sid, `{"zone":"Z","x":0,"y":0,"l":0,"dir":"D","command":"pull lever"}`)
	if ok.status != http.StatusOK || ok.json["hidden_exit"] != true || ok.json["source_exit_added"] != false {
		t.Fatalf("add = %+v", ok)
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	if r := slimRoomAt(t, s, setID, "Z", 0, 0, 0); r == nil || len(r.EA) == 0 || r.EA[0].Phrase != "pull lever" || r.EA[0].Dir != "D" {
		t.Fatalf("source face attrs = %+v", r)
	}

	setLiveRoom(t, sess, "Damp Cellar", "Water drips from the low ceiling.", "U")
	anchor := postJSON(t, ts, s.apiToken, sid, "map-anchor", `{"zone":"Z","x":0,"y":0,"l":-1}`)
	if anchor["ok"] != true || anchor["exact"] != true {
		t.Fatalf("anchor on the placeholder = %v", anchor)
	}
	rec := postRecordRoom(t, ts, s.apiToken, sid, "")
	if rec["applied"] != true || rec["updated"] != true {
		t.Fatalf("record = %v", rec)
	}
	room := storeRoomAt(t, s, setID, "Z", 0, 0, -1)
	if room.IsPlaceholder() || room.Hint != "Damp Cellar" || room.Desc == "" || room.VerificationState != storage.RoomVerificationVerified {
		t.Fatalf("recorded placeholder = %+v", room)
	}
	if r := slimRoomAt(t, s, setID, "Z", 0, 0, -1); r == nil || r.PH {
		t.Fatalf("slim after record = %+v", r)
	}
}

func TestMCPRoomAdd(t *testing.T) {
	s, sess, _, sid, _ := addRoomServer(t)
	res := callTool(t, s, "mud_room_add", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":2,"y":0,"l":0,"dir":"S","length":3,"hint":"Echo Room"}`, sid))
	text := toolText(t, res)
	if res["isError"] == true || !strings.Contains(text, "Added placeholder room \"Echo Room\" at {Z 5,0,0}") ||
		!strings.Contains(text, "2 pipe corridor cell(s)") || !strings.Contains(text, "forked_to:") || !strings.Contains(text, "mud_map_undo") {
		t.Fatalf("mud_room_add = %q", text)
	}
	res = callTool(t, s, "mud_room_add", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":0,"l":0,"dir":"S"}`, sid))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "already holds a room") || !strings.Contains(toolText(t, res), "Nothing was written") {
		t.Fatalf("occupied mud_room_add = %q", toolText(t, res))
	}
	res = callTool(t, s, "mud_room_add", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":0,"l":0,"dir":"U","command":"d"}`, sid))
	if res["isError"] != true || !strings.Contains(toolText(t, res), "movement command") {
		t.Fatalf("movement command mud_room_add = %q", toolText(t, res))
	}
	// mud_where flags the placeholder once the player stands on it.
	if ok, exact := sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 5}); !ok || !exact {
		t.Fatal("anchor failed")
	}
	if where := toolText(t, callTool(t, s, "mud_where", fmt.Sprintf(`{"session_id":%d}`, sid))); !strings.Contains(where, "placeholder") {
		t.Fatalf("mud_where = %q", where)
	}
	if undo := toolText(t, callTool(t, s, "mud_map_undo", fmt.Sprintf(`{"session_id":%d}`, sid))); strings.Contains(undo, "Nothing to undo") {
		t.Fatalf("undo = %q", undo)
	}
}

// A created pipe row is the row the importer writes for a legacy pipe cell
// (toStorageRooms of a parsed .mm2 pipe: Ch flags N,S, raw exits "NS").
func TestCreatedPipeRowEqualsTheImportedPipeRow(t *testing.T) {
	s, _, ts, sid, _ := addRoomServer(t)
	if got := postAddRoom(t, ts, s.apiToken, sid, `{"zone":"Z","x":2,"y":0,"l":0,"dir":"S","length":2}`); got.status != http.StatusOK {
		t.Fatalf("add = %+v", got)
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	created := storeRoomAt(t, s, setID, "Z", 3, 0, 0)
	imported := toStorageRooms([]mapimport.Room{{Zone: "Z", X: 3, Ch: []string{"N", "S"}, Exits: "NS", Pipe: true, Fingerprint: mapimport.Fingerprint("", "", "NS")}})[0]
	if created.Pipe != imported.Pipe || created.Ch != imported.Ch || created.Exits != imported.Exits || created.EDirs != imported.EDirs ||
		created.Doors != imported.Doors || created.Hint != imported.Hint || created.Desc != imported.Desc ||
		created.Fingerprint != imported.Fingerprint || created.Tag != nil || created.IsDT != imported.IsDT {
		t.Fatalf("created pipe %+v\nimported pipe %+v", created, imported)
	}
}

// OBS's stop for a placeholder the tracker did not confirm has its own code
// and Russian text, like the other runtime reasons (not the generic
// "stopped: <English detail>").
func TestPlaceholderUnconfirmedRecordingReasonIsLocalized(t *testing.T) {
	state := session.MapRecordingState{Mode: session.MapRecordingOff, Reason: session.MapRecordingPlaceholderUnconfirmedReason}
	ru := localizeMapRecordingState(appi18n.Russian, state)
	if ru.ReasonCode != string(appi18n.MapperRecordingPlaceholderUnconfirmed) || !strings.Contains(ru.Reason, "заготовку") || ru.ReasonDetail != "" {
		t.Fatalf("Russian = %+v", ru)
	}
	if en := localizeMapRecordingState(appi18n.English, state); en.Reason != session.MapRecordingPlaceholderUnconfirmedReason || en.ReasonCode != ru.ReasonCode {
		t.Fatalf("English = %+v", en)
	}
}
