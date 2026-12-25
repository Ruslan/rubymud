package session

import (
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
)

// The death-trap move guard.
//
// A movement command the player sends by hand — typed, a hotkey, an alias, a
// trigger, a timer, #N or speedwalk, or MCP mud_send_command — is checked
// before anything is written to the MUD. A direction step is checked inside
// reserveManualMapMove, under the same lock that admits it to the one physical
// hop slot, so two steps sent at once cannot both be judged from the cell before
// either was queued. A command that is not a direction word but takes a recorded
// passage (a portal's command, a traversal phrase) is checked before its write.
// The server-owned map walk writes its hops itself and plans around death traps,
// so it never comes here; the one-step permission never lets a walk into a trap.
//
// The guard asks the tracker which cells the step could enter
// (Tracker.StepTargetsByLikelihood / CommandTargetsByLikelihood): from the end
// of the queue of unconfirmed steps (where the player stands if they all
// succeed) and from every cell some of them failing leaves the player in (each
// is answered on its own: a refused n does not cancel the e after it). A trap
// from the end of the queue refuses the step: the notice is written and the
// rest of the movement commands of the same input line or trigger action are
// dropped; its other commands still run. A trap only from another combination
// — or too many combinations to list, on a map with traps — holds the step
// (map_hold.go) until the queue is answered, then judges it again from the
// known position. With a 🔴 or unknown position the guard cannot know, and
// lets the command through.
//
// A death trap may carry a safety condition (no-fly: safe while $fly is 1). It
// is judged with the session's variables at the moment of the decision — the
// guard's admission, a held step's re-judge, route planning and every walk hop
// (trapVars) — never baked into the index. While it holds, the cell is not
// deadly: a step into it goes without the permission and leaves an armed one
// unspent. A held step is judged again with the values at re-judge time.
//
// mapDTAllow is the one-step permission («Разрешить шаг в ловушку», #dtallow).
// Only the player arms it, from an interactive source (the input line, a hotkey,
// a clicked button, the map pane's toolbar), never a trigger, a timer, #delay or
// MCP. The next movement command that is actually written to the MUD spends it,
// into a trap or not; a refused or unsent one does not, and a command that is not
// a step leaves it armed. It also ends when a map walk starts, after
// DeathTrapStepAllowTimeout, and with the connection.

// DeathTrapStepAllowTimeout is how long an armed one-step permission waits for
// its step.
const DeathTrapStepAllowTimeout = 60 * time.Second

var dtGuardWhere = map[string]appi18n.Key{
	"N":  appi18n.MapperDTGuardWhereN,
	"S":  appi18n.MapperDTGuardWhereS,
	"E":  appi18n.MapperDTGuardWhereE,
	"W":  appi18n.MapperDTGuardWhereW,
	"U":  appi18n.MapperDTGuardWhereU,
	"D":  appi18n.MapperDTGuardWhereD,
	"NE": appi18n.MapperDTGuardWhereNE,
	"NW": appi18n.MapperDTGuardWhereNW,
	"SE": appi18n.MapperDTGuardWhereSE,
	"SW": appi18n.MapperDTGuardWhereSW,
}

// dtAllowSources are the interactive sources that may arm the permission.
var dtAllowSources = map[string]bool{"input": true, "key": true, "button": true}

// trapVars reads the session's variables for a death trap's safety condition:
// the VM's lock-free copy, current as of the latest #var, so it may be called
// under mapMu. nil without a VM: every condition fails.
func (s *Session) trapVars() mapper.VarLookup {
	if s.vm == nil {
		return nil
	}
	return s.vm.Variable
}

// TrapVars is trapVars for the web layer's route planning (map-path, mud_path),
// which judges conditional death traps under the session's map lock.
func (s *Session) TrapVars() mapper.VarLookup { return s.trapVars() }

// dtConditionVarGuard reports the variables a death-trap safety condition of
// the active map set reads, for a line from an agent (nil: none). It takes
// mapMu, so the caller holds no VM or map lock.
func (s *Session) dtConditionVarGuard() func(string) bool {
	s.mapMu.Lock()
	var vars map[string]struct{}
	indexed := s.mapTracker != nil && s.mapTracker.Index() != nil
	if indexed {
		vars = s.mapTracker.Index().DTConditionVars()
	}
	s.mapMu.Unlock()
	if !indexed && s.store != nil {
		// No live index (no tracker yet, or it is being rebuilt): the stored
		// conditions of the active map set decide, as for mud_set_variable.
		// A failed read protects every variable rather than none.
		setID, ok, err := s.store.GetActiveMapSetID(s.sessionID)
		if err == nil && ok {
			vars, err = s.store.DTConditionVarsInSet(setID)
		}
		if err != nil {
			log.Printf("death-trap condition variables unreadable, every variable protected: %v", err)
			return func(string) bool { return true }
		}
	}
	if len(vars) == 0 {
		return nil
	}
	return func(name string) bool {
		_, ok := vars[name]
		return ok
	}
}

