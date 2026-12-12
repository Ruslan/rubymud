package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

// The outbox bounds what one connection may leave unwritten three ways: by
// message count, by encoded bytes and by the age of the oldest waiting
// message. Crossing any of them cuts the client off; it reconnects and reloads
// recent history from the database, which beats showing it output minutes
// late. The message the writer is busy with is not counted: it is bounded by
// the write deadline (10s in the web server) instead.

// DefaultOutboxLimit is the most messages that may wait.
//
// The MUD read loop sends one "output" message per socket read (a whole login
// screen or a burst of fight spam is one batch of entries), plus a few small
// ones per room move (command hints, room_position, map_recording_state, a
// scan, a map_walk step). By that count even a fast speedwalk through a busy
// zone is in the low hundreds of messages per second, and a restore is seven
// messages however large its history payload is (restore_begin carries the
// whole backlog as one message). A writer that is not stuck drains far faster
// than that. 4096 covers a write that crawls for most of its deadline at a few
// hundred messages a second; the byte and age bounds below are what limit a
// client that is slow but still alive.
const DefaultOutboxLimit = 4096

// DefaultOutboxMaxBytes is the most encoded bytes that may wait.
//
// One output message can be up to the read loop's 100 KB read buffer plus its
// JSON and ANSI overhead, and restore_begin carries up to 500 lines per buffer
// plus 500 history entries, typically a few hundred KB. 16 MiB holds a large
// restore_begin plus a long burst of full-size output batches queued behind
// it, so a normal client never comes near it, while a dead or crawling socket
// can pin at most that much (the queue grows on demand; nothing is
// preallocated). A single message larger than the bound is still accepted
// when nothing else is waiting, so an unusually big restore never cuts a
// healthy client off by itself.
const DefaultOutboxMaxBytes = 16 << 20

// DefaultOutboxMaxAge is how long the oldest message may wait before a new
// Send gives up on the client.
//
// A message waits behind at most the writes ahead of it, and each write is cut
// at the 10s write deadline. The slowest normal case is a restore on a slow
// phone link: restore_begin takes up to that deadline, and what queued behind
// it goes out right after, well inside 30s. Thirty seconds therefore means
// the client has been behind for three whole write deadlines in a row, and
// whatever it would still be shown is stale; reconnecting and restoring is
// faster.
const DefaultOutboxMaxAge = 30 * time.Second

var (
	// ErrOutboxFull is returned by Send when the connection fell too far
	// behind; the connection has been closed.
	ErrOutboxFull = errors.New("client outbox full")
	// ErrOutboxClosed is returned by Send once the connection has ended.
	ErrOutboxClosed = errors.New("client outbox closed")
)

// OutboxConfig wires an Outbox to one client connection.
type OutboxConfig struct {
	// Name identifies the client in logs (e.g. its remote address).
	Name string
	// Limit is the most messages that may wait to be written; 0 means
	// DefaultOutboxLimit.
	Limit int
	// MaxBytes is the most encoded bytes that may wait; 0 means
	// DefaultOutboxMaxBytes.
	MaxBytes int
	// MaxAge is how long the oldest waiting message may have waited when
	// another is sent; 0 means DefaultOutboxMaxAge.
	MaxAge time.Duration
	// Encode turns a message into the frame payload. It runs on the sender's
	// goroutine, so the queue holds a snapshot and the caller may reuse the
	// message's slices and maps afterwards. nil means json.Marshal.
	Encode func(ServerMsg) ([]byte, error)
	// Write sends one payload to the socket. Only the outbox's writer
	// goroutine calls it, never concurrently; it should apply its own write
	// deadline.
	Write func([]byte) error
	// CloseConn closes the socket. It is called at most once: on overflow, on
	// a write or encode error, or from Close. It must not block (closing a
	// net.Conn or a gorilla websocket.Conn does not), because an overflow
	// calls it on the broadcasting goroutine; it is what unblocks a Write
	// stuck on a full TCP window.
	CloseConn func()
}

