package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newKxwtLineSession is a session on the real schema with the given room
// format, a client sink and a command queue nobody drains.
func newKxwtLineSession(t *testing.T, profile mapper.Profile, key string) (*Session, *storage.Store, *msgSink) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+uuid.New().String()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatal(err)
	}
	store := storage.NewTestStore(db)
	rec, err := store.CreateSession("kxwt", "localhost", 4000)
	if err != nil {
		t.Fatal(err)
	}
	sess := &Session{sessionID: rec.ID, conn: &recordingConn{}, store: store, vm: vm.New(store, rec.ID),
		clients: map[int]clientSink{}, cmdQueue: make(chan cmdItem, 8),
		mapDetector: mapper.NewSpecDetector(profile, mapper.DetectorInfo{Key: key})}
	sess.mapMu.Lock()
	sess.syncFormatRulesLocked()
	sess.mapMu.Unlock()
	sink := &msgSink{}
	sess.AttachClient("kxwt-test", sink.add)
	t.Cleanup(sess.closeLua)
	return sess, store, sink
}

// A step on Alter Aeon with kxwt on, synthetic text in the real shape: the
// frame comes after the prompt and before the room. Its lines are stored but
// not shown, never reach the room text, and identify the room; the server's
// short name is the room's name (the text name line of a shop also carries an
// address).
var kxwtStepLines = []string{
	"\x1b[1m<120hp 80m 150mv>\x1b[0m",
	"",
	"kxwt_audio move/step",
	"kxwt_sky 0 1 0",
	"kxwt_rvnum 71002 1 1 -3100 41 0 0",
	"kxwt_terrain 2",
	"kxwt_rshort A cramped, smoky forge",
	"kxwt_area 7100 You are near the ferry landing.",
	"kxwt_walkdir 0",
	"\x1b[1mA cramped, smoky forge \x1b[0m- \x1b[1m\x1b[35mhttp://example.test/shops/7",
	"\x1b[37m\x1b[0mSoot blackens the low beams of this forge.",
	"",
	"\x1b[0m\x1b[35mAn anvil squats on a stump here.",
	"\x1b[37m\x1b[0m[Exits: east south ]",
	"kxwt_prompt 70 70 60 60 150 150",
	"",
	"\x1b[1m<120hp 80m 150mv>\x1b[0m",
}

func TestKxwtLinesAreStoredHiddenAndIdentifyTheRoom(t *testing.T) {
	sess, store, sink := newKxwtLineSession(t, mapper.BuiltinAlterAeon(), "alter-aeon")
	for _, line := range kxwtStepLines {
		sess.processLine(line)
	}
	if shown := sink.texts(); strings.Contains(shown, "kxwt") || !strings.Contains(shown, "Soot blackens") {
		t.Fatalf("game window shows:\n%s", shown)
	}
	room, ok := sess.LastRoomEvent()
	if !ok || room.Hint != "A cramped, smoky forge" || room.Desc != "Soot blackens the low beams of this forge." || room.Exits != "east south" {
		t.Fatalf("room = %+v", room)
	}
	if room.Kxwt == nil || room.Kxwt.Vnum != 71002 || room.Kxwt.Area != 7100 || !room.Kxwt.HasWalkdir || room.Kxwt.X != -3100 || room.Kxwt.Y != 41 {
		t.Fatalf("frame = %+v", room.Kxwt)
	}
	logs, err := store.RecentMudLogs(sess.sessionID, 100)
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	for _, e := range logs {
		if strings.HasPrefix(e.PlainText, "kxwt") {
			stored++
			gag := false
			for _, o := range e.Overlays {
				gag = gag || (o.OverlayType == "gag" && o.SourceType == "kxwt")
			}
			if !gag {
				t.Errorf("stored kxwt line %q has no gag overlay", e.PlainText)
			}
		}
	}
	if stored != 8 {
		t.Fatalf("stored kxwt lines = %d, want 8", stored)
	}

	// Shown on request, from the next line on.
	sess.SetShowKxwt(true)
	sess.processLine("kxwt_time 610 morning 10:10 am")
	if !strings.Contains(sink.texts(), "kxwt_time 610") {
		t.Fatal("a shown kxwt line did not reach the game window")
	}
}

// The server announces support on every login: an auto-enabling format sends
// its enable command once per connection.
func TestKxwtAutoEnableOncePerConnection(t *testing.T) {
	sess, _, _ := newKxwtLineSession(t, mapper.BuiltinAlterAeon(), "alter-aeon")
	sess.processLine("kxwt_supported")
	sess.processLine("kxwt_supported")
	if len(sess.cmdQueue) != 1 {
		t.Fatalf("queued %d commands, want 1", len(sess.cmdQueue))
	}
	if item := <-sess.cmdQueue; item.line != "set kxwt on" || item.source != "connect" {
		t.Fatalf("queued %+v", item)
	}
}

// A format without kxwt (RMUD here) sees kxwt lines as ordinary text: shown,
// no command sent, no frame.
func TestKxwtLinesAreOrdinaryTextWithoutTheOptIn(t *testing.T) {
	sess, _, sink := newKxwtLineSession(t, mapper.BuiltinRMUD(), "rmud")
	sess.processLine("kxwt_supported")
	sess.processLine("kxwt_rvnum 5 1 1 0 0 0 0")
	if len(sess.cmdQueue) != 0 {
		t.Fatal("RMUD sent a kxwt command")
	}
	if !strings.Contains(sink.texts(), "kxwt_supported") || !strings.Contains(sink.texts(), "kxwt_rvnum 5") {
		t.Fatalf("game window:\n%s", sink.texts())
	}
	if sess.kxwtFrames.Pending() {
		t.Fatal("RMUD assembled a frame")
	}
}
