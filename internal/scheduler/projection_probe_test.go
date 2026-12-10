package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fitparams"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fleet"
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
