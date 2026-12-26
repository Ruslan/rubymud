package session

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// ---------------------------------------------------------------------------
// kxwt — the session side of Alter Aeon's out-of-band protocol (see
// mapper/kxwt.go for the protocol itself).
//
// Only a session whose room format opts in (ProfileSpec.Kxwt) reads it; every
// other session sees "kxwt…" lines as ordinary text, exactly as before.
//
//   - The line path (processLine) stores every kxwt line in the log as usual,
//     with a gag overlay unless the session shows them (sessions.show_kxwt),
//     so the game window and a restore do not show them while search and
//     export still find them. Triggers and Lua still see the line.
//   - The mapper path (observeIncomingLine) keeps kxwt lines away from the
//     room detector and the scan window and assembles the frame; the frame
//     is attached to the next room block (RoomEvent.Kxwt) and dropped at the
//     next block boundary (prompt) if no block came.
//   - `kxwt_supported` (sent on every login) makes an auto-enabling format
//     send its enable command once per connection.
// ---------------------------------------------------------------------------

// kxwtCommand is one command line written to the server while the format
// reads kxwt — by the player, a trigger, MCP, Lua, a route hop or the scan
// probe alike — whose response has not ended yet.
//
// The response-window model: the server answers commands in order, and
// each answer ends with a prompt (the format's block boundary). So the head
// of the log is the command whose response is arriving: a frame belongs to
// it, and the next prompt ends it (popKxwtResponseLocked). A step whose
// response ended without a frame was refused, whatever the words were. A
// prompt the server prints on its own (a tick, a fight round) ends the head
// early; then its frame finds the wrong command or none, which costs at
// most a passage (a portal is recorded only for a typed command in its own
// window, a step's direction comes from the frame's walkdir).
type kxwtCommand struct {
	cmd  string
	dir  string // canonical direction when the command is a step
	look bool
	// typed: the player sent it from the input line (with whatever their
	// alias or speedwalk expanded it to), a hotkey or a UI button. Triggers,
	// MCP, Lua, timers, startup commands and the mapper's own writes are not.
	typed bool
	// framed: a frame has already been read in this command's response.
	framed bool
	// portalSeen: a frame came while this command was the portal candidate.
	portalSeen bool
	at         time.Time
}

// kxwtClock is the kxwt command log's clock.
func (s *Session) kxwtClock() time.Time {
	if s.kxwtNow != nil {
		return s.kxwtNow()
	}
	return time.Now()
}

const (
	// kxwtCommandCap bounds the outstanding command log.
	kxwtCommandCap = 32
	// kxwtCommandAge drops a command whose response never ended this long
	// (a server that stopped printing prompts).
	kxwtCommandAge = 30 * time.Second
)

// kxwtTypedSource reports a command source the player typed (kxwtCommand).
func kxwtTypedSource(source string) bool {
	return source == "" || source == "input" || source == "key" || source == "button"
}

// detectorKxwt is mapper.DetectorKxwt behind a recover: a contributed
// detector is third-party code.
func detectorKxwt(det mapper.RoomDetector) (cfg *mapper.KxwtConfig) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("mapper: detector KxwtConfig panicked, kxwt off: %v", r)
			cfg = nil
		}
	}()
	return mapper.DetectorKxwt(det)
}

// syncKxwtLocked installs the format's kxwt opt-in. Caller holds mapMu.
func (s *Session) syncKxwtLocked() {
	cfg := detectorKxwt(s.mapDetector)
	if s.mapDetectorDisabled {
		cfg = nil
	}
	s.mapKxwt = cfg
	s.kxwtOn.Store(cfg != nil)
	if cfg == nil {
		s.kxwtFrames.Reset()
		s.kxwtCmds = s.kxwtCmds[:0]
		s.kxwtLastVnum = 0
	}
}

