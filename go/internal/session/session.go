package session

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/luascript"
	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

type clientSink struct {
	id   int
	name string
	send func(msg ServerMsg) error
}

// nextLiveWalkEpoch distinguishes successive live transports for the same
// persisted session row. Browser reconnects to the same transport retain the
// epoch; disconnect/connect creates a new Session and therefore a new epoch.
var nextLiveWalkEpoch atomic.Int64

type delayTask struct {
	id      string
	due     time.Time
	command string
}

type cmdItem struct {
	line   string
	source string
}

type Session struct {
	sessionID    int64
	mudAddr      string
	conn         net.Conn
	store        *storage.Store
	vm           *vm.VM
	clients      map[int]clientSink
	nextClientID int
	mu           sync.Mutex
	closed       bool
	timers       map[string]*Timer
	timersMu     sync.Mutex
	delays       map[string]*delayTask
	delaysMu     sync.Mutex
	cmdQueue     chan cmdItem
	done         chan struct{}

	outputBatch      []ClientLogEntry
	outputBatchHints []ServerMsg
	batchActive      bool
	batchOldestLine  time.Time
	batchLatency     latencyAggregate

	readSrc      io.Reader
	initCmds     string
	mccpOn       bool
	mccpAccepted bool
	zlibCloser   io.Closer

	mccpActive            atomic.Bool
	mccpCompressedBytes   atomic.Uint64
	mccpDecompressedBytes atomic.Uint64

	lastCommandAt time.Time
	ansiCarry     map[string]string

	// Mapper position tracker. mapDetector detects room blocks in the
	// incoming line pipeline; mapTracker holds the dead-reckoning state machine
	// over the active set's in-memory index. Both are guarded by mapMu (never the
	// hot-path s.mu). Nil until the active set is loaded.
	//
	// mapDetector is a mapper.RoomDetector INTERFACE, not the concrete accumulator.
	// The room-format detector interface lets a session parse either with a
	// declarative regex spec or with a contributed Go detector. Past this field
	// nothing upstream can tell the difference.
	//
	// lastRoom is the most recent completed room block the parser produced (the
	// "live room" the player is standing in). It is retained so a human write
	// ("record this room into the map") can use the game's own
	// text instead of asking the user to retype it. Guarded by mapMu; lastRoomOK
	// distinguishes "no room seen yet" from an empty event.
	//
	// mapFormatRef/mapProfileID/mapProfileName/mapProfileErr describe WHICH room
	// format mapDetector came from — the sessions.mapper_format reference it
	// resolved from, the mapper_profiles row id when it is a db: reference (0
	// otherwise), the display name, and, when the assignment could not be honoured,
	// why the session fell back to the default. Resolved once per detector
	// (re)build in LoadMapperProfile, never per line. Guarded by mapMu alongside
	// mapDetector so the detector and its provenance can never disagree.
	//
	// mapProfileMu serializes LoadMapperProfile's resolve+swap so two concurrent
	// admin edits cannot interleave and leave the session running the OLDER
	// profile. It is deliberately NOT mapMu: resolution reads the DB, and mapMu
	// must not be held across a DB read (a concurrent MCP mud_where would block on
	// it). Lock order is always mapProfileMu -> mapMu, never the reverse.
	//
	// mapDetectorFellBack / mapDetectorDisabled are the crash latches. The first is
	// set once a panicking detector has been swapped for the default; if the
	// default then panics too, the second drops the detector entirely and the hot
	// path returns early, so a permanently-panicking detector costs ONE stack dump
	// rather than one per incoming line. Both are cleared by an explicit
	// LoadMapperProfile. mapDetectorDisabled is also set when no detector could be
	// built at all, so a nil detector never reaches the hot path.
	mapProfileMu sync.Mutex
	mapMu        sync.Mutex
	mapDetector  mapper.RoomDetector
	// mapMoves is the movement vocabulary of mapDetector's format (see
	// syncFormatRulesLocked), readable without mapMu by the command path; nil
	// means the default vocabulary.
	mapMoves atomic.Pointer[mapper.MoveTable]
	// kxwt (kxwt.go): the format's opt-in (mapMu), lock-free mirrors for the
	// line path, the frame being assembled, the commands a frame may answer.
	mapKxwt        *mapper.KxwtConfig
	kxwtOn         atomic.Bool
	kxwtShow       atomic.Bool
	kxwtFrames     mapper.KxwtFrames
	kxwtEnableSent bool
	kxwtCmds       []kxwtCommand
	kxwtLastVnum   int64
	// kxwtFrameless counts room blocks in a row without a frame (kxwt.go).
	kxwtFrameless int
	// kxwtNow is the kxwt command log's clock: time.Now unless a test sets it.
	kxwtNow func() time.Time
	// kxwtJobs is the kxwt record worker's queue (kxwtJobMu, never mapMu).
	kxwtJobMu            sync.Mutex
	kxwtJobs             []mapKxwtJob
	kxwtJobRunning       bool
	mapDetectorFellBack  bool
	mapDetectorDisabled  bool
	mapTracker           *mapper.Tracker
	lastRoom             mapper.RoomEvent
	lastRoomOK           bool
	mapFormatRef         string
	mapProfileID         int64
	mapProfileName       string
	mapProfileErr        string
	mapRecordingMode     MapRecordingMode
	mapRecordingReason   string
	mapRecordingPending  []PendingMapMove
	mapRecordingConflict *MapRecordingConflictSnapshot
	mapRecordingSequence uint64
	mapRecordingEpoch    int64
	mapRecordingRevision uint64
	mapRecordingTimer    *time.Timer
	// mapRecordingClock and mapRecordingTimerDisabled are test seams. Production
	// uses time.Now and one bounded timer for the pending step; tests can advance a clock
	// and invoke expiry deterministically without sleeping or leaking timers.
	mapRecordingClock         func() time.Time
	mapRecordingTimerDisabled bool
	// A reserved single-step write is counted until its detached transaction has
	// either committed or been refused. The parser never waits for SQLite.
	// mapAutorecordCommitMu is the short lifecycle reservation immediately
	// around the final current-job check and SQLite commit. It gives immediate
	// stop/timeout paths an atomic winner without holding mapMu during storage.
	mapAutorecordCommitMu   sync.Mutex
	mapRecordingWrites      int
	mapReconcileMu          sync.Mutex
	mapReconcilePreview     *MapReconciliationPreview
	mapReconcileApplying    bool
	mapReconcileAfterCommit func() // test barrier after DB commit, before publication
	// Test-only barrier immediately before an autorecord transaction reserves the
	// lifecycle/topology locks. The goroutine has already performed its current-job
	// check when this hook runs, so cancellation in the hook must still fence the
	// transaction before it can commit.
	mapAutorecordBeforeCommit func()
	// Test-only commit-boundary seams. Internal parser stops deliberately do not
	// wait on SQLite; if they arrive after the final current-job check, the worker
	// must publish the transaction that already won rather than hide its result.
	mapAutorecordAfterCurrentCheck func()
	mapAutorecordAfterCommit       func()
	mapScanSequence                uint64
	mapScanLast                    mapScanKey
	mapScanLastOK                  bool
	mapScanCapture                 *mapScanCapture
	// mapScanKnown: the last real scan hint per room exit on this connection
	// (knownMapScanHintLocked).
	mapScanKnown          map[string]string
	mapScanAfterBoundary  *mapScanJob
	mapAutorecordBoundary *mapAutorecordBoundary
	mapScanTimer          *time.Timer
	mapScanSnapshot       *ServerMsg

	// mapWalk is a server-owned, confirmation-paced route. It deliberately has a
	// separate lock from mapMu: path/tracker reads stay short and no network write
	// or client broadcast happens while either lock is held.
	mapWalkMu sync.Mutex
	// mapWalkIOMu gates parser reconciliation while a physical route command is
	// being written. It is intentionally separate from lifecycle mutexes: Close
	// can close a stuck transport without waiting for this gate.
	mapWalkIOMu sync.RWMutex
	mapWalk     *mapWalkJob
	// manualMoveReserved occupies the same physical-hop slot while a user
	// command is between barrier admission and tracker FIFO publication.
	manualMoveReserved bool
	// manualMoveKeepsDTAllow: the reserved manual movement enters a conditional
	// death trap that was safe when it was admitted, so writing it does not
	// spend the one-step permission. Set with the reservation, read and cleared
	// by the write (commitManualMapMove, finishPassageMove); under mapWalkMu.
	manualMoveKeepsDTAllow bool
	// mapDTAllow is the armed one-step permission to walk into a death trap
	// (map_deathtrap.go); with its sequence number, deadline and timeout timer.
	// Guarded by mapMu. dtAllowTimeout overrides DeathTrapStepAllowTimeout in
	// tests.
	mapDTAllow      bool
	mapDTAllowSeq   uint64
	mapDTAllowUntil time.Time
	mapDTAllowTimer *time.Timer
	dtAllowTimeout  time.Duration
	// dtMarks logs the death-trap marks applied to the live index, so an index
	// built from storage while a mark was being written gets it replayed when
	// it is installed (installIndexOverlaysLocked). Guarded by mapMu.
	dtMarks   []dtMarkEntry
	dtMarkSeq uint64
	// passageCommands is the installed index's portal/phrase/corridor command
	// strings (mapper.Index.PassageCommands): the guard takes mapMu for a
	// non-direction command only when it is one of them.
	passageCommands atomic.Pointer[map[string]struct{}]
	// The death-trap guard's hold (map_hold.go): the held step and what waits
	// behind it, guarded by holdMu (taken before, never inside, mapMu).
	// holdWaiting lets the read loop skip checkHold without the lock.
	holdMu        sync.Mutex
	hold          *dtHold
	holdGen       uint64
	holdWaiting   atomic.Bool
	dtHoldTimeout time.Duration // tests; 0 = holdTimeout's default
	// lineGate keeps a MUD line's movement decisions after its trigger
	// effects (line_gate.go): the read loop holds it for writing from the room
	// parser to the end of the line; checkHold holds it for reading and skips
	// while a line is in progress (that line checks once it is done).
	// lineDefer (under lineMu) holds the walk work the current line put off:
	// a hop, or a replacement walk, goes out once the line is done.
	lineGate  sync.RWMutex
	lineMu    sync.Mutex
	lineDefer lineDeferred
	// mapDTAllowEpoch identifies this session object in map_dt_allow messages:
	// sequence numbers restart with a new session, so a client orders by
	// (epoch, seq). Set once at first use; guarded by mapMu.
	mapDTAllowEpoch uint64
	// testAfterIndexBuild runs after buildActiveIndex read storage. Nil in
	// production.
	testAfterIndexBuild func()
	// testBeforePassageWrite runs between a passage command's admission and
	// its write. Nil in production.
	testBeforePassageWrite func()
	nextWalk               uint64
	nextWalkRequest        uint64
	// nextWalkOpts are the options of request nextWalkRequest. Only the newest
	// request ever becomes a job (an older one is superseded), so the job made
	// from it takes these. Guarded by mapWalkMu.
	nextWalkOpts MapWalkOptions
	mapWalkEpoch int64
	// Test-only interleaving hook. Nil in production.
	mapWalkBeforeTimeoutInvalidate func()
	// Test-only hook after a manual FIFO has been published but before its stale
	// paused snapshot is broadcast. Nil in production.
	mapWalkBeforeManualPausedBroadcast func()
	// Test-only hook after dispatch claims the job and before any route write.
	mapWalkBeforeDispatchWrite func()
	// Test-only hook after the opener is written and before delayed-wait state is published.
	mapWalkAfterOpenWrite func()
	// lua is the running Lua engine (lua.go), nil without scripts. Swapped by
	// ReloadLua under luaReloadMu; read lock-free on the line path.
	lua         atomic.Pointer[luascript.Engine]
	luaReloadMu sync.Mutex
	luaMu       sync.Mutex
	luaActivity *luaActivityLog
	luaClosed   bool
	// luaTestOptions adjusts the engine options; luaTestAfterCheck runs in
	// ReloadLua between the closed check and the swap (tests only).
	luaTestOptions    func(*luascript.Options)
	luaTestAfterCheck func()
}

