package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
)

// DefaultOutboxLimit bounds one connection's queue of not-yet-written
// messages.
//
// It counts messages, not bytes. The MUD read loop sends one "output" message
// per socket read (a whole login screen or a burst of fight spam is one batch
// of entries), plus a few small ones per room move (command hints,
// room_position, map_recording_state, a scan, a map_walk step). By that count
// even a fast speedwalk through a busy zone is in the low hundreds of messages
// per second, and a restore is seven messages however large its history
// payload is (restore_begin carries the whole backlog as one message), so a
// big restore costs one slot rather than needing special handling. A writer
// that is not stuck drains far faster than that, and a stuck one is cut off by
// its write deadline (10s in the web server) anyway. 4096 therefore covers a
// write that crawls for most of that deadline at a few hundred messages a
// second before a client that would have recovered is cut off, while capping
// what a dead socket can pin in memory at 4096 encoded messages, typically a
// few megabytes (the queue grows on demand; nothing is preallocated).
const DefaultOutboxLimit = 4096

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
// When the queue is full the connection is cut off at once rather than
// waited for: the client reconnects and reloads recent history from the
// database. Send, Close and the writer may race freely; after the outbox has
// shut down Send just returns ErrOutboxClosed.
type Outbox struct {
	name      string
	limit     int
	encode    func(ServerMsg) ([]byte, error)
	write     func([]byte) error
	closeConn func()

	mu     sync.Mutex
	queue  [][]byte
	closed bool

	wake chan struct{} // capacity 1: "the queue may be non-empty"
	stop chan struct{} // closed once, on shutdown
	done chan struct{} // closed when the writer goroutine has returned
}

// NewOutbox starts the connection's writer goroutine. Call Close when the
// connection ends; the writer exits on its own after an overflow or a write
// error.
func NewOutbox(cfg OutboxConfig) *Outbox {
	o := &Outbox{
		name:      cfg.Name,
		limit:     cfg.Limit,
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
// with ErrOutboxFull when the queue overflowed (the connection is then
// closed). Its signature matches Session.AttachClient and Manager.AddListener.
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
	if len(o.queue) >= o.limit {
		o.mu.Unlock()
		o.shutdown(fmt.Errorf("%w: %d messages waiting", ErrOutboxFull, o.limit))
		return ErrOutboxFull
	}
	o.queue = append(o.queue, data)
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

// Len reports how many messages are waiting to be written.
func (o *Outbox) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.queue)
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
			data := o.queue[0]
			o.queue[0] = nil
			o.queue = o.queue[1:]
			o.mu.Unlock()

			if err := o.write(data); err != nil {
				o.shutdown(fmt.Errorf("write: %w", err))
				return
			}
		}
	}
}
