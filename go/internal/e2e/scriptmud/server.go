// Package scriptmud is the loopback test MUD of the scripting live E2E. The
// game side greets each connection and then stays silent: it never answers a
// command, so every line the client shows comes from the test. A loopback HTTP
// control side lets the test push arbitrary lines (ANSI allowed) to the
// connected client and read back every command line the client sent, exactly
// as received.
package scriptmud

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// Greeting is the first line of every connection: the client is attached
	// once it shows this line.
	Greeting       = "Welcome to the scripting test hall."
	maxLineBytes   = 4096
	maxPushBytes   = 1 << 20
	writeTimeout   = 5 * time.Second
	controlTimeout = 10 * time.Second
)

// Received is one command line as the client sent it: telnet sequences and
// the line terminator removed, nothing else touched.
type Received struct {
	Sequence   int    `json:"sequence"`
	Connection int    `json:"connection"`
	Line       string `json:"line"`
}

type Server struct {
	game    net.Listener
	control net.Listener
	http    *http.Server

	mu       sync.Mutex
	conns    map[int]net.Conn
	latest   int
	nextConn int
	received []Received
	// closed refuses connections accepted after Close took the open ones.
	closed bool

	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

// Listen starts the game listener and the control listener. Both must be
// loopback addresses.
func Listen(gameAddr, controlAddr string) (*Server, error) {
	for _, addr := range []string{gameAddr, controlAddr} {
		if err := requireLoopback(addr); err != nil {
			return nil, err
		}
	}
	game, err := net.Listen("tcp", gameAddr)
	if err != nil {
		return nil, err
	}
	control, err := net.Listen("tcp", controlAddr)
	if err != nil {
		game.Close()
		return nil, err
	}
	s := &Server{game: game, control: control, conns: make(map[int]net.Conn)}
	mux := http.NewServeMux()
	mux.HandleFunc("/push", s.handlePush)
	mux.HandleFunc("/received", s.handleReceived)
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: controlTimeout, ReadTimeout: controlTimeout, WriteTimeout: controlTimeout}
	s.wg.Add(2)
	go s.acceptLoop()
	go func() {
		defer s.wg.Done()
		_ = s.http.Serve(control)
	}()
	return s, nil
}

func requireLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost") {
		return fmt.Errorf("%q must be a loopback host:port", addr)
	}
	return nil
}

func (s *Server) GameAddr() *net.TCPAddr    { return s.game.Addr().(*net.TCPAddr) }
func (s *Server) ControlAddr() *net.TCPAddr { return s.control.Addr().(*net.TCPAddr) }

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		gameErr := s.game.Close()
		httpErr := s.http.Close()
		s.mu.Lock()
		s.closed = true
		for _, conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
		if gameErr != nil && !errors.Is(gameErr, net.ErrClosed) {
			s.closeErr = gameErr
		} else if httpErr != nil && !errors.Is(httpErr, net.ErrClosed) {
			s.closeErr = httpErr
		}
	})
	return s.closeErr
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.game.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.nextConn++
		id := s.nextConn
		s.conns[id] = conn
		s.latest = id
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serve(conn, id)
	}
}

func (s *Server) serve(conn net.Conn, id int) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, id)
		if s.latest == id {
			s.latest = 0
		}
		s.mu.Unlock()
		_ = conn.Close()
	}()
	if err := s.write(conn, []string{Greeting}); err != nil {
		return
	}
	reader := bufio.NewReaderSize(conn, maxLineBytes+16)
	for {
		line, err := readLine(reader)
		if err != nil {
			return
		}
		s.mu.Lock()
		s.received = append(s.received, Received{Sequence: len(s.received) + 1, Connection: id, Line: line})
		s.mu.Unlock()
	}
}

func (s *Server) write(conn net.Conn, lines []string) error {
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\r\n")
	}
	_, err := io.WriteString(conn, b.String())
	return err
}

// readLine returns one line without its CR LF terminator and without telnet
// negotiation; an escaped IAC IAC is a literal 0xFF byte, and every other byte
// is kept as sent.
func readLine(reader *bufio.Reader) (string, error) {
	var line []byte
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		switch b {
		case 255:
			literal, err := readTelnetSequence(reader)
			if err != nil {
				return "", err
			}
			if !literal {
				continue
			}
		case '\n':
			return strings.TrimSuffix(string(line), "\r"), nil
		}
		if len(line) >= maxLineBytes {
			return "", fmt.Errorf("line exceeds %d bytes", maxLineBytes)
		}
		line = append(line, b)
	}
}

// readTelnetSequence consumes the rest of a sequence after IAC. It reports
// true for IAC IAC, an escaped literal 0xFF data byte.
func readTelnetSequence(reader *bufio.Reader) (bool, error) {
	command, err := reader.ReadByte()
	if err != nil {
		return false, err
	}
	switch command {
	case 255: // IAC IAC
		return true, nil
	case 251, 252, 253, 254: // WILL, WONT, DO, DONT
		_, err = reader.ReadByte()
		return false, err
	case 250: // SB ... IAC SE
		previousIAC := false
		for {
			b, err := reader.ReadByte()
			if err != nil {
				return false, err
			}
			if previousIAC && b == 240 {
				return false, nil
			}
			previousIAC = b == 255 && !previousIAC
		}
	default:
		return false, nil
	}
}

// handlePush writes {"lines": [...]} to the newest live connection as one
// write, each line terminated by CR LF. 409 when no client is connected.
func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Lines []string `json:"lines"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxPushBytes)).Decode(&body); err != nil || len(body.Lines) == 0 {
		http.Error(w, "want {\"lines\": [...]}", http.StatusBadRequest)
		return
	}
	for _, line := range body.Lines {
		if strings.ContainsAny(line, "\r\n") {
			http.Error(w, "a line must not contain CR or LF", http.StatusBadRequest)
			return
		}
	}
	s.mu.Lock()
	id := s.latest
	conn := s.conns[id]
	s.mu.Unlock()
	if conn == nil {
		http.Error(w, "no client connected", http.StatusConflict)
		return
	}
	if err := s.write(conn, body.Lines); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]int{"connection": id})
}

// handleReceived lists every command line received after ?after=<sequence>
// and the number of live connections.
func (s *Server) handleReceived(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	after := 0
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			http.Error(w, "bad after", http.StatusBadRequest)
			return
		}
		after = n
	}
	s.mu.Lock()
	lines := []Received{}
	if after < len(s.received) {
		lines = append(lines, s.received[after:]...)
	}
	live := len(s.conns)
	s.mu.Unlock()
	writeJSON(w, map[string]any{"connections": live, "received": lines})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
