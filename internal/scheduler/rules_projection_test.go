package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// The reported case (design 0): a model whose stored layers run more than
// once, split 6:43 over a and b, file 13,000 MiB. By the fraction b would
// take more than it has; the projection puts 11,854 MiB there and it loads.
func loopTight(t *testing.T) *harness {
	h := projHarness(t)
	h.view.modify("b", func(n *core.Node) { n.FreeMiB = 13000 })
	h.viewChanged()
	return h
}

func TestRulesProjection_AcceptedWithAProjectionThatFits(t *testing.T) {
	h := loopTight(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.request("loop")
	ts := targets(h.lastLaunch())
	if ts["a"].ExpectMiB != 2684+150+111+600 || ts["b"].ExpectMiB != 10000+1051+203+600 {
		t.Fatalf("expect_mib a %d b %d", ts["a"].ExpectMiB, ts["b"].ExpectMiB)
	}
	if !strings.HasPrefix(h.lastLaunch().spec.Label, "loop") {
		t.Fatalf("the load's launch is labelled %q", h.lastLaunch().spec.Label)
	}
}

func TestRulesProjection_RefusedWithAProjectionThatDoesNotFit(t *testing.T) {
	h := loopTight(t)
	tooBig := loopFits
	tooBig[1].ContextMiB = 2300 // b: 10000 + 2300 + 203 + 600 = 13103 > 13000
	h.c.putProjection(h.keyedRow("loop", tooBig))
	w := h.request("loop")
	e := h.failed(w, 503, ReasonForcedDoesNotFit)
	if !strings.Contains(e.Message, "node b would take 13103 MiB") {
		t.Fatalf("message %q", e.Message)
	}
}

// Under the reservation rule the gate and the plan use the projected rows.
func TestRulesProjection_ReservationRuleUsesTheProjection(t *testing.T) {
	h := loopTight(t)
	h.cfg.Defaults.MarginMeasuredMiB = 200
	h.c.putProjection(h.keyedRow("loop", loopFits))
	rep := h.c.dryPlan("loop")
	if rep.Memory == nil || len(rep.Memory.Nodes) != 2 {
		t.Fatalf("plan %+v", rep)
	}
	b := rep.Memory.Nodes[1]
	if b.Basis != BasisProjected || b.WeightsMiB != 10000 || b.WillTakeMiB != 11854 || b.MarginMiB != 200 {
		t.Fatalf("row b %+v", b)
	}
	h.request("loop")
	if ts := targets(h.lastLaunch()); ts["b"].ExpectMiB != 11854 { // margin_refuses off: the margin is not part of expect_mib (tight.go)
		t.Fatalf("expect_mib b %d", ts["b"].ExpectMiB)
	}
}

// An ordinary model's projection is the fraction split within rounding:
// expect_mib is the projected share plus the runtime.
func TestRulesProjection_OrdinaryModel(t *testing.T) {
	h := projHarness(t)
	h.cfg.Profiles["loop"].TensorSplit = []int{1, 1}
	h.needs["loop"] = NeedInfo{Need: placer.Measured(16000), FileBytes: projFileBytes}
	h.c.putProjection(h.keyedRow("loop", [2]needstore.ProjectionFigures{{ModelMiB: 6500, ContextMiB: 1000, ComputeMiB: 200}, {ModelMiB: 6500, ContextMiB: 1000, ComputeMiB: 200}}))
	h.request("loop")
	ts := targets(h.lastLaunch())
	if ts["a"].ExpectMiB != 8300 || ts["b"].ExpectMiB != 8300 {
		t.Fatalf("projected expect_mib %+v", ts)
	}
}
