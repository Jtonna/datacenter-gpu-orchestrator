package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
)

// discreteOH returns an ohHarness whose host node "a" is discrete
// (SharedMemory = false) so that host overheads follow the discrete-GPU
// rule.
func discreteOH(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.c.agents = true
	h.c.llamaBuild, h.c.servedBuild = "aaaaaaa1", "aaaaaaa1"
	h.llama("q", 4000, func(p *core.Profile) {
		p.ForceNodes, p.TTL, p.Host = []string{"a"}, ptrDur(0), core.HostNode
	})
	h.view.modify("a", func(n *core.Node) { n.SharedMemory = false })
	h.viewChanged()
	return h
}

// TestHostOverhead_DiscreteSettleReadingNotStored: on a discrete-GPU node
// the settle reading is not stored at all.
func TestHostOverhead_DiscreteSettleReadingNotStored(t *testing.T) {
	h := discreteOH(t)

	hostLoad(h, 4600) // 4000 on device, 600 host
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)

	// No row should exist for this shape/node/devices.
	q := h.c.cfg.Profiles["q"]
	if e, ok := h.c.hostOverheadAt(shapeOf(q), "a", 1); ok || e != nil {
		t.Fatalf("expected no row, got %+v", e)
	}
	// No TLearnedNeed event with Warn severity.
	for _, ev := range h.histTypes(history.TLearnedNeed) {
		if ev.Severity == history.Warn {
			t.Fatalf("unexpected warn event: %+v", ev)
		}
	}
}

// TestHostOverhead_DiscreteNormalStopStoresTheCycleHigh: on a discrete-GPU
// node, a normal stop after serving stores the cycle's highest reading.
func TestHostOverhead_DiscreteNormalStopStoresTheCycleHigh(t *testing.T) {
	h := discreteOH(t)

	hostLoad(h, 4600) // base=15000, free drops by 4600, hostHigh=600
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)

	// Grow 500 more: hostHigh becomes 600+500=1100
	h.view.modify("a", func(n *core.Node) { n.FreeMiB -= 500 })
	h.viewChanged()
	// Then give it back (no growth)
	h.view.modify("a", func(n *core.Node) { n.FreeMiB += 500 })
	h.viewChanged()

	// Normal stop (evUnload force).
	h.step(evUnload{profile: "q", force: true})

	q := h.c.cfg.Profiles["q"]
	e, ok := h.c.hostOverheadAt(shapeOf(q), "a", 1)
	if !ok || e.MiB != 1100 || e.Cause != HostCauseCycleHigh {
		t.Fatalf("expected MiB 1100 Cause %q, got %+v", HostCauseCycleHigh, e)
	}
}

// TestHostOverhead_DiscreteNoRequestNoReading: on a discrete-GPU node, a
// normal stop with zero requests served stores nothing.
func TestHostOverhead_DiscreteNoRequestNoReading(t *testing.T) {
	h := discreteOH(t)

	hostLoad(h, 4600)
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)

	h.view.modify("a", func(n *core.Node) { n.FreeMiB -= 500 })
	h.viewChanged()

	// Zero requests served.
	h.c.insts["q"].served = 0

	h.step(evUnload{profile: "q", force: true})

	q := h.c.cfg.Profiles["q"]
	if e, ok := h.c.hostOverheadAt(shapeOf(q), "a", 1); ok || e != nil {
		t.Fatalf("expected no row with served=0, got %+v", e)
	}
}

// TestHostOverhead_DiscreteAbnormalStoresTheExitReason: on a discrete-GPU
// node, an abnormal end still stores the cycle's highest (as it did before
// this change).
func TestHostOverhead_DiscreteAbnormalStoresTheExitReason(t *testing.T) {
	h := discreteOH(t)

	hostLoad(h, 4600)
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)

	// Grow 500 more: hostHigh=1100
	h.view.modify("a", func(n *core.Node) { n.FreeMiB -= 500 })
	h.viewChanged()

	// Abnormal exit (exit code 137 = OOM).
	h.exit("q", 137)

	q := h.c.cfg.Profiles["q"]
	e, ok := h.c.hostOverheadAt(shapeOf(q), "a", 1)
	if !ok || e.MiB != 1100 || e.Cause == needstore.CauseLoad {
		t.Fatalf("expected MiB 1100 non-CauseLoad cause, got %+v", e)
	}
}
