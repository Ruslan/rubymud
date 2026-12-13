package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// Conditional death traps through the HTTP layer and MCP: the map cell menu's
// condition editor (POST map-cell-dt with condition), the marks the pane draws
// (GET death-traps), map-path and mud_path judged with the session's live
// variables, and the annotation tools.
//
// Invented geometry (S = x+1, E = y+1): the start (0,0), the edge A (1,0), the
// no-fly cell T (2,0), the far bank B (3,0); a detour from A east and round.

func seedNoFlySet(t *testing.T, s *Server, sessionID int64, nativeDT bool) int64 {
	t.Helper()
	bits := map[string]int{"N": 1, "S": 2, "E": 4, "W": 8}
	room := func(x, y, tag int, hint, exits string) storage.Room {
		dirs := strings.Fields(exits)
		ch := 0
		for _, d := range dirs {
			ch |= bits[d]
		}
		return storage.Room{Zone: "Z", X: x, Y: y, L: 0, Tag: intPtr(tag), Hint: hint, Desc: hint,
			Exits: exits, EDirs: `["` + strings.Join(dirs, `","`) + `"]`, Doors: `[]`, Ch: ch}
	}
	trap := room(2, 0, 3, "Над бездной", "N S")
	trap.IsDT = nativeDT
	id, err := s.store.CreateMapSet(storage.MapSetInput{Name: "no-fly", ZoneCount: 1, RoomCount: 7, Rooms: []storage.Room{
		room(0, 0, 1, "Площадка", "S"),
		room(1, 0, 2, "Край пустоты", "N S E"),
		trap,
		room(3, 0, 4, "Дальний берег", "N E"),
		room(1, 1, 5, "Ивовый склон", "W S"),
		room(2, 1, 6, "Каменный брод", "N S"),
		room(3, 1, 7, "Тихий плёс", "N W"),
	}})
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	if err := s.store.SetActiveMapSetID(sessionID, id); err != nil {
		t.Fatalf("SetActiveMapSetID: %v", err)
	}
	return id
}

func setVar(t *testing.T, sess *session.Session, value string) {
	t.Helper()
	if err := sess.SendCommand("#var {fly} {"+value+"}", "input"); err != nil {
		t.Fatalf("#var: %v", err)
	}
}

func TestMapCellDTConditionIsValidated(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	setID := seedNoFlySet(t, s, sid, false)
	for name, body := range map[string]string{
		"empty variable name":      `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":"","value":"1"}}`,
		"blank variable name":      `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":"   ","value":"1"}}`,
		"$ in the variable name":   `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":"$fly","value":"1"}}`,
		"a condition on dt:false":  `{"zone":"Z","x":2,"y":0,"l":0,"dt":false,"condition":{"var":"fly","value":"1"}}`,
		"no value":                 `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":"fly"}}`,
		"not an object":            `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":"fly=1"}`,
		"unknown field":            `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":"fly","value":"1","op":"!="}}`,
		"neither dt nor condition": `{"zone":"Z","x":2,"y":0,"l":0}`,
		"condition on no trap":     `{"zone":"Z","x":2,"y":0,"l":0,"condition":{"var":"fly","value":"1"}}`,
	} {
		status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", body)
		if status != http.StatusBadRequest {
			t.Fatalf("%s: status %d %#v, want 400", name, status, out)
		}
	}
	if _, ok, _ := s.store.GetRoomAnnotation(setID, "Z", 2, 0, 0); ok {
		t.Fatal("a refused condition wrote an annotation")
	}
	req, _ := newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/sessions/%d/map-cell-dt", ts.URL, sid),
		strings.NewReader(`{"zone":"Z","x":2,"y":0,"l":0,"condition":{"var":"fly","value":"1"}}`), s.apiToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if want := appi18n.Message(appi18n.English, appi18n.MapperDTCondNotTrap, nil); !strings.Contains(string(raw), want) {
		t.Fatalf("a condition on a cell that is no trap says why: %q, want %q", raw, want)
	}
}

