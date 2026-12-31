package session

import (
	"fmt"
	"log"
	"sync"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

type Manager struct {
	store    *storage.Store
	sessions map[int64]*Session
	mu       sync.Mutex

	// Tabs' app-event channels; see listeners.go.
	listeners      map[int]*listenerEntry
	nextListenerID int
}

func NewManager(store *storage.Store) *Manager {
	return &Manager{
		store:    store,
		sessions: make(map[int64]*Session),
	}
}

func (m *Manager) ListSessions() ([]storage.SessionRecord, error) {
	records, err := m.store.ListSessions()
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for i := range records {
		if sess, ok := m.sessions[records[i].ID]; ok && !sess.IsClosed() {
			records[i].Status = "connected"
			active, comp, decomp, ratio := sess.MCCPStats()
			records[i].MCCPActive = active
			records[i].MCCPCompressedBytes = comp
			records[i].MCCPDecompressedBytes = decomp
			records[i].MCCPCompressionRatio = ratio
		} else {
			records[i].Status = "disconnected"
		}
	}

	return records, nil
}

func (m *Manager) GetSession(id int64) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	if ok && sess.IsClosed() {
		delete(m.sessions, id)
		return nil, false
	}
	return sess, ok
}

// ReloadDeletedMapSetSessions clears live tracker indexes after storage has
// reset their active_map_set_id columns. It is intentionally separate from the
// DB mutation so ReloadActiveMapSet never runs while its SQLite transaction is
// open.
func (m *Manager) ReloadDeletedMapSetSessions(ids []int64) {
	for _, id := range ids {
		if sess, ok := m.GetSession(id); ok {
			sess.ReloadActiveMapSet()
		}
	}
}

// BroadcastMapSetsChanged invalidates map-set lists and panes in every tab,
// connected or not. A deletion is global: even a client following another set
// may show the deleted set in Settings or a selector.
func (m *Manager) BroadcastMapSetsChanged() {
	m.broadcastAppEvent(ServerMsg{Type: "map_sets_changed"}, anySession)
}

// BroadcastAppLanguageChanged emits one lightweight notification per live
// session (whose fanout delivers it to each attached tab) and per tab without
// a live session; no VM, parser, tracker, or transport state is rebuilt.
func (m *Manager) BroadcastAppLanguageChanged(locale string) {
	m.broadcastAppEvent(ServerMsg{Type: "app_language_changed", AppLanguage: locale}, anySession)
}

func anySession(int64) bool { return true }

// BroadcastUpdateNotice tells every tab, connected or not, which newer
// release to show (nil: none), so an open window follows a periodic check,
// Check now, the opt-out and a dismissal without a reload.
func (m *Manager) BroadcastUpdateNotice(notice *UpdateNotice) {
	m.broadcastAppEvent(ServerMsg{Type: "update_notice", Update: notice}, anySession)
}

// BroadcastRoomKnowledgeChanged invalidates only the lazy knowledge view for
// one logical room. It deliberately does not reload mapper indexes or rooms:
// inhabitants are a non-topological overlay, and a full zone/tracker refresh
// would both waste work and risk disturbing live position state.
func (m *Manager) BroadcastRoomKnowledgeChanged(mapSetID int64, zone string, x, y, l int) {
	m.BroadcastRoomsKnowledgeChanged(mapSetID, []storage.EdgeCell{{Zone: zone, X: x, Y: y, L: l}})
}

// BroadcastMapKnowledgeChanged coalesces an entity-wide shared-field update to
// one message per active session. Each browser can then refresh its one open
// room dialog, avoiding an unbounded placement read and coordinate fanout.
func (m *Manager) BroadcastMapKnowledgeChanged(mapSetID int64) {
	m.mu.Lock()
	sessions := make([]struct {
		id   int64
		sess *Session
	}, 0, len(m.sessions))
	for id, sess := range m.sessions {
		if !sess.IsClosed() {
			sessions = append(sessions, struct {
				id   int64
				sess *Session
			}{id: id, sess: sess})
		}
	}
	m.mu.Unlock()
	for _, item := range sessions {
		active, ok, err := m.store.GetActiveMapSetID(item.id)
		if err == nil && ok && active == mapSetID {
			item.sess.BroadcastServerMsg(ServerMsg{Type: "map_knowledge_changed", MapSetID: mapSetID})
		}
	}
}

