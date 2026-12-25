package luascript

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/metrics"
	"time"
	"unsafe"

	lua "github.com/yuin/gopher-lua"
)

// Every script's Lua state is driven by its own goroutine (worker). Two rules
// keep a script from ever holding the session hostage:
//
// P1 — no lock waits on a script. The engine lock is held while the engine
// waits for a call's result, but that wait always ends: the call's context
// has the time budget (the Lua VM and the bounded library functions check
// it), a watchdog cancels a call that allocates past Options.MemLimit, and a
// hard timer (budget + Options.HardGrace) abandons a call stuck in Go code
// that ignores the context. Nothing else is shared: there is no lock between
// the engine and the worker at all.
//
//   - A script's Lua state and everything the Lua API writes (handlers,
//     timers, stores, stats, rate buckets: the "worker-owned" fields of
//     script) belong to the engine between calls and to the worker during
//     a call; sending the request and receiving its result hand them over.
//   - The API never writes engine state: it writes the call's callCtx
//     (actions, gag, variables), which the engine merges when the call
//     returns. What the API reads of the engine (the batch, the pending
//     variables) is a copy made when the call starts.
//   - Abandoning a script only sets an atomic flag. From then on the engine
//     never touches the script's worker-owned fields; the stuck goroutine
//     may still write them and its callCtx, which nobody reads, and closes
//     the Lua state when its call finally returns.
//
// P2 — everything that walks or converts Lua values runs on the worker under
// a call's budget and hard timer: watch snapshots and panel conversion
// (convert.go, bounded in values and bytes too), tostring/__tostring in
// print, and the kept-memory estimate.

var (
	errMemoryLimit = errors.New("memory limit")
	errAbandoned   = errors.New("script abandoned")
)

// callCtx is one call's view of the engine and what the call did.
type callCtx struct {
	inLine bool
	gagged bool // the line was already hidden when the call started
	batch  uint64
	cause  string
	vars   map[string]string // the engine's pending variables; never mutated
	own    map[string]string // this call's setVar values
	out    Output
}

type callReq struct {
	ctx  context.Context
	cc   *callCtx
	run  func(L *lua.LState) error
	done chan error // buffered: a worker never blocks on an engine that left
}

func (sc *script) startWorker() {
	reqs := make(chan *callReq)
	sc.reqs = reqs
	L := sc.L
	go func() {
		defer L.Close()
		for req := range reqs {
			sc.cur = req.cc
			err := runReq(L, req)
			sc.cur = nil
			req.done <- err
			if sc.abandoned.Load() {
				return
			}
		}
	}()
}

func runReq(L *lua.LState, req *callReq) (err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("lua: panic in a script call: %v", r)
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	L.SetContext(req.ctx)
	defer L.RemoveContext()
	top := L.GetTop()
	defer L.SetTop(top)
	return req.run(L)
}

// heapAllocs is the process's cumulative heap allocation in bytes.
func heapAllocs() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}

const memPoll = 2 * time.Millisecond

type outcome int

const (
	outOK outcome = iota
	outError
	outTime
	outMemory
	outAbandoned
	outNotRunning
)

// run hands f to sc's worker and waits for it under the time budget, the
// memory watchdog and the hard timer. What the call's API did is merged into
// the engine's output whenever the call returned.
func (e *Engine) run(sc *script, budget time.Duration, f func(L *lua.LState) error) (outcome, error) {
	if sc.state != StateLoaded || sc.reqs == nil {
		return outNotRunning, nil
	}
	base, cancelCause := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithTimeout(base, budget)
	defer cancel()
	defer cancelCause(nil)
	cc := &callCtx{inLine: e.inLine, gagged: e.out.Gag, batch: e.batch, cause: e.cause, vars: e.pendingVars}
	req := &callReq{ctx: ctx, cc: cc, run: f, done: make(chan error, 1)}
	sc.frozen = sc.stats
	startAlloc := heapAllocs()
	sc.reqs <- req
	hard := time.NewTimer(budget + e.opts.HardGrace)
	defer hard.Stop()
	poll := time.NewTimer(memPoll)
	defer poll.Stop()
	memHit := false
	var err error
wait:
	for {
		select {
		case err = <-req.done:
			break wait
		case <-poll.C:
			if !memHit && heapAllocs()-startAlloc > e.opts.MemLimit {
				memHit = true
				cancelCause(errMemoryLimit)
			}
			poll.Reset(memPoll)
		case <-hard.C:
			select {
			case err = <-req.done: // it returned just in time
				break wait
			default:
			}
			e.abandonLocked(sc, budget+e.opts.HardGrace)
			return outAbandoned, nil
		}
	}
	e.mergeLocked(cc)
	switch {
	case err == nil:
		return outOK, nil
	case memHit:
		return outMemory, err
	case ctx.Err() == context.DeadlineExceeded:
		return outTime, err
	}
	return outError, err
}

