package web

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
)

// A main window keeps its WebSocket open whether or not its game session is
// connected. App-level map events must reach it either way, or a first-run
// player who imports maps before connecting never sees them on the open map.

func dialSessionWS(t *testing.T, ts *httptest.Server, token string, sessionID int64, wantStatus string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=" + token + "&session_id=" + strconv.FormatInt(sessionID, 10)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	var status session.ServerMsg
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := conn.ReadJSON(&status); err != nil {
		t.Fatalf("read initial status: %v", err)
	}
	if status.Type != "status" || status.Status != wantStatus {
		t.Fatalf("initial message = %+v, want status %q", status, wantStatus)
	}
	if wantStatus == "connected" {
		for {
			var msg session.ServerMsg
			if err := conn.ReadJSON(&msg); err != nil {
				t.Fatalf("read restore: %v", err)
			}
			if msg.Type == "restore_end" {
				break
			}
		}
	}
	return conn
}

// nextOfType reads until a message of type want arrives, failing after 2s.
func nextOfType(t *testing.T, conn *websocket.Conn, want string) session.ServerMsg {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		var msg session.ServerMsg
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("waiting for %s: %v", want, err)
		}
		if msg.Type == want {
			return msg
		}
	}
}

// expectNoneOfType asserts no message of the unwanted types arrives within a
// short window. A gorilla connection is unusable after a read timeout, so this
// must be the last read on conn.
func expectNoneOfType(t *testing.T, conn *websocket.Conn, unwanted ...string) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		var msg session.ServerMsg
		err := conn.ReadJSON(&msg)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return
			}
			t.Fatalf("read: %v", err)
		}
		for _, u := range unwanted {
			if msg.Type == u {
				t.Fatalf("unexpected extra %s: %+v", u, msg)
			}
		}
	}
}

func postActiveMapSet(t *testing.T, ts *httptest.Server, token string, sessionID, setID int64) {
	t.Helper()
	body := bytes.NewBufferString(`{"map_set_id":` + strconv.FormatInt(setID, 10) + `}`)
	req, err := newAuthenticatedRequest(http.MethodPost, ts.URL+"/api/sessions/"+strconv.FormatInt(sessionID, 10)+"/active-map-set", body, token)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST active-map-set: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("active-map-set status = %d", resp.StatusCode)
	}
}

func createOfflineSession(t *testing.T, s *Server) storage.SessionRecord {
	t.Helper()
	rec, err := s.store.CreateSession("Test Realm", "127.0.0.1", 1)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, live := s.manager.GetSession(rec.ID); live {
		t.Fatal("fixture session unexpectedly live")
	}
	return rec
}

func createTestMapSet(t *testing.T, s *Server) int64 {
	t.Helper()
	id, err := s.store.CreateMapSet(storage.MapSetInput{
		Name:  "test set",
		Rooms: []storage.Room{{Zone: "Test Field", Hint: "Field Post", EDirs: "[]", Doors: "[]"}},
	})
	if err != nil {
		t.Fatalf("CreateMapSet: %v", err)
	}
	return id
}

func TestDisconnectedSessionTabGetsImportedMapSet(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline := createOfflineSession(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, offline.ID, "disconnected")

	field := itoa(offline.ID)
	out := postMapImport(t, ts.URL, s.apiToken, &field)

	nextOfType(t, conn, "map_sets_changed")
	if got, ok, err := s.store.GetActiveMapSetID(offline.ID); err != nil || !ok || got != out.ID {
		t.Fatalf("active map set = %d ok=%v err=%v, want %d", got, ok, err, out.ID)
	}
}

func TestDisconnectedSessionTabFollowsActiveSetSwitch(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline := createOfflineSession(t, s)
	setID := createTestMapSet(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, offline.ID, "disconnected")

	postActiveMapSet(t, ts, s.apiToken, offline.ID, setID)
	nextOfType(t, conn, "map_sets_changed")
}

func TestDisconnectedSessionTabGetsLanguageChange(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline := createOfflineSession(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, offline.ID, "disconnected")

	s.manager.BroadcastAppLanguageChanged("ru")
	if msg := nextOfType(t, conn, "app_language_changed"); msg.AppLanguage != "ru" {
		t.Fatalf("language message = %+v, want ru", msg)
	}
}

// Another session's switch is not this tab's business.
func TestDisconnectedSessionTabIgnoresOtherSessionsSwitch(t *testing.T) {
	s, live := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	offline := createOfflineSession(t, s)
	setID := createTestMapSet(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, offline.ID, "disconnected")

	postActiveMapSet(t, ts, s.apiToken, live.SessionID(), setID)
	expectNoneOfType(t, conn, "map_sets_changed")
}

func TestConnectedTabGetsAppEventsOnce(t *testing.T) {
	s, live := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	conn := dialSessionWS(t, ts, s.apiToken, live.SessionID(), "connected")

	s.manager.BroadcastMapSetsChanged()
	s.manager.BroadcastAppLanguageChanged("ru")
	nextOfType(t, conn, "map_sets_changed")
	nextOfType(t, conn, "app_language_changed")
	expectNoneOfType(t, conn, "map_sets_changed", "app_language_changed")
}

// A connected tab used to get only the reset room_position on a switch from
// Settings → Sessions, and kept drawing the previous set.
func TestConnectedTabFollowsActiveSetSwitch(t *testing.T) {
	s, live := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	setID := createTestMapSet(t, s)
	conn := dialSessionWS(t, ts, s.apiToken, live.SessionID(), "connected")

	postActiveMapSet(t, ts, s.apiToken, live.SessionID(), setID)
	nextOfType(t, conn, "map_sets_changed")
	expectNoneOfType(t, conn, "map_sets_changed")
}

// A tab whose session closed after it attached is back to "disconnected" and
// must keep receiving app events.
func TestTabOfClosedSessionGetsAppEvents(t *testing.T) {
	s, live := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()
	conn := dialSessionWS(t, ts, s.apiToken, live.SessionID(), "connected")
	setUnexportedField(t, live, "closed", true)

	s.manager.BroadcastMapSetsChanged()
	nextOfType(t, conn, "map_sets_changed")
	expectNoneOfType(t, conn, "map_sets_changed")
}
