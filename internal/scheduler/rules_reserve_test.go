package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// The memory reservation rule (reserve.go).

// reserveOnSettings turns every part of the rule on, as recommended.
func reserveOnSettings(h *harness) {
	d := &h.cfg.Defaults
	d.FillReserveKiBPerToken, d.PlacementUsesReserved, d.MarginMeasuredMiB = 8, true, 300
}

// A node that gives up more for its instance than is reserved there is
// flagged (never an error), and the most it gave up is kept as the peak
// when the load ends.
func TestReserve_NodeAboveItsReservation(t *testing.T) {
	h := newHarness(t).nodes(psNode("a", 2, 12400))
	h.cfg.Defaults.FillReserveKiBPerToken = 8 // peaks are kept only with the reserve on
	h.llama("m", 8000)
	h.request("m")
	setLoad(h, "m", rpcDev(addrA, 7000, 700, 300)) // measured 8000
	h.healthy("m")
	h.view.modify("a", func(n *core.Node) { n.FreeMiB -= 9000 }) // the node gave up 9000
	h.viewChanged()
	var s NodeStatus
	for _, n := range h.c.statusDoc().View.Nodes {
		if n.ID == "a" {
			s = n
		}
	}
	if len(s.Reserved) != 1 || s.Reserved[0].Profile != "m" || s.ReservedMiB != 8032 || s.MeasuredUsedMiB == nil || *s.MeasuredUsedMiB != 9000 ||
		s.DriftMiB == nil || *s.DriftMiB != 968 || s.DriftWarning == "" {
		t.Fatalf("node %+v", s)
	}
	// Under the warn figure: no warning.
	h.cfg.Defaults.ReservedDriftWarnMiB = 1000
	for _, n := range h.c.statusDoc().View.Nodes {
		if n.ID == "a" && n.DriftWarning != "" {
			t.Fatalf("warned at the limit: %q", n.DriftWarning)
		}
	}
	// The stored peak is above need + reserve, so it replaces them.
	h.step(evUnload{profile: "m", force: true})
	h.advance(10 * time.Second)
	h.view.modify("a", func(n *core.Node) { n.FreeMiB += 9000 })
	h.viewChanged()
	if got := h.c.learnedNeeds()["m"]; got.PeakMiB != 9000 || got.MeasuredMiB != 8000 || got.PeakBasis == "" {
		t.Fatalf("peak after the cycle %+v", got)
	}
	r := h.c.dryPlan("m")
	if r.Memory == nil || len(r.Memory.Nodes) != 1 || r.Memory.Nodes[0].Basis != BasisPeak || r.Memory.Nodes[0].WillTakeMiB != 9000 ||
		r.Memory.Nodes[0].FillReserveMiB != 0 {
		t.Fatalf("plan memory %+v", r.Memory)
	}
}

// The peak is stored beside the learned need and comes back after a restart.
func TestReserve_PeakIsStored(t *testing.T) {
	st := openNeedStore(t)
	h := newHarness(t).nodes(psNode("a", 2, 12400))
	h.cfg.Configured = true
	h.cfg.Defaults.FillReserveKiBPerToken = 8
	h.c.restoreNeeds(st)
	h.llama("m", 8000)
	h.request("m")
	setLoad(h, "m", rpcDev(addrA, 7000, 700, 300))
	h.healthy("m")
	h.view.modify("a", func(n *core.Node) { n.FreeMiB -= 8400 })
	h.viewChanged()
	h.step(evUnload{profile: "m", force: true}) // the cycle's peak is stored when it ends
	flushNeeds(h, st)
	rec := storedNeeds(t, st)["m"]
	if len(rec.Nodes) != 1 || rec.Nodes[0].MiB != 8000 || rec.Nodes[0].PeakMiB != 8400 || rec.PeakAt.IsZero() {
		t.Fatalf("stored %+v", rec)
	}
	h2 := newHarness(t).nodes(psNode("a", 2, 12400))
	h2.cfg.Configured = true
	h2.llama("m", 8000)
	h2.c.restoreNeeds(st)
	if got := h2.c.learnedNeeds()["m"]; got.PeakMiB != 8400 || !got.Restored {
		t.Fatalf("restored %+v", got)
	}
}

// placement_uses_reserved places on min(latest, average): one lucky sample
// cannot admit a load.
func TestReserve_AverageWindow(t *testing.T) {
	for _, on := range []bool{false, true} {
		n := psNode("a", 2, 12400)                // latest: 12400 usable
		n.FreeAvgMiB, n.FreeAvgKnown = 9400, true // average: 8400 usable
		h := newHarness(t).nodes(n)
		h.cfg.Defaults.PlacementUsesReserved = on
		h.llama("m", 10000)
		h.viewChanged()
		r := h.c.dryPlan("m")
		want := PlanStart
		if on {
			want = PlanQueue
		}
		if r.Action != want || r.Memory == nil || r.Memory.Nodes[0].FreeAvgMiB != 9400 || !r.Memory.Nodes[0].FreeAvgKnown {
			t.Fatalf("on %v: plan %s %q memory %+v", on, r.Action, r.Reason, r.Memory)
		}
	}
}
