package scheduler

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/placer"
)

// The owner's rule (tight fit): "if we can load the model and make the
// context window fit on one console we can be looser with the fit. however
// if we cant fit the model and the configured context window than we
// cant". The live case: a single-console DeepSeek profile at ctx 2048 will
// take 11,571 MiB against 11,589 available, with an estimated margin of 578
// MiB: it fits by 18 MiB without the margin and starts as a tight fit; the
// same model at 8192 does not fit without eating the headroom and stays
// refused.

// deepSeek is a harness with one console "a" and the estimated profile
// "ds" at ctx (forced onto a, or automatic with max_pool 1), its node's
// free figure set so that the node has spare MiB beyond what ds will take
// (negative: short by that much even without the margin). It returns the
// will_take and margin figures of a's row.
func deepSeek(t *testing.T, mode string, forced bool, ctx, spare int) (h *harness, willTake, margin int) {
	t.Helper()
	h = inMode(newHarness(t).nodes(psNode("a", 2, 30000)), mode)
	liveTight(h)
	h.cfg.Defaults.MaxPool = 1
	h.llama("ds", 0, func(p *core.Profile) {
		p.Ctx, p.LoadTimeout = ctx, time.Hour
		if forced {
			p.ForceNodes = []string{"a"}
		}
	})
	h.needs["ds"] = NeedInfo{Need: placer.Estimated(10500 + ctx/8), FileBytes: 9885 << 20}
	h.viewChanged()
	r := h.c.dryPlan("ds")
	if r.Memory == nil || len(r.Memory.Nodes) != 1 {
		t.Fatalf("no memory rows: %+v", r)
	}
	row := r.Memory.Nodes[0]
	willTake, margin = row.WillTakeMiB, row.MarginMiB
	if margin < 500 {
		t.Fatalf("margin %d, want the estimated rule's at least 500", margin)
	}
	h.view.modify("a", func(n *core.Node) {
		n.FreeMiB = willTake + spare + n.HeadroomMiB
		n.TotalMiB = n.FreeMiB // what it has free is all it can have: the capacity check sees the same
	})
	h.viewChanged()
	return h, willTake, margin
}

func TestTightFit_OnlyTheMarginShortStartsTight(t *testing.T) {
	for _, mode := range []string{"fleet", "agents"} {
		for _, forced := range []bool{true, false} {
			name := fmt.Sprintf("%s, forced %v", mode, forced)
			h, willTake, margin := deepSeek(t, mode, forced, 2048, 18)
			r := h.c.dryPlan("ds")
			if r.Action != PlanStart {
				t.Fatalf("%s: plan %s (%s), want start", name, r.Action, r.Reason)
			}
			if !r.TightFit || r.Memory == nil || !r.Memory.TightFit || !r.Memory.Fits {
				t.Fatalf("%s: plan not marked tight: %+v", name, r.Memory)
			}
			row := r.Memory.Nodes[0]
			if !row.Tight || row.SpareMiB != 18 || row.MarginShortMiB != margin-18 {
				t.Fatalf("%s: row tight %v spare %d margin_short %d, want true 18 %d", name, row.Tight, row.SpareMiB, row.MarginShortMiB, margin-18)
			}
			want := fmt.Sprintf("tight fit: 18 MiB spare on a, margin %d MiB not met", margin)
			if !strings.Contains(r.Reason, want) {
				t.Fatalf("%s: plan text %q lacks %q", name, r.Reason, want)
			}
			w := h.request("ds")
			if _, answered := h.peek(w); answered && h.c.insts["ds"] == nil {
				a, _ := h.peek(w)
				t.Fatalf("%s: refused: %v", name, a.err)
			}
			if h.c.insts["ds"] == nil || h.c.entries["ds"] != nil {
				t.Fatalf("%s: did not start (entry %v)", name, h.c.entries["ds"] != nil)
			}
			if mode == "agents" {
				// the launch asks the agent for the floor plus what the load
				// will take: never the margin it was started without
				ts := targets(h.lastLaunch())
				if ts["a"].ExpectMiB != int64(willTake) || ts["a"].MinMemAvailableMiB != int64(willTake+1000) {
					t.Fatalf("%s: expect_mib %d min_mem_available_mib %d, want %d and %d", name, ts["a"].ExpectMiB, ts["a"].MinMemAvailableMiB, willTake, willTake+1000)
				}
				h.launched(WorkerResult{})
			}
			if mode == "fleet" {
				h.advance(time.Second)
			}
			st := h.of(history.TLoadStarted)
			if len(st) == 0 {
				t.Fatalf("%s: no loadStarted event", name)
			}
			tf, ok := st[len(st)-1].Data["tight_fit"].([]map[string]any)
			if !ok || len(tf) != 1 || tf[0]["spare_mib"] != 18 || tf[0]["margin_mib"] != margin {
				t.Fatalf("%s: loadStarted tight_fit %#v", name, st[len(st)-1].Data["tight_fit"])
			}
		}
	}
}

