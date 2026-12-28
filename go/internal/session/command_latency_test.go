package session

import (
	"bytes"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// slowConn takes delay over every write, as a congested socket would.
type slowConn struct {
	recordingConn
	delay time.Duration
}

func (c *slowConn) Write(p []byte) (int, error) {
	time.Sleep(c.delay)
	return c.recordingConn.Write(p)
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func latencyLines(buf *bytes.Buffer) []string {
	var out []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "[latency] command") {
			out = append(out, line)
		}
	}
	return out
}

// A command line slower than the threshold on its way to the MUD is logged
// with the time each stage took; the stage that was slow carries it.
func TestSlowCommandIsLoggedWithItsStages(t *testing.T) {
	s, _ := newFileStoreSession(t)
	conn := &slowConn{delay: commandLatencyThreshold + 20*time.Millisecond}
	s.conn = conn
	buf := captureLog(t)

	if _, err := s.SendCommandWithTrace("look", "input"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := conn.String(); got != "look\n" {
		t.Fatalf("MUD received %q, want look", got)
	}
	lines := latencyLines(buf)
	if len(lines) != 1 {
		t.Fatalf("latency lines = %q, want one", lines)
	}
	line := lines[0]
	for _, stage := range commandStageNames {
		if !strings.Contains(line, " "+stage+"=") {
			t.Errorf("latency line lacks stage %s: %s", stage, line)
		}
	}
	if !strings.Contains(line, "source=input writes=1 ") {
		t.Errorf("latency line = %s, want source=input writes=1", line)
	}
	m := regexp.MustCompile(` write=([0-9.]+m?s)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no write stage in %s", line)
	}
	if d, err := time.ParseDuration(m[1]); err != nil || d < conn.delay {
		t.Errorf("write stage = %s, want at least %v: %s", m[1], conn.delay, line)
	}
}

// The threshold keeps ordinary play out of the journal: a sample below it is
// not logged, one at or above it is, once.
func TestCommandLatencyReportsOnlyAboveTheThreshold(t *testing.T) {
	l := newCommandLatency("mcp")
	l.since(stageHint, l.start.Add(-time.Millisecond))
	l.wrote()
	if line, slow := l.report(l.start.Add(commandLatencyThreshold - time.Millisecond)); slow || !strings.HasPrefix(line, "[latency] command source=mcp writes=1 ") {
		t.Fatalf("fast sample: slow=%v line=%q", slow, line)
	}

	l = newCommandLatency("input")
	if _, slow := l.report(l.start.Add(commandLatencyThreshold)); !slow {
		t.Fatal("a sample at the threshold is not reported")
	}
	if _, slow := l.report(l.start.Add(time.Second)); slow {
		t.Fatal("a sample was reported twice")
	}
	l.since(stageWrite, time.Now().Add(-time.Second)) // a held step resuming later
	l.wrote()
	if l.stages[stageWrite] != 0 || l.writes != 0 {
		t.Fatalf("late additions kept after the report: write=%v writes=%d", l.stages[stageWrite], l.writes)
	}

	var none *commandLatency // untimed callers
	none.since(stageWrite, time.Now())
	none.wrote()
	if _, slow := none.report(time.Now()); slow {
		t.Fatal("nil sample reported")
	}
}
