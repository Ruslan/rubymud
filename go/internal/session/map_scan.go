package session

import (
	"fmt"
	"io"
	"strings"
	"time"

	"rubymud/go/internal/mapper"
)

const mapScanTimeout = 3 * time.Second

type mapScanKey struct {
	epoch    int64
	setID    int64
	revision int64
	coord    mapper.Coord
}

type mapScanJob struct {
	token   uint64
	key     mapScanKey
	config  mapper.ScanConfig
	unknown map[string]bool
}

type mapScanCapture struct {
	mapScanJob
	lines    int
	hints    map[string]string
	canceled bool
	// held are the lines of the reply window (scan lines and what the MUD
	// interleaves: creatures, chat, a pushed room's preamble and body), kept
	// from the detector. They are dropped with the reply at its boundary
	// (blank line or prompt), and handed to the detector, in order, when the
	// window ends any other way: at a room exits line, at max-lines, at the
	// timeout (see consumeMapScanLineLocked). Bounded by the capture's MaxLines.
	held []mapper.Line
}

// mapAutorecordBoundary bridges the only asynchronous room path: the detector
// emits a new-room event at the exits line, while the SQLite writer may finish
// either before or after the room's trailing blank/prompt. mapMu serializes the
// boundary observation with commit publication so the follow-up scan starts on
// the correct side in both orders.
type mapAutorecordBoundary struct {
	epoch  int64
	move   uint64
	config mapper.ScanConfig
	passed bool
}

// scheduleMapScan is intentionally cheap and best-effort. It probes only while
// single-step recording is active, the tracker is green with no move in flight,
// and the current room advertises at least one exit without a known target.
func (s *Session) scheduleMapScan() {
	s.mapMu.Lock()
	job, ok := s.prepareMapScanLocked()
	s.mapMu.Unlock()
	if !ok {
		return
	}
	go func() {
		defer s.recoverGoroutine("mapper scan writer")
		s.writeMapScan(job)
	}()
}

// scheduleMapScanAfterRoomBoundary reserves the exact current-room probe but
// does not write it until the detector's trailing room boundary has passed.
// Room events are emitted on the exits line; RMUD sends a blank after that
// line, which otherwise races the detached writer and looks like an empty scan
// response. Start/reload paths whose room boundary is already in the past keep
// using scheduleMapScan directly.
func (s *Session) scheduleMapScanAfterRoomBoundary() {
	s.mapMu.Lock()
	job, ok := s.prepareMapScanLocked()
	if ok && job.config.HasRoomBoundary() {
		s.mapScanAfterBoundary = &job
	}
	s.mapMu.Unlock()
	if ok && !job.config.HasRoomBoundary() {
		go func() {
			defer s.recoverGoroutine("mapper scan writer")
			s.writeMapScan(job)
		}()
	}
}

func (s *Session) takeMapScanAfterRoomBoundaryLocked(line string) *mapScanJob {
	job := s.mapScanAfterBoundary
	if job == nil || !job.config.RoomBoundary(line) {
		return nil
	}
	s.mapScanAfterBoundary = nil
	if !s.mapScanJobCurrentLocked(*job) {
		return nil
	}
	copy := *job
	return &copy
}

func (s *Session) reserveMapAutorecordBoundaryLocked(epoch int64, move uint64) {
	s.mapAutorecordBoundary = nil
	config, ok := mapper.DetectorScan(s.mapDetector)
	if !ok || !config.HasRoomBoundary() {
		return
	}
	s.mapAutorecordBoundary = &mapAutorecordBoundary{epoch: epoch, move: move, config: config}
}

func (s *Session) noteMapAutorecordBoundaryLocked(line string) {
	waiting := s.mapAutorecordBoundary
	if waiting != nil && waiting.config.RoomBoundary(line) {
		waiting.passed = true
	}
}

// prepareMapScanAfterAutorecordLocked decides under the same mapMu as incoming
// lines whether the room boundary is already behind us. Returning a job means
// "write now"; nil with mapScanAfterBoundary set means the parser will launch it
// immediately after the pending boundary. Caller holds mapMu.
func (s *Session) prepareMapScanAfterAutorecordLocked(job mapAutorecordJob) *mapScanJob {
	prepared, ok := s.prepareMapScanLocked()
	if !ok {
		s.mapAutorecordBoundary = nil
		return nil
	}
	waiting := s.mapAutorecordBoundary
	matched := waiting != nil && waiting.epoch == job.Epoch && waiting.move == job.Move.Sequence
	if prepared.config.HasRoomBoundary() && matched && !waiting.passed {
		copy := prepared
		s.mapScanAfterBoundary = &copy
		s.mapAutorecordBoundary = nil
		return nil
	}
	s.mapAutorecordBoundary = nil
	copy := prepared
	return &copy
}

