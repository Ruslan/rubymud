package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rubymud/go/internal/vm"
)

// stuckWriteTimeout plays the web server's per-write deadline for a stuck
// fake socket, shortened so a regression fails fast instead of hanging.
const stuckWriteTimeout = 2 * time.Second

// fakeSocket stands in for one client's WebSocket. With stuck set, every
// write blocks until the socket is closed or the write deadline passes, as on
// a phone whose TCP window is full; otherwise writes land in a buffered
// channel.
type fakeSocket struct {
	stuck     bool
	written   chan ServerMsg
	closed    chan struct{}
	closeOnce sync.Once
	closes    atomic.Int32
	writes    atomic.Int32
}

func newFakeSocket(stuck bool) *fakeSocket {
	return &fakeSocket{stuck: stuck, written: make(chan ServerMsg, 10000), closed: make(chan struct{})}
}

func (f *fakeSocket) Write(data []byte) error {
	f.writes.Add(1)
	if f.stuck {
		select {
		case <-f.closed:
			return errors.New("use of closed network connection")
		case <-time.After(stuckWriteTimeout):
			return errors.New("i/o timeout")
		}
	}
	select {
	case <-f.closed:
		return errors.New("use of closed network connection")
	default:
	}
	var msg ServerMsg
	if err := json.Unmarshal(data, &msg); err != nil {
		return err
	}
	f.written <- msg
	return nil
}

func (f *fakeSocket) Close() {
	f.closes.Add(1)
	f.closeOnce.Do(func() { close(f.closed) })
}

func (f *fakeSocket) outbox(t *testing.T, limit int) *Outbox {
	t.Helper()
	o := NewOutbox(OutboxConfig{Name: "fake", Limit: limit, Write: f.Write, CloseConn: f.Close})
	t.Cleanup(func() {
		o.Close()
		select {
		case <-o.Done():
		case <-time.After(2 * time.Second):
			t.Error("outbox writer goroutine did not exit")
		}
	})
	return o
}

// expectSeqs reads the echo texts "line N" from a fake socket and checks they
// are want, in order, each arriving within d.
func expectSeqs(t *testing.T, f *fakeSocket, from, to int, d time.Duration) {
	t.Helper()
	for want := from; want < to; want++ {
		select {
		case msg := <-f.written:
			if len(msg.Entries) != 1 || msg.Entries[0].Text != fmt.Sprintf("line %d", want) {
				t.Fatalf("got %+v, want line %d", msg.Entries, want)
			}
		case <-time.After(d):
			t.Fatalf("line %d did not arrive within %v", want, d)
		}
	}
}

func newClientsOnlySession() *Session {
	return &Session{sessionID: 1, clients: map[int]clientSink{}}
}

func TestBroadcastDoesNotWaitForAStuckClient(t *testing.T) {
	sess := newClientsOnlySession()
	stuck := newFakeSocket(true)
	healthy := newFakeSocket(false)
	sess.AttachClient("stuck", stuck.outbox(t, 0).Send)
	sess.AttachClient("healthy", healthy.outbox(t, 0).Send)

	const n = 200
	started := time.Now()
	for i := 0; i < n; i++ {
		sess.BroadcastEcho(fmt.Sprintf("line %d", i))
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("%d broadcasts took %v with one client stuck", n, elapsed)
	}
	expectSeqs(t, healthy, 0, n, time.Second)
	if got := sess.ClientCount(); got != 2 {
		t.Fatalf("clients = %d; a stuck client under the bound must stay attached", got)
	}
}

func TestBroadcastCutsOffAClientWhoseQueueOverflows(t *testing.T) {
	sess := newClientsOnlySession()
	stuck := newFakeSocket(true)
	healthy := newFakeSocket(false)
	stuckOut := stuck.outbox(t, 8)
	sess.AttachClient("stuck", stuckOut.Send)
	sess.AttachClient("healthy", healthy.outbox(t, 0).Send)

	const n = 50
	started := time.Now()
	for i := 0; i < n; i++ {
		sess.BroadcastEcho(fmt.Sprintf("line %d", i))
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("%d broadcasts took %v", n, elapsed)
	}
	if got := sess.ClientCount(); got != 1 {
		t.Fatalf("clients = %d, want the overflowing one detached", got)
	}
	select {
	case <-stuck.closed:
	default:
		t.Fatal("overflowing client's socket not closed")
	}
	select {
	case <-stuckOut.Done():
	case <-time.After(time.Second):
		t.Fatal("overflowing client's writer did not exit")
	}
	if got := stuck.closes.Load(); got != 1 {
		t.Fatalf("socket closed %d times, want 1", got)
	}
	if err := stuckOut.Send(ServerMsg{Type: "status"}); !errors.Is(err, ErrOutboxClosed) {
		t.Fatalf("Send after overflow = %v, want ErrOutboxClosed", err)
	}
	expectSeqs(t, healthy, 0, n, time.Second)
}

