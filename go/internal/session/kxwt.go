package session

import (
	"encoding/json"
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

// kxwtCommand is one command the player sent (input, key, alias, trigger,
// MCP) while the format reads kxwt: what a later frame may be the answer to.
type kxwtCommand struct {
	cmd  string
	dir  string // canonical direction when the command is a step
	look bool
	at   time.Time
}

const (
	// kxwtCommandCap bounds the outstanding command log.
	kxwtCommandCap = 32
	// kxwtCommandAge drops a command no frame answered within this long.
	kxwtCommandAge = 15 * time.Second
)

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

// noteKxwtCommandLocked records a command a later frame may answer. Caller
// holds mapMu.
func (s *Session) noteKxwtCommandLocked(command string, look bool) {
	if s.mapKxwt == nil {
		return
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return
	}
	dir, _ := s.moveDir(command)
	now := time.Now()
	s.pruneKxwtCommandsLocked(now)
	if len(s.kxwtCmds) >= kxwtCommandCap {
		s.kxwtCmds = append(s.kxwtCmds[:0], s.kxwtCmds[1:]...)
	}
	s.kxwtCmds = append(s.kxwtCmds, kxwtCommand{cmd: command, dir: dir, look: look, at: now})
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
	ev.Kxwt = frame
	if frame.Short != "" && !ev.Obscured {
		ev.Hint = frame.Short
	}
}

// locateKxwtOrphanLocked handles a frame whose room block never completed:
// a known room number still places the player. Returns the position message
// to broadcast. Caller holds mapMu.
func (s *Session) locateKxwtOrphanLocked(frame *mapper.KxwtRoom) (ServerMsg, bool) {
	return ServerMsg{}, false
}