// SetShowKxwt shows (true) or hides the kxwt lines in the game output from
// the next line on (sessions.show_kxwt).
func (s *Session) SetShowKxwt(show bool) { s.kxwtShow.Store(show) }

// kxwtHidden reports a line the game window must not show: a kxwt line on a
// session whose format reads kxwt and which does not show them. Lock-free;
// one prefix compare for a session that reads kxwt, one atomic load otherwise.
func (s *Session) kxwtHidden(plainText string) bool {
	return s.kxwtOn.Load() && !s.kxwtShow.Load() && mapper.IsKxwtLine(plainText)
}

func kxwtHiddenOverlay() storage.LogOverlay {
	payload, _ := json.Marshal(map[string]any{"reason": "kxwt protocol line"})
	return storage.LogOverlay{OverlayType: "gag", Layer: 0, PayloadJSON: string(payload), SourceType: "kxwt", SourceID: "kxwt"}
}

// observeKxwtLineLocked reads one protocol line into the frame. It returns
// the enable command to send when the server announced support and the
// format auto-enables (once per connection). Caller holds mapMu.
func (s *Session) observeKxwtLineLocked(plainText string) (enable string) {
	if s.kxwtFrames.Feed(plainText) && s.mapKxwt.AutoEnable && !s.kxwtEnableSent {
		s.kxwtEnableSent = true
		return s.mapKxwt.EnableCommand
	}
	return ""
}

// queueKxwtEnable sends the enable command through the startup queue: not
// echoed into history, written by the command goroutine, never by the read
// loop.
func (s *Session) queueKxwtEnable(command string) {
	select {
	case s.cmdQueue <- cmdItem{line: command, source: "connect"}:
	default:
		log.Printf("kxwt: command queue full, %q not sent", command)
	}
}

// noteKxwtCommandLocked records a command line written to the server (every
// write site calls it after a complete write; an empty line counts, the
// server answers it with a prompt). Caller holds mapMu.
func (s *Session) noteKxwtCommandLocked(command string, look, typed bool) {
	if s.mapKxwt == nil {
		return
	}
	command = strings.TrimSpace(command)
	if typed && strings.EqualFold(strings.Join(strings.Fields(command), " "), "set kxwt off") {
		// The player turned the protocol off: blocks come without frames
		// from now on and are tracked by their text again.
		s.kxwtFrames.Reset()
		s.kxwtFrameless = 0
	}
	dir, _ := s.moveDir(command)
	now := s.kxwtClock()
	s.pruneKxwtCommandsLocked(now)
	if len(s.kxwtCmds) >= kxwtCommandCap {
		s.kxwtCmds = append(s.kxwtCmds[:0], s.kxwtCmds[1:]...)
	}
	s.kxwtCmds = append(s.kxwtCmds, kxwtCommand{cmd: command, dir: dir, look: look, typed: typed && command != "", at: now})
}

// noteKxwtWrite is noteKxwtCommandLocked for write sites that do not hold
// mapMu (route hops, the scan probe).
func (s *Session) noteKxwtWrite(command string, typed bool) {
	s.mapMu.Lock()
	s.noteKxwtCommandLocked(command, false, typed)
	s.mapMu.Unlock()
}

// popKxwtResponseLocked ends the head command's response at a prompt. A
// step that got no frame was refused; it goes with it. Caller holds mapMu.
func (s *Session) popKxwtResponseLocked() {
	s.pruneKxwtCommandsLocked(s.kxwtClock())
	if len(s.kxwtCmds) == 0 {
		return
	}
	s.kxwtCmds = append(s.kxwtCmds[:0], s.kxwtCmds[1:]...)
}

func (s *Session) pruneKxwtCommandsLocked(now time.Time) {
	keep := s.kxwtCmds[:0]
	for _, c := range s.kxwtCmds {
		if now.Sub(c.at) <= kxwtCommandAge {
			keep = append(keep, c)
		}
	}
	s.kxwtCmds = keep
}

