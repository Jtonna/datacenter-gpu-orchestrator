package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fleet"
)

// probeView is a view whose agents take probes (agent contract 6.16), but
// not those in no.
type probeView struct {
	*fakeView
	no map[core.NodeID]bool
}

func (v probeView) ProbeAddr(id core.NodeID) (string, bool) {
	if v.no[id] {
		return "", false
	}
	return "probe-" + string(id) + ":50053", true
}

// busyB makes node b not free: it settles after a load.
func busyB(h *harness) {
	h.c.ns("b").settle = setWaiting
	h.c.ns("b").settleAt = h.c.now.Add(time.Hour)
}

// A pass on a busy node whose agent takes probes starts at once: the busy
// node is probed on its probe port (the free one gets the ordinary pass
// launch), it stays as it was (never marked projecting), and the pass's
// end clears the probe, holding the node from another probe only when its
// stop was not confirmed.
func TestProbe_PassOnABusyNodeStartsAtOnce(t *testing.T) {
	h := loopTight(t)
	h.c.view = probeView{fakeView: h.view}
	busyB(h)
	w := h.request("loop")
	ef := h.lastProject()
	ts := map[core.NodeID]WorkerTarget{}
	for _, wt := range ef.spec.Workers {
		ts[wt.Node] = wt
	}
	if !ts["b"].Probe || ts["b"].Addr != "probe-b:50053" || ts["a"].Probe || ts["b"].ExpectMiB != 0 || ts["b"].MinMemAvailableMiB <= 0 {
		t.Fatalf("pass targets %+v", ef.spec.Workers)
	}
	if !strings.Contains(strings.Join(ef.argv, " "), "probe-b:50053") {
		t.Fatalf("argv %q does not name b's probe", ef.argv)
	}
	if h.c.nodes["b"].projecting != 0 || h.c.nodes["b"].probing != ef.job || h.c.nodes["a"].projecting != ef.job {
		t.Fatalf("marks: b projecting %d probing %d, a projecting %d", h.c.nodes["b"].projecting, h.c.nodes["b"].probing, h.c.nodes["a"].projecting)
	}
	// another pass may not probe b while this one does
	if _, ok := h.c.probeAddr("b"); ok {
		t.Fatal("b offered for a second probe")
	}
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef)}, unstopped: []core.NodeID{"b"}})
	nb := h.c.nodes["b"]
	if nb.probing != 0 || nb.settle != setWaiting || !nb.releasedAt.IsZero() || nb.expectStop {
		t.Fatalf("b after the pass: probing %d settle %v releasedAt %v expectStop %v", nb.probing, nb.settle, nb.releasedAt, nb.expectStop)
	}
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d", len(h.c.proj.rows))
	}
	if _, answered := h.peek(w); answered {
		t.Fatal("the request was answered while b is still busy")
	}
	if _, ok := h.c.probeAddr("b"); ok {
		t.Fatal("b offered for a probe while its last one may still run")
	}
	h.advance(passStopHold + time.Second)
	if _, ok := h.c.probeAddr("b"); !ok {
		t.Fatal("b not offered for a probe after the hold")
	}
}

// Without the capability a pass still waits for a free node of the kind,
// as before probes.
func TestProbe_WithoutTheCapabilityThePassWaits(t *testing.T) {
	for name, view := range map[string]func(h *harness) fleet.View{
		"agent without probe":   func(h *harness) fleet.View { return probeView{fakeView: h.view, no: map[core.NodeID]bool{"b": true}} },
		"view without the gate": func(h *harness) fleet.View { return h.view },
	} {
		t.Run(name, func(t *testing.T) {
			h := loopTight(t)
			h.c.view = view(h)
			busyB(h)
			if h.c.projectionWaits(&entry{prof: h.cfg.Profiles["loop"]}) || len(h.projects) != 0 {
				t.Fatal("a pass started on a busy node without a probe")
			}
		})
	}
}