func TestMapCellDTConditionDrivesRoutesWithTheLiveVariables(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	setMcpUnexportedField(t, sess, "conn", &mockConn{})
	setID := seedNoFlySet(t, s, sid, false)
	sess.LoadActiveMapSet()
	callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":0,"l":0}`, sid))

	status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"dt":true,"condition":{"var":" fly ","value":"1"}}`)
	cond, _ := out["condition"].(map[string]any)
	if status != http.StatusOK || out["dt"] != true || cond["var"] != "fly" || cond["value"] != "1" || out["reason"] != "death trap is safe while fly = 1" {
		t.Fatalf("mark with condition = %d %#v", status, out)
	}
	traps := getDeathTraps(t, ts, s.apiToken, setID, "Z")
	if len(traps) != 1 || traps[0]["dt"] != true || fmt.Sprint(traps[0]["condition"]) != "map[value:1 var:fly]" {
		t.Fatalf("death-traps = %v", traps)
	}

	bank := `{"to":{"zone":"Z","x":3,"y":0,"l":0}}`
	path := postJSON(t, ts, s.apiToken, sid, "map-path", bank)
	if path["reachable"] != true || len(path["directions"].([]any)) != 5 || path["conditional_traps"] != nil {
		t.Fatalf("unset: map-path = %#v, want the 5-step detour", path)
	}
	setVar(t, sess, "1")
	path = postJSON(t, ts, s.apiToken, sid, "map-path", bank)
	through, _ := path["conditional_traps"].([]any)
	if path["reachable"] != true || fmt.Sprint(path["directions"]) != "[s s s]" || len(through) != 1 ||
		fmt.Sprint(through[0]) != "map[l:0 value:1 var:fly x:2 y:0 zone:Z]" {
		t.Fatalf("fly=1: map-path = %#v, want the short way through the cell", path)
	}
	// A route into the cell itself is planned while it is safe, refused while not.
	into := `{"to":{"zone":"Z","x":2,"y":0,"l":0}}`
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", into); p["reachable"] != true {
		t.Fatalf("fly=1: route into the safe cell = %#v", p)
	}
	setVar(t, sess, "0")
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", into); p["dt"] != true {
		t.Fatalf("fly=0: route into the deadly cell = %#v", p)
	}
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", bank); len(p["directions"].([]any)) != 5 {
		t.Fatalf("fly=0: map-path = %#v, want the detour", p)
	}
	text := toolText(t, callTool(t, s, "mud_path", fmt.Sprintf(`{"session_id":%d,"to":{"zone":"Z","x":3,"y":0,"l":0}}`, sid)))
	if strings.Contains(text, "conditional death trap") {
		t.Fatalf("fly=0: mud_path names a conditional trap on the detour: %q", text)
	}
	setVar(t, sess, "1")
	text = toolText(t, callTool(t, s, "mud_path", fmt.Sprintf(`{"session_id":%d,"to":{"zone":"Z","x":3,"y":0,"l":0}}`, sid)))
	if !strings.Contains(text, "Commands: s; s; s") || !strings.Contains(text, `{Z 2,0,0} safe while fly = "1"`) {
		t.Fatalf("fly=1: mud_path = %q", text)
	}

	// condition:null removes the condition only; the mark stays, the trap is
	// deadly again whatever the variable says.
	status, out = postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"condition":null}`)
	if status != http.StatusOK || out["dt"] != true || out["condition"] != nil || out["reason_code"] != string(appi18n.MapperDTCondCleared) {
		t.Fatalf("clear condition = %d %#v", status, out)
	}
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", bank); len(p["directions"].([]any)) != 5 {
		t.Fatalf("condition cleared: map-path = %#v, want the detour", p)
	}
	// Condition again, then dt:false takes both away.
	postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"condition":{"var":"fly","value":"1"}}`)
	status, out = postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"dt":false}`)
	if status != http.StatusOK || out["dt"] != false || out["condition"] != nil {
		t.Fatalf("unmark = %d %#v", status, out)
	}
	if got := getDeathTraps(t, ts, s.apiToken, setID, "Z"); len(got) != 0 {
		t.Fatalf("death-traps after unmark = %v", got)
	}
}