// detectorBoundary asks the detector whether a stripped line ends a block by
// its own rules (the prompt, for Alter Aeon), false for a detector that does
// not say. Behind a recover: third-party code.
func detectorBoundary(det mapper.RoomDetector, stripped string) (boundary bool) {
	defer func() {
		if r := recover(); r != nil {
			boundary = false
		}
	}()
	if d, ok := det.(mapper.BoundaryTail); ok {
		return d.IsBlockBoundary(stripped)
	}
	return false
}

// attachKxwtFrameLocked gives a completed room block the frame that preceded
// it. The server's short name is the room's name: it is the clean one (a
// shop's text name line also carries the shop's web address). Caller holds
// mapMu.
func (s *Session) attachKxwtFrameLocked(ev *mapper.RoomEvent) {
	frame := s.kxwtFrames.Take()
	if frame == nil {
		return
	}
	s.kxwtFrameless = 0
	ev.Kxwt = frame
	if frame.Short != "" && !ev.Obscured {
		ev.Hint = frame.Short
	}
}


// kxwtMoveKind is what a frame says the player did to get to its room.
type kxwtMoveKind int

const (
	kxwtMoveUnknown  kxwtMoveKind = iota // no command explains it: no passage
	kxwtMoveLook                         // the same room again: no passage
	kxwtMoveStep                         // a step: a direction passage
	kxwtMovePortal                       // a command that is not a step: a portal
	kxwtMoveTeleport                     // a recall or a teleport command: no passage
)

type kxwtMove struct {
	kind    kxwtMoveKind
	dir     string
	command string
}

// resolveKxwtMoveLocked reads what a frame says the player did, from the
// command whose response it arrived in (the head of the log). Caller holds
// mapMu.
//
//   - the same vnum as the previous frame: a look (or a command that did not
//     move the player);
//   - a verified walkdir: a step that way (the head's command when it walked
//     that way, for the passage);
//   - an unverified walkdir: the direction of the one step command
//     outstanding, logged; with none or several, unknown;
//   - the recall sound, or a teleport command at the head: a teleport;
//   - otherwise the portal candidate (kxwtPortalCandidateLocked: a command
//     the player typed within kxwtPortalWindow, neither a step nor a look,
//     with only steps after it, no frame yet): a portal with that command.
//     Anything else (a trigger, MCP, a server push, a summon after the
//     prompt of the last command, an old command whose answer had no
//     prompt): unknown, no passage.
func (s *Session) resolveKxwtMoveLocked(frame *mapper.KxwtRoom) kxwtMove {
	now := s.kxwtClock()
	s.pruneKxwtCommandsLocked(now)
	var head *kxwtCommand
	if len(s.kxwtCmds) > 0 {
		head = &s.kxwtCmds[0]
	}
	if head != nil {
		head.framed = true
	}
	// Whatever this frame turns out to be, the portal candidate of this
	// moment has now had a frame: a second frame is not its answer.
	if c := s.kxwtPortalCandidateLocked(now); c != nil {
		defer func() { c.portalSeen = true }()
	}
	if s.kxwtLastVnum == frame.Vnum {
		return kxwtMove{kind: kxwtMoveLook}
	}
	if frame.HasWalkdir {
		if d, ok := mapper.KxwtWalkDir(frame.Walkdir); ok {
			if head != nil && head.dir == d {
				return kxwtMove{kind: kxwtMoveStep, dir: d, command: head.cmd}
			}
			return kxwtMove{kind: kxwtMoveStep, dir: d}
		}
		var step *kxwtCommand
		steps := 0
		for i := range s.kxwtCmds {
			if s.kxwtCmds[i].dir != "" {
				steps++
				step = &s.kxwtCmds[i]
			}
		}
		if steps == 1 {
			log.Printf("kxwt: walkdir %d (not verified) read as %s from the command %q", frame.Walkdir, step.dir, step.cmd)
			return kxwtMove{kind: kxwtMoveStep, dir: step.dir, command: step.cmd}
		}
		log.Printf("kxwt: walkdir %d (not verified) with %d step commands outstanding; no passage recorded", frame.Walkdir, steps)
		return kxwtMove{kind: kxwtMoveUnknown}
	}
	if frame.Recall || head != nil && s.mapKxwt.IsTeleport(head.cmd) {
		return kxwtMove{kind: kxwtMoveTeleport}
	}
	if c := s.kxwtPortalCandidateLocked(now); c != nil {
		return kxwtMove{kind: kxwtMovePortal, command: c.cmd}
	}
	return kxwtMove{kind: kxwtMoveUnknown}
}

