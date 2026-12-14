package web

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
)

// «Записать комнату» on a room shown in RMUD's brief mode (name and exits only)
// must not write: the stored description would be replaced with nothing. The
// refusal tells the player to look first, and the cell keeps its description.
func TestRecordRoomRefusesABriefRoomAndKeepsTheDescription(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()

	seedTrackerSet(t, s, sid)
	sess.LoadActiveMapSet()
	sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
	setMcpUnexportedField(t, sess, "lastRoom", mapper.RoomEvent{Hint: "Первая", Exits: "S", Brief: true})
	setMcpUnexportedField(t, sess, "lastRoomOK", true)

	out := postRecordRoom(t, ts, s.apiToken, sid, "{}")
	if out["applied"] != false {
		t.Fatalf("record of a brief room should refuse: %#v", out)
	}
	if !strings.Contains(fmt.Sprint(out["reason"]), "brief mode") {
		t.Errorf("reason = %v, want the brief-mode explanation", out["reason"])
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	if s.store.WriteJournal().Depth(setID) != 0 {
		t.Error("a refused record must not journal a write")
	}
	if room := storeRoomAt(t, s, setID, "Z", 0, 0, 0); room.Desc != "one" {
		t.Errorf("stored description = %q, want it kept", room.Desc)
	}
}

// A block read without the minimap column is refused too: its name and
// description are heuristic guesses.
func TestRecordRoomRefusesANoColumnRoom(t *testing.T) {
	s, sess := setupMcpTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	sid := sess.SessionID()

	seedTrackerSet(t, s, sid)
	sess.LoadActiveMapSet()
	sess.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 0, Y: 0, L: 0})
	setMcpUnexportedField(t, sess, "lastRoom", mapper.RoomEvent{Hint: "HP:404 MV:127 $", Desc: "Первая", Exits: "S", NoColumn: true})
	setMcpUnexportedField(t, sess, "lastRoomOK", true)

	out := postRecordRoom(t, ts, s.apiToken, sid, "{}")
	if out["applied"] != false || out["reason_code"] != string(appi18n.MapperRecordNoColumnRoom) {
		t.Fatalf("record of a no-column room should refuse: %#v", out)
	}
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	if room := storeRoomAt(t, s, setID, "Z", 0, 0, 0); room.Hint != "Первая" || room.Desc != "one" {
		t.Errorf("stored room = %q / %q, want it kept", room.Hint, room.Desc)
	}
}

// The tracker's 🟡 "assumed (x,y,l) …" reasons reach a Russian player in
// Russian, with the coordinate, direction and exit diff carried over.
func TestAssumedPositionReasonsLocalize(t *testing.T) {
	cases := []struct {
		reason string
		key    appi18n.Key
		args   map[string]any
		ru     string
	}{
		{"assumed (0,1,0) by name and exits only (brief room) — look to confirm", appi18n.MapperPositionAssumedBrief,
			map[string]any{"coord": "(0,1,0)"}, "предположительно (0,1,0): совпали только название и выходы (краткий режим) — осмотритесь, чтобы подтвердить"},
		{"assumed (0,2,0) — a brief room answered a command and fits the cell next door too; look to confirm", appi18n.MapperPositionAssumedBriefMoved,
			map[string]any{"coord": "(0,2,0)"}, ""},
		{"assumed (0,3,0) — the look's description differs from the map (map may be outdated)", appi18n.MapperPositionAssumedOutdatedDesc,
			map[string]any{"coord": "(0,3,0)"}, ""},
		{"assumed (-4,7,-1) — adjacent and matching, but the map records no way there", appi18n.MapperPositionAssumedAdjacent,
			map[string]any{"coord": "(-4,7,-1)"}, ""},
		{"assumed (1,0,0) by E — edge/cell not in map (map may be outdated)", appi18n.MapperPositionAssumedNotInMap,
			map[string]any{"coord": "(1,0,0)", "dir": "E"}, "предположительно (1,0,0) после шага E: прохода или клетки нет на карте (карта могла устареть)"},
		{"assumed (1,0,0) by E (exits diverged — map may be outdated)", appi18n.MapperPositionAssumedExitsDiverged,
			map[string]any{"coord": "(1,0,0)", "dir": "E"}, ""},
		{"assumed (1,0,0) by E (exits diverged — map may be outdated); exits +D -U", appi18n.MapperPositionAssumedExitsDiff,
			map[string]any{"coord": "(1,0,0)", "dir": "E", "diff": "+D -U"}, "предположительно (1,0,0) после шага E: выходы разошлись с картой (карта могла устареть); выходы +D -U"},
	}
	for _, tc := range cases {
		key, args, detail := mapperPositionReason(tc.reason)
		if key != tc.key || !reflect.DeepEqual(args, tc.args) || detail != "" {
			t.Errorf("%q -> %q %v %q, want %q %v", tc.reason, key, args, detail, tc.key, tc.args)
			continue
		}
		if got := renderMapperWireText(appi18n.English, string(key), args); got != tc.reason {
			t.Errorf("English %q renders %q", tc.reason, got)
		}
		if tc.ru != "" {
			if got := renderMapperWireText(appi18n.Russian, string(key), args); got != tc.ru {
				t.Errorf("Russian %q renders %q", tc.reason, got)
			}
		}
	}
	if key, _, detail := mapperPositionReason("assumed (1,0,0) by something new"); key != appi18n.MapperPositionGeneric || detail == "" {
		t.Errorf("an unknown assumed reason = %q, want the generic message", key)
	}
}