// An Outbox owns every write to one client connection. Send only appends to a
// bounded queue and wakes the connection's single writer goroutine, so a slow
// or asleep client never holds up the MUD read loop, the other clients, or
// whatever goroutine produced the message. Everything sent to a connection
// goes through its one Outbox, so the connection sees messages in exactly the
// order Send accepted them.
//
// When the queue is over its message, byte or age bound the connection is
// cut off at once rather than waited for: the client reconnects and reloads
// recent history from the database. Send, Close and the writer may race
// freely; after the outbox has shut down Send just returns ErrOutboxClosed.
type Outbox struct {
	name      string
	limit     int
	maxBytes  int
	maxAge    time.Duration
	encode    func(ServerMsg) ([]byte, error)
	write     func([]byte) error
	closeConn func()
	now       func() time.Time // time.Now; tests move it

	mu          sync.Mutex
	queue       []outboxItem
	queuedBytes int
	closed      bool
	// progress, when not nil, is closed (and cleared) the next time the
	// writer takes a message or the outbox shuts down; WaitBelow sleeps on it.
	progress chan struct{}

	wake chan struct{} // capacity 1: "the queue may be non-empty"
	stop chan struct{} // closed once, on shutdown
	done chan struct{} // closed when the writer goroutine has returned
}

type outboxItem struct {
	data     []byte
	queuedAt time.Time
}

// NewOutbox starts the connection's writer goroutine. Call Close when the
// connection ends; the writer exits on its own after an overflow or a write
// error.
func NewOutbox(cfg OutboxConfig) *Outbox {
	o := &Outbox{
		name:      cfg.Name,
		limit:     cfg.Limit,
		maxBytes:  cfg.MaxBytes,
		maxAge:    cfg.MaxAge,
		now:       time.Now,
		encode:    cfg.Encode,
		write:     cfg.Write,
		closeConn: cfg.CloseConn,
		wake:      make(chan struct{}, 1),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	if o.limit <= 0 {
		o.limit = DefaultOutboxLimit
	}
	if o.maxBytes <= 0 {
		o.maxBytes = DefaultOutboxMaxBytes
	}
	if o.maxAge <= 0 {
		o.maxAge = DefaultOutboxMaxAge
	}
	if o.encode == nil {
		o.encode = func(msg ServerMsg) ([]byte, error) { return json.Marshal(msg) }
	}
	if o.closeConn == nil {
		o.closeConn = func() {}
	}
	go o.run()
	return o
}

// Send queues msg for the writer and returns at once; it never waits on the
// socket. It fails with ErrOutboxClosed once the outbox has shut down, and
// with ErrOutboxFull when the client is too far behind by any of the bounds
// (the connection is then closed). Its signature matches
// Session.AttachClient and Manager.AddListener.
func (o *Outbox) Send(msg ServerMsg) error {
	o.mu.Lock()
	closed := o.closed
	o.mu.Unlock()
	if closed {
		return ErrOutboxClosed
	}

	data, err := o.encode(msg)
	if err != nil {
		err = fmt.Errorf("encode %q: %w", msg.Type, err)
		o.shutdown(err)
		return err
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return ErrOutboxClosed
	}
	now := o.now()
	var behind error
	switch {
	case len(o.queue) >= o.limit:
		behind = fmt.Errorf("%w: %d messages waiting", ErrOutboxFull, len(o.queue))
	case len(o.queue) > 0 && o.queuedBytes+len(data) > o.maxBytes:
		behind = fmt.Errorf("%w: %d bytes waiting, %d more would pass the %d byte bound", ErrOutboxFull, o.queuedBytes, len(data), o.maxBytes)
	case len(o.queue) > 0 && now.Sub(o.queue[0].queuedAt) > o.maxAge:
		behind = fmt.Errorf("%w: oldest of %d messages has waited %v", ErrOutboxFull, len(o.queue), now.Sub(o.queue[0].queuedAt).Round(time.Millisecond))
	}
	if behind != nil {
		o.mu.Unlock()
		o.shutdown(behind)
		return ErrOutboxFull
	}
	o.queue = append(o.queue, outboxItem{data: data, queuedAt: now})
	o.queuedBytes += len(data)
	o.mu.Unlock()

	select {
	case o.wake <- struct{}{}:
	default: // the writer already has a pending wake-up
	}
	return nil
}

// Close stops the writer and closes the connection, dropping anything still
// queued. It is safe to call more than once and concurrently with Send.
func (o *Outbox) Close() {
	o.shutdown(nil)
}

// Done is closed once the writer goroutine has returned.
func (o *Outbox) Done() <-chan struct{} {
	return o.done
}

// Backlog reports how many messages, and how many encoded bytes, are waiting
// to be written (not counting the one being written).
func (o *Outbox) Backlog() (messages, bytes int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.queue), o.queuedBytes
}

