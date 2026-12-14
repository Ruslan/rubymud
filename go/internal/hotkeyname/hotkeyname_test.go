package hotkeyname

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

type sharedFixture struct {
	LegacyKeys    map[string]string `json:"legacy_keys"`
	ModifierOrder []string          `json:"modifier_order"`
	ModifierAlias map[string]string `json:"modifier_aliases"`
	Cases         [][2]string       `json:"cases"`
}

func loadFixture(t *testing.T) sharedFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/shortcuts.json")
	if err != nil {
		t.Fatal(err)
	}
	var f sharedFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The TS mirror (ui/src/hotkeys.ts) is checked against the same file by
// ui/src/hotkeys.test.ts, so the two tables cannot drift apart.
func TestTablesMatchSharedFixture(t *testing.T) {
	f := loadFixture(t)
	if !reflect.DeepEqual(LegacyKeys, f.LegacyKeys) {
		t.Errorf("LegacyKeys = %v, fixture %v", LegacyKeys, f.LegacyKeys)
	}
	if !reflect.DeepEqual(ModifierOrder, f.ModifierOrder) {
		t.Errorf("ModifierOrder = %v, fixture %v", ModifierOrder, f.ModifierOrder)
	}
	if !reflect.DeepEqual(ModifierAliases, f.ModifierAlias) {
		t.Errorf("ModifierAliases = %v, fixture %v", ModifierAliases, f.ModifierAlias)
	}
}

func TestCanonicalSharedCases(t *testing.T) {
	f := loadFixture(t)
	if len(f.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range f.Cases {
		if got := Canonical(c[0]); got != c[1] {
			t.Errorf("Canonical(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestCanonicalIsIdempotent(t *testing.T) {
	for _, c := range loadFixture(t).Cases {
		once := Canonical(c[0])
		if twice := Canonical(once); twice != once {
			t.Errorf("Canonical(%q) = %q, but Canonical(%q) = %q", c[0], once, once, twice)
		}
	}
}
