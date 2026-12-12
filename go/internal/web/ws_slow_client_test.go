package web

import (
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"rubymud/go/internal/session"
)

// A phone browser that goes to sleep stops reading its WebSocket. Once its TCP
// window fills, nothing it is sent may hold up the MUD read loop or the other
// tabs on the same session: the healthy tab keeps getting lines at once, and
// the stuck one is cut off when its queue overflows, then reconnects and gets
// its history back from the database.

// smallBufferListener shrinks every accepted socket's send buffer, so a
// client that stops reading fills the TCP path after a few kilobytes rather
// than the megabytes loopback autotuning would otherwise absorb.
type smallBufferListener struct{ net.Listener }

func (l smallBufferListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(4096)
	}
	return c, nil
}

var slowClientSeqRE = regexp.MustCompile(`seq (\d+) `)

// outputSeqs returns the sequence numbers of the test lines in an output message.
func outputSeqs(msg session.ServerMsg) []int {
	var seqs []int
	for _, entry := range msg.Entries {
		if m := slowClientSeqRE.FindStringSubmatch(entry.Text); m != nil {
			n, _ := strconv.Atoi(m[1])
			seqs = append(seqs, n)
		}
	}
	return seqs
}

func TestWebSocketStuckClientDoesNotStallSessionOrOtherClients(t *testing.T) {
	s, _ := setupTestServer(t)
	// A small bound so the overflow comes well before the 10s write deadline
	// could cut the stuck client off on its own.
	s.wsOutboxLimit = 32

	// A fake MUD on an ephemeral loopback port that the test feeds line by line.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	mudConns := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			buf := make([]byte, 4096)
			for {
				if _, err := c.Read(buf); err != nil {
					return
				}
			}
		}()
		mudConns <- c
	}()

	rec, err := s.store.CreateSession("Slow Client Realm", "127.0.0.1", ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sess, err := s.manager.Connect(rec.ID)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = s.manager.Disconnect(rec.ID) })
	var mud net.Conn
	select {
	case mud = <-mudConns:
	case <-time.After(2 * time.Second):
		t.Fatal("session never dialed the fake MUD")
	}
	t.Cleanup(func() { mud.Close() })

	ts := httptest.NewUnstartedServer(s.httpServer.Handler)
	ts.Listener = smallBufferListener{ts.Listener}
	ts.Start()
	t.Cleanup(ts.Close)

	healthy := dialSessionWS(t, ts, s.apiToken, rec.ID, "connected")

	// The stuck client takes its status and restore, then never reads again,
	// with a small receive buffer of its own.
	stuckDialer := websocket.Dialer{
		NetDial: func(network, addr string) (net.Conn, error) {
			c, err := net.Dial(network, addr)
			if err != nil {
				return nil, err
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(4096)
			}
			return c, nil
		},
	}
	stuckURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=" + s.apiToken + "&session_id=" + strconv.FormatInt(rec.ID, 10)
	stuck, _, err := stuckDialer.Dial(stuckURL, nil)
	if err != nil {
		t.Fatalf("dial stuck client: %v", err)
	}
	t.Cleanup(func() { stuck.Close() })
	stuck.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		var msg session.ServerMsg
		if err := stuck.ReadJSON(&msg); err != nil {
			t.Fatalf("stuck client restore: %v", err)
		}
		if msg.Type == "restore_end" {
			break
		}
	}
	if got := sess.ClientCount(); got != 2 {
		t.Fatalf("clients attached = %d, want 2", got)
	}

	const lines = 400
	payload := strings.Repeat("abcdefghijklmnopqrstuvwxyz0123456789", 28) // ~1KB per line

	// The healthy client reads continuously and reports each line as it lands.
	type arrival struct {
		seq int
		at  time.Time
	}
	arrivals := make(chan arrival, lines+1)
	healthyErr := make(chan error, 1)
	go func() {
		for {
			healthy.SetReadDeadline(time.Now().Add(15 * time.Second))
			var msg session.ServerMsg
			if err := healthy.ReadJSON(&msg); err != nil {
				healthyErr <- err
				return
			}
			now := time.Now()
			for _, seq := range outputSeqs(msg) {
				arrivals <- arrival{seq: seq, at: now}
				if seq == lines-1 {
					return
				}
			}
		}
	}()

	// The MUD sends one line at a time and the next only once the healthy
	// client has it, so every line is its own output message (as in a fight
	// that scrolls line by line) and the latency measured is delivery alone,
	// not a backlog of the read loop's own work on a slow (-race) build. The
	// stuck client's buffers fill after a few dozen lines; from then on a
	// broadcast that waited on its socket would hold each line for the whole
	// write deadline.
	var worst time.Duration
	worstSeq := -1
	for seq := 0; seq < lines; seq++ {
		sent := time.Now()
		if _, err := fmt.Fprintf(mud, "seq %d %s\r\n", seq, payload); err != nil {
			t.Fatalf("mud write: %v", err)
		}
		select {
		case a := <-arrivals:
			if a.seq != seq {
				t.Fatalf("healthy client got line %d, want %d", a.seq, seq)
			}
			if d := a.at.Sub(sent); d > worst {
				worst, worstSeq = d, seq
			}
		case err := <-healthyErr:
			t.Fatalf("healthy client read before line %d: %v", seq, err)
		case <-time.After(3 * time.Second):
			t.Fatalf("healthy client got no line %d within 3s: stalled behind the stuck client", seq)
		}
	}
	pushEnded := time.Now()
	if worst > 500*time.Millisecond {
		t.Fatalf("healthy client waited %v for line %d behind the stuck client", worst, worstSeq)
	}
	t.Logf("healthy client: worst line latency %v", worst)

	// The stuck client was detached on overflow, long before the 10s write
	// deadline could have done it.
	deadline := time.Now().Add(2 * time.Second)
	for sess.ClientCount() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("stuck client still attached %v after the burst (clients=%d)", time.Since(pushEnded), sess.ClientCount())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if elapsed := time.Since(pushEnded); elapsed > 5*time.Second {
		t.Fatalf("stuck client cut off only after %v", elapsed)
	}

	// What reached the stuck client before the cut is an in-order prefix, and
	// then the socket is closed (not merely idle).
	var stuckSeqs []int
	stuck.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var msg session.ServerMsg
		err := stuck.ReadJSON(&msg)
		if err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				t.Fatalf("stuck client socket left open after overflow (read %d lines)", len(stuckSeqs))
			}
			break
		}
		stuckSeqs = append(stuckSeqs, outputSeqs(msg)...)
	}
	for i, seq := range stuckSeqs {
		if seq != i {
			t.Fatalf("stuck client line %d has seq %d; got %v", i, seq, stuckSeqs)
		}
	}
	if len(stuckSeqs) >= lines {
		t.Fatalf("stuck client got all %d lines; its buffers never filled", len(stuckSeqs))
	}
	t.Logf("stuck client: %d lines before the cut", len(stuckSeqs))

	// The stuck client reconnects and reloads the lines it missed from history.
	again := dialRestoreBegin(t, ts, s.apiToken, rec.ID)
	var restored []int
	for _, entries := range again.begin.Buffers {
		restored = append(restored, outputSeqs(session.ServerMsg{Entries: entries})...)
	}
	if len(restored) == 0 || restored[len(restored)-1] != lines-1 {
		t.Fatalf("reconnect restore ends at %v, want last line %d", tail(restored), lines-1)
	}
	for i := 1; i < len(restored); i++ {
		if restored[i] != restored[i-1]+1 {
			t.Fatalf("restore out of order around %d: %v", i, tail(restored))
		}
	}
	if got := sess.ClientCount(); got != 2 {
		t.Fatalf("clients after reconnect = %d, want 2", got)
	}

	// Both live clients get the next line.
	if _, err := fmt.Fprintf(mud, "seq %d %s\r\n", lines, payload); err != nil {
		t.Fatalf("mud write: %v", err)
	}
	for _, c := range []*websocket.Conn{healthy, again.conn} {
		got := nextOfType(t, c, "output")
		if seqs := outputSeqs(got); len(seqs) != 1 || seqs[0] != lines {
			t.Fatalf("live client got %v, want [%d]", seqs, lines)
		}
	}
}

