package session

import (
	"errors"
	"io"
	"log"
	"strings"
	"time"

	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

var errMapWalkManualBarrier = errors.New("map walk is stopping; retry movement after confirmation")

// IsMapWalkManualBarrier distinguishes the expected movement drain response
// from a transport failure. WebSocket callers keep the connection alive so the
// client can receive the subsequent stopped map-walk event and retry.
func IsMapWalkManualBarrier(err error) bool {
	return errors.Is(err, errMapWalkManualBarrier)
}

// dtLineBatch is one input line's (or one incoming line's trigger actions')
// commands as the death-trap guard sees them: after a refused step, the rest of
// the batch's movement commands are dropped as well, and one notice says so.
type dtLineBatch struct {
	refused int
	dropped int
}

func (b *dtLineBatch) finish(s *Session) {
	if b.dropped > 0 {
		s.noticeRestDropped(b.dropped)
	}
}

func (s *Session) sendTriggerCommand(cmd string, entryID int64, buffer string) error {
	batch := &dtLineBatch{}
	err := s.sendTriggerCommandInBatch(batch, cmd, entryID, buffer)
	batch.finish(s)
	return err
}

func (s *Session) sendTriggerCommandInBatch(batch *dtLineBatch, cmd string, entryID int64, buffer string) error {
	dir, manualMove := s.moveDir(cmd)
	passage := !manualMove && s.mayBePassage(cmd)
	if (manualMove || passage) && batch.refused > 0 {
		batch.dropped++
		return nil
	}
	log.Printf("trigger sending command: %q (entry=%d, buffer=%s)", cmd, entryID, buffer)
	if manualMove || passage {
		// A step into a known death trap is not written (map_deathtrap.go).
		verdict, err := s.reserveMove(dir, cmd)
		if err != nil {
			return err
		}
		switch verdict {
		case moveRefused:
			batch.refused++
			return nil
		case moveNotPassage:
			passage = false
		}
	}
	if err := s.store.AppendHistoryEntry(s.sessionID, "trigger", cmd); err != nil {
		log.Printf("append history entry failed: %v", err)
	}
	// Add visual hint to the log entry that triggered this
	if err := s.store.AppendCommandOverlay(entryID, cmd); err != nil {
		log.Printf("append command overlay failed: %v", err)
	}
	// Broadcast hint to clients immediately with correct context
	s.broadcastCommandHint(cmd, entryID, buffer)

	if manualMove {
		return s.commitManualMapMove(cmd, dir, "trigger")
	}
	payload := []byte(cmd + "\n")
	n, err := s.writeCommandPayload(payload)
	if err == nil && n != len(payload) {
		err = io.ErrShortWrite
	}
	if passage {
		s.finishPassageMove(err == nil)
	}
	if err == nil {
		// Mapper: detect a movement direction only after the command actually
		// reached the MUD, covering trigger/alias/speedwalk-sent moves (already
		// alias/VM-expanded). Queuing before a failed write would leave an unsent
		// direction in the FIFO and mis-reconcile the next room event.
		s.observeOutgoingMove(cmd, "trigger")
	}
	return err
}

func (s *Session) SendCommand(command string, source string) error {
	_, err := s.SendCommandWithTrace(command, source)
	return err
}

func (s *Session) SendCommandWithTrace(command string, source string) ([]string, error) {
	sent, _, err := s.sendCommandWithTrace(command, source, false)
	return sent, err
}

// SendMCPCommand is the trusted MCP boundary. A browser-provided source string
// must not opt into public MCP command hints, so the capability is an explicit
// method call from the authenticated MCP handler rather than source == "mcp".
func (s *Session) SendMCPCommand(command string) error {
	_, err := s.SendMCPCommandReport(command)
	return err
}

// MCPSendReport says what of an MCP command line reached the MUD.
type MCPSendReport struct {
	Sent []string
	// Refused counts the movement commands the death-trap guard did not send:
	// the refused one and the rest of the line's.
	Refused int
}

// SendMCPCommandReport is SendMCPCommand with the outcome, so the agent is not
// told "sent" about a step the death-trap guard refused.
func (s *Session) SendMCPCommandReport(command string) (MCPSendReport, error) {
	sent, refused, err := s.sendCommandWithTrace(command, "mcp", true)
	return MCPSendReport{Sent: sent, Refused: refused}, err
}

func (s *Session) sendCommandWithTrace(command string, source string, publishMCP bool) (sent []string, refused int, err error) {
	batch := &dtLineBatch{}
	defer func() {
		refused = batch.refused + batch.dropped
		batch.finish(s)
	}()
	sent, err = s.sendCommandLine(command, source, publishMCP, batch)
	return sent, 0, err
}

func (s *Session) sendCommandLine(command string, source string, publishMCP bool, batch *dtLineBatch) ([]string, error) {
	if source == "" {
		source = "input"
	}

	originalCommand := strings.TrimSpace(command)

	// Special case: empty enter from user input sends just a newline
	if command == "" && source == "input" {
		_, err := s.writeCommandPayload([]byte("\n"))
		return nil, err
	}

	directManualMove := false
	if _, directManualMove = s.moveDir(originalCommand); source == "input" && originalCommand != "" && !directManualMove {
		if err := s.store.AppendHistoryEntry(s.sessionID, "input", originalCommand); err != nil {
			log.Printf("append history entry failed: %v", err)
		}
	}

	results := s.vm.ProcessInputDetailed(command)
	shouldBroadcastVariables := hasVariableChange(results)
	type echoMsg struct {
		Text         string
		TargetBuffer string
	}
	echoMessages := make([]echoMsg, 0)
	// outgoing keeps the order of MUD commands and #dtallow requests: the
	// permission applies to the next STEP after it, so "#dtallow;n" arms before
	// the n and "n;#dtallow;n" arms only for the second one.
	type outgoing struct {
		text    string
		dtAllow bool
	}
	commands := make([]outgoing, 0)
	canonicalCommands := make([]string, 0)
	for _, r := range results {
		if r.IsInternal && (source != "input" || (r.Depth > 0 && !r.ShowOnInput)) {
			continue
		}
		switch r.Kind {
		case vm.ResultEcho:
			echoMessages = append(echoMessages, echoMsg{Text: r.Text, TargetBuffer: r.TargetBuffer})
		case vm.ResultExec, vm.ResultWebFetch:
			for _, line := range s.runLocalResult(r) {
				echoMessages = append(echoMessages, echoMsg{Text: line, TargetBuffer: r.TargetBuffer})
			}
		case vm.ResultMapAllowDT:
			commands = append(commands, outgoing{text: r.Text, dtAllow: true})
		default:
			commands = append(commands, outgoing{text: r.Text})
		}
	}

	for _, msg := range echoMessages {
		buf := msg.TargetBuffer
		if buf == "" {
			buf = "main"
		}
		plain := stripANSI(msg.Text)
		id, err := s.store.AppendLogEntry(s.sessionID, buf, msg.Text, plain)
		if err == nil {
			entry := storage.LogEntry{ID: id, Buffer: buf, RawText: msg.Text, PlainText: plain}
			s.broadcastEntryWithText(entry, s.vm.ApplyHighlights(msg.Text))
		} else {
			log.Printf("failed to save echo: %v", err)
		}
	}

	for _, item := range commands {
		if item.dtAllow {
			s.runDTAllowResult(item.text, source, publishMCP)
			continue
		}
		cmd := strings.TrimSpace(item.text)
		if cmd == "" {
			continue
		}

		dir, manualMove := s.moveDir(cmd)
		passage := !manualMove && s.mayBePassage(cmd)
		// After a refused step the rest of the line's movement commands are
		// dropped too (one notice at the end); its other commands still run.
		if (manualMove || passage) && batch.refused > 0 {
			batch.dropped++
			continue
		}
		if manualMove || passage {
			// A step into a known death trap is refused with a local notice and
			// nothing reaches the MUD (map_deathtrap.go).
			verdict, err := s.reserveMove(dir, cmd)
			if err != nil {
				return canonicalCommands, err
			}
			switch verdict {
			case moveRefused:
				batch.refused++
				continue
			case moveNotPassage:
				passage = false
			}
		}

		historyKind := source
		if source == "input" {
			historyKind = "expanded"
		}

		log.Printf("sending command to MUD: %q (source=%s)", cmd, source)
		if directManualMove {
			if err := s.store.AppendHistoryEntry(s.sessionID, "input", originalCommand); err != nil {
				log.Printf("append history entry failed: %v", err)
			}
			directManualMove = false
		}
		if err := s.store.AppendHistoryEntry(s.sessionID, historyKind, cmd); err != nil {
			log.Printf("append history entry failed: %v", err)
		}
		var hintEntryID int64
		var hintBuffer string
		// Skip command_hint overlays for connect-sourced (session-init/auto-login)
		// commands so auto-login credentials stay out of command_hint overlays —
		// and therefore out of the colored-HTML log export, which reads those
		// overlays (see docs/dev/planned/html-log-export.md security note).
		if source != "connect" {
			if publishMCP {
				if anchor, err := s.store.LatestCommandHintAnchor(s.sessionID); err != nil {
					log.Printf("capture MCP command hint anchor failed: %v", err)
				} else {
					hintEntryID, hintBuffer = anchor.EntryID, anchor.Buffer
				}
			} else {
				if entryID, buffer, err := s.store.AppendCommandHintToLatestLogEntryWithAnchor(s.sessionID, cmd); err != nil {
					log.Printf("append command hint failed: %v", err)
				} else {
					hintEntryID, hintBuffer = entryID, buffer
				}
			}
		}
		publishMCPHint := func() {
			// Browser input has its origin-only optimistic trace. MCP has no
			// browser origin, so persist and publish its canonical command to
			// every observer only after the transport accepted the frame.
			if !publishMCP || hintEntryID <= 0 {
				return
			}
			anchor := storage.CommandHintAnchor{EntryID: hintEntryID, Buffer: hintBuffer}
			written, err := s.store.AppendCommandHintAtAnchor(anchor, cmd)
			if err != nil {
				log.Printf("append successful MCP command hint failed: %v", err)
				return
			}
			if written {
				s.broadcastCommandHint(cmd, hintEntryID, hintBuffer)
			}
		}
		if manualMove {
			if err := s.commitManualMapMove(cmd, dir, source); err != nil {
				return canonicalCommands, err
			}
			canonicalCommands = append(canonicalCommands, cmd)
			publishMCPHint()
			continue
		}
		if passage {
			if s.testBeforePassageWrite != nil {
				s.testBeforePassageWrite()
			}
			payload := []byte(cmd + "\n")
			n, err := s.writeCommandPayload(payload)
			if err == nil && n != len(payload) {
				err = io.ErrShortWrite
			}
			s.finishPassageMove(err == nil)
			if err != nil {
				return canonicalCommands, err
			}
			canonicalCommands = append(canonicalCommands, cmd)
			publishMCPHint()
			s.mu.Lock()
			s.lastCommandAt = time.Now()
			s.mu.Unlock()
			continue
		}
		if handled, err := s.writeManualMapScan(cmd); handled {
			if err != nil {
				return canonicalCommands, err
			}
			canonicalCommands = append(canonicalCommands, cmd)
			publishMCPHint()
			s.mu.Lock()
			s.lastCommandAt = time.Now()
			s.mu.Unlock()
			continue
		}
		payload := []byte(cmd + "\n")
		n, err := s.writeCommandPayload(payload)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return canonicalCommands, err
		}
		// Mapper: detect a movement direction after a SUCCESSFUL write (after
		// alias/VM expansion). Pushing before the write would leave an unsent
		// direction in the FIFO on a mid-speedwalk write error.
		s.observeOutgoingMove(cmd, source)
		canonicalCommands = append(canonicalCommands, cmd)
		publishMCPHint()
		s.mu.Lock()
		s.lastCommandAt = time.Now()
		s.mu.Unlock()
	}

	if shouldBroadcastVariables {
		s.BroadcastVariables()
	}
	return canonicalCommands, nil
}