// kxwtPortalWindow is how recently a command must have been sent for a frame
// without walkdir to be read as its answer (a portal's room comes right
// after it). Older outstanding commands are taken as answered by output
// without a prompt (a pager, a menu) and are not portal candidates.
const kxwtPortalWindow = 5 * time.Second

// kxwtPortalCandidateLocked is the command a frame without walkdir records a
// portal for: the oldest command sent within kxwtPortalWindow, typed by the
// player, neither a step nor a look, in whose response no frame came yet,
// with nothing but steps sent after it (typed ahead). nil otherwise. Caller
// holds mapMu.
//
// Known limit: a server move (a summon) that arrives while such a command is
// still unanswered is read as its portal; deleting it on the map undoes it.
func (s *Session) kxwtPortalCandidateLocked(now time.Time) *kxwtCommand {
	var cand *kxwtCommand
	for i := range s.kxwtCmds {
		c := &s.kxwtCmds[i]
		if now.Sub(c.at) > kxwtPortalWindow {
			continue
		}
		if cand == nil {
			cand = c
			continue
		}
		if c.dir == "" {
			return nil
		}
	}
	if cand == nil || !cand.typed || cand.look || cand.dir != "" || cand.cmd == "" || cand.portalSeen {
		return nil
	}
	return cand
}

// kxwtRecordingLocked reports an OBS run on a session in kxwt mode: rooms
// are recorded by their frames (kxwt job worker), not by the single-step
// text recorder. Caller holds mapMu.
func (s *Session) kxwtRecordingLocked() bool {
	return s.mapKxwt != nil && s.kxwtFrames.Seen &&
		(s.mapRecordingMode == MapRecordingArmed || s.mapRecordingMode == MapRecordingRecording)
}

// mapKxwtJob is one room observation handed to the kxwt record worker.
type mapKxwtJob struct {
	Epoch    int64
	MapSetID int64
	Input    storage.KxwtRecordInput
}

