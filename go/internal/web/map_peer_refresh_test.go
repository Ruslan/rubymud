package web

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"
	"unsafe"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/session"
)

// sharedSetServer: the tracker set (a line south: (0,0) — (1,0) — (2,0)) forked
// to an editable set active in the writer's session AND in a second live
// session (the peer), which stands on (2,0) «Третья». A write through REST or
// MCP must move the peer's position with the rooms, and so must its undo.
func sharedSetServer(t *testing.T) (*Server, *session.Session, *httptest.Server, int64, *session.Session) {
	t.Helper()
	s, sess, ts, sid, frozen := addRoomServer(t)
	set, err := s.store.ForkMapSet(frozen)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(sid, set); err != nil {
		t.Fatal(err)
	}
	sess.LoadActiveMapSet()
	if ok, _ := sess.AnchorMapPosition(mapper.Coord{Zone: "Z"}); !ok {
		t.Fatal("anchor writer")
	}
	rec, err := s.store.CreateSession("peer", "localhost", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetActiveMapSetID(rec.ID, set); err != nil {
		t.Fatal(err)
	}
	peer := &session.Session{}
	setMcpUnexportedField(t, peer, "sessionID", rec.ID)
	setMcpUnexportedField(t, peer, "store", s.store)
	setMcpUnexportedField(t, peer, "conn", &mockConn{})
	clients := reflect.ValueOf(peer).Elem().FieldByName("clients")
	setMcpUnexportedField(t, peer, "clients", reflect.MakeMap(clients.Type()).Interface())
	sessions := reflect.ValueOf(s.manager).Elem().FieldByName("sessions")
	reflect.NewAt(sessions.Type(), unsafe.Pointer(sessions.UnsafeAddr())).Elem().SetMapIndex(reflect.ValueOf(rec.ID), reflect.ValueOf(peer))
	peer.LoadActiveMapSet()
	if ok, exact := peer.AnchorMapPosition(mapper.Coord{Zone: "Z", X: 2}); !ok || !exact {
		t.Fatal("anchor peer")
	}
	return s, sess, ts, sid, peer
}

func peerAt(t *testing.T, peer *session.Session) (mapper.Coord, string) {
	t.Helper()
	var pos mapper.Position
	hint := ""
	peer.WithMapTracker(func(tr *mapper.Tracker) {
		pos = tr.Position()
		if r := tr.Index().Room(pos.Coord); r != nil {
			hint = r.Hint
		}
	})
	if !pos.Valid {
		t.Fatal("the peer lost its position")
	}
	return pos.Coord, hint
}

func TestRESTShiftAndItsUndoMoveAPeerSessionWithTheRooms(t *testing.T) {
	s, _, ts, sid, peer := sharedSetServer(t)
	if got := postShift(t, ts, s.apiToken, sid, `{"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":2}`); got.status != 200 || got.json["forked_to"] != nil {
		t.Fatalf("shift = %+v", got)
	}
	if at, hint := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 4}) || hint != "Третья" {
		t.Fatalf("peer after the shift at %v %q", at, hint)
	}
	if undo := postMapUndo(t, ts, s.apiToken, sid); undo["applied"] != true {
		t.Fatalf("undo = %v", undo)
	}
	if at, hint := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 2}) || hint != "Третья" {
		t.Fatalf("peer after the undo at %v %q, it stands in «Третья» at (2,0)", at, hint)
	}
}

func TestMCPUndoOfAShiftMovesAPeerSessionBack(t *testing.T) {
	s, _, _, sid, peer := sharedSetServer(t)
	if res := callTool(t, s, "mud_rooms_shift", fmt.Sprintf(`{"session_id":%d,"zone":"Z","from":{"x":0,"y":0,"l":0},"dir":"S","k":3}`, sid)); res["isError"] == true {
		t.Fatalf("shift = %q", toolText(t, res))
	}
	if at, _ := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 5}) {
		t.Fatalf("peer after the shift at %v", at)
	}
	callTool(t, s, "mud_map_undo", fmt.Sprintf(`{"session_id":%d}`, sid))
	if at, hint := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 2}) || hint != "Третья" {
		t.Fatalf("peer after the undo at %v %q", at, hint)
	}
}

// The zone move had a peer refresh that nothing called: a rename moves the
// peer's position to the new zone name, and its undo moves it back.
func TestZoneRenameAndItsUndoMoveAPeerSessionWithTheRooms(t *testing.T) {
	s, _, ts, sid, peer := sharedSetServer(t)
	setID, _, _ := s.store.GetActiveMapSetID(sid)
	set, err := s.store.GetMapSet(setID)
	if err != nil {
		t.Fatal(err)
	}
	out := postJSON(t, ts, s.apiToken, sid, "map-zones/rename/apply", fmt.Sprintf(`{"source_zone":"Z","target_zone":"Lowfield","expected_revision":%d}`, set.TopologyRevision))
	if out["ok"] != true {
		t.Fatalf("rename = %v", out)
	}
	if at, hint := peerAt(t, peer); at != (mapper.Coord{Zone: "Lowfield", X: 2}) || hint != "Третья" {
		t.Fatalf("peer after the REST rename at %v %q", at, hint)
	}
	if undo := toolText(t, callTool(t, s, "mud_map_undo", fmt.Sprintf(`{"session_id":%d}`, sid))); undo == "" {
		t.Fatal("no undo answer")
	}
	if at, _ := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 2}) {
		t.Fatalf("peer after the MCP undo at %v", at)
	}
	set, err = s.store.GetMapSet(setID)
	if err != nil {
		t.Fatal(err)
	}
	if res := callTool(t, s, "mud_map_rename_zone", fmt.Sprintf(`{"session_id":%d,"source_zone":"Z","target_zone":"Highfield","expected_revision":%d}`, sid, set.TopologyRevision)); res["isError"] == true {
		t.Fatalf("MCP rename = %q", toolText(t, res))
	}
	if at, _ := peerAt(t, peer); at != (mapper.Coord{Zone: "Highfield", X: 2}) {
		t.Fatalf("peer after the MCP rename at %v", at)
	}
	if undo := postMapUndo(t, ts, s.apiToken, sid); undo["applied"] != true {
		t.Fatalf("REST undo = %v", undo)
	}
	if at, _ := peerAt(t, peer); at != (mapper.Coord{Zone: "Z", X: 2}) {
		t.Fatalf("peer after the REST undo at %v", at)
	}
}
