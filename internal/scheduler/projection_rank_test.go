package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/placer"
)

// shares is reservedShares of profile name on its forced placement.
func (h *harness) shares(name string) []reservedShare {
	h.t.Helper()
	delete(h.c.needs_, name) // the test changes h.needs between calls
	h.viewChanged()
	rs, _ := h.c.reservedShares(h.cfg.Profiles[name], h.forcedPlacement(name))
	if len(rs) == 0 {
		h.t.Fatalf("no reserved shares for %s", name)
	}
	return rs
}

// Projected shares are model + context + compute + device_overhead_mib per
// node until a residual is measured, the weights are the projected model
// buffer, and no estimator compute buffer is added.
func TestProjectionRank_ProjectedReplacesTheFraction(t *testing.T) {
	h := projHarness(t)
	est := h.shares("loop")
	if est[0].Basis != BasisEstimated || est[0].Proj != nil {
		t.Fatalf("before: %+v", est[0])
	}
	h.needs["loop"] = NeedInfo{Need: placer.Estimated(13000), FileBytes: projFileBytes, DeviceMiB: 333}
	h.c.putProjection(h.keyedRow("loop", loopFits))
	rs := h.shares("loop")
	for i, want := range []struct{ total, weights int }{{2684 + 150 + 111 + 600, 2684}, {10000 + 1051 + 203 + 600, 10000}} {
		r := rs[i]
		if r.Basis != BasisProjected || r.Total != want.total || r.Weights != want.weights || r.Context != want.total-want.weights {
			t.Fatalf("node %d: %+v, want total %d weights %d", i, r, want.total, want.weights)
		}
		if r.Proj == nil || r.Proj.runtimeSrc != RuntimeFromSetting {
			t.Fatalf("node %d runtime %+v", i, r.Proj)
		}
	}
	// the estimate puts most of the need on b by the fraction, the projection
	// moves it: a rises above its fraction, b falls below
	if !(rs[0].Total > est[0].Total && rs[1].Total < est[1].Total) {
		t.Fatalf("estimated %d/%d projected %d/%d", est[0].Total, est[1].Total, rs[0].Total, rs[1].Total)
	}
	if !strings.Contains(rs[1].MarginRule, "projected for this node set and split: no split margin") || rs[1].Margin != 0 {
		t.Fatalf("margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
}

// A residual measured on the node for the build in use replaces the setting.
func TestProjectionRank_RuntimeIsTheResidualOnceMeasured(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.c.proj.residuals = map[residKey]*hostOH{{"b", projBuild}: {}}
	h.c.proj.residuals[residKey{"b", projBuild}].MiB = 188
	rs := h.shares("loop")
	if rs[1].Total != 10000+1051+203+188 || rs[1].Proj.runtimeSrc != RuntimeMeasured || rs[0].Total != 2684+150+111+600 {
		t.Fatalf("a %d b %d (%+v)", rs[0].Total, rs[1].Total, rs[1].Proj)
	}
	// a residual of another build is not used
	h.c.proj.residuals = map[residKey]*hostOH{{"b", "bbbbbbb2"}: {}}
	if rs := h.shares("loop"); rs[1].Proj.runtimeSrc != RuntimeFromSetting {
		t.Fatalf("residual of another build used: %+v", rs[1].Proj)
	}
}

// A measured need above the projected sum raises the shares to it, the skew
// kept; one below never lowers them; an estimate never moves them.
func TestProjectionRank_ScaledUpToAMeasuredNeedNeverDown(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	sum := 2684 + 150 + 111 + 600 + 10000 + 1051 + 203 + 600
	h.needs["loop"] = NeedInfo{Need: placer.Measured(sum + 1000), FileBytes: projFileBytes}
	rs := h.shares("loop")
	if got := rs[0].Total + rs[1].Total; got < sum+1000 || !rs[0].Proj.scaled || rs[1].Total <= rs[0].Total {
		t.Fatalf("raised: %d + %d", rs[0].Total, rs[1].Total)
	}
	h.needs["loop"] = NeedInfo{Need: placer.Measured(sum - 3000), FileBytes: projFileBytes}
	if rs := h.shares("loop"); rs[0].Total+rs[1].Total != sum || rs[0].Proj.scaled {
		t.Fatalf("lowered: %d + %d", rs[0].Total, rs[1].Total)
	}
	h.needs["loop"] = NeedInfo{Need: placer.Estimated(sum + 5000), FileBytes: projFileBytes}
	if rs := h.shares("loop"); rs[0].Total+rs[1].Total != sum {
		t.Fatalf("an estimate moved the projection: %d + %d", rs[0].Total, rs[1].Total)
	}
}

// Per-node figures measured by a real load on the same node set and split
// rank above a projection; an untrusted learned figure does not.
func TestProjectionRank_LearnedAboveProjected(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	fr := []float64{6.0 / 49, 43.0 / 49}
	l := &learnedNeed{TotalMiB: 15000, key: needKeyOf(p), devices: 2, build: projBuild, placement: []core.NodeID{"a", "b"},
		Nodes: []learnedNode{{ID: "a", Fraction: fr[0], MiB: 3000}, {ID: "b", Fraction: fr[1], MiB: 12000}}}
	h.c.putLearned(l)
	_ = pl
	rs := h.shares("loop")
	if rs[0].Basis != BasisMeasured || rs[0].Proj != nil || rs[1].Total != 12000 {
		t.Fatalf("learned not first: %+v", rs)
	}
	// a restored figure of another llama build says nothing per node
	l.restored, l.build = true, "bbbbbbb2"
	if rs := h.shares("loop"); rs[1].Basis != BasisProjected {
		t.Fatalf("untrusted learned won: %+v", rs[1])
	}
}

// Margins on a projected basis (decision 1): margin_measured_mib as for a
// measured figure; with only the estimated percent, the percent.
func TestProjectionRank_Margins(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.cfg.Defaults.MarginMeasuredMiB = 300
	if rs := h.shares("loop"); rs[1].Margin != 300 || rs[1].MarginRule != "margin_measured_mib" {
		t.Fatalf("measured margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
	h.cfg.Defaults.MarginMeasuredMiB, h.cfg.Defaults.MarginEstimatedPercent, h.cfg.Defaults.MarginEstimatedMinMiB = 0, 10, 256
	if rs := h.shares("loop"); rs[1].Margin != (rs[1].Total*10+99)/100 || !strings.Contains(rs[1].MarginRule, "margin_estimated_percent") {
		t.Fatalf("percent margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
}

// expect_mib and the legacy forced check use the projected figure, without
// the split skew margin.
func TestProjectionConsumers_ExpectAndLegacyShortfalls(t *testing.T) {
	h := projHarness(t)
	h.viewChanged()
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	before := h.c.expectShares(p, pl)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	got := h.c.expectShares(p, pl)
	if got[0] != 2684+150+111+600 || got[1] != 10000+1051+203+600 || got[1] >= before[1] {
		t.Fatalf("expect %v (estimate %v)", got, before)
	}
	h.view.modify("b", func(n *core.Node) { n.FreeMiB = 11000 })
	h.viewChanged()
	info, _ := h.c.needAt(p, 2)
	short, ok := h.c.sharedShortfalls(p, info, pl, false)
	if !ok || len(short) != 1 || !strings.Contains(short[0].fitText, "projected by llama.cpp (build aaaaaaa1") ||
		!strings.Contains(short[0].fitText, "model 10000 + context 1051 + compute 203 + runtime 600 MiB (device_overhead_mib)") {
		t.Fatalf("short %+v", short)
	}
}
