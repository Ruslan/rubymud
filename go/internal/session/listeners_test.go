package session

import "testing"

func TestDetachedListenersGetAppEventsForTheirSession(t *testing.T) {
	m := NewManager(nil)
	var a, b, removed []string
	la := m.AddListener(1, func(msg ServerMsg) error { a = append(a, msg.Type); return nil })
	m.AddListener(2, func(msg ServerMsg) error { b = append(b, msg.Type); return nil })
	lr := m.AddListener(1, func(msg ServerMsg) error { removed = append(removed, msg.Type); return nil })
	lr.Remove()

	m.BroadcastMapSetsChanged()
	m.BroadcastAppLanguageChanged("ru")
	m.NotifyActiveMapSetChanged(2)

	if want := []string{"map_sets_changed", "app_language_changed"}; !equalStrings(a, want) {
		t.Fatalf("session 1 tab got %v, want %v", a, want)
	}
	if want := []string{"map_sets_changed", "app_language_changed", "map_sets_changed"}; !equalStrings(b, want) {
		t.Fatalf("session 2 tab got %v, want %v", b, want)
	}
	if len(removed) != 0 {
		t.Fatalf("removed listener got %v", removed)
	}

	// A tab re-attached to another session follows it.
	la.Attach(2, nil)
	m.NotifyActiveMapSetChanged(2)
	if len(a) != 3 || a[2] != "map_sets_changed" {
		t.Fatalf("re-attached tab got %v", a)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