func (s *Session) prepareMapScanLocked() (mapScanJob, bool) {
	if s.mapRecordingMode != MapRecordingArmed && s.mapRecordingMode != MapRecordingRecording {
		return mapScanJob{}, false
	}
	// Do not overlap request/response windows. A canceled capture remains here
	// only long enough to discard its bounded response through the boundary.
	if s.mapScanCapture != nil {
		return mapScanJob{}, false
	}
	config, ok := mapper.DetectorScan(s.mapDetector)
	if !ok || s.mapTracker == nil || s.mapTracker.Index() == nil || s.mapTracker.PendingCount() != 0 {
		return mapScanJob{}, false
	}
	pos := s.mapTracker.Position()
	room := s.mapTracker.CurrentRoom()
	if !pos.Valid || pos.Confidence != mapper.Green || !pos.EventDescribesCell || room == nil {
		return mapScanJob{}, false
	}
	configured := make(map[string]bool, len(config.Directions))
	for _, dir := range config.Dirs() {
		configured[dir] = true
	}
	unknown := make(map[string]bool, len(room.EDirs))
	liveDirs := room.EDirs
	if s.lastRoomOK {
		if added, removed, ok := room.ObservedMutableExitVariant(s.lastRoom); ok {
			liveDirs = applyExitDiff(room.EDirs, added, removed)
		}
	}
	for _, dir := range liveDirs {
		if !configured[dir] {
			continue
		}
		edge := room.GridEdge(dir)
		if edge == nil || (edge.Passable && edge.To == nil) {
			unknown[dir] = true
		}
	}
	if len(unknown) == 0 {
		return mapScanJob{}, false
	}
	idx := s.mapTracker.Index()
	key := mapScanKey{epoch: s.mapRecordingEpoch, setID: idx.MapSetID, revision: idx.TopologyRevision, coord: pos.Coord}
	if s.mapScanLastOK && s.mapScanLast == key {
		return mapScanJob{}, false
	}
	s.mapScanSequence++
	s.mapScanLast, s.mapScanLastOK = key, true
	return mapScanJob{token: s.mapScanSequence, key: key, config: config, unknown: unknown}, true
}

func applyExitDiff(base, added, removed []string) []string {
	set := make(map[string]bool, len(base)+len(added))
	for _, dir := range base {
		set[dir] = true
	}
	for _, dir := range removed {
		delete(set, dir)
	}
	for _, dir := range added {
		set[dir] = true
	}
	out := make([]string, 0, len(set))
	for _, dir := range mapper.DirOrder() {
		if set[dir] {
			out = append(out, dir)
		}
	}
	return out
}