// A probe that fails is not the key's failure: a refused probe (the pool's
// launch error) and a probe whose port takes no connection from here both
// end the pass without running the tool; nothing is remembered for the
// key, the node gets no probe for probeCooldown (listed in GET /api/needs),
// and the next pass waits for a free node of its kind, then runs there as
// an ordinary pass launch.
func TestProbe_FailedProbeIsNotAFailedKey(t *testing.T) {
	for name, tc := range map[string]struct {
		w    *passLauncher
		dial func(context.Context, string) error
	}{
		"launch refused": {w: &passLauncher{res: WorkerResult{Node: "b", Reason: agentproto.ReasonLowMemory, Message: "MemAvailable 900 MiB is below the required 1000 MiB"}}},
		"port unreachable": {w: &passLauncher{}, dial: func(_ context.Context, addr string) error {
			if addr == "probe-b:50053" {
				return errors.New("connect: connection timed out")
			}
			return nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := loopTight(t)
			h.c.view = probeView{fakeView: h.view}
			busyB(h)
			w := h.request("loop")
			ef := h.lastProject()
			pr := &passProjector{out: fitparams.Result{Stdout: h.loopPrint(ef)}}
			s := passScheduler(pr)
			s.opts.ProbeDial = tc.dial
			res, unstopped, _, failed, err := s.runProjectionAt(context.Background(), tc.w, ef)
			if err == nil || !slices.Equal(failed, []core.NodeID{"b"}) || pr.argv != nil {
				t.Fatalf("failed %v err %v; tool ran: %v", failed, err, pr.argv != nil)
			}
			h.step(evProjected{job: ef.job, res: res, err: err, unstopped: unstopped, probeFailed: failed})
			if len(h.c.proj.failed) != 0 {
				t.Fatalf("the key was marked failed: %+v", h.c.proj.failed)
			}
			if _, answered := h.peek(w); answered {
				t.Fatal("the request was answered")
			}
			if _, ok := h.c.probeAddr("b"); ok {
				t.Fatal("b offered for a probe during its cooldown")
			}
			cd := h.c.needsProjection().ProbeCooldowns
			if len(cd) != 1 || cd[0].Node != h.c.nodeName("b") || !cd[0].Until.Equal(h.c.now.Add(probeCooldown)) || cd[0].Reason == "" {
				t.Fatalf("cooldowns %+v", cd)
			}
			// b still busy: no pass (no free node of its kind)
			h.advance(time.Second)
			if len(h.projects) != 1 {
				t.Fatalf("%d passes while b is busy and cooling down", len(h.projects))
			}
			// b free: the pass runs there with an ordinary launch
			h.c.ns("b").settle = setNone
			h.advance(time.Second)
			if len(h.projects) != 2 {
				t.Fatalf("%d passes once b is free", len(h.projects))
			}
			// (a, just released by the first pass and settling, may be probed)
			for _, wt := range h.lastProject().spec.Workers {
				if wt.Node == "b" && wt.Probe {
					t.Fatalf("b probed during its cooldown: %+v", wt)
				}
			}
		})
	}
}

// The tool fails and a probe is found gone: the probe's failure, not the
// key's. The tool failing with every probe up is the key's failure.
func TestProbe_ToolFailureWithAProbeGone(t *testing.T) {
	ef := effProject{job: 9, spec: WorkerLaunchSpec{IID: 9, Workers: []WorkerTarget{{Node: "a"}, {Node: "b", Addr: "probe-b:50053", Probe: true}}}, argv: []string{"llama-fit-params"}}
	down := false
	s := passScheduler(nil)
	s.opts.ProbeDial = func(context.Context, string) error {
		if down {
			return errors.New("connection refused")
		}
		return nil
	}
	// up at the check before the tool, gone after it failed
	s.opts.Projector = projectorFunc(func() { down = true })
	_, _, _, failed, err := s.runProjectionAt(context.Background(), &passLauncher{}, ef)
	if err == nil || !slices.Equal(failed, []core.NodeID{"b"}) {
		t.Fatalf("failed %v err %v", failed, err)
	}
	down = false
	s.opts.Projector = &passProjector{err: errors.New("exit status 1")}
	_, _, _, failed, err = s.runProjectionAt(context.Background(), &passLauncher{}, ef)
	if err == nil || len(failed) != 0 {
		t.Fatalf("a tool failure with the probe up: failed %v err %v", failed, err)
	}
}

// projectorFunc is a Projector that fails after calling f.
type projectorFunc func()

func (f projectorFunc) Project(context.Context, []string, []string) (fitparams.Result, error) {
	f()
	return fitparams.Result{}, errors.New("exit status 1")
}