// A load that meets its margin is not tight and asks the agent for the
// margin as before.
func TestTightFit_MarginMetIsNotTight(t *testing.T) {
	h, willTake, margin := deepSeek(t, "agents", true, 2048, 900)
	r := h.c.dryPlan("ds")
	if r.Action != PlanStart || r.TightFit || r.Memory.TightFit || r.Memory.Nodes[0].Tight || strings.Contains(r.Reason, "tight") {
		t.Fatalf("plan %s tight %v (%s)", r.Action, r.TightFit, r.Reason)
	}
	h.request("ds")
	if ts := targets(h.lastLaunch()); ts["a"].ExpectMiB != int64(willTake+margin) {
		t.Fatalf("expect_mib %d, want %d (will take + margin, as before)", ts["a"].ExpectMiB, willTake+margin)
	}
}

// The headroom stays hard: short without the margin is refused at once,
// with the shortfall against available, not the margin.
func TestTightFit_ShortEvenWithoutTheMarginIsRefused(t *testing.T) {
	for _, mode := range []string{"fleet", "agents"} {
		for _, forced := range []bool{true, false} {
			name := fmt.Sprintf("%s, forced %v", mode, forced)
			h, _, _ := deepSeek(t, mode, forced, 8192, -643)
			r := h.c.dryPlan("ds")
			if r.Action != PlanReject {
				t.Fatalf("%s: plan %s (%s), want reject", name, r.Action, r.Reason)
			}
			want := "short by 643 MiB on a even without the margin"
			if !forced {
				want = "short by 643 MiB even without the margin" // the capacity check: the cluster, not a node
			}
			if !strings.Contains(r.Reason, want) || strings.Contains(r.Reason, "margin_estimated") {
				t.Fatalf("%s: the reason does not name the shortfall without the margin: %s", name, r.Reason)
			}
			w := h.request("ds")
			if a, ok := h.peek(w); !ok || a.err == nil {
				t.Fatalf("%s: not refused at once", name)
			}
			if h.c.insts["ds"] != nil || h.c.entries["ds"] != nil {
				t.Fatalf("%s: started or queued", name)
			}
		}
	}
}

// margin_refuses brings the old rule back: the margin refuses again.
func TestTightFit_MarginRefusesRestoresTheOldRule(t *testing.T) {
	for _, forced := range []bool{true, false} {
		h, _, _ := deepSeek(t, "agents", forced, 2048, 18)
		cfg := cloneCfg(h.c.cfg)
		cfg.Defaults.MarginRefuses = true
		h.step(evConfig{cfg})
		r := h.c.dryPlan("ds")
		if r.Action != PlanReject || r.TightFit {
			t.Fatalf("forced %v: plan %s tight %v (%s), want reject", forced, r.Action, r.TightFit, r.Reason)
		}
		w := h.request("ds")
		if a, ok := h.peek(w); !ok || a.err == nil {
			t.Fatalf("forced %v: not refused at once", forced)
		}
	}
}