// writeManualMapScan recognizes the profile's exact scan command after VM/alias
// expansion and gives a player-requested scan the same bounded capture as the
// automatic probe. Unlike the automatic path it considers every configured
// direction absent from the graph, because the point of the manual command may
// be to reveal an exit the stored room text did not advertise yet.
func (s *Session) writeManualMapScan(command string) (bool, error) {
	s.mapWalkIOMu.Lock()
	defer s.mapWalkIOMu.Unlock()

	s.mapMu.Lock()
	config, configured := mapper.DetectorScan(s.mapDetector)
	if !configured || !strings.EqualFold(strings.TrimSpace(command), strings.TrimSpace(config.Command)) || s.mapScanCapture != nil {
		s.mapMu.Unlock()
		return false, nil
	}
	if s.mapRecordingMode != MapRecordingArmed && s.mapRecordingMode != MapRecordingRecording {
		s.mapMu.Unlock()
		return false, nil
	}
	if s.mapTracker == nil || s.mapTracker.Index() == nil || s.mapTracker.PendingCount() != 0 {
		s.mapMu.Unlock()
		return false, nil
	}
	pos := s.mapTracker.Position()
	room := s.mapTracker.CurrentRoom()
	if !pos.Valid || pos.Confidence != mapper.Green || !pos.EventDescribesCell || room == nil || s.conn == nil {
		s.mapMu.Unlock()
		return false, nil
	}
	unknown := make(map[string]bool, len(config.Directions))
	for _, dir := range config.Dirs() {
		edge := room.GridEdge(dir)
		if edge == nil || (edge.Passable && edge.To == nil) {
			unknown[dir] = true
		}
	}
	if len(unknown) == 0 {
		s.mapMu.Unlock()
		return false, nil
	}
	idx := s.mapTracker.Index()
	s.mapScanSequence++
	key := mapScanKey{epoch: s.mapRecordingEpoch, setID: idx.MapSetID, revision: idx.TopologyRevision, coord: pos.Coord}
	job := mapScanJob{token: s.mapScanSequence, key: key, config: config, unknown: unknown}
	s.mapScanLast, s.mapScanLastOK = key, true
	s.mapScanAfterBoundary = nil
	s.mapScanSnapshot = nil
	s.mapScanCapture = &mapScanCapture{mapScanJob: job, hints: make(map[string]string, len(unknown))}
	s.mapMu.Unlock()

	payload := []byte(command + "\n")
	n, err := s.conn.Write(payload)
	if err == nil && n != len(payload) {
		err = io.ErrShortWrite
	}
	s.mapMu.Lock()
	if err == nil {
		s.noteKxwtCommandLocked(command, false, false)
	}
	if err != nil {
		if s.mapScanCapture != nil && s.mapScanCapture.token == job.token {
			s.clearMapScanCaptureLocked()
		}
	} else if s.mapScanCapture != nil && s.mapScanCapture.token == job.token {
		// No tracker NoteCommand here, unlike writeCommandPayload: the capture
		// consumes every reply line up to its boundary, and a room block that
		// ends the window early is not this command's answer (a scan answers
		// with direction lines, never a room), so an outstanding note would
		// only make that block look like a look.
		token := job.token
		s.mapScanTimer = time.AfterFunc(mapScanTimeout, func() { s.expireMapScan(token) })
	}
	s.mapMu.Unlock()
	return true, err
}

func (s *Session) mapScanJobCurrentLocked(job mapScanJob) bool {
	if s.mapRecordingEpoch != job.key.epoch || s.mapTracker == nil || s.mapTracker.Index() == nil || s.mapTracker.PendingCount() != 0 {
		return false
	}
	pos := s.mapTracker.Position()
	idx := s.mapTracker.Index()
	return (s.mapRecordingMode == MapRecordingArmed || s.mapRecordingMode == MapRecordingRecording) &&
		pos.Valid && pos.Confidence == mapper.Green && pos.EventDescribesCell && pos.Coord == job.key.coord &&
		idx.MapSetID == job.key.setID && idx.TopologyRevision == job.key.revision &&
		s.mapScanLastOK && s.mapScanLast == job.key && s.mapScanSequence == job.token
}

func (s *Session) writeMapScan(job mapScanJob) {
	// The parser gate closes the only dangerous gap: response bytes cannot be
	// reconciled before the capture is installed for the exact position/epoch.
	s.mapWalkIOMu.Lock()
	defer s.mapWalkIOMu.Unlock()
	s.mapMu.Lock()
	if !s.mapScanJobCurrentLocked(job) || s.conn == nil {
		s.mapMu.Unlock()
		return
	}
	s.clearMapScanCaptureLocked()
	s.mapScanCapture = &mapScanCapture{mapScanJob: job, hints: make(map[string]string, len(job.unknown))}
	s.mapMu.Unlock()

	payload := []byte(job.config.Command + "\n")
	n, err := s.conn.Write(payload)
	if err == nil && n != len(payload) {
		err = io.ErrShortWrite
	}
	s.mapMu.Lock()
	if err == nil {
		s.noteKxwtCommandLocked(job.config.Command, false, false)
	}
	if err != nil {
		if s.mapScanCapture != nil && s.mapScanCapture.token == job.token {
			s.clearMapScanCaptureLocked()
		}
		s.mapMu.Unlock()
		return
	}
	if s.mapScanCapture != nil && s.mapScanCapture.token == job.token {
		token := job.token
		s.mapScanTimer = time.AfterFunc(mapScanTimeout, func() { s.expireMapScan(token) })
	}
	s.mapMu.Unlock()
}