func New(sessionID int64, mudAddr string, store *storage.Store, v *vm.VM, initCmds string, mccpOn bool) (*Session, error) {
	dialer := net.Dialer{KeepAlive: 30 * time.Second}
	conn, err := dialer.Dial("tcp", mudAddr)
	if err != nil {
		return nil, err
	}

	s := &Session{
		sessionID:        sessionID,
		mapWalkEpoch:     nextLiveWalkEpoch.Add(1),
		mudAddr:          mudAddr,
		conn:             conn,
		store:            store,
		vm:               v,
		clients:          make(map[int]clientSink),
		timers:           make(map[string]*Timer),
		delays:           make(map[string]*delayTask),
		cmdQueue:         make(chan cmdItem, 100),
		done:             make(chan struct{}),
		readSrc:          conn,
		initCmds:         initCmds,
		mccpOn:           mccpOn,
		ansiCarry:        make(map[string]string),
		mapRecordingMode: MapRecordingOff,
	}

	s.restoreTimers()

	v.SetTimerControl(s)
	s.startLua()

	go s.runTimerLoop()
	go s.runCommandDispatcher()

	return s, nil
}

func (s *Session) runCommandDispatcher() {
	defer s.recoverGoroutine("command dispatcher")

	for {
		select {
		case item := <-s.cmdQueue:
			if item.source == "" {
				item.source = "scheduler"
			}
			if err := s.SendCommand(item.line, item.source); err != nil {
				log.Printf("scheduler send command error: %v", err)
			}
			time.Sleep(50 * time.Millisecond)
		case <-s.done:
			return
		}
	}
}