// writeCommandPayload serializes every ordinary game command with mapper-owned
// scan and route writes. The scan capture is canceled before the later command
// reaches the wire, so a sequential MUD's scan response can only be discarded
// through its own boundary and cannot consume the later command's response.
// Telnet negotiation bytes deliberately do not use this command protocol.
//
// It is also where the mapper learns that the player sent something that is not
// a queued move (a look, an action, chat, a bare Enter): every caller writes such
// a command, from input, keys, aliases, triggers or MCP alike. The note is taken
// before the parser gate opens, so a fast response cannot be reconciled first.
func (s *Session) writeCommandPayload(payload []byte) (int, error) {
	s.mapWalkIOMu.Lock()
	defer s.mapWalkIOMu.Unlock()
	s.cancelMapScanForOutbound()
	n, err := s.conn.Write(payload)
	if err == nil && n == len(payload) {
		s.noteMapCommandSent(string(payload))
	}
	return n, err
}

// noteMapCommandSent tells the tracker that the next block arriving with an
// empty move queue may answer a player command (and so may be a look) rather
// than a move the server made on its own — provided no move is queued after it
// and the block comes within mapper.lookReplyWindow. Whether the command is a
// look in the full sense (one the room format names in LookCommands, whose
// reply may give an anchored unmapped cell its room) is the format's call, not
// this code's. Mapper-owned writes (route hops, the scan probe) and the
// player's scan command, whose reply the capture swallows, never call it.
// Caller holds mapWalkIOMu, not mapMu.
func (s *Session) noteMapCommandSent(command string) {
	s.mapMu.Lock()
	if s.mapTracker == nil {
		s.mapMu.Unlock()
		return
	}
	look, panicked := detectorLooks(s.mapDetector, command)
	if look {
		s.mapTracker.NoteLook()
	} else {
		s.mapTracker.NoteCommand()
	}
	s.mapMu.Unlock()
	if panicked != nil {
		s.recoverFromDetectorPanic(panicked)
	}
}

