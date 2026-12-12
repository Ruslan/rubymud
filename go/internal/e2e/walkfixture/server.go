package walkfixture

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"rubymud/go/internal/mapper"
)

const (
	maxCommandBytes = 256
	readIdleTimeout = 10 * time.Minute
	writeTimeout    = 5 * time.Second
)

// TraceEntry is one line of the server's JSONL trace. Step is the fixture step
// the command played, or -1 for an unscripted command (the mapper's own scan,
// a demo's extra input). A server push has an empty Command.
type TraceEntry struct {
	Sequence     uint64 `json:"sequence"`
	ConnectionID uint64 `json:"connection_id"`
	Step         int    `json:"step"`
	Command      string `json:"command"`
	From         int    `json:"from"`
	To           int    `json:"to"`
	Moved        bool   `json:"moved"`
	AtUnixMilli  int64  `json:"at_unix_milli"`
	// Prompt is the prompt line (trailing space trimmed) that ends this
	// answer. mudhost runs the room detector on each line before it logs it,
	// so once mudhost's log holds this prompt (after the command was sent) it
	// has seen the whole answer.
	Prompt string `json:"prompt"`
}

// ServerOptions tune presentation timing only.
type ServerOptions struct {
	// PushDelay separates a step's answer from a following server push.
	PushDelay time.Duration
	// BoundaryLag holds a room block's trailing blank line back, the way the
	// live server's output arrives in two reads (see fiveroom.Options).
	BoundaryLag time.Duration
	// ControlDir, when set, holds a scripted server push until the driver
	// creates ControlDir/release-<step>, so a test can check the state between
	// two pushes that the log shows back to back.
	ControlDir string
	// PushOnScan sends a due server push the moment the client's `scan`
	// arrives, before answering it: the order in which a push already on the
	// wire meets the mapper's own scan (reproduces the swallowed-block defect).
	PushOnScan bool
}

// Server is a deterministic loopback MUD that plays one fixture per
// connection: scripted steps in order, and the walk's own graph for anything
// unscripted.
type Server struct {
	listener net.Listener
	trace    *os.File
	fixture  *Fixture
	options  ServerOptions
	world    replayWorld

	traceMu sync.Mutex
	connMu  sync.Mutex
	conns   map[net.Conn]struct{}

	nextConnection atomic.Uint64
	nextSequence   atomic.Uint64
	acceptWG       sync.WaitGroup
	connWG         sync.WaitGroup
	closeOnce      sync.Once
	closeErr       error
}

type replayWorld struct {
	rooms       map[int]Room
	transitions map[int]map[string]int
}

func newReplayWorld(f *Fixture) replayWorld {
	w := replayWorld{rooms: map[int]Room{}, transitions: map[int]map[string]int{}}
	for _, r := range f.Rooms {
		w.rooms[r.ID] = r
		w.transitions[r.ID] = map[string]int{}
	}
	cur := f.Start
	for _, s := range f.Steps {
		switch s.Kind {
		case StepMove:
			if _, seen := w.transitions[cur][s.Dir]; !seen {
				w.transitions[cur][s.Dir] = s.To
			}
			cur = s.To
		case StepLook, StepRelocate:
			cur = s.To
		}
	}
	return w
}

// Listen starts the server on a loopback address.
func Listen(addr, tracePath string, f *Fixture, options ServerOptions) (*Server, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		return nil, fmt.Errorf("listen address must be loopback host:port")
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	trace, err := os.Create(tracePath)
	if err != nil {
		listener.Close()
		return nil, err
	}
	s := &Server{listener: listener, trace: trace, fixture: f, options: options, world: newReplayWorld(f), conns: map[net.Conn]struct{}{}}
	s.acceptWG.Add(1)
	go s.acceptLoop()
	return s, nil
}

func (s *Server) Addr() net.Addr { return s.listener.Addr() }

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		listenerErr := s.listener.Close()
		s.acceptWG.Wait()
		s.connMu.Lock()
		for conn := range s.conns {
			_ = conn.Close()
		}
		s.connMu.Unlock()
		s.connWG.Wait()
		traceErr := s.trace.Close()
		if listenerErr != nil && !errors.Is(listenerErr, net.ErrClosed) {
			s.closeErr = listenerErr
		} else {
			s.closeErr = traceErr
		}
	})
	return s.closeErr
}

func (s *Server) acceptLoop() {
	defer s.acceptWG.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.connMu.Lock()
		s.conns[conn] = struct{}{}
		s.connMu.Unlock()
		s.connWG.Add(1)
		go s.handle(conn, s.nextConnection.Add(1))
	}
}