// WaitBelow blocks until at most maxMessages messages and maxBytes bytes are
// waiting. A request handler calls it before serving the client's next
// request, so a client that stops reading stops getting work done for it, as
// when its replies were written on the handler's own goroutine. It returns
// ErrOutboxClosed as soon as the outbox shuts down (hang-up, write error or
// deadline, overflow, Close), so it never holds up the connection's cleanup.
// If the backlog has not dropped within maxWait the client is cut off and
// ErrOutboxFull is returned.
func (o *Outbox) WaitBelow(maxMessages, maxBytes int, maxWait time.Duration) error {
	var timeout <-chan time.Time
	for {
		o.mu.Lock()
		if o.closed {
			o.mu.Unlock()
			return ErrOutboxClosed
		}
		if len(o.queue) <= maxMessages && o.queuedBytes <= maxBytes {
			o.mu.Unlock()
			return nil
		}
		if o.progress == nil {
			o.progress = make(chan struct{})
		}
		progress := o.progress
		o.mu.Unlock()

		if timeout == nil {
			timer := time.NewTimer(maxWait)
			defer timer.Stop()
			timeout = timer.C
		}
		select {
		case <-progress:
		case <-timeout:
			o.shutdown(fmt.Errorf("%w: backlog not drained within %v", ErrOutboxFull, maxWait))
			return ErrOutboxFull
		}
	}
}

// wakeWaitersLocked releases WaitBelow callers; o.mu must be held.
func (o *Outbox) wakeWaitersLocked() {
	if o.progress != nil {
		close(o.progress)
		o.progress = nil
	}
}

// shutdown marks the outbox closed, drops the queue, stops the writer and
// closes the connection. Only the first call does anything; a non-nil reason
// is logged then, so a client is reported once however many sends fail.
func (o *Outbox) shutdown(reason error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.closed = true
	o.queue = nil
	o.queuedBytes = 0
	o.wakeWaitersLocked()
	o.mu.Unlock()

	if reason != nil {
		log.Printf("client %s cut off: %v", o.name, reason)
	}
	close(o.stop)
	o.closeConn()
}

func (o *Outbox) run() {
	defer close(o.done)
	for {
		select {
		case <-o.stop:
			return
		case <-o.wake:
		}
		for {
			o.mu.Lock()
			if o.closed {
				o.mu.Unlock()
				return
			}
			if len(o.queue) == 0 {
				o.queue = nil // let a burst's backing array go
				o.mu.Unlock()
				break
			}
			data := o.queue[0].data
			o.queue[0] = outboxItem{}
			o.queue = o.queue[1:]
			o.queuedBytes -= len(data)
			o.wakeWaitersLocked()
			o.mu.Unlock()

			if err := o.write(data); err != nil {
				o.shutdown(fmt.Errorf("write: %w", err))
				return
			}
		}
	}
}