func (e *Engine) mergeLocked(cc *callCtx) {
	e.out.Actions = append(e.out.Actions, cc.out.Actions...)
	if cc.out.Gag {
		e.out.Gag = true
	}
	if len(cc.out.Vars) > 0 {
		// copy on write: a call that started earlier may still hold the old map
		nv := make(map[string]string, len(e.pendingVars)+len(cc.out.Vars))
		for k, v := range e.pendingVars {
			nv[k] = v
		}
		for _, v := range cc.out.Vars {
			nv[v.Name] = v.Value
		}
		e.pendingVars = nv
		e.out.Vars = append(e.out.Vars, cc.out.Vars...)
	}
}

// call runs fn (args from build, made on the worker) and then post on its
// results, also on the worker and within the same budget. Limit hits count
// toward stopping the script; a success resets the counts.
func (e *Engine) call(sc *script, budget time.Duration, fn *lua.LFunction, build func(L *lua.LState) []lua.LValue, post func(L *lua.LState, res []lua.LValue) error) bool {
	if !sc.live() || sc.reqs == nil {
		return false
	}
	if why := e.outOfTime(sc, budget); why != "" {
		e.skipLocked(sc, why)
		return false
	}
	start := time.Now()
	oc, err := e.run(sc, budget, func(L *lua.LState) error {
		var args []lua.LValue
		if build != nil {
			args = build(L)
		}
		top := L.GetTop()
		if err := L.CallByParam(lua.P{Fn: fn, NRet: lua.MultRet, Protect: true}, args...); err != nil {
			return err
		}
		if post == nil {
			return nil
		}
		res := make([]lua.LValue, L.GetTop()-top)
		for i := range res {
			res[i] = L.Get(top + 1 + i)
		}
		return post(L, res)
	})
	e.charge(sc, time.Since(start))
	if oc != outAbandoned && sc.aliasesChanged { // the call returned: its fields are the engine's
		sc.aliasesChanged = false
		sc.knownAliases = sc.knownAliases[:0]
		for _, a := range sc.aliases {
			sc.knownAliases = append(sc.knownAliases, a.name)
		}
	}
	switch oc {
	case outOK:
		sc.memHits = 0
		e.maybeCheckRetainedLocked(sc)
		return true
	case outTime:
		e.timeHitLocked(sc, fmt.Sprintf("time limit exceeded (%v) in %s", budget, e.cause))
	case outMemory:
		// The watchdog sees the whole process's allocation, so another
		// script or the server may have caused this one: it counts toward
		// stopping only when it repeats.
		sc.stats.Timeouts++
		sc.memHits++
		e.limitHitLocked(sc, sc.memHits, fmt.Sprintf("memory limit exceeded (more than %d MB allocated during one call) in %s", e.opts.MemLimit>>20, e.cause))
	case outError:
		e.setErr(sc, errText(err))
		e.errorf(sc, "%s", sc.err)
	}
	return false
}

func (e *Engine) limitHitLocked(sc *script, inARow int, msg string) {
	e.setErr(sc, msg)
	e.errorf(sc, "%s", msg)
	if inARow >= e.opts.MaxTimeouts {
		e.stopLocked(sc, fmt.Sprintf("stopped after %d limit hits in a row (last: %s)", inARow, msg))
	}
}

// abandonLocked gives up a script whose call did not return in time. It
// waits for nothing and never touches the script's worker-owned fields.
func (e *Engine) abandonLocked(sc *script, waited time.Duration) {
	sc.abandoned.Store(true)
	sc.frozen.Timeouts++
	sc.frozen.Errors++
	msg := fmt.Sprintf("hung: a call did not return within %v (stuck in a library call); the script is abandoned until the next reload", waited)
	sc.state = StateStopped
	sc.err = msg
	e.add(sc, KindStopped, msg, false)
	e.dropScriptLocked(sc)
}

// --- retained memory ---

// retainMaxNodes caps the values (tables, functions, table entries) one
// script may keep, and the walk that counts them.
const retainMaxNodes = 1_000_000

// retainWalkBudget is the kept-memory walk's time (at least twice the call
// limit; a variable for tests).
var retainWalkBudget = 100 * time.Millisecond

