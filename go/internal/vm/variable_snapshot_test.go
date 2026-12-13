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

// A saved variable is published even when the reload after it fails (here the
// alias table is gone, so the reload stops before it reads the variables).
func TestVariableSnapshotSurvivesAFailedReload(t *testing.T) {
	store := newRuntimeTestStore(t)
	v := New(store, 1)
	if err := v.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if err := store.DB().Exec(`DROP TABLE alias_rules`).Error; err != nil {
		t.Fatalf("drop alias_rules: %v", err)
	}
	v.ProcessInputDetailed("#var {fly} {1}")
	if got, ok := v.Variable("fly"); got != "1" || !ok {
		t.Fatalf("after #var with a failing reload Variable(fly) = %q, %v; want 1", got, ok)
	}
	v.ProcessInputDetailed("#math {fly} {$fly + 1}")
	if got, _ := v.Variable("fly"); got != "2" {
		t.Fatalf("after #math with a failing reload Variable(fly) = %q; want 2", got)
	}
}
