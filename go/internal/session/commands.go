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

func (s *Session) sendTriggerCommand(cmd string, entryID int64, buffer string) error {
	batch := newTriggerBatch()
	err := s.sendTriggerCommandInBatch(batch, cmd, entryID, buffer)
	batch.finishPass(s)
	return err
}

func (s *Session) sendTriggerCommandInBatch(batch *dtLineBatch, cmd string, entryID int64, buffer string) error {
	return s.dispatchOutgoing(batch, outgoing{text: cmd, entryID: entryID, buffer: buffer}, false)
}

// dispatchOutgoing sends one command of a line — or, while a held step waits
// (map_hold.go), queues it behind that step so the line keeps its order. The
// hold's own resume passes resuming=true.
func (s *Session) dispatchOutgoing(b *dtLineBatch, item outgoing, resuming bool) error {
	if b.isCancelled() {
		// The connection closed while the line was held: nothing more of it.
		b.discard(1)
		return nil
	}
	if !resuming && s.queueBehindHold(b, item) {
		return nil
	}
	if (item.dtAllow || item.gotoQuery) && b.isMovesDropped() {
		b.discard(1)
		return nil
	}
	// #goto is a movement item: after a refused step of its line it is
	// dropped like the line's other steps (and counted in that notice), so a
	// walk never starts from where the refused step did not take the player.
	if item.gotoQuery && b.stopsMoves() {
		b.drop(1)
		return nil
	}
	if item.dtAllow {
		s.runDTAllowResult(item.text, b.source, b.publishMCP)
		return nil
	}
	if item.gotoQuery {
		// In the line's order: the commands before it are written, the walk
		// starts now, the ones after it follow.
		buf := item.echoBuffer
		if buf == "" {
			buf = "main"
		}
		for _, line := range s.runGoto(item.text) {
			s.BroadcastResult(vm.Result{Text: line, Kind: vm.ResultEcho, TargetBuffer: buf})
		}
		return nil
	}
	if b.trigger {
		return s.sendTriggerItem(b, item)
	}
	return s.sendInputItem(b, item)
}

// guardMovement runs the death-trap guard for a movement command (a direction
// word or a known passage command) before anything else happens to it.
// proceed=false means it is not to be written now: refused, dropped after an
// earlier refusal of its line, or held until the steps before it are
// confirmed. passage is false for a command that turned out to take no
// passage from here.
func (s *Session) guardMovement(b *dtLineBatch, item outgoing) (dir string, manualMove, passage, proceed bool, err error) {
	cmd := strings.TrimSpace(item.text)
	dir, manualMove = s.moveDir(cmd)
	passage = !manualMove && s.mayBePassage(cmd)
	if !manualMove && !passage {
		return dir, false, false, true, nil
	}
	// After a refused step the rest of the line's movement commands are dropped
	// too (one notice at the end); its other commands still run. The same after
	// its held step's wait ended, whose notice already said so.
	if b.isMovesDropped() {
		b.discard(1)
		return dir, manualMove, passage, false, nil
	}
	if b.stopsMoves() {
		b.drop(1)
		return dir, manualMove, passage, false, nil
	}
	verdict, err := s.reserveMove(dir, cmd)
	if err != nil {
		return dir, manualMove, passage, false, err
	}
	switch verdict {
	case moveRefused:
		b.refuse()
		return dir, manualMove, passage, false, nil
	case moveHeld:
		s.holdOutgoing(b, item)
		return dir, manualMove, passage, false, nil
	case moveNotPassage:
		passage = false
	}
	return dir, manualMove, passage, true, nil
}

func (s *Session) sendTriggerItem(b *dtLineBatch, item outgoing) error {
	cmd, entryID, buffer := item.text, item.entryID, item.buffer
	dir, manualMove, passage, proceed, err := s.guardMovement(b, item)
	if err != nil || !proceed {
		return err
	}
	log.Printf("trigger sending command: %q (entry=%d, buffer=%s)", cmd, entryID, buffer)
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
		if err := s.commitManualMapMove(cmd, dir, "trigger"); err != nil {
			return err
		}
		b.noteSent(cmd)
		return nil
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
		b.noteSent(cmd)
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
	// Refused counts the commands the death-trap guard did not send: a refused
	// step, the rest of its line's movement commands, and a held line dropped
	// when its wait ended without a confirmation.
	Refused int
	// Held counts the commands still waiting behind a held step when the report
	// was made (the wait for them is bounded by the hold timeout).
	Held int
	// Protected names the variables the line tried to change and was refused:
	// a death trap's safety condition reads them.
	Protected []string
}

