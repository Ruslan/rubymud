package luascript

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/metrics"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// Every script's Lua state is driven by its own goroutine (worker). The engine
// hands it one call at a time and waits:
//
//   - the call's context has the time budget; the Lua VM checks it between
//     instructions and the bounded string functions (strlib.go) inside their
//     loops, so an ordinary overrun ends as a "time limit exceeded" error;
//   - while waiting, the engine watches the heap: a call that allocates more
//     than Options.MemLimit has its context cancelled (a s = s .. s loop stops
//     after one more doubling);
//   - if a call still has not returned budget + Options.HardGrace later (stuck
//     in some Go code that does not look at the context), the script is
//     abandoned: marked stopped, dropped from the engine, its API made inert.
//     The engine lock is released; the stuck goroutine closes its state and
//     exits whenever its call ends. No caller ever waits on it.
//
// Lua API functions run on the worker; they touch engine state only under the
// script's apiMu and only while the script is not abandoned, so a goroutine
// that wakes up after being abandoned cannot race with the engine.

var (
	errMemoryLimit = errors.New("memory limit")
	errAbandoned   = errors.New("script abandoned")
)

type callReq struct {
	ctx   context.Context
	fn    *lua.LFunction
	build func(L *lua.LState) []lua.LValue
	done  chan callRes
}

type callRes struct {
	vals []lua.LValue
	err  error
}

func (sc *script) startWorker() {
	sc.reqs = make(chan *callReq)
	L := sc.L
	reqs := sc.reqs
	go func() {
		for req := range reqs {
			req.done <- runCall(L, req)
			if sc.isAbandoned() {
				L.Close()
				return
			}
		}
		L.Close()
	}()
}

func runCall(L *lua.LState, req *callReq) (res callRes) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("lua: panic in a script call: %v", r)
			res = callRes{err: fmt.Errorf("internal error: %v", r)}
		}
	}()
	L.SetContext(req.ctx)
	defer L.RemoveContext()
	var args []lua.LValue
	if req.build != nil {
		args = req.build(L)
	}
	top := L.GetTop()
	err := L.CallByParam(lua.P{Fn: req.fn, NRet: lua.MultRet, Protect: true}, args...)
	if err == nil {
		n := L.GetTop() - top
		res.vals = make([]lua.LValue, n)
		for i := 0; i < n; i++ {
			res.vals[i] = L.Get(top + 1 + i)
		}
	}
	L.SetTop(top)
	res.err = err
	return res
}

func (sc *script) isAbandoned() bool {
	sc.apiMu.Lock()
	defer sc.apiMu.Unlock()
	return sc.abandoned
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

// call runs fn in sc's state under a time budget and the memory watchdog. A
// limit hit counts toward stopping the script; any success resets that count.
func (e *Engine) call(sc *script, budget time.Duration, fn *lua.LFunction, build func(L *lua.LState) []lua.LValue) ([]lua.LValue, bool) {
	if sc.state != StateLoaded || sc.reqs == nil {
		return nil, false
	}
	base, cancelCause := context.WithCancelCause(context.Background())
	ctx, cancel := context.WithTimeout(base, budget)
	defer cancel()
	defer cancelCause(nil)
	req := &callReq{ctx: ctx, fn: fn, build: build, done: make(chan callRes, 1)}
	startAlloc := heapAllocs()
	sc.reqs <- req
	hard := time.NewTimer(budget + e.opts.HardGrace)
	defer hard.Stop()
	poll := time.NewTimer(memPoll)
	defer poll.Stop()
	memHit := false
	var res callRes
wait:
	for {
		select {
		case res = <-req.done:
			break wait
		case <-poll.C:
			if !memHit && heapAllocs()-startAlloc > e.opts.MemLimit {
				memHit = true
				cancelCause(errMemoryLimit)
			}
			poll.Reset(memPoll)
		case <-hard.C:
			e.abandonLocked(sc, budget+e.opts.HardGrace)
			return nil, false
		}
	}
	if res.err != nil {
		timedOut := ctx.Err() == context.DeadlineExceeded
		switch {
		case memHit:
			e.limitHitLocked(sc, fmt.Sprintf("memory limit exceeded (more than %d MB allocated in one call) in %s", e.opts.MemLimit>>20, e.cause))
		case timedOut:
			e.limitHitLocked(sc, fmt.Sprintf("time limit exceeded (%v) in %s", budget, e.cause))
		default:
			sc.err = errText(res.err)
			e.errorf(sc, "%s", sc.err)
		}
		return nil, false
	}
	sc.timeouts = 0
	e.maybeCheckRetainedLocked(sc)
	return res.vals, true
}

func (e *Engine) limitHitLocked(sc *script, msg string) {
	sc.stats.Timeouts++
	sc.timeouts++
	sc.err = msg
	e.errorf(sc, "%s", msg)
	if sc.timeouts >= e.opts.MaxTimeouts {
		e.stopLocked(sc, fmt.Sprintf("stopped after %d limit hits in a row (last: %s)", sc.timeouts, msg))
	}
}

// abandonLocked gives up a script whose call did not return in time.
func (e *Engine) abandonLocked(sc *script, waited time.Duration) {
	sc.apiMu.Lock()
	sc.abandoned = true
	sc.apiMu.Unlock()
	sc.stats.Timeouts++
	sc.stats.Errors++
	msg := fmt.Sprintf("hung: a call did not return within %v (stuck in a library call); the script is abandoned until the next reload", waited)
	sc.state = StateStopped
	sc.err = msg
	e.add(sc, KindStopped, msg, false)
	e.dropScriptLocked(sc)
}

// --- retained memory ---

const retainMaxNodes = 200_000

// retainCheckEvery is how often a script's kept memory is estimated (a
// variable for tests).
var retainCheckEvery = 5 * time.Second

// maybeCheckRetainedLocked estimates, every few seconds, how much the script
// keeps (its globals, state and store tables, handlers and timers) and stops
// it when that grows past Options.RetainLimit or retainMaxNodes values.
func (e *Engine) maybeCheckRetainedLocked(sc *script) {
	if time.Since(sc.lastRetainCheck) < retainCheckEvery || sc.L == nil {
		return
	}
	sc.lastRetainCheck = time.Now()
	bytes, nodes := retainedSize(sc)
	if nodes > retainMaxNodes || bytes > e.opts.RetainLimit {
		e.stopLocked(sc, fmt.Sprintf("memory: the script keeps more than %d values or %d MB (about %d values, %d MB)",
			retainMaxNodes, e.opts.RetainLimit>>20, nodes, bytes>>20))
	}
}

// retainedSize walks the values reachable from the script and estimates
// their size, giving up past retainMaxNodes.
func retainedSize(sc *script) (bytes uint64, nodes int) {
	seen := map[any]struct{}{}
	var visit func(v lua.LValue)
	visit = func(v lua.LValue) {
		if nodes > retainMaxNodes {
			return
		}
		switch x := v.(type) {
		case lua.LString:
			bytes += uint64(len(x)) + 16
			nodes++
		case *lua.LTable:
			if _, ok := seen[x]; ok {
				return
			}
			seen[x] = struct{}{}
			nodes++
			bytes += 64
			x.ForEach(func(k, val lua.LValue) {
				bytes += 32
				nodes++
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
	visit(sc.L.G.Global)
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
	return bytes, nodes
}