func (s *Session) runTimerLoop() {
	defer s.recoverGoroutine("timer loop")

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	lastRemSecs := make(map[string]int)

	for {
		select {
		case <-ticker.C:
			s.timersMu.Lock()
			changed := false
			var commandsToRun []string

			for name, t := range s.timers {
				rem, cmds := t.CheckSubscriptions()
				if last, ok := lastRemSecs[name]; ok && last != rem && rem >= 0 {
					// Second boundary crossed
					if len(cmds) > 0 {
						commandsToRun = append(commandsToRun, cmds...)
					}
				}
				lastRemSecs[name] = rem

				if t.Check() {
					changed = true
				}
			}
			if changed {
				s.BroadcastTick()
			}
			s.timersMu.Unlock()

			// Handle delays
			now := time.Now()
			s.delaysMu.Lock()
			for id, task := range s.delays {
				if now.After(task.due) {
					commandsToRun = append(commandsToRun, task.command)
					delete(s.delays, id)
				}
			}
			s.delaysMu.Unlock()

			// Queue commands
			for _, cmd := range commandsToRun {
				select {
				case s.cmdQueue <- cmdItem{line: cmd, source: "scheduler"}:
				default:
					log.Printf("command queue full, dropping scheduled command: %s", cmd)
				}
			}
		case <-s.done:
			return
		}
	}
}

func (s *Session) recoverGoroutine(name string) {
	if r := recover(); r != nil {
		log.Printf("%s panic: %v\n%s", name, r, debug.Stack())
		_ = s.Close()
	}
}