// SendMCPCommandReport is SendMCPCommand with the outcome, so the agent is not
// told "sent" about a step the death-trap guard refused or holds. A line with a
// held step is waited for until it resolves, at most the hold timeout and a
// little more.
func (s *Session) SendMCPCommandReport(command string) (MCPSendReport, error) {
	batch := newInputBatch("mcp", true)
	_, err := s.sendCommandLine(command, "mcp", true, batch)
	batch.finishPass(s)
	if err == nil {
		select {
		case <-batch.done:
		case <-time.After(s.holdTimeout() + 2*time.Second):
		}
	}
	sent, refused, held := batch.report()
	return MCPSendReport{Sent: sent, Refused: refused, Held: held, Protected: batch.protectedVarsReport()}, err
}

func (s *Session) sendCommandWithTrace(command string, source string, publishMCP bool) (sent []string, refused int, err error) {
	batch := newInputBatch(source, publishMCP)
	defer batch.finishPass(s)
	sent, err = s.sendCommandLine(command, source, publishMCP, batch)
	_, refused, _ = batch.report()
	return sent, refused, err
}

func (s *Session) sendCommandLine(command string, source string, publishMCP bool, batch *dtLineBatch) ([]string, error) {
	if source == "" {
		source = "input"
	}

	originalCommand := strings.TrimSpace(command)
	lat := newCommandLatency(source)
	batch.lat = lat
	defer lat.finish()

	// Special case: empty enter from user input sends just a newline
	if command == "" && source == "input" {
		_, err := s.writeCommandPayloadTimed([]byte("\n"), true, lat)
		return nil, err
	}

	directManualMove := false
	if _, directManualMove = s.moveDir(originalCommand); source == "input" && originalCommand != "" && !directManualMove {
		t0 := time.Now()
		if err := s.store.AppendHistoryEntry(s.sessionID, "input", originalCommand); err != nil {
			log.Printf("append history entry failed: %v", err)
		}
		lat.since(stageHistory, t0)
	}

	vmStart := time.Now()
	if e := s.luaEngine(); e != nil {
		// one typed line: the script alias calls it causes share a budget
		e.BeginInput()
	}
	var results []vm.Result
	if source == "mcp" || source == "lua" {
		// An agent may not change the variable of a death trap's safety
		// condition: that would make the trap passable on its say-so. Lua
		// scripts may be written by an agent, so the same holds for them.
		var refusedVars []string
		results, refusedVars = s.vm.ProcessInputDetailedProtected(command, s.dtConditionVarGuard())
		batch.noteProtectedVars(refusedVars)
	} else {
		results = s.vm.ProcessInputDetailed(command)
	}
	lat.since(stageVM, vmStart)
	shouldBroadcastVariables := hasVariableChange(results)
	type echoMsg struct {
		Text         string
		TargetBuffer string
	}
	echoMessages := make([]echoMsg, 0)
	// commands keeps the order of MUD commands and #dtallow requests: the
	// permission applies to the next STEP after it, so "#dtallow;n" arms before
	// the n and "n;#dtallow;n" arms only for the second one.
	commands := make([]outgoing, 0)
	batch.originalCommand = originalCommand
	batch.directManualMove = directManualMove
	for _, r := range results {
		if r.IsInternal && (source != "input" || (r.Depth > 0 && !r.ShowOnInput)) {
			continue
		}
		switch r.Kind {
		case vm.ResultEcho:
			echoMessages = append(echoMessages, echoMsg{Text: r.Text, TargetBuffer: r.TargetBuffer})
		case vm.ResultExec, vm.ResultWebFetch, vm.ResultLua:
			t0 := time.Now()
			for _, line := range s.runLocalResult(r) {
				echoMessages = append(echoMessages, echoMsg{Text: line, TargetBuffer: r.TargetBuffer})
			}
			lat.since(stageLocal, t0)
		case vm.ResultMapAllowDT:
			commands = append(commands, outgoing{text: r.Text, dtAllow: true})
		case vm.ResultMapGoto:
			commands = append(commands, outgoing{text: r.Text, gotoQuery: true, echoBuffer: r.TargetBuffer})
		default:
			commands = append(commands, outgoing{text: r.Text})
		}
	}

	echoStart := time.Now()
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
	lat.since(stageEcho, echoStart)

	for _, item := range commands {
		if strings.TrimSpace(item.text) == "" && !item.dtAllow && !item.gotoQuery {
			continue
		}
		if err := s.dispatchOutgoing(batch, item, false); err != nil {
			return batch.sentSnapshot(), err
		}
	}

	if shouldBroadcastVariables {
		t0 := time.Now()
		s.BroadcastVariables()
		lat.since(stageEcho, t0)
	}
	return batch.sentSnapshot(), nil
}

