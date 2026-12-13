package session

import (
	"log"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/storage"
)

// The death-trap move guard.
//
// A movement command the player sends by hand — typed, a hotkey, an alias, a
// trigger, a timer, #N or speedwalk, or MCP mud_send_command — is checked here
// before anything is written to the MUD: every one of them reaches the session
// through sendCommandWithTrace or sendTriggerCommand, and both ask
// guardMoveIntoDeathTrap right after the format's move matcher recognised the
// command as a step. The server-owned map walk writes its hops itself and
// plans around death traps, so it never comes here; the one-step permission
// below therefore never lets a walk into a trap.
//
// The guard asks the tracker where the step leads (Tracker.StepTargets: the
// position after every queued step, then the same seam/portal, grid face,
// corridor or coordinate-delta prediction Reconcile uses, through a pipe run)
// and refuses the step when any of those cells is an effective death trap:
// the room's own is_dt, or a dt annotation on a room or on an empty coordinate
// (Index.DeathTrapAt). With a 🔴 or unknown position it cannot know, and lets
// the command through.
//
// mapDTAllow is the one-step permission («Разрешить шаг в ловушку», #dtallow).
// The very next movement command consumes it, into a trap or not; a command
// that is not a step leaves it armed. It lives on the Session (per connection),
// so a disconnect drops it.

var dtGuardWhere = map[string]appi18n.Key{
	"N": appi18n.MapperDTGuardWhereN,
	"S": appi18n.MapperDTGuardWhereS,
	"E": appi18n.MapperDTGuardWhereE,
	"W": appi18n.MapperDTGuardWhereW,
	"U": appi18n.MapperDTGuardWhereU,
	"D": appi18n.MapperDTGuardWhereD,
}

// guardMoveIntoDeathTrap decides whether the recognised step in dir may be
// written. It consumes the one-step permission (any step does), and when it
// refuses the step it writes the local explanation to the game output. It
// takes mapMu itself; callers hold no mapper lock.
func (s *Session) guardMoveIntoDeathTrap(dir string) (blocked bool) {
	s.mapMu.Lock()
	allowed := s.mapDTAllow
	s.mapDTAllow = false
	intoTrap := false
	if s.mapTracker != nil {
		if cells, ok := s.mapTracker.StepTargets(dir); ok {
			idx := s.mapTracker.Index()
			for _, c := range cells {
				if idx.DeathTrapAt(c) {
					intoTrap = true
					break
				}
			}
		}
	}
	s.mapMu.Unlock()
	if allowed {
		s.broadcastMsg(mapDTAllowMsg(false))
	}
	if !intoTrap || allowed {
		return false
	}
	locale := s.appLocale()
	where := appi18n.Message(locale, dtGuardWhere[dir], nil)
	s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTGuardBlocked, map[string]string{"where": where}))
	return true
}

// SetDeathTrapStepAllowed arms or disarms the one-step permission and tells
// every attached tab. Returns the resulting state.
func (s *Session) SetDeathTrapStepAllowed(armed bool) bool {
	s.mapMu.Lock()
	s.mapDTAllow = armed
	s.mapMu.Unlock()
	s.broadcastMsg(mapDTAllowMsg(armed))
	return armed
}

// DeathTrapStepAllowed reports whether the one-step permission is armed.
func (s *Session) DeathTrapStepAllowed() bool {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	return s.mapDTAllow
}

// DeathTrapStepMsg is the restore-time snapshot of the permission.
func (s *Session) DeathTrapStepMsg() ServerMsg {
	return mapDTAllowMsg(s.DeathTrapStepAllowed())
}

func mapDTAllowMsg(armed bool) ServerMsg {
	value := armed
	return ServerMsg{Type: "map_dt_allow", MapDTAllow: &value}
}

// runDTAllowResult applies a #dtallow from a user script. An agent (MCP) may
// not arm it: the permission is the player's deliberate act.
func (s *Session) runDTAllowResult(arg string, fromAgent bool) {
	locale := s.appLocale()
	if fromAgent {
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowAgentRefused, nil))
		return
	}
	if arg == "off" {
		s.SetDeathTrapStepAllowed(false)
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowDisarmed, nil))
		return
	}
	s.SetDeathTrapStepAllowed(true)
	s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowArmed, nil))
}

// appLocale is the instance language for a server-authored line that is
// persisted into the game log. Read on the rare refusal path only.
func (s *Session) appLocale() appi18n.Locale {
	if s.store == nil {
		return appi18n.English
	}
	value, err := s.store.GetSetting("language")
	if err != nil {
		return appi18n.English
	}
	return appi18n.NormalizeLocale(value)
}

// appendLocalNotice writes one client-authored line to the main buffer, kept
// across reloads like other local echoes, in red so it is not mistaken for
// game text.
func (s *Session) appendLocalNotice(text string) {
	raw := "\x1b[1;31m" + text + "\x1b[0m"
	plain := text
	if s.store == nil {
		s.BroadcastEcho(raw)
		return
	}
	id, err := s.store.AppendLogEntry(s.sessionID, "main", raw, plain)
	if err != nil {
		log.Printf("death-trap guard notice failed: %v", err)
		return
	}
	s.broadcastEntryWithText(storage.LogEntry{ID: id, Buffer: "main", RawText: raw, PlainText: plain}, raw)
}
