package session

import (
	"strings"
	"testing"

	"rubymud/go/internal/mapper"
	"rubymud/go/internal/vm"
)

// The session hands its room format's movement words to the VM: on a format
// with diagonals a typed "ne" is one northeast step, on RMUD it stays the
// speedwalk "n" then "e".
func TestTypedDiagonalFollowsTheSessionFormat(t *testing.T) {
	for _, tc := range []struct {
		name string
		det  mapper.RoomDetector
		want string
	}{
		{"alter-aeon", mapper.NewSpecDetector(mapper.BuiltinAlterAeon(), mapper.DetectorInfo{Key: "alter-aeon"}), "ne"},
		{"rmud", mapper.NewSpecDetector(mapper.BuiltinRMUD(), mapper.DetectorInfo{Key: "rmud"}), "n,e"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{vm: vm.New(nil, 1), mapDetector: tc.det}
			s.mapMu.Lock()
			s.syncFormatRulesLocked()
			s.mapMu.Unlock()
			if got := strings.Join(s.vm.ProcessInput("ne"), ","); got != tc.want {
				t.Fatalf("ne = %q, want %q", got, tc.want)
			}
		})
	}
}