// reserveManualMapMove claims the physical-hop slot before any history or UI
// side effects. A rejected movement therefore never appears as an optimistic
// command. It does no blocking I/O under mapWalkMu.
// moveVerdict is reserveMove's answer.
type moveVerdict int

const (
	moveReserved   moveVerdict = iota // admitted; commit/finish releases the slot
	moveRefused                       // into a death trap without the permission; notice written
	moveNotPassage                    // cmd takes no passage from here: an ordinary command, no slot
)

// reserveManualMapMove admits the manual step in dir to the one physical-hop
// slot (see reserveMove). refused=true means the step was refused.
func (s *Session) reserveManualMapMove(dir string) (refused bool, err error) {
	verdict, err := s.reserveMove(dir, "")
	return verdict == moveRefused, err
}

// finishPassageMove releases the slot a passage command reserved, and spends the
// one-step permission when the command was written.
func (s *Session) finishPassageMove(written bool) {
	s.mapWalkMu.Lock()
	s.manualMoveReserved = false
	s.mapWalkMu.Unlock()
	if written {
		s.spendDeathTrapStep()
	}
}

// reserveMove admits a manual movement — a direction step (dir) or a command
// that takes a recorded passage (cmd, with dir empty) — to the one physical-hop
// slot. The death-trap guard is asked here, under the same lock and before the
// reservation, so two movements sent at once are judged one after the other
// (the second with the first already reserved or queued), the permission it
// relies on cannot be spent by another movement before this one is written
// (the slot is held until then), and a refused movement has no side effect: no
// walk stop, no history, no hint.
func (s *Session) reserveMove(dir, cmd string) (moveVerdict, error) {
	s.mapWalkMu.Lock()
	var stopped *MapWalkState
	if s.manualMoveReserved {
		s.mapWalkMu.Unlock()
		return moveReserved, errMapWalkManualBarrier
	}
	s.mapMu.Lock()
	var intoTrap, allowed bool
	if dir != "" {
		intoTrap, allowed = s.stepIntoTrapLocked(dir)
	} else {
		var passage bool
		passage, intoTrap, allowed = s.passageIntoTrapLocked(cmd)
		if !passage {
			s.mapMu.Unlock()
			s.mapWalkMu.Unlock()
			return moveNotPassage, nil
		}
	}
	s.mapMu.Unlock()
	if intoTrap && !allowed {
		s.mapWalkMu.Unlock()
		if dir != "" {
			s.noticeStepRefused(dir)
		} else {
			s.noticePassageRefused(cmd)
		}
		return moveRefused, nil
	}
	if s.mapWalk != nil {
		job := s.mapWalk
		if job.paused {
			s.manualMoveReserved = true
			s.mapWalkMu.Unlock()
			return moveReserved, nil
		}
		job.stopping = true
		job.stopReason = "manual movement requested; waiting for route hop"
		job.desired = nil
		if job.inFlight || job.dispatching || job.planning {
			st := s.mapWalkStateLocked("")
			s.mapWalkMu.Unlock()
			s.broadcastMapWalk(st)
			return moveReserved, errMapWalkManualBarrier
		}
		if job.timer != nil {
			job.timer.Stop()
		}
		s.mapWalk = nil
		st := MapWalkState{JobID: job.id, Current: job.current, Total: len(job.steps), Reason: "manual movement requested", State: "stopped"}
		stopped = &st
	}
	s.manualMoveReserved = true
	s.mapWalkMu.Unlock()
	if stopped != nil {
		s.broadcastMapWalk(*stopped)
	}
	return moveReserved, nil
}