// session is one connection's walk.
type session struct {
	s       *Server
	conn    net.Conn
	id      uint64
	current int
	exits   string // exits the current room last showed
	cursor  int
	tick    int
	// answeredAt is when the server last finished an answer (push pacing).
	answeredAt time.Time
}

func (s *Server) handle(conn net.Conn, id uint64) {
	defer s.connWG.Done()
	defer func() {
		s.connMu.Lock()
		delete(s.conns, conn)
		s.connMu.Unlock()
		_ = conn.Close()
	}()
	ss := &session{s: s, conn: conn, id: id, current: s.fixture.Start}
	start := s.world.rooms[s.fixture.Start]
	ss.exits = start.Exits
	if err := ss.sendRoom(nil, start, start.Exits, false); err != nil {
		return
	}
	ss.answeredAt = time.Now()
	commands := make(chan string)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(commands)
		reader := bufio.NewReaderSize(conn, maxCommandBytes+16)
		for {
			command, err := readCommand(conn, reader)
			if err != nil {
				return
			}
			if command == "" {
				continue
			}
			select {
			case commands <- command:
			case <-done:
				return
			}
		}
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if index, due := ss.pushDue(); due {
			ss.cursor++
			if err := ss.play(index, ""); err != nil {
				return
			}
			ss.answeredAt = time.Now()
			continue
		}
		select {
		case command, ok := <-commands:
			if !ok {
				return
			}
			if err := ss.answer(command); err != nil {
				return
			}
			ss.answeredAt = time.Now()
		case <-tick.C:
		}
	}
}

func (ss *session) answer(command string) error {
	steps := ss.s.fixture.Steps
	if ss.cursor < len(steps) && steps[ss.cursor].Cmd != "" && strings.EqualFold(command, steps[ss.cursor].Cmd) {
		index := ss.cursor
		ss.cursor++
		return ss.play(index, command)
	}
	if ss.s.options.PushOnScan && strings.EqualFold(command, "scan") && ss.cursor < len(steps) && steps[ss.cursor].Cmd == "" {
		// The push was already on its way when the scan arrived.
		index := ss.cursor
		ss.cursor++
		if err := ss.play(index, ""); err != nil {
			return err
		}
	}
	return ss.unscripted(command)
}

// pushDue reports whether the next step is a server push that may fire now:
// with a control directory once the driver released it (a file named
// release-<step>), otherwise PushDelay after the last answer. Commands keep
// being answered while a push waits.
func (ss *session) pushDue() (int, bool) {
	steps := ss.s.fixture.Steps
	if ss.cursor >= len(steps) || steps[ss.cursor].Cmd != "" {
		return 0, false
	}
	if dir := ss.s.options.ControlDir; dir != "" {
		_, err := os.Stat(filepath.Join(dir, fmt.Sprintf("release-%d", ss.cursor)))
		return ss.cursor, err == nil
	}
	return ss.cursor, time.Since(ss.answeredAt) >= ss.s.options.PushDelay
}

func (ss *session) play(index int, command string) error {
	step := ss.s.fixture.Steps[index]
	from := ss.current
	entry := TraceEntry{Step: index, Command: command, From: from, To: from}
	switch step.Kind {
	case StepMove, StepLook, StepRelocate:
		room := ss.s.world.rooms[step.To]
		exits := step.ObservedExits(room)
		ss.current, ss.exits = step.To, exits
		entry.To, entry.Moved = step.To, step.Kind != StepLook
		if err := ss.appendTrace(entry); err != nil {
			return err
		}
		return ss.sendRoom(SayLines(step.Say), room, exits, step.Dark)
	case StepRefused:
		if err := ss.appendTrace(entry); err != nil {
			return err
		}
		return ss.sendLines(RefusalLine(step.Refuse))
	default:
		if err := ss.appendTrace(entry); err != nil {
			return err
		}
		return ss.sendLines(SayLines(step.Say)...)
	}
}

// unscripted answers from the walk's own graph: a known transition moves, an
// unknown direction is refused, a look reprints, scan lists known neighbours.
func (ss *session) unscripted(command string) error {
	from := ss.current
	entry := TraceEntry{Step: -1, Command: command, From: from, To: from}
	lower := strings.ToLower(strings.TrimSpace(command))
	if lower == "scan" {
		if err := ss.appendTrace(entry); err != nil {
			return err
		}
		return ss.sendScan()
	}
	if dir, ok := mapper.MoveDir(command); ok {
		to, known := ss.s.world.transitions[from][dir]
		if !known {
			if err := ss.appendTrace(entry); err != nil {
				return err
			}
			return ss.sendLines(RefusalLine(RefuseNoExit))
		}
		room := ss.s.world.rooms[to]
		ss.current, ss.exits = to, room.Exits
		entry.To, entry.Moved = to, true
		if err := ss.appendTrace(entry); err != nil {
			return err
		}
		return ss.sendRoom(nil, room, room.Exits, false)
	}
	if err := ss.appendTrace(entry); err != nil {
		return err
	}
	if fixtureVerbs[lower] && (lower == "см" || lower == "смотреть" || lower == "look") {
		return ss.sendRoom(nil, ss.s.world.rooms[from], ss.exits, false)
	}
	return ss.sendLines(UnknownCommandLine)
}

