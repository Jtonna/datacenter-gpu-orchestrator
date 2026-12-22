package scheduler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// unloadOrWithdraw without force on a model that is only queued withdraws
// the synthetic loads a person sent (w.synthetic && w.benchRun == ""), leaves
// benchmark loads (benchRun != "") and client requests (synthetic == false)
// untouched, and returns ErrQueued when nothing to withdraw exists.
func TestUnloadOrWithdraw_WithoutForce_WithdrawsQueuedLoads(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	h.ready("busy")

	// A queued load and a client request for m.
	load := &waiter{profile: "m", synthetic: true}
	h.step(evAcquire{w: load})
	req := h.request("m")
	h.pending(req)
	if h.entry("m") == nil {
		t.Fatal("m did not queue")
	}

	// Unload without force: the load is withdrawn, the request stays pending.
	w, err := h.c.unloadOrWithdraw("m", false)
	if err != nil {
		t.Fatalf("unloadOrWithdraw: %v", err)
	}
	if w.Loads != 1 || w.Left != 1 {
		t.Fatalf("Withdrawal %+v, want Loads=1 Left=1", w)
	}
	h.pending(req)
	if h.entry("m") == nil {
		t.Fatal("entry disappeared after withdrawing load")
	}

	h.release(h.ready("busy"))
	h.drain()
}

// Without force on a model that is only queued, ErrQueued when nothing
// matches the withdrawal set (only bench runs and client requests remain).
func TestUnloadOrWithdraw_WithoutForce_ErrQueuedWhenNothingToWithdraw(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	h.ready("busy")

	// A benchmark run's load and a client request for m.
	bench := &waiter{profile: "m", synthetic: true, benchRun: "run-1"}
	h.step(evAcquire{w: bench})
	req := h.request("m")
	h.pending(req)

	w, err := h.c.unloadOrWithdraw("m", false)
	if !errors.Is(err, ErrQueued) {
		t.Fatalf("expected ErrQueued, got %v", err)
	}
	if w.Left != 2 {
		t.Fatalf("Withdrawal %+v, want Left=2", w)
	}
	// Nothing changed: the entry still exists with both waiters.
	e := h.entry("m")
	if len(e.waiters) != 2 {
		t.Fatalf("entry waiters=%d, want 2", len(e.waiters))
	}
	h.cancel(req)
	h.drain()
}

// Without force: only the load of a benchmark run remains (benchRun != ""), so
// ErrQueued because nothing matches the withdrawal set.
func TestUnloadOrWithdraw_WithoutForce_BenchRunOnly(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	h.ready("busy")

	bench := &waiter{profile: "m", synthetic: true, benchRun: "run-1"}
	h.step(evAcquire{w: bench})

	_, err := h.c.unloadOrWithdraw("m", false)
	if !errors.Is(err, ErrQueued) {
		t.Fatalf("expected ErrQueued, got %v", err)
	}
}

// With force on a model that is only queued, every waiter (loads and requests)
// is answered 503 unloaded and the entry is dropped.
func TestUnloadOrWithdraw_WithForce_AnswersAllWaitersAndDropsEntry(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	h.ready("busy")

	load := &waiter{profile: "m", synthetic: true}
	h.step(evAcquire{w: load})
	req1, req2 := h.request("m"), h.request("m")
	h.pending(req1)
	h.pending(req2)

	w, err := h.c.unloadOrWithdraw("m", true)
	if err != nil {
		t.Fatalf("unloadOrWithdraw: %v", err)
	}
	if w.Loads != 1 || w.Requests != 2 {
		t.Fatalf("Withdrawal %+v, want Loads=1 Requests=2", w)
	}
	h.drain()
	for _, r := range []*waiter{req1, req2} {
		if e := h.failed(r, http.StatusServiceUnavailable, ReasonUnloaded); e.Message == "" {
			t.Fatalf("waiter %s got empty message", r.profile)
		}
	}
	// synthetic load has no reply channel; just check it was answered.
	if !load.answered {
		t.Fatal("synthetic load was not answered")
	}
	h.noEntry("m")
}

