package luascript

import (
	"fmt"
	"time"
)

// Batch budgets. A per-call time limit alone does not bound a line: forty
// triggers of 40 ms each pass it one by one and hold the line for 1.6 s. So
// every engine entry point starts a batch (a line, a typed input, a timer
// tick, a render pass, a load) with two pools of time:
//
//   - each script may spend Options.BatchBudget in it;
//   - all scripts together Options.LineBudget (a tick: TickBudget).
//
// A call starts only when both pools still hold its whole limit (a call
// started with less would be cut short and its work lost); what it used is
// charged to both. When a pool cannot cover another call the remaining
// calls are skipped: a line's handlers and watchers do not run, a
// tick's timers wait for the next tick, a render keeps the last frame of the
// panels it skipped and renders them later.
//
// Running out counts as a time hit for the script (the heaviest script, when
// the shared pool ran out), at most one per batch; a batch the script gets
// through without one clears its count. MaxTimeouts batches in a row with a
// hit stop the script, so a script that is always too slow is stopped
// however its time is split between calls.

type batch struct {
	id      uint64
	kind    string
	start   time.Time
	limited bool
	total   time.Duration // all scripts' time, when limited
	left    time.Duration // of which left
	script  time.Duration // each script's budget
	noted   bool          // the shared pool's exhaustion was reported
	heavy   *script       // the script that used the most of this batch
	input   uint64        // an input batch: the BeginInput it belongs to
}

const (
	whyScript = "script" // the script's share of the batch is used up
	whyBatch  = "batch"  // the batch's shared pool is used up
)

func (e *Engine) beginBudget(kind string, shared, perScript time.Duration) {
	e.batSeq++
	e.bat = batch{id: e.batSeq, kind: kind, start: time.Now(), limited: shared > 0, total: shared, left: shared, script: perScript}
}

// enter gives sc its share of the current batch the first time it runs in
// it. A batch the script got through without a time hit clears its count.
func (e *Engine) enter(sc *script) {
	if sc.batchID == e.bat.id {
		return
	}
	if sc.batchID != 0 && !sc.batchHit {
		sc.timeouts = 0
	}
	sc.batchID, sc.batchLeft, sc.batchUsed, sc.batchHit = e.bat.id, e.bat.script, 0, false
}

// outOfTime reports why sc may not start a call with limit want in this
// batch ("" when it may).
func (e *Engine) outOfTime(sc *script, want time.Duration) string {
	e.enter(sc)
	switch {
	case e.bat.limited && e.bat.left < want:
		return whyBatch
	case sc.batchLeft < want:
		return whyScript
	}
	return ""
}

func (e *Engine) charge(sc *script, used time.Duration) {
	sc.batchLeft -= used
	sc.batchUsed += used
	if e.bat.limited {
		e.bat.left -= used
	}
	if e.bat.heavy == nil || (sc != e.bat.heavy && sc.batchUsed > e.bat.heavy.batchUsed) {
		e.bat.heavy = sc
	}
}

// skipLocked reports a call of sc not started for lack of time.
func (e *Engine) skipLocked(sc *script, why string) {
	e.skipped = true
	switch why {
	case whyScript:
		if !sc.batchHit {
			e.timeHitLocked(sc, fmt.Sprintf("busy: the script used its %v for this %s; its remaining handlers did not run", e.bat.script, e.bat.kind))
		}
	case whyBatch:
		if e.bat.noted {
			return
		}
		e.bat.noted = true
		culprit := e.bat.heavy
		if culprit == nil || !culprit.live() {
			// the time went to a script that is gone (stopped or hung):
			// report it on the one that missed out, without a hit
			e.errorf(sc, "busy: the scripts used the %v of this %s; the remaining handlers did not run", e.bat.total, e.bat.kind)
			return
		}
		if culprit.batchUsed <= e.bat.script {
			// everyone stayed within its share: the shared pool simply ran
			// out, a notice and not a fault
			e.errorf(sc, "busy: the scripts used the %v of this %s; the remaining handlers did not run", e.bat.total, e.bat.kind)
			return
		}
		msg := fmt.Sprintf("busy: the scripts used the %v of this %s; the remaining handlers did not run (%s used the most: %v)",
			e.bat.total, e.bat.kind, culprit.src.label(), culprit.batchUsed.Round(time.Millisecond))
		if culprit.batchHit {
			e.errorf(culprit, "%s", msg)
			return
		}
		e.timeHitLocked(culprit, msg)
	}
}

// timeHitLocked counts a time hit (at most one per batch) and stops the
// script after MaxTimeouts batches in a row with one.
func (e *Engine) timeHitLocked(sc *script, msg string) {
	sc.stats.Timeouts++
	if sc.batchHit {
		e.setErr(sc, msg)
		e.errorf(sc, "%s", msg)
		return
	}
	sc.batchHit = true
	sc.timeouts++
	e.limitHitLocked(sc, sc.timeouts, msg)
}