// sendInputItem writes one command of an input (or scheduler, key, MCP) line.
func (s *Session) sendInputItem(b *dtLineBatch, item outgoing) error {
	cmd := strings.TrimSpace(item.text)
	lat := b.lat

	t0 := time.Now()
	dir, manualMove, passage, proceed, err := s.guardMovement(b, item)
	lat.since(stageGuard, t0)
	if err != nil || !proceed {
		return err
	}
	source, publishMCP := b.source, b.publishMCP

	historyKind := source
	if source == "input" {
		historyKind = "expanded"
	}

	log.Printf("sending command to MUD: %q (source=%s)", cmd, source)
	t0 = time.Now()
	if b.directManualMove {
		if err := s.store.AppendHistoryEntry(s.sessionID, "input", b.originalCommand); err != nil {
			log.Printf("append history entry failed: %v", err)
		}
		b.directManualMove = false
	}
	// Connect-sourced commands (the session's startup commands: auto-login
	// lines that may carry a password, the client's own "set kxwt on") are
	// sent but never kept in the command history.
	if source != "connect" {
		if err := s.store.AppendHistoryEntry(s.sessionID, historyKind, cmd); err != nil {
			log.Printf("append history entry failed: %v", err)
		}
	}
	lat.since(stageHistory, t0)
	t0 = time.Now()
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
	lat.since(stageHint, t0)
	publishMCPHint := func() {
		// Browser input has its origin-only optimistic trace. MCP has no
		// browser origin, so persist and publish its canonical command to
		// every observer only after the transport accepted the frame.
		if !publishMCP || hintEntryID <= 0 {
			return
		}
		defer lat.since(stageHint, time.Now())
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
		t0 = time.Now()
		err := s.commitManualMapMove(cmd, dir, source)
		lat.since(stageMapper, t0)
		if err != nil {
			return err
		}
		lat.wrote()
		b.noteSent(cmd)
		publishMCPHint()
		return nil
	}
	if passage {
		if s.testBeforePassageWrite != nil {
			s.testBeforePassageWrite()
		}
		payload := []byte(cmd + "\n")
		n, err := s.writeCommandPayloadTimed(payload, kxwtTypedSource(source), lat)
		if err == nil && n != len(payload) {
			err = io.ErrShortWrite
		}
		t0 = time.Now()
		s.finishPassageMove(err == nil)
		lat.since(stageGuard, t0)
		if err != nil {
			return err
		}
		b.noteSent(cmd)
		publishMCPHint()
		s.mu.Lock()
		s.lastCommandAt = time.Now()
		s.mu.Unlock()
		return nil
	}
	t0 = time.Now()
	handled, err := s.writeManualMapScan(cmd)
	lat.since(stageMapper, t0)
	if handled {
		if err != nil {
			return err
		}
		lat.wrote()
		b.noteSent(cmd)
		publishMCPHint()
		s.mu.Lock()
		s.lastCommandAt = time.Now()
		s.mu.Unlock()
		return nil
	}
	payload := []byte(cmd + "\n")
	n, err := s.writeCommandPayloadTimed(payload, kxwtTypedSource(source), lat)
	if err == nil && n != len(payload) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return err
	}
	// Mapper: detect a movement direction after a SUCCESSFUL write (after
	// alias/VM expansion). Pushing before the write would leave an unsent
	// direction in the FIFO on a mid-speedwalk write error.
	t0 = time.Now()
	s.observeOutgoingMove(cmd, source)
	lat.since(stageMapper, t0)
	b.noteSent(cmd)
	publishMCPHint()
	s.mu.Lock()
	s.lastCommandAt = time.Now()
	s.mu.Unlock()
	return nil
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
	return s.writeCommandPayloadFrom(payload, false)
}