func (s *Session) BroadcastTick() {
	// Caller must hold s.timersMu
	s.mu.Lock()
	if len(s.clients) == 0 {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	var snapshots []TimerSnapshot
	for name, t := range s.timers {
		if name == "ticker" || t.Enabled {
			snapshots = append(snapshots, t.Snapshot())
		}
	}

	s.broadcastMsg(ServerMsg{
		Type:   "tick",
		Timers: snapshots,
	})
}

// TimerControl implementation
func (s *Session) TickOn(name string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	if t.On() {
		s.BroadcastTick()
		s.persistTimer(t)
	}
}

func (s *Session) ensureTimer(name string) *Timer {
	t, ok := s.timers[name]
	if ok {
		return t
	}

	// Try to load from declaration (works for both named and 'ticker')
	if t := s.loadProfileTimerDeclaration(name); t != nil {
		s.timers[name] = t
		s.persistTimer(t)
		s.persistSubscriptions(t)
		return t
	}

	// Fallback to default auto-create
	t = NewTimer(name, 60*time.Second)
	s.timers[name] = t
	return t
}

func (s *Session) resolveTimerSubscriptions(name string) map[int][]string {
	if s.store == nil {
		return nil
	}

	profileIDs, err := s.store.GetOrderedProfileIDs(s.sessionID)
	if err != nil || len(profileIDs) == 0 {
		return nil
	}

	resolvedSubs := make(map[int][]string)

	for i := len(profileIDs) - 1; i >= 0; i-- {
		profileID := profileIDs[i]
		subs, err := s.store.GetProfileTimerSubscriptions(profileID, name)
		if err != nil {
			continue
		}

		for _, sub := range subs {
			if sub.IsRemoval {
				if sub.IsBulk {
					delete(resolvedSubs, sub.Second)
				} else {
					cmds := resolvedSubs[sub.Second]
					newCmds := make([]string, 0, len(cmds))
					for _, cmd := range cmds {
						if cmd != sub.Command {
							newCmds = append(newCmds, cmd)
						}
					}
					if len(newCmds) > 0 {
						resolvedSubs[sub.Second] = newCmds
					} else {
						delete(resolvedSubs, sub.Second)
					}
				}
			} else {
				cmds := resolvedSubs[sub.Second]
				exists := false
				for _, cmd := range cmds {
					if cmd == sub.Command {
						exists = true
						break
					}
				}
				if !exists {
					resolvedSubs[sub.Second] = append(resolvedSubs[sub.Second], sub.Command)
				}
			}
		}
	}

	return resolvedSubs
}

func (s *Session) loadProfileTimerDeclaration(name string) *Timer {
	if s.store == nil {
		return nil
	}
	profileIDs, err := s.store.GetOrderedProfileIDs(s.sessionID)
	if err != nil || len(profileIDs) == 0 {
		return nil
	}

	var resolvedTimer *storage.ProfileTimer
	var hasDeclaration bool

	// Process in reverse to go from base (lowest priority) to primary (highest priority)
	for i := len(profileIDs) - 1; i >= 0; i-- {
		profileID := profileIDs[i]
		d, err := s.store.GetProfileTimer(profileID, name)
		if err == nil && d != nil {
			hasDeclaration = true
			if resolvedTimer == nil {
				resolvedTimer = &storage.ProfileTimer{
					Name:       name,
					Icon:       d.Icon,
					CycleMS:    d.CycleMS,
					RepeatMode: d.RepeatMode,
				}
			} else {
				// Scalar Field Override Rules: later profile wins
				if d.Icon != "" {
					resolvedTimer.Icon = d.Icon
				}
				if d.CycleMS > 0 {
					resolvedTimer.CycleMS = d.CycleMS
				}
				if d.RepeatMode != "" {
					resolvedTimer.RepeatMode = d.RepeatMode
				}
			}
		}
	}

	// For default ticker, even if no explicit ProfileTimer is found, we should still return a default ticker
	// and merge its subscriptions, because ticker is always available by default.
	if name == "ticker" {
		t := NewTimer("ticker", 60*time.Second)
		if resolvedTimer != nil {
			if resolvedTimer.CycleMS > 0 {
				t.Cycle = time.Duration(resolvedTimer.CycleMS) * time.Millisecond
				t.CycleMS = resolvedTimer.CycleMS
			}
			t.Icon = resolvedTimer.Icon
			if resolvedTimer.RepeatMode != "" {
				t.RepeatMode = resolvedTimer.RepeatMode
			}
		}
		if resolved := s.resolveTimerSubscriptions("ticker"); resolved != nil {
			t.Subscriptions = resolved
		}
		return t
	}

	// For named timers, if none of the active profiles declared it, return nil
	if !hasDeclaration {
		return nil
	}

	cycleMS := resolvedTimer.CycleMS
	if cycleMS <= 0 {
		cycleMS = 60000 // default 60s
	}
	t := NewTimer(name, time.Duration(cycleMS)*time.Millisecond)
	t.Icon = resolvedTimer.Icon
	t.RepeatMode = resolvedTimer.RepeatMode
	if t.RepeatMode == "" {
		t.RepeatMode = "repeating"
	}

	if resolved := s.resolveTimerSubscriptions(name); resolved != nil {
		t.Subscriptions = resolved
	}
	return t
}

func (s *Session) mergeTickerSubscriptionsFromAllProfiles(t *Timer) {
	s.applyMergedTickerSubscriptions(t)
}

func (s *Session) applyMergedTickerSubscriptions(t *Timer) {
	if resolved := s.resolveTimerSubscriptions(t.Name); resolved != nil {
		t.mu.Lock()
		t.Subscriptions = resolved
		t.mu.Unlock()
	}
}

func (s *Session) TickOff(name string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	if t, ok := s.timers[name]; ok {
		if t.Off() {
			s.BroadcastTick()
			s.persistTimer(t)
		}
	}
}

func (s *Session) TickReset(name string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	if t.Reset() {
		s.BroadcastTick()
		s.persistTimer(t)
	}
}

func (s *Session) TickSet(name string, seconds float64) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	if t.Set(time.Duration(seconds * float64(time.Second))) {
		s.BroadcastTick()
		s.persistTimer(t)
		s.persistProfileTimerDeclaration(t)
	}
}