// observeKxwtRoomLocked is the mapper path of a room block that carries a
// frame (ev may be nil for a frame whose block never completed). It replaces
// the text tracker and the single-step recorder for that block: a known vnum
// places the player at once, an unknown one is reconciled by text (and
// recorded during OBS). Returns the position, whether it changed, and a job
// for the worker. Caller holds mapMu; s.mapTracker is not nil.
func (s *Session) observeKxwtRoomLocked(ev *mapper.RoomEvent, frame *mapper.KxwtRoom) (mapper.Position, bool, *mapKxwtJob) {
	move := s.resolveKxwtMoveLocked(frame)
	tr := s.mapTracker
	idx := tr.Index()
	prevVnum := s.kxwtLastVnum
	prev := tr.Position()
	var prevCell *mapper.Coord
	if prev.Valid && prev.Confidence == mapper.Green && prev.EventDescribesCell {
		c := prev.Coord
		prevCell = &c
	}
	s.kxwtLastVnum = frame.Vnum
	popMove := move.kind == kxwtMoveStep

	var pos mapper.Position
	var changed bool
	room := idx.RoomByVnum(frame.Vnum)
	switch {
	case room != nil:
		pos, changed = tr.LocateVnum(ev, room, popMove)
	case ev != nil:
		pos, changed = tr.Reconcile(*ev)
		if pos.Valid && pos.Confidence != mapper.Red {
			if at := idx.Room(pos.Coord); at != nil && at.Vnum != 0 && at.Vnum != frame.Vnum {
				pos, _ = tr.LoseVnum(frame.Vnum)
				changed = true
			}
		}
	default:
		if pos = tr.Position(); pos.Valid && pos.Confidence != mapper.Red {
			pos, changed = tr.LoseVnum(frame.Vnum)
		}
	}

	if !s.kxwtRecordingLocked() || move.kind == kxwtMoveLook && room != nil {
		return pos, changed, nil
	}
	if s.mapRecordingMode == MapRecordingArmed {
		s.mapRecordingMode = MapRecordingRecording
		s.mapRecordingRevision++
	}
	in := storage.KxwtRecordInput{
		Vnum: frame.Vnum, Area: frame.Area, AreaName: frame.AreaName,
		X: frame.X, Y: frame.Y, Z: frame.Z, Plane: frame.Plane, HasPos: frame.HasPos,
		XSize: frame.XSize, YSize: frame.YSize,
		RecordBatchID: fmt.Sprintf("session-%d-kxwt-%d", s.sessionID, frame.Vnum),
		RecordOrigin:  fmt.Sprintf("session:%d", s.sessionID),
	}
	switch move.kind {
	case kxwtMoveStep:
		in.Dir, in.Command = move.dir, boundedMapText(move.command, 512)
	case kxwtMovePortal:
		in.Command = boundedMapText(move.command, 512)
	}
	if in.Dir != "" || in.Command != "" {
		in.FromVnum = prevVnum
		if prevCell != nil {
			if from := idx.Room(*prevCell); from != nil && (from.Vnum == 0 || from.Vnum == prevVnum) {
				in.FromCell = &storage.EdgeCell{Zone: prevCell.Zone, X: prevCell.X, Y: prevCell.Y, L: prevCell.L}
			}
		}
	}
	if room != nil {
		// Known room: only a passage may be missing.
		from := idx.RoomByVnum(prevVnum)
		if from == nil && in.FromCell != nil {
			from = idx.Room(*prevCell)
		}
		if from == nil || (in.Dir == "" && in.Command == "") || from.HasPassageTo(in.Dir, room.Coord) {
			return pos, changed, nil
		}
	} else {
		if ev == nil || ev.Obscured || !ev.Recordable() || !mapRecordingRoomComplete(*ev) {
			s.mapRecordingReason = fmt.Sprintf("room %d not recorded: its block is incomplete", frame.Vnum)
			s.mapRecordingRevision++
			return pos, changed, nil
		}
		// A room recorded from its text before kxwt was on, which the text
		// tracker found, gets the vnum instead of a twin.
		if pos.Valid && pos.Confidence == mapper.Green && pos.EventDescribesCell {
			if at := idx.Room(pos.Coord); at != nil && at.Vnum == 0 {
				in.Adopt = &storage.EdgeCell{Zone: pos.Coord.Zone, X: pos.Coord.X, Y: pos.Coord.Y, L: pos.Coord.L}
			}
		}
		hint := boundedMapText(ev.Hint, mapRecordingMaxHint)
		desc := boundedMapText(ev.Desc, mapRecordingMaxDesc)
		exits := boundedMapText(ev.Exits, mapRecordingMaxExits)
		in.Fields = storage.RoomFields{Hint: &hint, Desc: &desc, Exits: &exits}
	}
	s.mapRecordingWrites++
	s.mapRecordingRevision++
	return pos, changed, &mapKxwtJob{Epoch: s.mapRecordingEpoch, MapSetID: idx.MapSetID, Input: in}
}