// BroadcastRoomsKnowledgeChanged batches caller-supplied exact-room
// invalidations. Active map-set lookup happens once per session and duplicate
// coordinates are collapsed before WebSocket fanout.
func (m *Manager) BroadcastRoomsKnowledgeChanged(mapSetID int64, cells []storage.EdgeCell) {
	unique := make([]storage.EdgeCell, 0, len(cells))
	seen := make(map[string]bool, len(cells))
	for _, cell := range cells {
		key := fmt.Sprintf("%s\x00%d\x00%d\x00%d", cell.Zone, cell.X, cell.Y, cell.L)
		if !seen[key] {
			seen[key] = true
			unique = append(unique, cell)
		}
	}
	if len(unique) == 0 {
		return
	}
	m.mu.Lock()
	sessions := make([]struct {
		id   int64
		sess *Session
	}, 0, len(m.sessions))
	for id, sess := range m.sessions {
		if !sess.IsClosed() {
			sessions = append(sessions, struct {
				id   int64
				sess *Session
			}{id: id, sess: sess})
		}
	}
	m.mu.Unlock()
	for _, item := range sessions {
		active, ok, err := m.store.GetActiveMapSetID(item.id)
		if err != nil || !ok || active != mapSetID {
			continue
		}
		for _, cell := range unique {
			item.sess.BroadcastServerMsg(ServerMsg{
				Type: "room_knowledge_changed", MapSetID: mapSetID,
				Zone: cell.Zone, RoomX: cell.X, RoomY: cell.Y, RoomL: cell.L,
			})
		}
	}
}

// RefreshSharedZoneMove keeps other live sessions on an editable shared set
// coherent after a namespace move. A COW fork has no peers on its new id, but an
// ordinary editable set can be active in several sessions.
func (m *Manager) RefreshSharedZoneMove(mapSetID, skipSessionID int64, move storage.ZoneMoveInput) {
	m.mu.Lock()
	sessions := make([]struct {
		id int64
		s  *Session
	}, 0, len(m.sessions))
	for id, s := range m.sessions {
		if id != skipSessionID && !s.IsClosed() {
			sessions = append(sessions, struct {
				id int64
				s  *Session
			}{id, s})
		}
	}
	m.mu.Unlock()
	for _, item := range sessions {
		active, ok, err := m.store.GetActiveMapSetID(item.id)
		if err == nil && ok && active == mapSetID {
			item.s.RefreshTopologyAfterZoneMove(mapSetID, move)
		}
	}
}

// RefreshSharedShift keeps other live sessions on the same editable set
// coherent after a shift of rooms (storage.TopoShiftRooms): each moves its
// tracker and walk with the rooms before it rebuilds, as the writer did.
func (m *Manager) RefreshSharedShift(mapSetID, skipSessionID int64, plan storage.ShiftRoomsPlan) {
	for _, s := range m.peersOn(mapSetID, skipSessionID) {
		s.RefreshTopologyAfterShift(mapSetID, plan)
	}
}

// RefreshSharedAfterUndo brings an undo to the other live sessions on the
// same set the way the writer's own undo reloads: a shift or a zone move is
// translated back (their position, hop and walk move with the rooms), any
// other undo is the plain shared reload.
func (m *Manager) RefreshSharedAfterUndo(mapSetID, skipSessionID int64, entry storage.UndoEntry) {
	switch {
	case entry.Before.Shift != nil:
		sh := shiftOf(*entry.Before.Shift, true)
		for _, s := range m.peersOn(mapSetID, skipSessionID) {
			s.reloadPreservingPositionAfterShift(sh)
			s.broadcastRoomsChanged(mapSetID)
		}
	case entry.Before.ZoneMove != nil:
		move := entry.Before.ZoneMove.Input
		move.SourceZone, move.TargetZone = move.TargetZone, move.SourceZone
		m.RefreshSharedZoneMove(mapSetID, skipSessionID, move)
	default:
		m.RefreshSharedTopology(mapSetID, skipSessionID)
	}
}

// peersOn lists the live sessions other than skipSessionID whose active set
// is mapSetID.
func (m *Manager) peersOn(mapSetID, skipSessionID int64) []*Session {
	m.mu.Lock()
	type peer struct {
		id int64
		s  *Session
	}
	all := make([]peer, 0, len(m.sessions))
	for id, s := range m.sessions {
		if id != skipSessionID && !s.IsClosed() {
			all = append(all, peer{id, s})
		}
	}
	m.mu.Unlock()
	var out []*Session
	for _, p := range all {
		active, ok, err := m.store.GetActiveMapSetID(p.id)
		if err == nil && ok && active == mapSetID {
			out = append(out, p.s)
		}
	}
	return out
}

// ApplyAnnotationDTShared brings an annotation write to every live session
// whose active set is mapSetID: each updates its index in place (the cell's
// effective is_dt, or the empty-coordinate death-trap set, and the trap's
// safety condition) without losing its position, and each session's tabs get
// annotations_changed for the cell. anno is the row as stored after the write;
// marks=false means the write touched neither dt nor the condition: the mark
// is left alone. The cell's hazard and strategy are always applied (route
// warnings, a walk's stop before a hazard).
func (m *Manager) ApplyAnnotationDTShared(mapSetID int64, anno storage.RoomAnnotation, marks bool) {
	zone, x, y, l := anno.Zone, anno.X, anno.Y, anno.L
	var cond *mapper.DTCondition
	if name, value, ok := anno.DTCondition(); ok {
		cond = &mapper.DTCondition{Var: name, Value: value}
	}
	m.mu.Lock()
	items := make([]struct {
		id int64
		s  *Session
	}, 0, len(m.sessions))
	for id, s := range m.sessions {
		if !s.IsClosed() {
			items = append(items, struct {
				id int64
				s  *Session
			}{id, s})
		}
	}
	m.mu.Unlock()
	for _, item := range items {
		active, ok, err := m.store.GetActiveMapSetID(item.id)
		if err != nil || !ok || active != mapSetID {
			continue
		}
		if marks {
			item.s.ApplyDTMark(zone, x, y, l, anno.DT, cond)
		}
		// Hazard and strategy reach route warnings and the walk's stop before
		// a hazard on every write; they never change a route.
		item.s.ApplyKnowledge(zone, x, y, l, mapper.CellKnowledge{Hazard: anno.Hazard, Strategy: anno.Strategy, Author: anno.Author})
		item.s.BroadcastServerMsg(ServerMsg{
			Type: "annotations_changed", MapSetID: mapSetID,
			Zone: zone, RoomX: x, RoomY: y, RoomL: l,
		})
	}
}