func (s *Session) TickSize(name string, seconds float64) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	if t.Size(time.Duration(seconds * float64(time.Second))) {
		s.BroadcastTick()
		s.persistTimer(t)
		s.persistProfileTimerDeclaration(t)
	}
}

func (s *Session) TickIcon(name string, icon string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	t.SetIcon(icon)
	s.BroadcastTick()
	s.persistTimer(t)
	s.persistProfileTimerDeclaration(t)
}

func (s *Session) TickMode(name string, mode string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	t.mu.Lock()
	t.RepeatMode = mode
	t.mu.Unlock()
	s.BroadcastTick()
	s.persistTimer(t)
	s.persistProfileTimerDeclaration(t)
}

func (s *Session) persistProfileTimerDeclaration(t *Timer) {
	if s.store == nil {
		return
	}
	profileID, err := s.store.GetPrimaryProfileID(s.sessionID)
	if err != nil {
		return
	}
	timerDecl := storage.ProfileTimer{
		ProfileID:  profileID,
		Name:       t.Name,
		CycleMS:    t.CycleMS,
		Icon:       t.Icon,
		RepeatMode: t.RepeatMode,
	}
	if timerDecl.RepeatMode == "" {
		timerDecl.RepeatMode = "repeating"
	}
	if err := s.store.SaveProfileTimer(timerDecl); err != nil {
		log.Printf("failed to persist profile timer declaration %q: %v", t.Name, err)
	}
}

func (s *Session) SubscribeTimer(name string, second int, command string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)

	t.mu.Lock()
	// Deduplicate: check if command already exists for this second
	exists := false
	for _, existing := range t.Subscriptions[second] {
		if existing == command {
			exists = true
			break
		}
	}
	if !exists {
		t.Subscriptions[second] = append(t.Subscriptions[second], command)
	}
	t.mu.Unlock()

	// Parent rows first: timer_subscriptions references timers(session_id, name),
	// and a timer no profile declares has no row until persistTimer writes it.
	s.persistTimer(t)
	s.persistSubscriptions(t)
	s.persistProfileTimerDeclaration(t)

	if !exists {
		s.appendProfileTimerSubscription(t, second, command, false, false)
	}
}

// appendProfileTimerSubscription records a subscription or removal in the
// primary profile. profile_timer_subscriptions references
// profile_timers(profile_id, name), and a timer inherited from a lower profile
// or created by #tick reset/on has no declaration in the primary profile yet:
// one is created from the timer first (an existing one is left as it is), or
// the foreign key refuses the row and the change is lost.
func (s *Session) appendProfileTimerSubscription(t *Timer, second int, command string, isRemoval bool, isBulk bool) {
	if s.store == nil {
		return
	}
	profileID, err := s.store.GetPrimaryProfileID(s.sessionID)
	if err != nil {
		return
	}
	timerName := t.Name
	snapshot := t.Snapshot()

	err = s.store.Transaction(func(store *storage.Store) error {
		if _, err := store.GetProfileTimer(profileID, timerName); errors.Is(err, gorm.ErrRecordNotFound) {
			decl := storage.ProfileTimer{
				ProfileID:  profileID,
				Name:       timerName,
				CycleMS:    snapshot.CycleMS,
				Icon:       snapshot.Icon,
				RepeatMode: snapshot.RepeatMode,
			}
			if decl.RepeatMode == "" {
				decl.RepeatMode = "repeating"
			}
			if err := store.SaveProfileTimer(decl); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		subs, err := store.GetProfileTimerSubscriptions(profileID, timerName)
		if err != nil {
			return err
		}

		maxSort := -1
		for _, existing := range subs {
			if existing.Second == second && existing.SortOrder > maxSort {
				maxSort = existing.SortOrder
			}
		}

		sub := storage.ProfileTimerSubscription{
			ProfileID: profileID,
			TimerName: timerName,
			Second:    second,
			SortOrder: maxSort + 1,
			Command:   command,
			IsRemoval: isRemoval,
			IsBulk:    isBulk,
		}

		return store.SaveProfileTimerSubscription(sub)
	})
	if err != nil {
		log.Printf("failed to record profile timer subscription for %q: %v", timerName, err)
	}
}

func (s *Session) UnsubscribeTimer(name string, second int) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	if t, ok := s.timers[name]; ok {
		t.mu.Lock()
		delete(t.Subscriptions, second)
		t.mu.Unlock()

		s.persistTimer(t)
		s.persistSubscriptions(t)

		s.appendProfileTimerSubscription(t, second, "", true, true)
	}
}

func (s *Session) UnsubscribeTimerExact(name string, second int, command string) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	if t, ok := s.timers[name]; ok {
		t.mu.Lock()
		cmds := t.Subscriptions[second]
		newCmds := make([]string, 0, len(cmds))
		modified := false
		for _, cmd := range cmds {
			if cmd != command {
				newCmds = append(newCmds, cmd)
			} else {
				modified = true
			}
		}
		if len(newCmds) > 0 {
			t.Subscriptions[second] = newCmds
		} else {
			delete(t.Subscriptions, second)
		}
		t.mu.Unlock()

		if modified {
			s.persistTimer(t)
			s.persistSubscriptions(t)

			s.appendProfileTimerSubscription(t, second, command, true, false)
		}
	}
}

