package web

import (
	"fmt"
	"net/http/httptest"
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

func TestBriefReasonsLocalize(t *testing.T) {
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