func (m *Manager) RefreshSharedTopology(mapSetID, skipSessionID int64) {
	m.mu.Lock()
	items := make([]struct {
		id int64
		s  *Session
	}, 0, len(m.sessions))
	for id, s := range m.sessions {
		if id != skipSessionID && !s.IsClosed() {
			items = append(items, struct {
				id int64
				s  *Session
			}{id, s})
		}
	}
	m.mu.Unlock()
	for _, item := range items {
		active, ok, err := m.store.GetActiveMapSetID(item.id)
		if err == nil && ok && active == mapSetID {
			item.s.RefreshSharedTopology(mapSetID)
		}
	}
}

func (m *Manager) Connect(id int64) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if sess, ok := m.sessions[id]; ok && !sess.IsClosed() {
		return sess, nil
	}

	record, err := m.store.GetSession(id)
	if err != nil {
		return nil, err
	}

	v := vm.New(m.store, record.ID)
	v.SetLocation(storage.LoadLocationOrUTC(record.Timezone))
	if err := v.Reload(); err != nil {
		return nil, fmt.Errorf("vm reload: %w", err)
	}

	mccpOn := record.MCCPEnabled != 0

	addr := fmt.Sprintf("%s:%d", record.MudHost, record.MudPort)
	sess, err := New(record.ID, addr, m.store, v, record.InitialCommands, mccpOn)
	if err != nil {
		return nil, err
	}
	sess.SetShowKxwt(record.ShowKxwt != 0)
	// Build the mapper tracker index from the session's active map set (off the
	// hot path; degrades to an empty tracker if no/dangling set).
	sess.LoadActiveMapSet()

	// Resolve the session's room-format profile and build the accumulator from it
	// (off the hot path; degrades to the builtin RMUD profile on any problem, and
	// says so on the wire). This is the ONE place the profile is resolved on the
	// connect path — never per incoming line.
	sess.LoadMapperProfile()

	// Install the tracker and detector BEFORE reading the socket. A MUD may send
	// its first room block immediately after TCP connect; the kernel already
	// buffers those bytes while the cheap DB-backed mapper setup runs. Starting
	// the read loop earlier loses that first room for mapping even though it is
	// still shown in the output log.
	//
	// Mark the session connected (the TCP dial has succeeded) before the read
	// loop starts: that write then cannot contend with the MUD's first line,
	// and a MUD that hangs up at once cannot have the read loop's
	// "disconnected" overwritten by a late "connected".
	if err := m.store.MarkSessionConnected(id); err != nil {
		log.Printf("failed to mark session connected in db: %v", err)
	}
	m.sessions[id] = sess
	go sess.RunReadLoop()

	sess.QueueStartupCommands()

	return sess, nil
}

func (m *Manager) Disconnect(id int64) error {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	if ok {
		return sess.Close()
	}

	return m.store.MarkSessionDisconnected(id)
}

// CloseAll closes every live game session the same way Disconnect does (map
// recording stopped, clients told, session marked disconnected). It is the
// process-shutdown path of the desktop app; afterwards the manager is empty.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for id, sess := range m.sessions {
		sessions = append(sessions, sess)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, sess := range sessions {
		if err := sess.Close(); err != nil {
			log.Printf("close session %d: %v", sess.sessionID, err)
		}
	}
}

func (m *Manager) CreateSession(name, host string, port int) (storage.SessionRecord, error) {
	return m.store.CreateSession(name, host, port)
}

func (m *Manager) UpdateSession(record storage.SessionRecord) error {
	if err := m.store.UpdateSession(record); err != nil {
		return err
	}
	// Keep a live VM in sync so a manual timezone edit takes effect immediately,
	// mirroring the follow/pin sync on the WS-connect path.
	if sess, ok := m.GetSession(record.ID); ok {
		sess.SetTimezoneLocation(storage.LoadLocationOrUTC(storage.NormalizeTimezone(record.Timezone)))
		sess.SetShowKxwt(record.ShowKxwt != 0)
	}
	return nil
}

func (m *Manager) DeleteSession(id int64) error {
	_ = m.Disconnect(id)
	return m.store.DeleteSession(id)
}