// locateKxwtOrphanLocked handles a frame whose room block never completed:
// a known room number still places the player. Caller holds mapMu.
func (s *Session) locateKxwtOrphanLocked(frame *mapper.KxwtRoom) (ServerMsg, bool) {
	if s.mapTracker == nil {
		return ServerMsg{}, false
	}
	_, changed, job := s.observeKxwtRoomLocked(nil, frame)
	if job != nil {
		// Unreachable: an orphan frame is never recorded (no room text).
		s.mapRecordingWrites--
	}
	if !changed {
		return ServerMsg{}, false
	}
	return s.roomPositionMsgLocked(), true
}

// enqueueKxwtJob hands a job to the session's serial kxwt record worker,
// starting it when idle. Jobs run in arrival order, so a room is recorded
// before the passage out of it.
func (s *Session) enqueueKxwtJob(job mapKxwtJob) {
	s.kxwtJobMu.Lock()
	s.kxwtJobs = append(s.kxwtJobs, job)
	start := !s.kxwtJobRunning
	s.kxwtJobRunning = true
	s.kxwtJobMu.Unlock()
	if start {
		go func() {
			defer s.recoverGoroutine("kxwt record writer")
			s.runKxwtJobs()
		}()
	}
}

func (s *Session) runKxwtJobs() {
	for {
		s.kxwtJobMu.Lock()
		if len(s.kxwtJobs) == 0 {
			s.kxwtJobRunning = false
			s.kxwtJobMu.Unlock()
			return
		}
		job := s.kxwtJobs[0]
		s.kxwtJobs = s.kxwtJobs[1:]
		s.kxwtJobMu.Unlock()
		s.applyKxwtJob(job)
	}
}

func (s *Session) kxwtJobCurrent(job mapKxwtJob) bool {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	return (s.mapRecordingMode == MapRecordingRecording || s.mapRecordingMode == MapRecordingArmed) &&
		s.mapRecordingEpoch == job.Epoch && s.mapRecordingWrites > 0 &&
		s.mapTracker != nil && s.mapTracker.Index() != nil && s.mapTracker.Index().MapSetID == job.MapSetID
}

func (s *Session) applyKxwtJob(job mapKxwtJob) {
	if s.store == nil || !s.kxwtJobCurrent(job) {
		s.finishKxwtJob(job, nil, nil)
		return
	}
	var res storage.KxwtRecordResult
	in := job.Input
	in.Result = &res
	op := storage.TopologyOp{Kind: storage.TopoKxwtRecord, Kxwt: &in}
	s.mapReconcileMu.Lock()
	s.mapAutorecordCommitMu.Lock()
	err := func() error {
		lock := s.store.TopologyLock(job.MapSetID)
		lock.Lock()
		defer lock.Unlock()
		active, ok, err := s.store.GetActiveMapSetID(s.sessionID)
		if err != nil {
			return err
		}
		if !ok || active != job.MapSetID {
			return fmt.Errorf("active map set changed")
		}
		set, err := s.store.GetMapSet(active)
		if err != nil {
			return err
		}
		if !set.Editable {
			return fmt.Errorf("room autorecord requires an editable map set")
		}
		if !s.kxwtJobCurrent(job) {
			return errKxwtJobStale
		}
		_, err = s.applyTopologyToSet(job.MapSetID, op, TopologyWriteResult{SetID: job.MapSetID}, true)
		return err
	}()
	s.mapAutorecordCommitMu.Unlock()
	s.mapReconcileMu.Unlock()
	if err == errKxwtJobStale {
		err = nil
		s.finishKxwtJob(job, nil, nil)
		return
	}
	s.finishKxwtJob(job, &res, err)
}

var errKxwtJobStale = fmt.Errorf("kxwt job is stale")

