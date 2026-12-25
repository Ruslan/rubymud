package mapimport

import (
	"strings"
	"testing"
)

// A diagonal may be spelled out or abbreviated in an exits line; both are the
// same direction, so both give the same room identity (synthetic text).
func TestDiagonalExitSpellingsAreOneDirection(t *testing.T) {
	long := Fingerprint("Reed Hollow", "Wet reeds sway.", "north northeast southwest")
	short := Fingerprint("Reed Hollow", "Wet reeds sway.", "n ne sw")
	if long != short {
		t.Fatalf("spellings differ: %q vs %q", long, short)
	}
	dirs, _ := NormExits("[Exits: up northwest se ]")
	if got := strings.Join(dirs, " "); got != "NW SE U" {
		t.Fatalf("dirs = %q", got)
	}
}