// commitManualMapMove writes and publishes the reserved manual hop without
// holding lifecycle mutexes. The parser I/O gate gives it the same no-gap FIFO
// publication guarantee as map-walk dispatch.
func (s *Session) commitManualMapMove(cmd, dir, source string) error {
	s.mapWalkIOMu.Lock()
	s.cancelMapScanForOutbound()
	n, err := s.conn.Write([]byte(cmd + "\n"))
	if err == nil && n != len(cmd)+1 {
		err = io.ErrShortWrite
	}
	var recordingState *MapRecordingState
	var dtAllowMsg *ServerMsg
	if err == nil {
		s.mapMu.Lock()
		beforeRevision := s.mapRecordingRevision
		if s.mapTracker != nil {
			s.mapTracker.PushMove(dir)
			s.recordAcceptedMapMoveLocked(cmd, dir, source, nil)
		}
		if s.mapRecordingRevision != beforeRevision {
			state := s.mapRecordingStateLocked()
			recordingState = &state
		}
		// The written step spends the one-step permission, into a trap or not.
		if s.mapDTAllow {
			msg := s.setDTAllowLocked(false)
			dtAllowMsg = &msg
		}
		s.mapMu.Unlock()
	}
	s.mapWalkMu.Lock()
	s.manualMoveReserved = false
	var positionMsg ServerMsg
	if err != nil && n > 0 {
		s.mapMu.Lock()
		if s.mapTracker != nil {
			s.mapTracker.Invalidate("manual movement command outcome unknown")
			s.stopMapRecordingLocked("manual movement command outcome unknown")
			state := s.mapRecordingStateLocked()
			recordingState = &state
			positionMsg = s.roomPositionMsgLocked()
		}
		s.mapMu.Unlock()
	}
	var paused *MapWalkState
	if s.mapWalk != nil && s.mapWalk.paused {
		if err != nil && n > 0 {
			s.mapWalk.pauseReason = "manual movement command outcome unknown — re-anchor before continuing"
		}
		st := s.mapWalkStateLocked("")
		paused = &st
	}
	s.mapWalkMu.Unlock()
	s.mapWalkIOMu.Unlock()
	if s.mapWalkBeforeManualPausedBroadcast != nil {
		s.mapWalkBeforeManualPausedBroadcast()
	}
	if paused != nil {
		s.broadcastMapWalk(*paused)
	}
	if positionMsg.Type != "" {
		s.broadcastMsg(positionMsg)
	}
	if recordingState != nil {
		s.broadcastMsg(mapRecordingMsg(*recordingState))
	}
	if dtAllowMsg != nil {
		s.broadcastMsg(*dtAllowMsg)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.lastCommandAt = time.Now()
	s.mu.Unlock()
	return nil
}

func hasVariableChange(results []vm.Result) bool {
	for _, result := range results {
		if result.VariablesChanged {
			return true
		}
	}
	return false
}