func (s *Session) ScheduleDelay(id string, seconds float64, command string) error {
	s.delaysMu.Lock()
	defer s.delaysMu.Unlock()

	if len(s.delays) >= 50 {
		return fmt.Errorf("too many pending delays (max 50)")
	}

	// If id is empty, use a generated one
	if id == "" {
		id = "auto_" + time.Now().Format("150405.000000")
	}

	// Guardrail: minimum 100ms effective delay
	delay := time.Duration(seconds * float64(time.Second))
	if delay < 100*time.Millisecond {
		delay = 100 * time.Millisecond
	}

	s.delays[id] = &delayTask{
		id:      id,
		due:     time.Now().Add(delay),
		command: command,
	}
	return nil
}

func (s *Session) CancelDelay(id string) {
	s.delaysMu.Lock()
	defer s.delaysMu.Unlock()
	delete(s.delays, id)
}

func (s *Session) GetTimerCycleSeconds(name string) int {
	s.timersMu.Lock()
	t, ok := s.timers[name]
	s.timersMu.Unlock()

	if ok {
		t.mu.Lock()
		defer t.mu.Unlock()
		cycle := int(t.Cycle.Seconds())
		if cycle == 0 && name == "ticker" {
			return 60 // Default cycle for default ticker
		}
		return cycle
	}

	// Not in runtime, check declaration using layered active profile resolution
	if s.store != nil {
		if tDecl := s.loadProfileTimerDeclaration(name); tDecl != nil {
			cycle := int(tDecl.Cycle.Seconds())
			if cycle == 0 && name == "ticker" {
				return 60
			}
			return cycle
		}
	}

	return 60 // Default cycle for any unknown named timer
}

func (s *Session) TickAdjust(name string, deltaSeconds float64) {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	t := s.ensureTimer(name)
	if t.Adjust(deltaSeconds) {
		s.BroadcastTick()
		s.persistTimer(t)
	}
}

func (s *Session) persistTimer(t *Timer) {
	if s.store == nil {
		return
	}

	snapshot := t.Snapshot()
	record := storage.TimerRecord{
		SessionID:   s.sessionID,
		Name:        snapshot.Name,
		CycleMS:     snapshot.CycleMS,
		RemainingMS: snapshot.RemainingMS,
		Enabled:     snapshot.Enabled,
		Icon:        snapshot.Icon,
		RepeatMode:  snapshot.RepeatMode,
	}

	if snapshot.Enabled && snapshot.CycleMS > 0 {
		at := storage.SQLiteTime{Time: snapshot.NextTickAt}
		record.NextTickAt = &at
	}

	if err := s.store.SaveTimer(record); err != nil {
		log.Printf("failed to persist timer %q: %v", t.Name, err)
	}
}

func (s *Session) persistSubscriptions(t *Timer) {
	if s.store == nil {
		return
	}

	t.mu.Lock()
	// Create a copy of subscriptions to avoid holding lock during DB operations
	subsCopy := make(map[int][]string)
	for k, v := range t.Subscriptions {
		subsCopy[k] = append([]string{}, v...)
	}
	t.mu.Unlock()

	err := s.store.Transaction(func(store *storage.Store) error {
		if err := store.ClearAllSubscriptions(s.sessionID, t.Name); err != nil {
			return err
		}

		for second, commands := range subsCopy {
			for i, cmd := range commands {
				subRecord := storage.TimerSubscriptionRecord{
					SessionID: s.sessionID,
					TimerName: t.Name,
					Second:    second,
					SortOrder: i,
					Command:   cmd,
				}
				if err := store.SaveSubscription(subRecord); err != nil {
					return err
				}
			}
		}
		return nil
	})

	if err != nil {
		log.Printf("failed to persist subscriptions for timer %q: %v", t.Name, err)
	}
}