// consumeMapScanLineLocked decides, while a scan reply is expected, which lines
// belong to it. With no pending capture it is one nil check and no allocation;
// with one, at most ten prefix comparisons and the format's exits guard.
//
// THE CONTRACT. The reply window opens when the scan is written and closes at
// its boundary (blank line, prompt, max-lines) or timeout. Inside it:
//
//   - every line up to and including the boundary is kept from the room
//     detector and from refusal matching (consumed=true). Direction lines
//     become hints; the rest (creatures, chat the MUD interleaves) is held. So
//     scan output can never become, or become part of, a room block;
//   - EXCEPT a line the room format recognizes as its exits line
//     (ScanConfig.RoomLine). A scan reply never prints one, so it means a room
//     block arrived before the reply — the server moved the player (following a
//     leader, a flee, a summons) or answered something else with a room. The
//     window ends at once without publishing hints, and the held lines are
//     returned (release) for the caller to feed to the detector, in order,
//     before this exits line, so the block reaches the detector whole. The rest
//     of the scan reply, arriving later, is ordinary output: it has no exits
//     line and cannot produce a room.
//
// A window that ends without its boundary — max-lines reached, or the timeout
// (expireMapScan) — did not see a whole reply: what it held may be the start of
// a room block whose exits line is still to come. Those held lines (and, at
// max-lines, the last line if it is not a scan line) are released to the
// detector too, so the block is not cut. Only a window closed by its own
// boundary drops them: that is the reply's interleaved noise.
//
// Which lines are scan lines, which is the exits line and what ends the reply
// are all the room format's (mapper.ScanConfig); nothing here is MUD-specific.
// Caller holds mapMu.
func (s *Session) consumeMapScanLineLocked(line mapper.Line) (msg *ServerMsg, consumed bool, release []mapper.Line) {
	capture := s.mapScanCapture
	if capture == nil {
		return nil, false, nil
	}
	if !s.mapScanJobCurrentLocked(capture.mapScanJob) {
		s.cancelMapScanCaptureLocked()
	}
	if capture.config.RoomLine(line.Stripped) {
		release = capture.held
		s.clearMapScanCaptureLocked()
		return nil, false, release
	}
	capture.lines++
	dir, hint, scanLine, neighbour := capture.config.MatchNeighbour(line.Stripped)
	if scanLine && neighbour && !capture.canceled && capture.unknown[dir] {
		// A server may print one line per thing it sees in a direction; every
		// one is kept, in order, within the bound.
		if prior, seen := capture.hints[dir]; seen && prior != "" && hint != "" {
			hint = prior + "; " + hint
		} else if seen && hint == "" {
			hint = prior
		}
		capture.hints[dir] = boundedMapText(hint, 256)
	}
	trimmed := strings.TrimSpace(line.Stripped)
	boundary := (capture.config.StopBlank && trimmed == "") || capture.config.Boundary(line.Stripped)
	if !boundary {
		// Scan lines are held too: if a room block turns out to be what this
		// window was reading (its exits line ends the window), a description
		// line that merely starts with a direction word ("north is a gate …")
		// belongs to that block.
		capture.held = append(capture.held, line)
	}
	if boundary {
		return s.finishMapScanLocked(capture.token), true, nil
	}
	if capture.lines >= capture.config.MaxLines {
		release = capture.held
		return s.finishMapScanLocked(capture.token), true, release
	}
	return nil, true, nil
}

func (s *Session) finishMapScanLocked(token uint64) *ServerMsg {
	capture := s.mapScanCapture
	if capture == nil || capture.token != token {
		return nil
	}
	if capture.canceled || !s.mapScanJobCurrentLocked(capture.mapScanJob) || len(capture.hints) == 0 {
		s.clearMapScanCaptureLocked()
		return nil
	}
	hints := make([]RoomScanHint, 0, len(capture.hints))
	for _, dir := range capture.config.Dirs() {
		if hint, ok := capture.hints[dir]; ok {
			hint = s.knownMapScanHintLocked(capture.key, dir, hint)
			hints = append(hints, RoomScanHint{Dir: dir, Hint: hint})
		}
	}
	msg := &ServerMsg{Type: "room_scan", MapSetID: capture.key.setID, Zone: capture.key.coord.Zone, RoomX: capture.key.coord.X, RoomY: capture.key.coord.Y, RoomL: capture.key.coord.L, RoomScan: hints, RoomScanRecordingRevision: s.mapRecordingRevision}
	snapshot := *msg
	snapshot.RoomScan = append([]RoomScanHint(nil), hints...)
	s.mapScanSnapshot = &snapshot
	s.clearMapScanCaptureLocked()
	return msg
}

