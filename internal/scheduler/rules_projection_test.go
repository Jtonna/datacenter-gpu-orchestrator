package scheduler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/placer"
)

// The reported case (design 0): a model whose stored layers run more than
// once, split 6:43 over a and b, file 13,000 MiB. By the fraction b would
// take 14,376 MiB (13,650 x 43/49 x 1.15 + 600) and has 13,000 usable, so
// it is refused; the projection puts 11,854 MiB there and it loads.
func loopTight(t *testing.T) *harness {
	h := projHarness(t)
	h.view.modify("b", func(n *core.Node) { n.FreeMiB = 13000 })
	h.viewChanged()
	return h
}

func TestRulesProjection_RefusedOnTheEstimateWithoutAProjection(t *testing.T) {
	h := loopTight(t)
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff
	w := h.request("loop")
	e := h.failed(w, 503, ReasonForcedDoesNotFit)
	if !strings.Contains(e.Message, "node b is expected to take 14376 MiB") {
		t.Fatalf("message %q", e.Message)
	}
	if len(h.wlaunches) != 0 {
		t.Fatalf("launched %+v", h.wlaunches)
	}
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
	if !strings.Contains(e.Message, "node b is expected to take 13103 MiB") {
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

// An ordinary model's projection is the fraction split within rounding: the
// decisions do not change.
func TestRulesProjection_OrdinaryModelSameDecision(t *testing.T) {
	for _, withRow := range []bool{false, true} {
		h := projHarness(t)
		h.cfg.Profiles["loop"].TensorSplit = []int{1, 1}
		h.needs["loop"] = NeedInfo{Need: placer.Measured(16000), FileBytes: projFileBytes}
		if !withRow {
			h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff // today's decision, no pass
		}
		if withRow {
			h.c.putProjection(h.keyedRow("loop", [2]needstore.ProjectionFigures{{ModelMiB: 6500, ContextMiB: 1000, ComputeMiB: 200}, {ModelMiB: 6500, ContextMiB: 1000, ComputeMiB: 200}}))
		}
		h.request("loop")
		ts := targets(h.lastLaunch())
		if withRow && (ts["a"].ExpectMiB != 8300 || ts["b"].ExpectMiB != 8300) {
			t.Fatalf("projected expect_mib %+v", ts)
		}
		if !withRow && (ts["a"].ExpectMiB != 9200 || ts["b"].ExpectMiB != 9200) {
			t.Fatalf("estimated expect_mib %+v", ts)
		}
	}
}

// With the setting off a stored projection changes nothing in the plan.
func TestRulesProjection_SettingOffPlansAreIdentical(t *testing.T) {
	plan := func(withRow bool) string {
		h := loopTight(t)
		h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff
		h.cfg.Defaults.MarginMeasuredMiB = 200
		if withRow {
			h.c.proj.rows = map[string]*projRow{}
			r := h.keyedRow("loop", loopFits)
			h.c.proj.rows[r.Key] = r
		}
		b, _ := json.Marshal(h.c.dryPlan("loop"))
		return string(b)
	}
	if a, b := plan(false), plan(true); a != b {
		t.Fatalf("plans differ:\n%s\n%s", a, b)
	}
}