func (s *Session) restoreTimers() {
	newTimers := make(map[string]*Timer)

	if s.store != nil {
		timers, err := s.store.GetTimers(s.sessionID)
		if err != nil {
			log.Printf("failed to load persisted timers: %v", err)
		} else {
			subs, err := s.store.GetSubscriptions(s.sessionID)
			if err != nil {
				log.Printf("failed to load timer subscriptions: %v", err)
			}

			for _, rt := range timers {
				cycleMS := rt.CycleMS
				enabled := rt.Enabled

				if cycleMS <= 0 {
					if rt.Name == "ticker" {
						cycleMS = 60000 // Fallback to 60s for default ticker
					} else {
						enabled = false // Disable broken named timers
						cycleMS = 60000 // Keep a safe positive cycle even if disabled
					}
				}

				if enabled && rt.NextTickAt == nil {
					log.Printf("timer %q in session %d had enabled=true but next_tick_at=NULL, forcing disabled", rt.Name, s.sessionID)
					enabled = false
				}

				t := NewTimer(rt.Name, time.Duration(cycleMS)*time.Millisecond)
				t.Enabled = enabled
				t.Icon = rt.Icon
				t.RemainingMS = rt.RemainingMS
				t.RepeatMode = rt.RepeatMode
				if t.RepeatMode == "" {
					t.RepeatMode = "repeating"
				}

				if enabled && rt.NextTickAt != nil {
					nextAt := rt.NextTickAt.Time
					now := time.Now()

					if now.After(nextAt) {
						// Timer was running while server was down
						if rt.RepeatMode == "one_shot" {
							t.Enabled = false
							t.RemainingMS = 0
						} else {
							elapsed := now.Sub(nextAt)
							cycle := time.Duration(cycleMS) * time.Millisecond
							if cycle > 0 {
								// Recalculate phase: remaining = cycle - (elapsed % cycle)
								rem := cycle - (elapsed % cycle)
								t.NextTickAt = now.Add(rem)
								t.RemainingMS = int(rem.Milliseconds())
							} else {
								t.Enabled = false
								t.RemainingMS = 0
							}
						}
					} else {
						t.NextTickAt = nextAt
						t.RemainingMS = int(time.Until(nextAt).Milliseconds())
					}
				}

				// Attach subscriptions
				for _, rs := range subs {
					if rs.TimerName == rt.Name {
						t.Subscriptions[rs.Second] = append(t.Subscriptions[rs.Second], rs.Command)
					}
				}

				newTimers[rt.Name] = t
			}
		}
	}

	// Merge scalar fields (icon, repeat_mode) from profile declarations
	// into runtime timers. Profile declarations are the source of truth for config,
	// runtime state only tracks dynamic fields (enabled, next_tick_at, remaining_ms).
	// CycleMS is NOT overridden because the user may have changed it at runtime via #tick set.
	for name, t := range newTimers {
		if decl := s.loadProfileTimerDeclaration(name); decl != nil {
			t.Icon = decl.Icon
			if decl.RepeatMode != "" {
				t.RepeatMode = decl.RepeatMode
			}
		}
	}

	// Ensure default ticker exists
	_, hasTicker := newTimers["ticker"]

	if !hasTicker {
		// No session runtime state for ticker, try profile declaration
		if t := s.loadProfileTimerDeclaration("ticker"); t != nil {
			newTimers["ticker"] = t
			s.persistTimer(t)
			s.persistSubscriptions(t)
		} else {
			// Absolute fallback
			t := NewTimer("ticker", 60*time.Second)
			newTimers["ticker"] = t
		}
	}

	var timerNames []string
	for name := range newTimers {
		timerNames = append(timerNames, name)
	}

	for _, name := range timerNames {
		if resolved := s.resolveTimerSubscriptions(name); resolved != nil {
			if t, ok := newTimers[name]; ok {
				t.mu.Lock()
				t.Subscriptions = resolved
				t.mu.Unlock()
			}
		}
	}

	s.timersMu.Lock()
	s.timers = newTimers
	s.timersMu.Unlock()
}

func (s *Session) SessionID() int64 {
	return s.sessionID
}

func (s *Session) Variables() map[string]string {
	return s.vm.Variables()
}

func (s *Session) TimerSnapshots() []TimerSnapshot {
	s.timersMu.Lock()
	defer s.timersMu.Unlock()
	var snapshots []TimerSnapshot
	for name, t := range s.timers {
		if name == "ticker" || t.Enabled {
			snapshots = append(snapshots, t.Snapshot())
		}
	}
	return snapshots
}

func (s *Session) CurrentVariables() ([]VariableJSON, error) {
	vars, err := s.store.ListVariables(s.sessionID)
	if err != nil {
		return nil, err
	}
	result := make([]VariableJSON, 0, len(vars))
	for _, v := range vars {
		result = append(result, VariableJSON{Key: v.Key, Value: v.Value})
	}
	return result, nil
}

func (s *Session) SetVariable(key, value string) error {
	return s.store.SetVariable(s.sessionID, key, value)
}

func (s *Session) DeleteVariable(key string) error {
	return s.store.DeleteVariable(s.sessionID, key)
}

func (s *Session) RecentLogs(limit int) ([]storage.LogEntry, error) {
	return s.store.RecentLogs(s.sessionID, limit)
}

func (s *Session) RecentLogsPerBuffer(limit int) (map[string][]storage.LogEntry, error) {
	return s.store.RecentLogsPerBuffer(s.sessionID, limit)
}

func (s *Session) RecentInputHistory(limit int) ([]string, error) {
	return s.store.RecentInputHistory(s.sessionID, limit)
}

func (s *Session) HighlightText(text string) string {
	if s == nil || s.vm == nil {
		return text
	}
	return s.vm.ApplyHighlights(text)
}

func (s *Session) RenderLogEntry(entry storage.LogEntry) string {
	return s.HighlightText(entry.DisplayRawText())
}

func (s *Session) BroadcastResult(res vm.Result) {
	if res.Kind == vm.ResultMapAllowDT {
		// #dtallow from a trigger action: not an interactive source, so it may
		// only withdraw the permission (map_deathtrap.go).
		s.runDTAllowResult(res.Text, "trigger", false)
		return
	}
	if isLocalResultKind(res.Kind) {
		for _, line := range s.runLocalResult(res) {
			s.BroadcastResult(vm.Result{Text: line, Kind: vm.ResultEcho, TargetBuffer: res.TargetBuffer})
		}
		return
	}

	if res.Kind != vm.ResultEcho || res.IsInternal {
		return
	}

	target := res.TargetBuffer
	if target == "" {
		target = "main"
	}

	// Echo to database
	id, err := s.store.AppendLogEntry(s.sessionID, target, res.Text, res.Text)
	if err != nil {
		log.Printf("failed to append echo to logs: %v", err)
		return
	}

	// Apply highlights and broadcast
	highlighted := s.HighlightText(res.Text)
	s.broadcastEntryWithText(storage.LogEntry{
		ID:        id,
		Buffer:    target,
		RawText:   res.Text,
		PlainText: res.Text,
	}, highlighted)
}

