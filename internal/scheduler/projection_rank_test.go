package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/instance"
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

// A llama placement's reservation is its projection: model + context +
// compute + device_overhead_mib per node until a residual is measured, the
// weights the projected model buffer. Without a projection there is none.
func TestProjectionRank_ProjectedIsTheReservation(t *testing.T) {
	h := projHarness(t)
	if rs, _ := h.c.reservedShares(h.cfg.Profiles["loop"], h.forcedPlacement("loop")); rs != nil {
		t.Fatalf("a reservation without a projection: %+v", rs)
	}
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
	if rs[1].MarginRule != "margin_measured_mib" || rs[1].Margin != 0 {
		t.Fatalf("margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
}

// A residual measured on the node for the build in use replaces the setting;
// a node of the same device kind never measured borrows it.
func TestProjectionRank_RuntimeIsTheResidualOnceMeasured(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.c.proj.residuals = map[residKey]*hostOH{{"b", projBuild}: {}}
	h.c.proj.residuals[residKey{"b", projBuild}].MiB = 188
	rs := h.shares("loop")
	if rs[1].Total != 10000+1051+203+188 || rs[1].Proj.runtimeSrc != RuntimeMeasured || rs[0].Total != 2684+150+111+188 || rs[0].Proj.runtimeSrc != RuntimeSameKind {
		t.Fatalf("a %d b %d (%+v)", rs[0].Total, rs[1].Total, rs[1].Proj)
	}
	// a residual of another build stands in until this build's is measured
	h.c.proj.residuals = map[residKey]*hostOH{{"b", "bbbbbbb2"}: {}}
	h.c.proj.residuals[residKey{"b", "bbbbbbb2"}].MiB = 120
	if rs := h.shares("loop"); rs[1].Proj.runtimeSrc != RuntimeOtherBuild || rs[1].Proj.runtime != 120 {
		t.Fatalf("residual of another build not used: %+v", rs[1].Proj)
	}
}

// A stored peak above the projected share + fill reserve counts whole on
// its node; below it, the projection stands.
func TestProjectionRank_PeakAboveTheProjectionCountsWhole(t *testing.T) {
	h := projHarness(t)
	h.cfg.Defaults.FillReserveKiBPerToken = 8
	h.c.putProjection(h.keyedRow("loop", loopFits))
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	fr := instance.SplitFractions(*p, pl)
	l := &learnedNeed{TotalMiB: 15000, key: needKeyOf(p), devices: 2, build: projBuild, placement: []core.NodeID{"a", "b"}, split: fr,
		deviceOrder: h.c.deviceOrderOf(p, pl),
		Nodes:       []learnedNode{{ID: "a", Fraction: fr[0], MiB: 3000, PeakMiB: 3000}, {ID: "b", Fraction: fr[1], MiB: 13000, PeakMiB: 13000}}}
	h.c.putLearned(l)
	rs := h.shares("loop")
	if rs[1].Basis != BasisPeak || rs[1].Total != 13000 || rs[0].Basis != BasisProjected {
		t.Fatalf("peak: %+v", rs)
	}
}

// Margins on a projected basis: margin_measured_mib on a shared-memory
// node; the estimated percent is no longer read (there is no estimate).
func TestProjectionRank_Margins(t *testing.T) {
	h := projHarness(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.cfg.Defaults.MarginMeasuredMiB = 300
	if rs := h.shares("loop"); rs[1].Margin != 300 || rs[1].MarginRule != "margin_measured_mib" {
		t.Fatalf("measured margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
	h.cfg.Defaults.MarginMeasuredMiB, h.cfg.Defaults.MarginEstimatedPercent, h.cfg.Defaults.MarginEstimatedMinMiB = 0, 10, 256
	if rs := h.shares("loop"); rs[1].Margin != 0 {
		t.Fatalf("percent margin %d %q", rs[1].Margin, rs[1].MarginRule)
	}
}

// expect_mib and the forced check use the projected figure; before a
// projection there is no expect_mib figure.
func TestProjectionConsumers_ExpectAndShortfalls(t *testing.T) {
	h := projHarness(t)
	h.viewChanged()
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	if before := h.c.expectShares(p, pl); before != nil {
		t.Fatalf("expect before a projection %v", before)
	}
	h.c.putProjection(h.keyedRow("loop", loopFits))
	got := h.c.expectShares(p, pl)
	if len(got) != 2 || got[0] != 2684+150+111+600 || got[1] != 10000+1051+203+600 {
		t.Fatalf("expect %v", got)
	}
	h.view.modify("b", func(n *core.Node) { n.FreeMiB = 11000 })
	h.viewChanged()
	info, _ := h.c.needAt(p, 2)
	short, ok := h.c.sharedShortfalls(p, info, pl, false)
	if !ok || len(short) != 1 || short[0].share != 10000+1051+203+600 || !strings.Contains(short[0].fitText, "projected: weights 10000 + context 1854") {
		t.Fatalf("short %+v", short)
	}
}