// finishKxwtJob publishes a kxwt write: the rebuilt map, the position on the
// recorded room when the player is still in it, and the recording state
// (with the placement note, or the error that stopped recording).
func (s *Session) finishKxwtJob(job mapKxwtJob, res *storage.KxwtRecordResult, err error) {
	s.mapMu.Lock()
	current := s.mapRecordingEpoch == job.Epoch && s.mapRecordingWrites > 0
	if current {
		s.mapRecordingWrites--
		s.mapRecordingRevision++
	}
	if err != nil {
		if current {
			s.stopMapRecordingLocked("kxwt record: " + err.Error())
		}
	} else if res != nil && current && s.mapTracker != nil {
		if s.kxwtLastVnum == job.Input.Vnum {
			if room := s.mapTracker.Index().RoomByVnum(job.Input.Vnum); room != nil {
				s.mapTracker.RelocateRecorded(room)
			}
		}
		if res.Note != "" {
			s.mapRecordingReason = fmt.Sprintf("room %d: %s", job.Input.Vnum, res.Note)
		} else if res.Created || res.Adopted || res.Edge != "" {
			s.mapRecordingReason = ""
		}
	}
	position := s.roomPositionMsgLocked()
	state := s.mapRecordingStateLocked()
	s.mapMu.Unlock()
	if res != nil && err == nil {
		if position.Type != "" {
			s.broadcastMsg(position)
		}
		s.broadcastRoomsChanged(job.MapSetID)
	}
	s.broadcastMsg(mapRecordingMsg(state))
}

// kxwtStartJobLocked is the job that records the live room when OBS starts
// in kxwt mode and the map does not know the room's vnum. Caller holds mapMu.
func (s *Session) kxwtStartJobLocked() *mapKxwtJob {
	frame := s.lastRoom.Kxwt
	idx := s.mapTracker.Index()
	if frame == nil || idx == nil || idx.RoomByVnum(frame.Vnum) != nil {
		return nil
	}
	ev := s.lastRoom
	hint := boundedMapText(ev.Hint, mapRecordingMaxHint)
	desc := boundedMapText(ev.Desc, mapRecordingMaxDesc)
	exits := boundedMapText(ev.Exits, mapRecordingMaxExits)
	in := storage.KxwtRecordInput{
		Vnum: frame.Vnum, Area: frame.Area, AreaName: frame.AreaName,
		X: frame.X, Y: frame.Y, Z: frame.Z, Plane: frame.Plane, HasPos: frame.HasPos,
		XSize: frame.XSize, YSize: frame.YSize,
		Fields:        storage.RoomFields{Hint: &hint, Desc: &desc, Exits: &exits},
		RecordBatchID: fmt.Sprintf("session-%d-kxwt-%d", s.sessionID, frame.Vnum),
		RecordOrigin:  fmt.Sprintf("session:%d", s.sessionID),
	}
	if pos := s.mapTracker.Position(); pos.Valid && pos.Confidence == mapper.Green && pos.EventDescribesCell {
		if at := idx.Room(pos.Coord); at != nil && at.Vnum == 0 {
			in.Adopt = &storage.EdgeCell{Zone: pos.Coord.Zone, X: pos.Coord.X, Y: pos.Coord.Y, L: pos.Coord.L}
		}
	}
	s.kxwtLastVnum = frame.Vnum
	s.mapRecordingWrites++
	return &mapKxwtJob{Epoch: s.mapRecordingEpoch, MapSetID: idx.MapSetID, Input: in}
}

// kxwtFramelessResume is how many room blocks in a row without a frame turn
// kxwt mode off for the connection (the protocol was turned off in a way
// the client did not see): text tracking resumes with the last of them.
const kxwtFramelessResume = 3

// kxwtFramelessLocked counts a room block that came without a frame while
// frames have been seen, and reports whether that ends kxwt mode (the block
// is then tracked by its text). Caller holds mapMu.
func (s *Session) kxwtFramelessLocked() bool {
	s.kxwtFrameless++
	if s.kxwtFrameless < kxwtFramelessResume {
		return false
	}
	log.Printf("kxwt: %d room blocks without a frame; tracking by text again", s.kxwtFrameless)
	s.kxwtFrames.Reset()
	s.kxwtFrameless = 0
	return true
}