func (s *Session) Close() error {
	s.closeLua()
	// A closed transport can never confirm its outstanding hop. Stop the timer
	// before notifying clients so reconnect/restore cannot replay a stale route.
	s.invalidateMapWalk("session disconnected")
	// Commands held by the death-trap guard can never be confirmed now.
	s.clearHold(appi18n.MapperDTHoldReasonDisconnect)
	// The one-step death-trap permission belongs to this connection only.
	s.mapMu.Lock()
	s.mapDTAllow = false
	if s.mapDTAllowTimer != nil {
		s.mapDTAllowTimer.Stop()
		s.mapDTAllowTimer = nil
	}
	s.mapMu.Unlock()
	// Close is a hard lifecycle fence: once it returns no autorecord worker may
	// still commit a reserved room/edge. The wait happens outside mapMu, so parser
	// and transport state are never held behind SQLite.
	state := s.StopMapRecordingAndWait("session disconnected")
	s.broadcastMsg(mapRecordingMsg(state))
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.done != nil {
		close(s.done)
	}
	clients := make([]clientSink, 0, len(s.clients))
	for _, client := range s.clients {
		clients = append(clients, client)
	}
	s.clients = map[int]clientSink{}
	s.mu.Unlock()

	statusMsg := ServerMsg{Type: "status", Status: "disconnected"}
	for _, client := range clients {
		if err := client.send(statusMsg); err != nil && !errors.Is(err, ErrOutboxClosed) && !errors.Is(err, ErrOutboxFull) {
			// The outbox logs its own cut-off once; anything else is new.
			log.Printf("client send error to %s: %v", client.name, err)
		}
	}

	log.Printf("closing session for %s", s.mudAddr)
	if s.store != nil {
		if err := s.store.MarkSessionDisconnected(s.sessionID); err != nil {
			log.Printf("mark session disconnected failed: %v", err)
		}
	}
	if s.zlibCloser != nil {
		_ = s.zlibCloser.Close()
	}
	if s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

func (s *Session) NotifySettingsChanged(domain string) {
	msg := ServerMsg{
		Type: "settings.changed",
		Settings: &SettingsChangedJSON{
			Domain: domain,
		},
	}
	s.broadcastMsg(msg)

	// Also reload VM state and rebuild compiled caches
	if err := s.vm.ReloadFromStore(); err != nil {
		log.Printf("failed to reload vm after settings change: %v", err)
	}

	if domain == "lua" || domain == "profiles" {
		s.ReloadLua()
	}

	if domain == "timers" || domain == "profiles" {
		s.restoreTimers()
		s.timersMu.Lock()
		s.BroadcastTick()
		s.timersMu.Unlock()
	}
}

func (s *Session) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Session) writeTelnet(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if _, err := s.conn.Write(data); err != nil {
		log.Printf("telnet write error: %v", err)
	}
}

func (s *Session) handleTelnetEvent(ev telEvent) {
	switch ev.typ {
	case telEventWill:
		if ev.opt == mccp2 && s.mccpOn {
			log.Printf("telnet: server offers MCCP2, accepting")
			s.writeTelnet([]byte{telIAC, telDO, mccp2})
			s.mccpAccepted = true
		} else {
			s.writeTelnet([]byte{telIAC, telDONT, ev.opt})
		}
	case telEventWont:
	case telEventDo:
		s.writeTelnet([]byte{telIAC, telWONT, ev.opt})
	case telEventDont:
	case telEventSB:
	}
}

func (s *Session) activateMCCP2(decoder *telnetDecoder) {
	remaining := decoder.RemainingCompressed()
	var zlibReader io.ReadCloser
	var err error

	var rawSrc io.Reader = s.conn
	if len(remaining) > 0 {
		rawSrc = io.MultiReader(bytes.NewReader(remaining), s.conn)
	}

	countingSrc := &countingReader{r: rawSrc, count: &s.mccpCompressedBytes}
	zlibReader, err = zlib.NewReader(countingSrc)
	if err != nil {
		log.Printf("MCCP2 activation failed: %v", err)
		s.Close()
		return
	}

	decoder.SetCompressionActive(true)
	s.readSrc = zlibReader
	s.zlibCloser = zlibReader
	s.mccpActive.Store(true)
	log.Printf("MCCP2 compression activated (%d bytes leftover)", len(remaining))
}

func (s *Session) MCCPStats() (bool, uint64, uint64, string) {
	active := s.mccpActive.Load()
	comp := s.mccpCompressedBytes.Load()
	decomp := s.mccpDecompressedBytes.Load()
	ratio := "0%"
	if comp > 0 && decomp > comp {
		pct := 100.0 * (1.0 - float64(comp)/float64(decomp))
		ratio = fmt.Sprintf("%.1f%%", pct)
	}
	return active, comp, decomp, ratio
}

type countingReader struct {
	r     io.Reader
	count *atomic.Uint64
}

func (c *countingReader) Read(p []byte) (n int, err error) {
	n, err = c.r.Read(p)
	c.count.Add(uint64(n))
	return n, err
}

func (s *Session) QueueStartupCommands() {
	if s.initCmds == "" {
		return
	}
	for _, line := range strings.Split(s.initCmds, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		select {
		case s.cmdQueue <- cmdItem{line: line, source: "connect"}:
		default:
			log.Printf("startup command queue full, dropping: %s", line)
		}
	}
}
