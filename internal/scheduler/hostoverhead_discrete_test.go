package scheduler

import (
	"strings"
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

// TestHostOverhead_DiscreteCycleRowUsedWithReserve: a cycle row of 300 on
// a discrete node with reserve on is used.
func TestHostOverhead_DiscreteCycleRowUsedWithReserve(t *testing.T) {
	h := discreteOH(t)
	reserveOnSettings(h)
	h.viewChanged()

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), build))
	e := h.c.hostOHs[hostKey{shape: shapeOf(q), node: "a", devices: 1}]
	e.Cause = HostCauseCycleHigh
	e.Readings[0].Cause = HostCauseCycleHigh

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 300 || r.HostOverheadSource != HostOverheadMeasured {
		t.Fatalf("expected 300 %q, got %d %q", HostOverheadMeasured, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if !rows[0].Used || rows[0].Why != "" {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
}

// TestHostOverhead_DiscreteCycleRowNotUsedWithoutReserve: a cycle row of
// 300 on a discrete node without reserve is not used.
func TestHostOverhead_DiscreteCycleRowNotUsedWithoutReserve(t *testing.T) {
	h := discreteOH(t)
	// reserve off (the default)

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), build))
	e := h.c.hostOHs[hostKey{shape: shapeOf(q), node: "a", devices: 1}]
	e.Cause = HostCauseCycleHigh
	e.Readings[0].Cause = HostCauseCycleHigh

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("expected 1024 %q, got %d %q", HostOverheadFromSetting, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].Used || !strings.Contains(rows[0].Why, "fill_reserve_kib_per_token") {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
	if r.Memory == nil || len(r.Memory.Nodes) != 1 {
		t.Fatalf("memory %+v", r.Memory)
	}
	if r.Memory.Nodes[0].HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("node host overhead source %q", r.Memory.Nodes[0].HostOverheadSource)
	}
}

// TestHostOverhead_DiscreteLoadRowNotUsed: a cause "load" row of 300 on a
// discrete node with reserve on is not used.
func TestHostOverhead_DiscreteLoadRowNotUsed(t *testing.T) {
	h := discreteOH(t)
	reserveOnSettings(h)
	h.viewChanged()

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), build))
	// e.Cause stays "load" (from measured)

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("expected 1024 %q, got %d %q", HostOverheadFromSetting, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].Used || !strings.Contains(rows[0].Why, "normal cycle") {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
}

// TestHostOverhead_DiscreteOtherBuildCarried: a cycle row of 300 with
// another llama build on a discrete node with reserve on is carried
// (placer design step 1, rewritten on purpose: it was not used before):
// max(300 x 1.25, 300 + 256) = 556, below the setting.
func TestHostOverhead_DiscreteOtherBuildCarried(t *testing.T) {
	h := discreteOH(t)
	reserveOnSettings(h)
	h.viewChanged()

	q := h.c.cfg.Profiles["q"]
	// Use a different build
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), "bbbbbbb2"))
	e := h.c.hostOHs[hostKey{shape: shapeOf(q), node: "a", devices: 1}]
	e.Cause = HostCauseCycleHigh
	e.Readings[0].Cause = HostCauseCycleHigh

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 556 || r.HostOverheadSource != HostOverheadCarried {
		t.Fatalf("expected 556 %q, got %d %q", HostOverheadCarried, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if !rows[0].Used || rows[0].Why != "" {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
	if n := h.c.hostOverheadNote(q, "a", 1); !strings.Contains(n, "carried from 300 MiB") {
		t.Fatalf("note %q", n)
	}
	// Reserve off: the carried figure keeps the below-setting rule.
	h.cfg.Defaults.FillReserveKiBPerToken = 0
	h.viewChanged()
	if r := h.c.dryPlan("q"); r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("reserve off: %d %q", r.HostOverheadMiB, r.HostOverheadSource)
	}
}

// TestHostOverhead_DiscreteRowAboveSettingUsed: a "load" row of 1500
// (above setting) on a discrete node with reserve off is used.
func TestHostOverhead_DiscreteRowAboveSettingUsed(t *testing.T) {
	h := discreteOH(t)
	// reserve off (the default)

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 1500, h.clk.Now(), build))
	// e.Cause stays "load"

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 1500 || r.HostOverheadSource != HostOverheadMeasured {
		t.Fatalf("expected 1500 %q, got %d %q", HostOverheadMeasured, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if !rows[0].Used || rows[0].Why != "" {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
}

// TestHostOverhead_SharedLoadRowStillUsed: a "load" row of 300 on a shared
// node with reserve off is still used (today's behaviour).
func TestHostOverhead_SharedLoadRowStillUsed(t *testing.T) {
	h := ohHarness(t)
	// reserve off (the default)

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), build))

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 300 || r.HostOverheadSource != HostOverheadMeasured {
		t.Fatalf("expected 300 %q, got %d %q", HostOverheadMeasured, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if !rows[0].Used || rows[0].Why != "" {
		t.Fatalf("row Used=%v Why=%q", rows[0].Used, rows[0].Why)
	}
}

// TestHostOverhead_DiscreteSettingOnlyWins: a cycle row of 300 on a
// discrete node with reserve on, but host_overhead_setting_only, still
// uses the setting.
func TestHostOverhead_DiscreteSettingOnlyWins(t *testing.T) {
	h := discreteOH(t)
	reserveOnSettings(h)
	h.viewChanged()

	h.cfg.Defaults.HostOverheadSettingOnly = true

	q := h.c.cfg.Profiles["q"]
	build := h.c.llamaBuild
	h.c.putHostOverhead(measured(shapeOf(q), "a", 1, 300, h.clk.Now(), build))
	e := h.c.hostOHs[hostKey{shape: shapeOf(q), node: "a", devices: 1}]
	e.Cause = HostCauseCycleHigh
	e.Readings[0].Cause = HostCauseCycleHigh

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("expected 1024 %q, got %d %q", HostOverheadFromSetting, r.HostOverheadMiB, r.HostOverheadSource)
	}
	rows := h.c.hostOverheadRows()
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if rows[0].Used || rows[0].Why != "" {
		t.Fatalf("row Used=%v Why=%q (discrete check passed, but setting_only blocks)", rows[0].Used, rows[0].Why)
	}
}