// unloadOrWithdraw on a model that is not loaded and not queued returns
// ErrNotLoaded.
func TestUnloadOrWithdraw_NotLoadedNorQueued(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)

	// Not loaded and not queued: ErrNotLoaded.
	_, err := h.c.unloadOrWithdraw("m", false)
	if !errors.Is(err, ErrNotLoaded) {
		t.Fatalf("expected ErrNotLoaded, got %v", err)
	}
}

// unloadOrWithdraw with force on a loaded idle model uses unloadFor which
// stops the instance and returns nil (not ErrNotLoaded).
func TestUnloadOrWithdraw_LoadedIdle_StopsInstance(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	g := h.ready("m")
	h.release(g)
	h.drain()
	if st := h.state("m"); st != "ready" {
		t.Fatalf("m is %s, want ready", st)
	}

	w, err := h.c.unloadOrWithdraw("m", true)
	if err != nil {
		t.Fatalf("unloadOrWithdraw: %v", err)
	}
	if w != (Withdrawal{}) {
		t.Fatalf("Withdrawal %+v, want empty", w)
	}
	if st := h.state("m"); st != "stopping" {
		t.Fatalf("m is %s, want stopping", st)
	}
}

// unloadOrWithdraw with force on a loaded idle model (no force) returns
// ErrBusy when there are in-flight requests, because unloadFor returns ErrBusy.
func TestUnloadOrWithdraw_LoadedBusy(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	g := h.ready("m")

	// Without force on a loaded model with in-flight requests returns ErrBusy.
	_, err := h.c.unloadOrWithdraw("m", false)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}

	h.release(g)
	h.drain()
}

// runner-level UnloadOrWithdraw: the public API method.
func TestRunner_UnloadOrWithdraw_WithForce(t *testing.T) {
	f := startScheduler(t, []core.Node{ps5("a", 2, 15000)}, llamaP("m", 8000), llamaP("s", 8000))

	// Load m first; it will run and occupy the node.
	if err := f.s.Load(ctxT(t), "m"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := f.s.Upstream("m"); return ok })

	// Load s while m is running; s will queue.
	if err := f.s.Load(ctxT(t), "s"); err != nil {
		t.Fatal(err)
	}
	// s is queued behind m.

	// UnloadOrWithdraw with force while s is in the queue.
	w, err := f.s.UnloadOrWithdraw(ctxT(t), "s", true)
	if err != nil {
		t.Fatalf("UnloadOrWithdraw: %v", err)
	}
	if w.Loads != 1 {
		t.Fatalf("Withdrawal %+v, want Loads=1", w)
	}
	// s was withdrawn, so it should no longer be running after m is done.
	f.s.Unload(ctxT(t), "m", true)
	waitFor(t, func() bool { return len(f.s.Running()) == 0 })
	// m unloaded, but s was already withdrawn from queue, so nothing runs.
	if len(f.s.Running()) != 0 {
		t.Fatalf("unexpected running: %v", f.s.Running())
	}
}

func TestRunner_UnloadOrWithdraw_UnknownModel(t *testing.T) {
	f := startScheduler(t, []core.Node{ps5("a", 2, 15000)})
	_, err := f.s.UnloadOrWithdraw(ctxT(t), "nope", false)
	var se *Error
	if !errors.As(err, &se) || se.Status != http.StatusNotFound {
		t.Fatalf("expected 404, got %v", err)
	}
}

func TestRunner_UnloadOrWithdraw_WhenAlreadyLoaded(t *testing.T) {
	f := startScheduler(t, []core.Node{ps5("a", 2, 15000)}, llamaP("m", 8000))
	if err := f.s.Load(ctxT(t), "m"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, ok := f.s.Upstream("m"); return ok })

	w, err := f.s.UnloadOrWithdraw(ctxT(t), "m", true)
	if err != nil {
		t.Fatalf("UnloadOrWithdraw: %v", err)
	}
	if w != (Withdrawal{}) {
		t.Fatalf("Withdrawal %+v, want empty", w)
	}
}
