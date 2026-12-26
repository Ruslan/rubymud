package session

import "testing"

// Startup commands (connect-sourced: the session's auto-login lines, the
// client's own "set kxwt on") may carry a character's password. They are sent
// but never kept in the command history; a typed command still is.
func TestConnectSourcedCommandsAreNotKeptInHistory(t *testing.T) {
	sess, _, _ := newLuaTestSession(t)
	if err := sess.SendCommand("Adventurer", "connect"); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendCommand("hunter2", "connect"); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendCommand("look", "input"); err != nil {
		t.Fatal(err)
	}
	conn := sess.conn.(*recordingConn)
	if got := conn.String(); got != "Adventurer\nhunter2\nlook\n" {
		t.Fatalf("sent %q", got)
	}
	entries, err := sess.store.ListHistory(sess.sessionID, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Line == "Adventurer" || e.Line == "hunter2" || e.Kind == "connect" {
			t.Fatalf("history keeps a startup command: %+v", e)
		}
	}
	found := false
	for _, e := range entries {
		found = found || e.Line == "look"
	}
	if !found {
		t.Fatalf("a typed command is missing from history: %+v", entries)
	}
}