// writeCommandPayloadFrom is writeCommandPayload for a command whose origin
// is known: typed says the player sent it (kxwtTypedSource), which only the
// kxwt passage rules read.
func (s *Session) writeCommandPayloadFrom(payload []byte, typed bool) (int, error) {
	return s.writeCommandPayloadTimed(payload, typed, nil)
}

// writeCommandPayloadTimed is writeCommandPayloadFrom that adds its stages to
// a command line's latency (nil: untimed): the wait for the socket gate and
// the scan cancel, the write, and the mapper's note.
func (s *Session) writeCommandPayloadTimed(payload []byte, typed bool, lat *commandLatency) (int, error) {
	t0 := time.Now()
	s.mapWalkIOMu.Lock()
	defer s.mapWalkIOMu.Unlock()
	s.cancelMapScanForOutbound()
	lat.since(stageIOWait, t0)
	t0 = time.Now()
	n, err := s.conn.Write(payload)
	lat.since(stageWrite, t0)
	if err == nil && n == len(payload) {
		lat.wrote()
		t0 = time.Now()
		s.noteMapCommandSent(string(payload), typed)
		lat.since(stageMapper, t0)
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
func (s *Session) noteMapCommandSent(command string, typed bool) {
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
	s.noteKxwtCommandLocked(command, look, typed)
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
	moveHeld                          // into a trap only if an earlier unconfirmed step failed: wait for the queue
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
	keep := s.manualMoveKeepsDTAllow
	s.manualMoveKeepsDTAllow = false
	s.mapWalkMu.Unlock()
	if written && !keep {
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
	var risk trapRisk
	var allowed, safeTrap bool
	if dir != "" {
		risk, allowed, safeTrap = s.stepRiskLocked(dir)
	} else {
		var passage bool
		passage, risk, allowed, safeTrap = s.passageRiskLocked(cmd)
		if !passage {
			s.mapMu.Unlock()
			s.mapWalkMu.Unlock()
			return moveNotPassage, nil
		}
	}
	s.mapMu.Unlock()
	held := risk == trapHypothetical && !allowed
	if risk == trapLikely && !allowed {
		s.mapWalkMu.Unlock()
		if dir != "" {
			s.noticeStepRefused(dir)
		} else {
			s.noticePassageRefused(cmd)
		}
		return moveRefused, nil
	}
	// A manual movement during a map walk stops it — or meets the barrier while
	// a hop is in flight — before it may be held: a held step must not wait
	// behind a walk that goes on.
	if s.mapWalk != nil {
		job := s.mapWalk
		if job.paused {
			if held {
				s.mapWalkMu.Unlock()
				return moveHeld, nil
			}
			s.manualMoveReserved = true
			s.manualMoveKeepsDTAllow = safeTrap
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
	if held {
		s.mapWalkMu.Unlock()
		if stopped != nil {
			s.broadcastMapWalk(*stopped)
		}
		return moveHeld, nil
	}
	s.manualMoveReserved = true
	// A movement into a conditional trap that is safe now needs no permission
	// and leaves an armed one for the step that does.
	s.manualMoveKeepsDTAllow = safeTrap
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
	// The reservation this hop holds says whether it may spend the permission.
	s.mapWalkMu.Lock()
	keepDTAllow := s.manualMoveKeepsDTAllow
	s.manualMoveKeepsDTAllow = false
	s.mapWalkMu.Unlock()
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
		s.noteKxwtCommandLocked(cmd, false, kxwtTypedSource(source))
		if s.mapRecordingRevision != beforeRevision {
			state := s.mapRecordingStateLocked()
			recordingState = &state
		}
		// The written step spends the one-step permission, into a trap or not —
		// unless it entered a conditional trap that was safe when admitted.
		if s.mapDTAllow && !keepDTAllow {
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
			s.mapWalk.repauseLocked("manual movement command outcome unknown — re-anchor before continuing")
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
