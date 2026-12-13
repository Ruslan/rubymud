package vm

import "testing"

// Variable reads the session variables without the VM lock: every way a value
// changes (#var, #unvar, #math, a reload after Settings wrote one) is visible at
// once, with and without a store.
func TestVariableSnapshotFollowsEveryChange(t *testing.T) {
	check := func(t *testing.T, v *VM, name, want string, wantOK bool) {
		t.Helper()
		got, ok := v.Variable(name)
		if got != want || ok != wantOK {
			t.Fatalf("Variable(%q) = %q, %v; want %q, %v", name, got, ok, want, wantOK)
		}
	}
	t.Run("store", func(t *testing.T) {
		store := newRuntimeTestStore(t)
		v := New(store, 1)
		if err := v.Reload(); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		check(t, v, "fly", "", false)
		v.ProcessInputDetailed("#var {fly} {1}")
		check(t, v, "fly", "1", true)
		v.ProcessInputDetailed("#math {fly} {$fly - 1}")
		check(t, v, "fly", "0", true)
		v.ProcessInputDetailed("#unvar {fly}")
		check(t, v, "fly", "", false)
		// Settings writes the store and reloads the VM.
		if err := store.SetVariable(1, "fly", "1"); err != nil {
			t.Fatalf("SetVariable: %v", err)
		}
		if err := v.ReloadFromStore(); err != nil {
			t.Fatalf("ReloadFromStore: %v", err)
		}
		check(t, v, "fly", "1", true)
	})
	t.Run("memory", func(t *testing.T) {
		v := New(nil, 0)
		check(t, v, "fly", "", false)
		v.ProcessInputDetailed("#var {fly} {1}")
		check(t, v, "fly", "1", true)
		v.ProcessInputDetailed("#unvar {fly}")
		check(t, v, "fly", "", false)
	})
}