// The MUD read loop itself keeps going while a client is stuck: every line
// reaches the healthy client as it arrives.
func TestReadLoopKeepsDeliveringWhileAClientIsStuck(t *testing.T) {
	store := newTestStore(t)
	if err := store.EnsureSessionProfiles(1, "TestSession"); err != nil {
		t.Fatalf("EnsureSessionProfiles: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	mudConns := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			mudConns <- c
		}
	}()
	v := vm.New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	sess, err := New(1, ln.Addr().String(), store, v, "", false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer sess.Close()
	mud := <-mudConns
	defer mud.Close()

	stuck := newFakeSocket(true)
	healthy := newFakeSocket(false)
	sess.AttachClient("stuck", stuck.outbox(t, 0).Send)
	sess.AttachClient("healthy", healthy.outbox(t, 0).Send)
	go sess.RunReadLoop()

	for i := 0; i < 20; i++ {
		sent := time.Now()
		if _, err := fmt.Fprintf(mud, "mud line %d\r\n", i); err != nil {
			t.Fatalf("mud write: %v", err)
		}
		want := fmt.Sprintf("mud line %d", i)
	wait:
		for {
			select {
			case msg := <-healthy.written:
				for _, e := range msg.Entries {
					if strings.Contains(e.Text, want) {
						break wait
					}
				}
			case <-time.After(time.Second):
				t.Fatalf("%q not delivered within 1s while another client is stuck", want)
			}
		}
		if d := time.Since(sent); d > 500*time.Millisecond {
			t.Fatalf("%q took %v", want, d)
		}
	}
	if stuck.writes.Load() == 0 {
		t.Fatal("stuck client's writer never started a write; the test proves nothing")
	}
}

func TestOutboxKeepsOrderAcrossConcurrentProducers(t *testing.T) {
	sock := newFakeSocket(false)
	o := sock.outbox(t, 0)
	const producers, each = 4, 250
	var wg sync.WaitGroup
	for p := 0; p < producers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if err := o.Send(ServerMsg{Type: "output", Entries: []ClientLogEntry{{Text: fmt.Sprintf("%d:%d", p, i)}}}); err != nil {
					t.Errorf("Send: %v", err)
					return
				}
			}
		}(p)
	}
	wg.Wait()
	next := make([]int, producers)
	for k := 0; k < producers*each; k++ {
		select {
		case msg := <-sock.written:
			var p, i int
			fmt.Sscanf(msg.Entries[0].Text, "%d:%d", &p, &i)
			if i != next[p] {
				t.Fatalf("producer %d: got %d, want %d", p, i, next[p])
			}
			next[p]++
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of %d messages written", k, producers*each)
		}
	}
}

func TestOutboxWriteErrorClosesConnectionOnce(t *testing.T) {
	var closes atomic.Int32
	o := NewOutbox(OutboxConfig{
		Name:      "broken",
		Write:     func([]byte) error { return errors.New("broken pipe") },
		CloseConn: func() { closes.Add(1) },
	})
	if err := o.Send(ServerMsg{Type: "status"}); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	select {
	case <-o.Done():
	case <-time.After(time.Second):
		t.Fatal("writer did not exit after a write error")
	}
	o.Close()
	o.Close()
	if got := closes.Load(); got != 1 {
		t.Fatalf("CloseConn called %d times, want 1", got)
	}
	if err := o.Send(ServerMsg{Type: "status"}); !errors.Is(err, ErrOutboxClosed) {
		t.Fatalf("Send after write error = %v, want ErrOutboxClosed", err)
	}
}

// Broadcasts race a disconnect: sends, detaches and closes interleave freely
// without a panic, a leaked writer or a second close of the socket.
func TestOutboxSendRacesCloseAndDetach(t *testing.T) {
	for round := 0; round < 50; round++ {
		sess := newClientsOnlySession()
		sock := newFakeSocket(round%2 == 0)
		o := NewOutbox(OutboxConfig{Name: "racer", Limit: 16, Write: sock.Write, CloseConn: sock.Close})
		id := sess.AttachClient("racer", o.Send)

		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 100; i++ {
					sess.BroadcastEcho("x")
				}
			}()
		}
		wg.Add(2)
		go func() { defer wg.Done(); sess.DetachClient(id) }()
		go func() { defer wg.Done(); o.Close() }()
		wg.Wait()
		o.Close()
		select {
		case <-o.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("writer leaked after close")
		}
		if got := sock.closes.Load(); got != 1 {
			t.Fatalf("socket closed %d times, want 1", got)
		}
	}
}