// Automatic placement prefers a placement that meets the margin (here a
// split over two consoles) to a tight one (one console).
func TestTightFit_AutomaticPrefersMetMargins(t *testing.T) {
	for _, mode := range []string{"fleet", "agents"} {
		h := inMode(newHarness(t).nodes(psNode("a", 2, 30000), psNode("b", 4, 9000), psNode("c", 6, 9000)), mode)
		liveTight(h)
		h.cfg.Defaults.MaxPool = 2
		h.llama("m", 0, func(p *core.Profile) { p.LoadTimeout = time.Hour })
		h.needs["m"] = NeedInfo{Need: placer.Measured(10000), FileBytes: 8 << 30}
		h.viewChanged()
		pl, err := placer.Place(func() placer.Request { r, _, _ := h.c.request(h.c.cfg.Profiles["m"]); return r }(), h.c.freeCandidates(h.c.cfg.Profiles["m"]))
		if err != nil || len(pl.Nodes) != 1 {
			t.Fatalf("%s: setup: the loose placer should take one node: %v %v", mode, pl, err)
		}
		rows, _ := h.c.memoryRows(h.c.cfg.Profiles["m"], pl, map[string]bool{"m": true})
		h.view.modify(pl.Nodes[0].ID, func(n *core.Node) { n.FreeMiB = rows[0].WillTakeMiB + 50 + n.HeadroomMiB })
		h.viewChanged()
		r := h.c.dryPlan("m")
		if r.Action != PlanStart || r.TightFit || len(r.Placement) != 2 {
			t.Fatalf("%s: plan %s tight %v on %v (%s), want a margin-met split", mode, r.Action, r.TightFit, r.Placement, r.Reason)
		}
		h.request("m")
		if in := h.c.insts["m"]; in == nil || len(in.placement.Nodes) != 2 {
			t.Fatalf("%s: the request did not start the split", mode)
		}
	}
}

// A tight fit on a free node beats an eviction that would meet the margin.
func TestTightFit_NoEvictionToMeetTheMargin(t *testing.T) {
	for _, mode := range []string{"fleet", "agents"} {
		h := inMode(newHarness(t).nodes(psNode("a", 2, 30000), psNode("b", 4, 30000)), mode)
		liveTight(h)
		h.cfg.Defaults.MaxPool = 1
		h.llama("small", 3000, func(p *core.Profile) { p.ForceNodes = []string{"b"} })
		h.llama("m", 0, func(p *core.Profile) { p.LoadTimeout = time.Hour })
		h.needs["m"] = NeedInfo{Need: placer.Measured(10000), FileBytes: 8 << 30}
		h.viewChanged()
		loadSmall(h, mode)
		p := h.c.cfg.Profiles["m"]
		pl := core.Placement{Nodes: []core.PlacedNode{{ID: "a"}}}
		rows, _ := h.c.memoryRows(p, pl, map[string]bool{"m": true})
		h.view.modify("a", func(n *core.Node) { n.FreeMiB = rows[0].WillTakeMiB + 50 + n.HeadroomMiB })
		h.view.modify("b", func(n *core.Node) { n.FreeMiB = 16000 })
		h.viewChanged()
		h.advance(time.Minute) // small is past min_hold and idle
		r := h.c.dryPlan("m")
		if r.Action != PlanStart || !r.TightFit || len(r.Victims) != 0 {
			t.Fatalf("%s: plan %s tight %v victims %v (%s), want a tight start on a", mode, r.Action, r.TightFit, r.Victims, r.Reason)
		}
		// with the old rule the same situation evicts small: the eviction
		// was there to be had (fleet membership: in agents membership
		// small is still loading, so nothing is evictable)
		if mode != "fleet" {
			continue
		}
		cfg := cloneCfg(h.c.cfg)
		cfg.Defaults.MarginRefuses = true
		h.step(evConfig{cfg})
		if r := h.c.dryPlan("m"); r.Action != PlanEvict {
			t.Fatalf("%s: with margin_refuses the plan is %s (%s), want evict", mode, r.Action, r.Reason)
		}
	}
}