type restoredConn struct {
	conn  *websocket.Conn
	begin session.ServerMsg
}

// dialRestoreBegin connects to a live session and reads its restore through
// restore_end, keeping the restore_begin snapshot.
func dialRestoreBegin(t *testing.T, ts *httptest.Server, token string, sessionID int64) restoredConn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=" + token + "&session_id=" + strconv.FormatInt(sessionID, 10)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	out := restoredConn{conn: conn}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		var msg session.ServerMsg
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("read restore: %v", err)
		}
		if msg.Type == "restore_begin" {
			out.begin = msg
		}
		if msg.Type == "restore_end" {
			return out
		}
	}
}

func tail(seqs []int) []int {
	if len(seqs) > 5 {
		return seqs[len(seqs)-5:]
	}
	return seqs
}

// A client that stops reading but keeps sending requests must not make the
// server do unbounded work for it. Before the outbox, a reply blocked the
// handler once the client's TCP window filled, so it stopped serving
// requests. Each attach runs a restore (DB reads and a restore_begin of up to
// hundreds of KB); queued replies must hold the handler back the same way.
func TestWebSocketNonReadingClientCannotPileUpRestores(t *testing.T) {
	s, sess := setupTestServer(t)
	// History worth ~60 KB per restore_begin, as a real session has, so the
	// socket buffers hold only a restore or two.
	line := strings.Repeat("history line ", 23) // ~300 bytes
	for i := 0; i < 200; i++ {
		text := fmt.Sprintf("%d %s", i, line)
		if _, err := s.store.AppendLogEntry(sess.SessionID(), "main", text, text); err != nil {
			t.Fatalf("AppendLogEntry: %v", err)
		}
	}
	var restores atomic.Int32
	s.restoreAfterCursorHook = func(*session.Session) error {
		restores.Add(1)
		return nil
	}

	ts := httptest.NewUnstartedServer(s.httpServer.Handler)
	ts.Listener = smallBufferListener{ts.Listener}
	ts.Start()
	t.Cleanup(ts.Close)

	dialer := websocket.Dialer{
		NetDial: func(network, addr string) (net.Conn, error) {
			c, err := net.Dial(network, addr)
			if err != nil {
				return nil, err
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(4096)
			}
			return c, nil
		},
	}
	sessionID := sess.SessionID()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?token=" + s.apiToken + "&session_id=" + strconv.FormatInt(sessionID, 10)
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		var msg session.ServerMsg
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("initial restore: %v", err)
		}
		if msg.Type == "restore_end" {
			break
		}
	}
	restores.Store(0)

	// From here on the client never reads, and asks for 300 restores.
	const attaches = 300
	go func() {
		frame := []byte(fmt.Sprintf(`{"method":"attach","sess_id":%d}`, sessionID))
		for i := 0; i < attaches; i++ {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
				return
			}
		}
	}()

	time.Sleep(1500 * time.Millisecond)
	served := restores.Load()
	time.Sleep(500 * time.Millisecond)
	if later := restores.Load(); later != served {
		t.Fatalf("restores still being served to a non-reading client: %d, then %d", served, later)
	}
	if served > 24 { // the backlog threshold and the socket buffers let a handful through
		t.Fatalf("served %d of %d restores to a client that reads nothing", served, attaches)
	}
	t.Logf("restores served to the non-reading client: %d of %d", served, attaches)

	// Hanging up ends the held-back handler promptly: cleanup is not wedged.
	conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	for sess.ClientCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("handler still attached 3s after the client hung up (clients=%d)", sess.ClientCount())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