// RoomScanSnapshot replays the last completed ephemeral scan to a reconnected
// browser, but only while it still belongs to the active recording position.
func (s *Session) RoomScanSnapshot() (ServerMsg, bool) {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	if s.mapScanSnapshot == nil || s.mapTracker == nil || (s.mapRecordingMode != MapRecordingArmed && s.mapRecordingMode != MapRecordingRecording) {
		return ServerMsg{}, false
	}
	pos := s.mapTracker.Position()
	msg := *s.mapScanSnapshot
	if !pos.Valid || pos.Confidence != mapper.Green || !pos.EventDescribesCell || pos.Coord != (mapper.Coord{Zone: msg.Zone, X: msg.RoomX, Y: msg.RoomY, L: msg.RoomL}) {
		return ServerMsg{}, false
	}
	msg.RoomScan = append([]RoomScanHint(nil), msg.RoomScan...)
	return msg, true
}

func (s *Session) expireMapScan(token uint64) {
	s.mapMu.Lock()
	var held []mapper.Line
	if capture := s.mapScanCapture; capture != nil && capture.token == token {
		held = capture.held
	}
	msg := s.finishMapScanLocked(token)
	panicked := s.feedHeldScanLinesLocked(held)
	s.mapMu.Unlock()
	if msg != nil {
		s.broadcastMsg(*msg)
	}
	if panicked != nil {
		s.recoverFromDetectorPanic(panicked)
	}
}

// feedHeldScanLinesLocked gives the room detector, in order, the lines a scan
// window held when the window ended without its own boundary. None of them is
// an exits line (that ends the window before being held), so they only fill
// the detector's block ring and produce no room event. Returns a detector
// panic for the caller to handle once mapMu is released. Caller holds mapMu.
func (s *Session) feedHeldScanLinesLocked(lines []mapper.Line) any {
	if len(lines) == 0 || s.mapDetectorDisabled || s.mapDetector == nil {
		return nil
	}
	for _, line := range lines {
		if _, _, panicked := feedDetector(s.mapDetector, line); panicked != nil {
			return panicked
		}
	}
	return nil
}

func (s *Session) clearMapScanCaptureLocked() {
	if s.mapScanTimer != nil {
		s.mapScanTimer.Stop()
		s.mapScanTimer = nil
	}
	s.mapScanCapture = nil
}

// cancelMapScanCaptureLocked turns an in-flight response into a bounded discard
// window. We deliberately keep the capture until blank/prompt/max-lines (or its
// timer): clearing it immediately would feed the old scan response into the
// ordinary room detector after a user command or movement overtook the probe.
func (s *Session) cancelMapScanCaptureLocked() {
	if s.mapScanCapture == nil {
		return
	}
	s.mapScanCapture.canceled = true
	clear(s.mapScanCapture.hints)
}

func (s *Session) cancelMapScanForOutbound() {
	s.mapMu.Lock()
	// Invalidate both an installed capture and a writer goroutine that has been
	// scheduled but has not reached the transport gate yet.
	s.mapScanSequence++
	s.mapScanAfterBoundary = nil
	s.cancelMapScanCaptureLocked()
	s.mapMu.Unlock()
}

// mapScanKnownCap bounds the per-connection memory of scan hints.
const mapScanKnownCap = 1024

// knownMapScanHintLocked remembers a real hint for this room's exit, and
// gives the remembered one back for an empty answer (a dark room's "Too dark
// to tell.", dropped by scan.hint_ignore), so a name learned earlier on this
// connection is not replaced by nothing. Caller holds mapMu.
func (s *Session) knownMapScanHintLocked(key mapScanKey, dir, hint string) string {
	k := fmt.Sprintf("%d|%s|%d|%d|%d|%s", key.setID, key.coord.Zone, key.coord.X, key.coord.Y, key.coord.L, dir)
	if hint == "" {
		return s.mapScanKnown[k]
	}
	if s.mapScanKnown == nil || len(s.mapScanKnown) >= mapScanKnownCap {
		s.mapScanKnown = make(map[string]string)
	}
	s.mapScanKnown[k] = hint
	return hint
}