// A native is_dt room takes a condition through an annotation without a mark
// of its own; the pane gets it as dt:false with the condition.
func TestMapCellDTConditionOnANativeDeathTrap(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	setID := seedNoFlySet(t, s, sid, true)
	sess.LoadActiveMapSet()
	callTool(t, s, "mud_anchor_here", fmt.Sprintf(`{"session_id":%d,"zone":"Z","x":0,"y":0,"l":0}`, sid))
	status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"condition":{"var":"fly","value":"1"}}`)
	if status != http.StatusOK || out["dt"] != false || out["native_dt"] != true || out["condition"] == nil {
		t.Fatalf("condition on a native trap = %d %#v", status, out)
	}
	traps := getDeathTraps(t, ts, s.apiToken, setID, "Z")
	if len(traps) != 1 || traps[0]["dt"] != false || traps[0]["condition"] == nil {
		t.Fatalf("death-traps = %v", traps)
	}
	bank := `{"to":{"zone":"Z","x":3,"y":0,"l":0}}`
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", bank); len(p["directions"].([]any)) != 5 {
		t.Fatalf("unset: map-path = %#v, want the detour", p)
	}
	setVar(t, sess, "1")
	if p := postJSON(t, ts, s.apiToken, sid, "map-path", bank); fmt.Sprint(p["directions"]) != "[s s s]" {
		t.Fatalf("fly=1: map-path = %#v, want the short way through the native trap", p)
	}
}

// The player sets the condition from the map; MCP shows it, but an agent can
// never weaken a trap: no dt:false, no condition set, changed or removed, and
// no change to a variable a condition reads — by mud_set_variable or by
// #var/#unvar/#math/#strop (directly or from an alias) through
// mud_send_command. Other variables stay writable.
func TestMCPShowsADTConditionButCannotWeakenTheTrap(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()
	setID := seedNoFlySet(t, s, sid, false)
	sess.LoadActiveMapSet()
	call := func(name, args string) (string, bool) {
		res := callTool(t, s, name, fmt.Sprintf(`{"session_id":%d%s}`, sid, args))
		return toolText(t, res), res["isError"] == true
	}
	cell := `,"zone":"Z","x":2,"y":0,"l":0`
	// An agent may mark a trap, but not with a condition.
	if text, isErr := call("mud_room_annotate", cell+`,"dt":true,"dt_safe_var":"fly","dt_safe_value":"1"`); !isErr || !strings.Contains(text, "safety condition") {
		t.Fatalf("agent's condition = %q %v, want refused", text, isErr)
	}
	if anno, ok, _ := s.store.GetRoomAnnotation(setID, "Z", 2, 0, 0); ok {
		t.Fatalf("a refused annotate wrote %+v", anno)
	}
	if text, isErr := call("mud_room_annotate", cell+`,"dt":true`); isErr {
		t.Fatalf("agent's mark = %q", text)
	}
	// The player gives it the condition from the map.
	if status, out := postStatus(t, ts, s.apiToken, sid, "map-cell-dt", `{"zone":"Z","x":2,"y":0,"l":0,"condition":{"var":"fly","value":"1"}}`); status != http.StatusOK {
		t.Fatalf("player's condition = %d %#v", status, out)
	}
	if text, _ := call("mud_room_annotations", `,"zone":"Z"`); !strings.Contains(text, `dt_safe_while: fly = "1"`) {
		t.Fatalf("annotations = %q", text)
	}
	call("mud_anchor_here", cell)
	if text, _ := call("mud_look_map", ``); !strings.Contains(text, `** DEATH TRAP ** (safe while fly = "1" — deadly now)`) {
		t.Fatalf("look_map with fly unset = %q", text)
	}
	call("mud_anchor_here", `,"zone":"Z","x":0,"y":0,"l":0`)

	for name, args := range map[string]string{
		"unmark":           `,"dt":false`,
		"change condition": `,"dt_safe_var":"fly","dt_safe_value":"0"`,
		"other variable":   `,"dt_safe_var":"swim","dt_safe_value":"1"`,
		"clear condition":  `,"dt_safe_var":""`,
	} {
		if text, isErr := call("mud_room_annotate", cell+args); !isErr || !strings.Contains(text, "only the player") {
			t.Fatalf("%s = %q %v, want refused", name, text, isErr)
		}
	}
	if anno, ok, _ := s.store.GetRoomAnnotation(setID, "Z", 2, 0, 0); !ok || !anno.DT || anno.DTSafeVar == nil || *anno.DTSafeVar != "fly" || *anno.DTSafeValue != "1" {
		t.Fatalf("after the refused writes the mark is %+v", anno)
	}

	// The variable the condition reads: refused from every MCP path.
	if text, isErr := call("mud_set_variable", `,"key":"fly","value":"1"`); !isErr || !strings.Contains(text, "only the player") {
		t.Fatalf("mud_set_variable fly = %q %v, want refused", text, isErr)
	}
	setVar(t, sess, "0") // the player's own value
	if err := sess.SendCommand("#alias {взлёт} {#var {fly} {1}}", "input"); err != nil {
		t.Fatalf("alias: %v", err)
	}
	for _, line := range []string{"#var {fly} {1}", "#unvar {fly}", "#math {fly} {1}", "#strop {fly} {1} {trim}", "взлёт", "#var {mood} {бодрое};#var {fly} {1}"} {
		report, err := sess.SendMCPCommandReport(line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		if len(report.Protected) != 1 || report.Protected[0] != "fly" {
			t.Fatalf("%s: report %+v, want fly refused", line, report)
		}
		if v, ok := sess.TrapVars()("fly"); !ok || v != "0" {
			t.Fatalf("%s from an agent changed fly to %q (set %v)", line, v, ok)
		}
	}
	if v, _ := sess.TrapVars()("mood"); v != "бодрое" {
		t.Fatalf("a variable no condition reads stays writable: mood = %q", v)
	}
	if text, isErr := call("mud_set_variable", `,"key":"mood","value":"хмурое"`); isErr {
		t.Fatalf("mud_set_variable mood = %q", text)
	}
	// The agent sees why in mud_send_command's answer.
	if text, _ := call("mud_send_command", `,"command":"#var {fly} {1}","sync":0`); !strings.Contains(text, "NOT changed: $fly") {
		t.Fatalf("mud_send_command = %q", text)
	}
	// The trap is still deadly: mud_path goes round it.
	if text, _ := call("mud_path", `,"to":{"zone":"Z","x":3,"y":0,"l":0}`); strings.Contains(text, "Commands: s; s; s") {
		t.Fatalf("mud_path through the trap after the refused writes: %q", text)
	}
}

func TestWalkStoppedByAFailedConditionIsLocalized(t *testing.T) {
	reason := "death trap safety condition no longer holds: fly = 1"
	ru := localizeMapWalkState(appi18n.Russian, session.MapWalkState{Reason: reason})
	if ru.ReasonCode != string(appi18n.MapperWalkDTConditionFailed) ||
		ru.Reason != "Условие безопасности fly = 1 больше не выполняется — маршрут остановлен перед смертельной ловушкой." {
		t.Fatalf("ru = %+v", ru)
	}
	en := localizeMapWalkState(appi18n.English, session.MapWalkState{Reason: reason})
	if en.Reason != "The safety condition fly = 1 no longer holds — route stopped before a death trap." {
		t.Fatalf("en = %+v", en)
	}
}

// An agent cannot take a native death trap off the map through topology
// either: mud_room_upsert is_dt:false and mud_room_delete are refused on a
// death-trap cell (native is_dt or a dt mark), and routes still avoid it.
func TestMCPCannotRemoveADeathTrapThroughTopology(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	setID := seedNoFlySet(t, s, sid, true)
	sess.LoadActiveMapSet()
	call := func(name, args string) (string, bool) {
		res := callTool(t, s, name, fmt.Sprintf(`{"session_id":%d%s}`, sid, args))
		return toolText(t, res), res["isError"] == true
	}
	trapCell := `,"zone":"Z","x":2,"y":0,"l":0`
	if text, isErr := call("mud_room_upsert", trapCell+`,"is_dt":false`); !isErr || !strings.Contains(text, "only the player") {
		t.Fatalf("upsert is_dt:false on the native trap = %q %v, want refused", text, isErr)
	}
	if text, isErr := call("mud_room_delete", trapCell); !isErr || !strings.Contains(text, "only the player") {
		t.Fatalf("delete of the native trap = %q %v, want refused", text, isErr)
	}
	if active, _, _ := s.store.GetActiveMapSetID(sid); active != setID {
		t.Fatalf("a refused write forked the set: active %d, want %d", active, setID)
	}
	if _, native, _ := s.store.RoomIsDTInSet(setID, "Z", 2, 0, 0); !native {
		t.Fatal("the native trap is gone")
	}
	call("mud_anchor_here", `,"zone":"Z","x":0,"y":0,"l":0`)
	if text, _ := call("mud_path", `,"to":{"zone":"Z","x":3,"y":0,"l":0}`); strings.Contains(text, "Commands: s; s; s") {
		t.Fatalf("mud_path through the native trap: %q", text)
	}
	// A cell marked by annotation: the room under it is protected the same way.
	if text, isErr := call("mud_room_annotate", `,"zone":"Z","x":3,"y":1,"l":0,"dt":true`); isErr {
		t.Fatalf("mark = %q", text)
	}
	if text, isErr := call("mud_room_delete", `,"zone":"Z","x":3,"y":1,"l":0`); !isErr || !strings.Contains(text, "only the player") {
		t.Fatalf("delete of a marked room = %q %v, want refused", text, isErr)
	}
	if text, isErr := call("mud_room_upsert", `,"zone":"Z","x":3,"y":1,"l":0,"is_dt":false`); !isErr || !strings.Contains(text, "only the player") {
		t.Fatalf("upsert is_dt:false on a marked room = %q %v, want refused", text, isErr)
	}
	// Other cells stay editable: is_dt:false on a plain room and deleting one.
	if text, isErr := call("mud_room_upsert", `,"zone":"Z","x":1,"y":1,"l":0,"is_dt":false,"note":"тихо"`); isErr {
		t.Fatalf("upsert of a plain room = %q", text)
	}
	if text, isErr := call("mud_room_delete", `,"zone":"Z","x":2,"y":1,"l":0`); isErr {
		t.Fatalf("delete of a plain room = %q", text)
	}
}

// Without a live map index (the session has not loaded its map set yet) an
// agent's #var is still checked, against the stored conditions.
func TestMCPCommandProtectsAConditionVariableWithoutALiveIndex(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	sid := sess.SessionID()
	setID := seedNoFlySet(t, s, sid, false)
	if _, err := s.store.UpsertRoomAnnotation(setID, "Z", 2, 0, 0, storage.AnnotationFields{DT: boolPtrForTest(true), DTCond: &storage.DTConditionPatch{Var: "fly", Value: "1"}}); err != nil {
		t.Fatalf("player's mark: %v", err)
	}
	var indexed bool
	sess.WithMapTracker(func(tr *mapper.Tracker) { indexed = tr.Index() != nil })
	if indexed {
		t.Fatal("precondition: the session must have no live index")
	}
	report, err := sess.SendMCPCommandReport("#var {fly} {1};#var {mood} {бодрое}")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(report.Protected) != 1 || report.Protected[0] != "fly" {
		t.Fatalf("report %+v, want fly refused", report)
	}
	if v, ok := sess.TrapVars()("fly"); ok {
		t.Fatalf("fly = %q, want unset", v)
	}
	if v, _ := sess.TrapVars()("mood"); v != "бодрое" {
		t.Fatalf("mood = %q, want the agent's value", v)
	}
}

func boolPtrForTest(b bool) *bool { return &b }