// anyDeathTrapLocked reports whether any of cells is a death trap that is
// deadly now (a conditional one whose condition fails). Caller holds mapMu.
func (s *Session) anyDeathTrapLocked(cells []mapper.Coord) bool {
	idx := s.mapTracker.Index()
	vars := s.trapVars()
	for _, c := range cells {
		if idx.DeadlyAt(c, vars) {
			return true
		}
	}
	return false
}

// anySafeTrapLocked reports whether any of cells is a conditional death trap
// whose condition holds now. Caller holds mapMu.
func (s *Session) anySafeTrapLocked(cells []mapper.Coord) bool {
	idx := s.mapTracker.Index()
	vars := s.trapVars()
	for _, c := range cells {
		if idx.SafeTrapAt(c, vars) {
			return true
		}
	}
	return false
}

// trapRisk is how a movement could end in a death trap.
type trapRisk int

const (
	trapNone         trapRisk = iota // safe from every cell the player may stand in
	trapLikely                       // into a trap from the end of the queue: refused
	trapHypothetical                 // only if some unconfirmed steps failed: held
)

// riskLocked classifies the cells a movement enters (Tracker.*ByLikelihood).
// When the tracker could not list every cell the queue may leave the player
// in, a map with death traps holds the movement: never sent on a partial
// answer, never refused on one either. safeTrap reports a safe movement that
// enters a conditional trap whose condition holds: it needs no permission and
// must not spend one. Caller holds mapMu.
func (s *Session) riskLocked(j mapper.StepJudgement) (risk trapRisk, safeTrap bool) {
	if s.anyDeathTrapLocked(j.Likely) {
		return trapLikely, false
	}
	if s.anyDeathTrapLocked(j.Hypothetical) {
		return trapHypothetical, false
	}
	if j.Truncated && s.mapTracker.Index().HasDeathTraps() {
		return trapHypothetical, false
	}
	return trapNone, s.anySafeTrapLocked(j.Likely) || s.anySafeTrapLocked(j.Hypothetical)
}

// stepRiskLocked: could the step in dir enter a death trap, is it allowed, and
// does it enter a conditional trap that is safe now? Caller holds mapMu.
func (s *Session) stepRiskLocked(dir string) (trapRisk, bool, bool) {
	// A map without death traps pays nothing for the guard.
	if s.mapTracker != nil && s.mapTracker.Index().HasDeathTraps() {
		if j, ok := s.mapTracker.StepTargetsByLikelihood(dir); ok {
			risk, safeTrap := s.riskLocked(j)
			return risk, s.mapDTAllow, safeTrap
		}
	}
	return trapNone, s.mapDTAllow, false
}

// mayBePassage is the lock-free pre-filter for a command that is not a direction
// word: true only when the installed index has a portal, traversal phrase or
// corridor with this command, so ordinary commands (trigger ones included)
// never take mapMu for the guard.
func (s *Session) mayBePassage(cmd string) bool {
	set := s.passageCommands.Load()
	if set == nil {
		return false
	}
	_, ok := (*set)[strings.ToLower(strings.TrimSpace(cmd))]
	return ok
}

// passageRiskLocked: does cmd take a recorded passage from where the player may
// stand, could that enter a trap, is it allowed, and does it enter a
// conditional trap that is safe now? Caller holds mapMu.
func (s *Session) passageRiskLocked(cmd string) (bool, trapRisk, bool, bool) {
	if s.mapTracker == nil {
		return false, trapNone, s.mapDTAllow, false
	}
	if !s.mapTracker.Index().HasDeathTraps() {
		// Nothing to judge: the command is one of the map's passage commands
		// (mayBePassage), and takes the hop slot like one.
		return true, trapNone, s.mapDTAllow, false
	}
	j, ok := s.mapTracker.CommandTargetsByLikelihood(cmd)
	if !ok || (len(j.Likely)+len(j.Hypothetical) == 0 && !j.Truncated) {
		return false, trapNone, s.mapDTAllow, false
	}
	risk, safeTrap := s.riskLocked(j)
	return true, risk, s.mapDTAllow, safeTrap
}

// dtAllowEpochs hands every session object its own map_dt_allow epoch: the
// process start in ms plus a counter, so a later session — after a reconnect
// or a restart — always has a larger one, well inside a JS safe integer.
var dtAllowEpochs atomic.Uint64

func init() { dtAllowEpochs.Store(uint64(time.Now().UnixMilli())) }

// noticeStepRefused writes the local explanation for a refused step in dir.
func (s *Session) noticeStepRefused(dir string) {
	locale := s.appLocale()
	where := appi18n.Message(locale, dtGuardWhere[dir], nil)
	s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTGuardBlocked, map[string]string{"where": where}))
}

func (s *Session) noticePassageRefused(cmd string) {
	s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTGuardBlockedPassage, map[string]string{"command": cmd}))
}

func (s *Session) noticeRestDropped(count int) {
	s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTGuardRestDropped, map[string]string{"count": strconv.Itoa(count)}))
}