// retainCheckEvery is how often a script's kept memory is estimated (a
// variable for tests).
var retainCheckEvery = 5 * time.Second

// maybeCheckRetainedLocked estimates, every few seconds and on the worker,
// how much the script keeps (its globals, state and store tables, handlers
// and timers) and stops it when that grows past Options.RetainLimit or
// retainMaxNodes values. The walk's time comes from the batch and is charged
// to the script. A walk cut short below the cap is retried at the script's
// next call with more time; only MaxTimeouts cut walks in a row stop it.
func (e *Engine) maybeCheckRetainedLocked(sc *script) {
	if time.Since(sc.lastRetainCheck) < retainCheckEvery {
		return
	}
	base := max(retainWalkBudget, 2*e.opts.CallBudget)
	want := base << min(sc.walkFails, 2)
	if e.bat.limited && e.bat.left < want {
		want = e.bat.left
	}
	if want < base/2 {
		return // the batch is nearly out of time: at the next call
	}
	var bytes uint64
	var nodes int
	start := time.Now()
	oc, _ := e.run(sc, want, func(L *lua.LState) error {
		var cut bool
		bytes, nodes, cut = retainedSize(L, sc)
		if cut {
			return L.Context().Err()
		}
		return nil
	})
	e.charge(sc, time.Since(start))
	if nodes > retainMaxNodes || bytes > e.opts.RetainLimit {
		// over the cap, even if the walk was cut short
		e.stopLocked(sc, fmt.Sprintf("memory: the script keeps more than %d values or %d MB (at least %d values, %d MB)",
			retainMaxNodes, e.opts.RetainLimit>>20, nodes, bytes>>20))
		return
	}
	switch oc {
	case outOK:
		sc.walkFails = 0
		sc.lastRetainCheck = time.Now()
	case outTime:
		if want >= base {
			sc.walkFails++
		}
		if sc.walkFails >= e.opts.MaxTimeouts {
			e.stopLocked(sc, fmt.Sprintf("memory: the script keeps more values than can be counted in %v (%d counted, the limit is %d)", want, nodes, retainMaxNodes))
		}
	}
}

// retainedSize walks the values reachable from the script and estimates
// their size, stopping past retainMaxNodes. Runs on the worker.
func retainedSize(L *lua.LState, sc *script) (bytes uint64, nodes int, cut bool) {
	seen := map[any]struct{}{}
	seenStr := map[*byte]struct{}{}
	ctx := L.Context()
	over := func() bool {
		if nodes > retainMaxNodes || cut {
			return true
		}
		if nodes&4095 == 0 && ctx != nil && ctx.Err() != nil {
			cut = true
		}
		return cut
	}
	str := func(s lua.LString) {
		if len(s) >= 64 {
			p := unsafe.StringData(string(s))
			if _, ok := seenStr[p]; ok {
				return
			}
			seenStr[p] = struct{}{}
		}
		bytes += uint64(len(s)) + 16
	}
	var visit func(v lua.LValue)
	visit = func(v lua.LValue) {
		if over() {
			return
		}
		switch x := v.(type) {
		case lua.LString:
			str(x)
		case *lua.LTable:
			if _, ok := seen[x]; ok {
				return
			}
			seen[x] = struct{}{}
			nodes++
			bytes += 64
			x.ForEach(func(k, val lua.LValue) {
				if over() {
					return
				}
				nodes++
				bytes += 40
				visit(k)
				visit(val)
			})
			if mt, ok := x.Metatable.(*lua.LTable); ok {
				visit(mt)
			}
		case *lua.LFunction:
			if _, ok := seen[x]; ok {
				return
			}
			seen[x] = struct{}{}
			nodes++
			bytes += 64
			for _, uv := range x.Upvalues {
				if uv != nil {
					visit(uv.Value())
				}
			}
		case *lua.LUserData:
			nodes++
			bytes += 64
		}
	}
	visit(L.G.Global)
	// one value per handler entry, even when they share a function
	nodes += len(sc.triggers) + len(sc.aliases) + 2*len(sc.watchers) + len(sc.panels) + len(sc.timers)
	for _, t := range sc.stores {
		visit(t)
	}
	for _, t := range sc.triggers {
		visit(t.fn)
	}
	for _, a := range sc.aliases {
		visit(a.fn)
	}
	for _, w := range sc.watchers {
		visit(w.sel)
		visit(w.fn)
	}
	for _, p := range sc.panels {
		visit(p.render)
	}
	for _, t := range sc.timers {
		visit(t.fn)
	}
	return bytes, nodes, cut
}
