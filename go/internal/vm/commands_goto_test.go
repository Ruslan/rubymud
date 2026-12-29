package vm

import "testing"

// #goto reports the bookmark name for the session: braced, quoted, or the
// whole unbraced rest (names have spaces); an empty name too (usage line).
func TestCmdGotoName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"{Северная башня}", "Северная башня"},
		{"Северная башня", "Северная башня"},
		{`"Старый мост"`, "Старый мост"},
		{"  гостин  ", "гостин"},
		{"", ""},
	} {
		got := cmdGoto(tc.in, 0)
		if len(got) != 1 || got[0].Kind != ResultMapGoto || got[0].Text != tc.want {
			t.Errorf("cmdGoto(%q) = %+v, want %q", tc.in, got, tc.want)
		}
	}
}
