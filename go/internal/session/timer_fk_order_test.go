package session

import (
	"path/filepath"
	"testing"

	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

// newFileStoreSession opens a real migrated database file (the production
// schema with its composite foreign keys, enforced on every connection) and a
// session on its default session row.
func newFileStoreSession(t *testing.T) (*Session, *storage.Store) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "mudhost.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rec, err := store.EnsureDefaultSession("127.0.0.1", 4000)
	if err != nil {
		t.Fatalf("EnsureDefaultSession: %v", err)
	}
	v := vm.New(store, rec.ID)
	s := &Session{
		sessionID: rec.ID,
		conn:      &recordingConn{},
		store:     store,
		vm:        v,
		clients:   make(map[int]clientSink),
		timers:    make(map[string]*Timer),
		done:      make(chan struct{}),
	}
	v.SetTimerControl(s)
	return s, store
}

// timer_subscriptions references timers(session_id, name). Subscribing to a
// timer no profile declares used to write the subscription rows before the
// timer row, which the foreign key refuses: the subscription was lost.
func TestSubscribeTimerPersistsSubscriptionOfANewTimer(t *testing.T) {
	s, store := newFileStoreSession(t)

	s.SubscribeTimer("herb", 5, "herbcmd")

	subs, err := store.GetSubscriptions(s.sessionID)
	if err != nil {
		t.Fatalf("GetSubscriptions: %v", err)
	}
	if len(subs) != 1 || subs[0].TimerName != "herb" || subs[0].Second != 5 || subs[0].Command != "herbcmd" {
		t.Fatalf("subscriptions = %+v, want herb@5 herbcmd", subs)
	}
}

// A timer inherited from a lower-priority profile has no declaration in the
// primary profile. Removing one of its subscriptions records a removal row in
// the primary profile, and profile_timer_subscriptions references
// profile_timers(profile_id, name): without the declaration the foreign key
// refused the row and the removal was silently lost.
func TestUnsubscribeInheritedTimerRecordsRemovalInPrimaryProfile(t *testing.T) {
	s, store := newFileStoreSession(t)
	primary, err := store.GetPrimaryProfileID(s.sessionID)
	if err != nil || primary == 0 {
		t.Fatalf("primary profile: %d %v", primary, err)
	}
	base, err := store.CreateProfile("Test Base", "")
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if err := store.AddProfileToSession(s.sessionID, base.ID, -1); err != nil {
		t.Fatalf("AddProfileToSession: %v", err)
	}
	if ids, _ := store.GetOrderedProfileIDs(s.sessionID); len(ids) != 2 || ids[0] != primary {
		t.Fatalf("ordered profiles = %v, want primary %d first", ids, primary)
	}
	if err := store.SaveProfileTimer(storage.ProfileTimer{ProfileID: base.ID, Name: "herb", CycleMS: 30000, RepeatMode: "repeating"}); err != nil {
		t.Fatalf("SaveProfileTimer: %v", err)
	}
	if err := store.SaveProfileTimerSubscription(storage.ProfileTimerSubscription{ProfileID: base.ID, TimerName: "herb", Second: 5, Command: "basecmd"}); err != nil {
		t.Fatalf("SaveProfileTimerSubscription: %v", err)
	}
	s.timersMu.Lock()
	s.ensureTimer("herb")
	s.timersMu.Unlock()

	s.UnsubscribeTimerExact("herb", 5, "basecmd")

	subs, err := store.GetProfileTimerSubscriptions(primary, "herb")
	if err != nil {
		t.Fatalf("GetProfileTimerSubscriptions: %v", err)
	}
	if len(subs) != 1 || !subs[0].IsRemoval || subs[0].Command != "basecmd" || subs[0].Second != 5 {
		t.Fatalf("primary profile subscriptions = %+v, want the basecmd removal", subs)
	}
	decl, err := store.GetProfileTimer(base.ID, "herb")
	if err != nil || decl.CycleMS != 30000 {
		t.Fatalf("base declaration changed: %+v %v", decl, err)
	}
}

// The unsubscribe paths rewrite the subscription set of a timer that may not
// have a row yet (a restored in-memory timer); they must write the timer first
// too, and leave the remaining subscriptions stored.
func TestUnsubscribeTimerKeepsRemainingSubscriptionsStored(t *testing.T) {
	s, store := newFileStoreSession(t)
	s.SubscribeTimer("herb", 5, "first")
	s.SubscribeTimer("herb", 5, "second")
	s.SubscribeTimer("herb", 9, "other")

	s.UnsubscribeTimerExact("herb", 5, "first")
	s.UnsubscribeTimer("herb", 9)

	subs, err := store.GetSubscriptions(s.sessionID)
	if err != nil {
		t.Fatalf("GetSubscriptions: %v", err)
	}
	if len(subs) != 1 || subs[0].Second != 5 || subs[0].Command != "second" {
		t.Fatalf("subscriptions = %+v, want only herb@5 second", subs)
	}
}