// spendDeathTrapStep is called after a movement command was written: it spends
// an armed permission. The caller skips it for a movement into a conditional
// trap that was safe when it was admitted.
func (s *Session) spendDeathTrapStep() {
	s.mapMu.Lock()
	if !s.mapDTAllow {
		s.mapMu.Unlock()
		return
	}
	msg := s.setDTAllowLocked(false)
	s.mapMu.Unlock()
	s.broadcastMsg(msg)
}

// setDTAllowLocked changes the permission, gives the change a new sequence
// number (clients ignore an older one that arrives late) and (re)starts the
// timeout. Caller holds mapMu and broadcasts the returned message after
// unlocking.
func (s *Session) setDTAllowLocked(armed bool) ServerMsg {
	s.mapDTAllow = armed
	s.mapDTAllowSeq++
	next := s.mapDTAllowSeq
	if s.mapDTAllowTimer != nil {
		s.mapDTAllowTimer.Stop()
		s.mapDTAllowTimer = nil
	}
	s.mapDTAllowUntil = time.Time{}
	if armed {
		timeout := s.dtAllowTimeout
		if timeout <= 0 {
			timeout = DeathTrapStepAllowTimeout
		}
		s.mapDTAllowUntil = time.Now().Add(timeout)
		seq := next
		s.mapDTAllowTimer = time.AfterFunc(timeout, func() { s.expireDeathTrapStep(seq) })
	}
	return s.dtAllowMsgLocked()
}

// expireDeathTrapStep ends the permission armed with sequence seq when its time
// is up and nothing has changed it since.
func (s *Session) expireDeathTrapStep(seq uint64) {
	s.mapMu.Lock()
	if !s.mapDTAllow || s.mapDTAllowSeq != seq {
		s.mapMu.Unlock()
		return
	}
	msg := s.setDTAllowLocked(false)
	s.mapMu.Unlock()
	s.broadcastMsg(msg)
	s.appendLocalNotice(appi18n.Message(s.appLocale(), appi18n.MapperDTAllowExpired, nil))
}

// dtAllowMsgLocked is the current permission as a client message. Caller holds
// mapMu.
func (s *Session) dtAllowMsgLocked() ServerMsg {
	value := s.mapDTAllow
	if s.mapDTAllowEpoch == 0 {
		s.mapDTAllowEpoch = dtAllowEpochs.Add(1)
	}
	msg := ServerMsg{Type: "map_dt_allow", MapDTAllow: &value, MapDTAllowSeq: s.mapDTAllowSeq, MapDTAllowEpoch: s.mapDTAllowEpoch}
	if value && !s.mapDTAllowUntil.IsZero() {
		left := time.Until(s.mapDTAllowUntil).Milliseconds()
		if left < 1 {
			left = 1
		}
		msg.MapDTAllowLeftMS = left
	}
	return msg
}

// SetDeathTrapStepAllowed arms or disarms the one-step permission and tells
// every attached tab. Returns the resulting state.
func (s *Session) SetDeathTrapStepAllowed(armed bool) bool {
	s.mapMu.Lock()
	msg := s.setDTAllowLocked(armed)
	s.mapMu.Unlock()
	s.broadcastMsg(msg)
	return armed
}

// endDeathTrapStep withdraws an armed permission (a map walk started).
func (s *Session) endDeathTrapStep() {
	s.mapMu.Lock()
	if !s.mapDTAllow {
		s.mapMu.Unlock()
		return
	}
	msg := s.setDTAllowLocked(false)
	s.mapMu.Unlock()
	s.broadcastMsg(msg)
}

// DeathTrapStepAllowed reports whether the one-step permission is armed.
func (s *Session) DeathTrapStepAllowed() bool {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	return s.mapDTAllow
}

// DeathTrapStepMsg is the restore-time snapshot of the permission.
func (s *Session) DeathTrapStepMsg() ServerMsg {
	s.mapMu.Lock()
	defer s.mapMu.Unlock()
	return s.dtAllowMsgLocked()
}

// runDTAllowResult applies a #dtallow. Withdrawing ("off") is accepted from
// anywhere; arming only from an interactive source the player drives — the
// permission is the player's deliberate act, so a trigger, a timer, #delay or an
// agent (MCP, in any form) may not arm it.
func (s *Session) runDTAllowResult(arg, source string, fromAgent bool) {
	locale := s.appLocale()
	if arg == "off" {
		s.SetDeathTrapStepAllowed(false)
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowDisarmed, nil))
		return
	}
	if fromAgent || !dtAllowSources[source] {
		s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowAgentRefused, nil))
		return
	}
	s.SetDeathTrapStepAllowed(true)
	s.appendLocalNotice(appi18n.Message(locale, appi18n.MapperDTAllowArmed, nil))
}

// appLocale is the instance language for a server-authored line that is
// persisted into the game log. Read on the rare refusal path only. It is the
// effective locale (auto resolves to the system locale cached at startup),
// the one the web server and the UI use.
func (s *Session) appLocale() appi18n.Locale {
	if s.store == nil {
		return appi18n.ResolveLanguage("")
	}
	value, err := s.store.GetSetting(appi18n.LanguageSettingKey)
	if err != nil {
		return appi18n.ResolveLanguage("")
	}
	return appi18n.ResolveLanguage(value)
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
