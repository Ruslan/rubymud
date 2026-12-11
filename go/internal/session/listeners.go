package session

// A Listener is one browser tab's channel for app-level events (map sets
// changed, active map set switched, app language changed). A tab keeps its
// WebSocket open whether or not its game session is connected, but only a live
// Session fans messages out to its attached clients. The listener covers the
// rest: while the tab is not attached to a live session (never connected, or
// the session has since closed), app-level broadcasts reach it here instead.
// A tab attached to a live session receives them through that session only,
// so every tab gets each event exactly once.
type Listener struct {
	m  *Manager
	id int
}

type listenerEntry struct {
	sessionID int64
	attached  *Session
	send      func(ServerMsg) error
}

// AddListener registers a tab of sessionID (0: none) for app-level events,
// not yet attached to a live session. Call Attach whenever the tab's session
// or attachment changes, and Remove when the tab goes away.
func (m *Manager) AddListener(sessionID int64, send func(ServerMsg) error) *Listener {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listeners == nil {
		m.listeners = make(map[int]*listenerEntry)
	}
	m.nextListenerID++
	id := m.nextListenerID
	m.listeners[id] = &listenerEntry{sessionID: sessionID, send: send}
	return &Listener{m: m, id: id}
}

// Attach records which session the tab is for and the live session it is
// attached to (nil when the session is not connected). A tab attached to a
// live session gets app events through it; call Attach right after
// Session.AttachClient so the two paths never both deliver for long.
func (l *Listener) Attach(sessionID int64, sess *Session) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if entry, ok := l.m.listeners[l.id]; ok {
		entry.sessionID = sessionID
		entry.attached = sess
	}
}

func (l *Listener) Remove() {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	delete(l.m.listeners, l.id)
}

// appEventTargets collects, under m.mu, the live sessions and the detached
// listeners whose session id matches.
func (m *Manager) appEventTargets(match func(sessionID int64) bool) ([]*Session, []func(ServerMsg) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var sessions []*Session
	for id, sess := range m.sessions {
		if match(id) && !sess.IsClosed() {
			sessions = append(sessions, sess)
		}
	}
	var sends []func(ServerMsg) error
	for _, entry := range m.listeners {
		if entry.attached != nil && !entry.attached.IsClosed() {
			continue // delivered through the live session
		}
		if match(entry.sessionID) {
			sends = append(sends, entry.send)
		}
	}
	return sessions, sends
}

// broadcastAppEvent sends msg once to every tab whose session matches.
func (m *Manager) broadcastAppEvent(msg ServerMsg, match func(sessionID int64) bool) {
	sessions, sends := m.appEventTargets(match)
	for _, sess := range sessions {
		sess.BroadcastServerMsg(msg)
	}
	for _, send := range sends {
		// A failed send closes that WebSocket; its handler removes the listener.
		_ = send(msg)
	}
}

// NotifyActiveMapSetChanged tells the tabs of one session that its active map
// set changed. They answer map_sets_changed by re-reading the active set and
// reloading their map panes.
func (m *Manager) NotifyActiveMapSetChanged(sessionID int64) {
	m.broadcastAppEvent(ServerMsg{Type: "map_sets_changed"}, func(id int64) bool { return id == sessionID })
}