// waitWriting waits until the fake socket's writer has taken n messages, so
// what is sent next queues behind them.
func waitWriting(t *testing.T, f *fakeSocket, n int32) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for f.writes.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("writer took %d messages, want %d", f.writes.Load(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func textMsg(n int) ServerMsg {
	return ServerMsg{Type: "output", Entries: []ClientLogEntry{{Text: strings.Repeat("x", n)}}}
}

// A client slow enough to stay under the message count can still pin a lot
// of memory with big output batches; the byte bound cuts it off too.
func TestOutboxByteBoundCutsClientOff(t *testing.T) {
	sock := newFakeSocket(true)
	o := NewOutbox(OutboxConfig{Name: "bytes", MaxBytes: 1000, Write: sock.Write, CloseConn: sock.Close})
	t.Cleanup(o.Close)

	// A single message over the bound is fine when nothing else waits.
	if err := o.Send(textMsg(1500)); err != nil {
		t.Fatalf("oversize first message: %v", err)
	}
	waitWriting(t, sock, 1) // now being written, not counted
	if err := o.Send(textMsg(1500)); err != nil {
		t.Fatalf("oversize message onto an empty queue: %v", err)
	}
	if msgs, bytes := o.Backlog(); msgs != 1 || bytes < 1500 {
		t.Fatalf("backlog = %d messages, %d bytes", msgs, bytes)
	}
	if err := o.Send(textMsg(10)); !errors.Is(err, ErrOutboxFull) {
		t.Fatalf("Send past the byte bound = %v, want ErrOutboxFull", err)
	}
	select {
	case <-o.Done():
	case <-time.After(time.Second):
		t.Fatal("writer did not exit after the byte overflow")
	}
	if got := sock.closes.Load(); got != 1 {
		t.Fatalf("socket closed %d times, want 1", got)
	}
}

// A client that drains, but ever further behind, is cut off once the oldest
// waiting message is too old: it would only be shown stale output.
func TestOutboxAgeBoundCutsClientOff(t *testing.T) {
	sock := newFakeSocket(true)
	o := NewOutbox(OutboxConfig{Name: "age", MaxAge: 30 * time.Second, Write: sock.Write, CloseConn: sock.Close})
	t.Cleanup(o.Close)
	base := time.Now()
	var offset atomic.Int64
	o.now = func() time.Time { return base.Add(time.Duration(offset.Load())) }

	if err := o.Send(textMsg(10)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	waitWriting(t, sock, 1)
	if err := o.Send(textMsg(10)); err != nil { // queued at base
		t.Fatalf("Send: %v", err)
	}
	offset.Store(int64(29 * time.Second))
	if err := o.Send(textMsg(10)); err != nil {
		t.Fatalf("Send with the oldest 29s old: %v", err)
	}
	offset.Store(int64(31 * time.Second))
	if err := o.Send(textMsg(10)); !errors.Is(err, ErrOutboxFull) {
		t.Fatalf("Send with the oldest 31s old = %v, want ErrOutboxFull", err)
	}
	if got := sock.closes.Load(); got != 1 {
		t.Fatalf("socket closed %d times, want 1", got)
	}
}

func TestOutboxWaitBelow(t *testing.T) {
	t.Run("returns once the writer drains", func(t *testing.T) {
		release := make(chan struct{})
		o := NewOutbox(OutboxConfig{Name: "gated", Write: func([]byte) error {
			<-release
			return nil
		}})
		t.Cleanup(func() { close(release); o.Close() })
		for i := 0; i < 6; i++ {
			if err := o.Send(textMsg(10)); err != nil {
				t.Fatalf("Send: %v", err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- o.WaitBelow(2, 1<<20, 5*time.Second) }()
		select {
		case err := <-done:
			t.Fatalf("WaitBelow returned %v with the backlog above the threshold", err)
		case <-time.After(50 * time.Millisecond):
		}
		for i := 0; i < 3; i++ {
			release <- struct{}{}
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("WaitBelow = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("WaitBelow still waiting after the backlog drained")
		}
		if msgs, _ := o.Backlog(); msgs > 2 {
			t.Fatalf("backlog %d after WaitBelow(2)", msgs)
		}
	})

	t.Run("ends at once when the connection ends", func(t *testing.T) {
		sock := newFakeSocket(true)
		o := sock.outbox(t, 0)
		for i := 0; i < 3; i++ {
			_ = o.Send(textMsg(10))
		}
		done := make(chan error, 1)
		go func() { done <- o.WaitBelow(0, 0, time.Minute) }()
		time.Sleep(20 * time.Millisecond)
		o.Close()
		select {
		case err := <-done:
			if !errors.Is(err, ErrOutboxClosed) {
				t.Fatalf("WaitBelow after Close = %v, want ErrOutboxClosed", err)
			}
		case <-time.After(time.Second):
			t.Fatal("WaitBelow wedged after Close")
		}
	})

	t.Run("cuts the client off when it never drains", func(t *testing.T) {
		sock := newFakeSocket(true)
		o := sock.outbox(t, 0)
		for i := 0; i < 3; i++ {
			_ = o.Send(textMsg(10))
		}
		if err := o.WaitBelow(0, 0, 100*time.Millisecond); !errors.Is(err, ErrOutboxFull) {
			t.Fatalf("WaitBelow = %v, want ErrOutboxFull", err)
		}
		select {
		case <-sock.closed:
		default:
			t.Fatal("socket left open after the wait gave up")
		}
	})
}
