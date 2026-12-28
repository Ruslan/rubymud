package session

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// commandStage is one step of a command line on its way to the MUD socket.
type commandStage int

const (
	stageVM      commandStage = iota // aliases, #commands, Lua aliases (ProcessInput)
	stageLocal                       // #exec, #webfetch, #lua run locally
	stageEcho                        // local echo lines and variable broadcasts
	stageHistory                     // command history rows
	stageGuard                       // death-trap guard and hold, passage slot
	stageHint                        // command-hint anchor lookup and overlay write
	stageMapper                      // mapper hooks; a manual map move or scan with its own write
	stageIOWait                      // waiting for the socket gate (a map scan or route write)
	stageWrite                       // the socket write itself
	numCommandStages
)

var commandStageNames = [numCommandStages]string{"vm", "local", "echo", "history", "dt_guard", "hint", "mapper", "io_wait", "write"}

// commandLatencyThreshold: a command line slower than this from its arrival
// to the end of its synchronous pass is logged as "[latency] command". A
// variable so a test can lower it.
var commandLatencyThreshold = latencyLogThreshold

// commandLatency times one command line (typed, key, button, timer, Lua,
// MCP) from the moment the session receives it to its writes to the MUD
// socket, by stage, like "[latency] line" does for a received line. A held
// step resumes later on another goroutine and may still add to it; whatever
// arrives after the line was reported is dropped.
type commandLatency struct {
	mu         sync.Mutex
	source     string
	start      time.Time
	stages     [numCommandStages]time.Duration
	writes     int
	firstWrite time.Duration
	reported   bool
}

func newCommandLatency(source string) *commandLatency {
	return &commandLatency{source: source, start: time.Now()}
}

// since adds the time from t0 to now to stage. Nil-safe: callers outside a
// timed command line pass a nil *commandLatency.
func (l *commandLatency) since(stage commandStage, t0 time.Time) {
	if l == nil {
		return
	}
	d := time.Since(t0)
	l.mu.Lock()
	if !l.reported {
		l.stages[stage] += d
	}
	l.mu.Unlock()
}

// wrote notes that a command of the line reached the socket.
func (l *commandLatency) wrote() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if !l.reported {
		if l.writes == 0 {
			l.firstWrite = time.Since(l.start)
		}
		l.writes++
	}
	l.mu.Unlock()
}

// finish ends the line's synchronous pass and logs it when it was slow.
func (l *commandLatency) finish() {
	if line, slow := l.report(time.Now()); slow {
		log.Print(line)
	}
}

// report closes the sample at now and returns its log line, and whether the
// line took at least commandLatencyThreshold.
func (l *commandLatency) report(now time.Time) (string, bool) {
	if l == nil {
		return "", false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reported {
		return "", false
	}
	l.reported = true
	total := now.Sub(l.start)
	var b strings.Builder
	fmt.Fprintf(&b, "[latency] command source=%s writes=%d total=%v to_first_write=%v", l.source, l.writes, total, l.firstWrite)
	for i, d := range l.stages {
		fmt.Fprintf(&b, " %s=%v", commandStageNames[i], d)
	}
	return b.String(), total >= commandLatencyThreshold
}