var scanPrefixes = []struct{ dir, prefix string }{
	{"N", "На севере:"}, {"E", "На востоке:"}, {"S", "На юге:"}, {"W", "На западе:"}, {"U", "Наверху:"}, {"D", "Внизу:"},
}

// ScanLine is one line of the replay server's scan answer.
func ScanLine(prefix, hint string) string { return prefix + " " + hint + "." }

// ScanPrefixes are the rmud scan direction prefixes (the profile's protocol).
func ScanPrefixes() []string {
	out := make([]string, 0, len(scanPrefixes))
	for _, p := range scanPrefixes {
		out = append(out, p.prefix)
	}
	return out
}

func (ss *session) sendScan() error {
	var lines []string
	for _, p := range scanPrefixes {
		if to, ok := ss.s.world.transitions[ss.current][p.dir]; ok {
			lines = append(lines, ScanLine(p.prefix, ss.s.world.rooms[to].Hint))
		}
	}
	return ss.write(strings.Join(append(lines, ""), "\r\n") + "\r\n" + ss.prompt())
}

func (ss *session) prompt() string {
	ss.tick++
	return RenderPrompt(ss.exits, ss.tick) + "\xff\xf9" // IAC GA ends the prompt line
}

func (ss *session) sendLines(lines ...string) error {
	return ss.write(strings.Join(lines, "\r\n") + "\r\n\r\n" + ss.prompt())
}

func (ss *session) sendRoom(say []string, room Room, exits string, dark bool) error {
	lines := append(append([]string(nil), say...), RenderRoom(room, exits, dark)...)
	if err := ss.write(strings.Join(lines, "\r\n") + "\r\n"); err != nil {
		return err
	}
	if lag := ss.s.options.BoundaryLag; lag > 0 {
		time.Sleep(lag)
	}
	return ss.write("\r\n" + ss.prompt())
}

func (ss *session) write(text string) error {
	if err := ss.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err := io.WriteString(ss.conn, text)
	return err
}

// appendTrace records an answer before it is written, with the prompt that
// will end it: every answer ends with exactly one prompt, built from the exits
// the session holds once the answer has moved it (set before this call).
func (ss *session) appendTrace(entry TraceEntry) error {
	entry.Prompt = strings.TrimRight(RenderPrompt(ss.exits, ss.tick+1), " ")
	return ss.s.appendTrace(ss.id, entry)
}

func (s *Server) appendTrace(connection uint64, entry TraceEntry) error {
	entry.Sequence = s.nextSequence.Add(1)
	entry.ConnectionID = connection
	entry.AtUnixMilli = time.Now().UnixMilli()
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	return json.NewEncoder(s.trace).Encode(entry)
}

func readCommand(conn net.Conn, reader *bufio.Reader) (string, error) {
	var command strings.Builder
	for {
		if err := conn.SetReadDeadline(time.Now().Add(readIdleTimeout)); err != nil {
			return "", err
		}
		b, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		if b == 255 {
			if err := discardTelnetSequence(reader); err != nil {
				return "", err
			}
			continue
		}
		switch b {
		case '\r':
			continue
		case '\n':
			if !utf8.ValidString(command.String()) {
				return "", fmt.Errorf("command is not valid UTF-8")
			}
			return strings.TrimSpace(command.String()), nil
		}
		if b < 32 {
			continue
		}
		if command.Len() >= maxCommandBytes {
			return "", fmt.Errorf("command exceeds %d bytes", maxCommandBytes)
		}
		command.WriteByte(b)
	}
}

func discardTelnetSequence(reader *bufio.Reader) error {
	command, err := reader.ReadByte()
	if err != nil {
		return err
	}
	switch command {
	case 251, 252, 253, 254: // WILL, WONT, DO, DONT
		_, err = reader.ReadByte()
		return err
	case 250: // SB ... IAC SE
		previousIAC := false
		for {
			b, readErr := reader.ReadByte()
			if readErr != nil {
				return readErr
			}
			if previousIAC && b == 240 {
				return nil
			}
			previousIAC = b == 255
		}
	default:
		return nil
	}
}