func TestBriefReasonsLocalize(t *testing.T) {
	if key, _, _ := mapperRecordingRuntimeReason(session.MapRecordingNoColumnRoomReason); key != appi18n.MapperRecordingNoColumnRoom {
		t.Errorf("no-column stop key = %q", key)
	}
	if got := appi18n.Message(appi18n.English, appi18n.MapperRecordingNoColumnRoom, nil); got != session.MapRecordingNoColumnRoomReason {
		t.Errorf("English no-column stop = %q", got)
	}
	if key, ok := mapperRecordingReasonKey(session.MapRecordingNoColumnLiveRoomReason); !ok || key != appi18n.MapperRecordingNoColumnLiveRoom {
		t.Errorf("no-column start key = %q, %v", key, ok)
	}
	if got := appi18n.Message(appi18n.English, appi18n.MapperRecordingNoColumnLiveRoom, nil); got != session.MapRecordingNoColumnLiveRoomReason {
		t.Errorf("English no-column start = %q", got)
	}
	for _, reason := range []string{session.MapRecordingBriefRoomReason} {
		state := session.MapRecordingState{Mode: session.MapRecordingOff, Reason: reason}
		en := localizeMapRecordingState(appi18n.English, state)
		if en.Reason != reason || en.ReasonCode != string(appi18n.MapperRecordingBriefRoom) {
			t.Errorf("English %q = %+v", reason, en)
		}
		ru := localizeMapRecordingState(appi18n.Russian, state)
		if ru.Reason == reason || !strings.Contains(ru.Reason, "кратком режиме") {
			t.Errorf("Russian %q = %+v", reason, ru)
		}
	}
	if key, ok := mapperRecordingReasonKey(session.MapRecordingBriefLiveRoomReason); !ok || key != appi18n.MapperRecordingBriefLiveRoom {
		t.Errorf("start refusal key = %q, %v", key, ok)
	}
	if got := appi18n.Message(appi18n.English, appi18n.MapperRecordingBriefLiveRoom, nil); got != session.MapRecordingBriefLiveRoomReason {
		t.Errorf("English start refusal = %q, want the session reason", got)
	}
	for reason, want := range map[string]appi18n.Key{
		mapper.BriefLostReason:    appi18n.MapperPositionBriefLost,
		mapper.BriefUnknownReason: appi18n.MapperPositionBriefUnknown,
	} {
		key, _, _ := mapperPositionReason(reason)
		if key != want {
			t.Errorf("position reason %q key = %q, want %q", reason, key, want)
		}
		if got := appi18n.Message(appi18n.English, key, nil); got != reason {
			t.Errorf("English %q = %q", reason, got)
		}
	}
}