// evictCase: "small" (6000 MiB) is loaded on a; "mid" is forced onto a and
// fits only once small is stopped. a's free figure is set so that, with
// small counted as freed, mid keeps spare MiB beyond what it will take.
func evictCase(t *testing.T, spare int) (*harness, PlanMemoryNode) {
	t.Helper()
	h := newHarness(t).nodes(psNode("a", 2, 30000))
	liveTight(h)
	h.llama("small", 6000, func(p *core.Profile) { p.ForceNodes = []string{"a"} })
	h.viewChanged()
	loadSmall(h, "fleet")
	h.llama("mid", 0, func(p *core.Profile) { p.ForceNodes, p.LoadTimeout = []string{"a"}, time.Hour })
	h.needs["mid"] = NeedInfo{Need: placer.Measured(15000), FileBytes: 12 << 30}
	h.viewChanged()
	h.advance(time.Minute) // small is past min_hold and idle
	p, pl := h.c.cfg.Profiles["mid"], core.Placement{Nodes: []core.PlacedNode{{ID: "a"}}}
	freed := map[string]bool{"mid": true, "small": true}
	h.view.modify("a", func(n *core.Node) { n.TotalMiB = 100000 }) // the sum is not cut at the total
	var rows []PlanMemoryNode
	for range 3 {
		rows, _ = h.c.memoryRowsFor(p, pl, freed, true)
		d := rows[0].WillTakeMiB + spare - rows[0].AvailableMiB
		h.view.modify("a", func(n *core.Node) { n.FreeMiB += d })
		h.viewChanged()
	}
	rows, _ = h.c.memoryRowsFor(p, pl, freed, true)
	if rows[0].SpareMiB != spare || !rows[0].victimFreed {
		t.Fatalf("row %+v, want spare %d with small counted as freed", rows[0], spare)
	}
	return h, rows[0]
}

// A real cluster: the plan evicted for a tight fit (165 MiB spare on a node
// counting the victim's memory as freed, margin 300 not met); once the
// victim was stopped the node had 272 MiB less than counted and the load
// was refused, the victim stopped for nothing. An eviction is not started
// for a tight fit on such a node: the margin must be met there.
func TestTightFit_NoEvictionForATightFitOnAFreedFigure(t *testing.T) {
	h, row := evictCase(t, 165)
	if row.MarginMiB <= 165 {
		t.Fatalf("margin %d", row.MarginMiB)
	}
	r := h.c.dryPlan("mid")
	if r.Action == PlanEvict || len(r.Victims) != 0 {
		t.Fatalf("plan %s victims %v (%s), want no eviction", r.Action, r.Victims, r.Reason)
	}
	w := h.request("mid")
	if h.c.insts["small"] == nil || h.c.insts["small"].state != stReady {
		t.Fatal("small was stopped")
	}
	if a, answered := h.peek(w); answered && a.err != nil && !strings.Contains(a.err.Error(), "no eviction for a tight fit") {
		t.Fatalf("refused: %v", a.err)
	}
	// the same eviction with the margin met goes ahead
	h2, row2 := evictCase(t, 0)
	_ = row2
	h2.view.modify("a", func(n *core.Node) { n.FreeMiB += row.MarginMiB + 50 })
	h2.viewChanged()
	if r := h2.c.dryPlan("mid"); r.Action != PlanEvict {
		t.Fatalf("margin met: plan %s (%s), want evict", r.Action, r.Reason)
	}
}

// What a victim's node would have once it is stopped is never counted above
// the node's free figure when the victim was created, when that base was
// settled: a node is not expected to give back more than the victim took
// there (its load log may report more than the node gave up).
func TestTightFit_FreedFigureCappedByTheVictimsBase(t *testing.T) {
	h, _ := evictCase(t, 1000)
	in := h.c.insts["small"]
	in.baseFree, in.baseUnsettled = map[core.NodeID]int{"a": 20000}, map[core.NodeID]bool{}
	if got := h.c.evictedFree(in, "a", 20500); got != 20000 {
		t.Fatalf("freed %d, want the base 20000", got)
	}
	if got := h.c.evictedFree(in, "a", 19000); got != 19000 {
		t.Fatalf("freed %d, want 19000", got)
	}
	in.baseUnsettled["a"] = true // a base taken just after a release is not trusted: as before
	if got := h.c.evictedFree(in, "a", 20500); got != 20500 {
		t.Fatalf("freed %d with an unsettled base, want 20500", got)
	}
}
