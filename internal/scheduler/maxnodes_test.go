package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// max_nodes (v116.7): a profile's cap on the nodes of one load, every node
// counted (the host on a node and every worker).

func withMaxNodes(n int) func(*core.Profile) { return func(p *core.Profile) { p.MaxNodes = n } }

// The cap reaches the placer: two consoles of 15,000 MiB, a 20,000 MiB need.
// Cap 2 places on both; cap 1 leaves no placement and the plan says why.
func TestMaxNodes_PlannedWithinTheCap(t *testing.T) {
	h := autoHarness(t, withMaxNodes(2))
	h.viewChanged()
	r := h.c.dryPlan("m")
	if r.Action != PlanStart || len(r.Placement) != 2 || r.MaxNodes != 2 || !strings.Contains(r.MaxNodesNote, "the host and every worker counted") {
		t.Fatalf("cap 2: %+v", r)
	}
	h = autoHarness(t, withMaxNodes(1))
	h.viewChanged()
	r = h.c.dryPlan("m")
	if r.Action == PlanStart || r.Action == PlanEvict || len(r.Placement) != 0 {
		t.Fatalf("cap 1 placed: %+v", r)
	}
	if r.MaxNodes != 1 || !strings.Contains(r.Reason, "max_nodes 1") {
		t.Fatalf("cap 1 reason %q (max_nodes %d)", r.Reason, r.MaxNodes)
	}
}

// A request for a profile whose need fits only on three nodes, capped at
// two, never starts: it waits with the cap in its reason.
func TestMaxNodes_RequestOverTheCapWaits(t *testing.T) {
	h, p, _ := fewestHarness(t, 33000, 7600, withMaxNodes(2))
	h.viewChanged()
	if r := h.c.dryPlan("m"); r.Action != PlanReject || !strings.Contains(r.Reason, "max_nodes 2") || r.MaxNodes != 2 {
		t.Fatalf("plan %s on %v: %q", r.Action, r.Placement, r.Reason)
	}
	if reason, text := h.c.waitWhy(p); !strings.Contains(text, "max_nodes") {
		t.Fatalf("wait reason %s %q", reason, text)
	}
	h.request("m")
	if in := h.c.insts["m"]; in != nil {
		t.Fatalf("started on %v over max_nodes 2", nodeIDsOf(in.placement))
	}
}

// The host counts: three workers fit, but an added host would make four, so
// with max_nodes 3 the fewest-stages set (the host beside two workers) is
// taken; with max_nodes 2 no set fits and the choice is refused for the cap.
func TestMaxNodes_TheHostCounts(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600)
	if ch := h.c.chooseHost(p, pl, false); ch.refused != "" || len(ch.pl.Nodes) != 3 {
		t.Fatalf("no cap: %v (%s)", nodeIDsOf(ch.pl), ch.why)
	}
	h, p, pl = fewestHarness(t, 26000, 7600, withMaxNodes(3))
	ch := h.c.chooseHost(p, pl, false)
	if ch.refused != "" || ch.node != "pc" || len(ch.pl.Nodes) != 3 {
		t.Fatalf("cap 3: host %q on %v refused %q", ch.node, nodeIDsOf(ch.pl), ch.refused)
	}
	if ch.prof.MaxNodes != 3 {
		t.Fatalf("the hosted copy lost the cap: %d", ch.prof.MaxNodes)
	}
	h, p, pl = fewestHarness(t, 26000, 7600, withMaxNodes(2))
	ch = h.c.chooseHost(p, pl, false)
	if ch.refused == "" || !strings.Contains(ch.refused, "max_nodes 2") {
		t.Fatalf("cap 2: host %q on %v, want refused for the cap (%q)", ch.node, nodeIDsOf(ch.pl), ch.refused)
	}
	if why := h.c.hostWaits(p, pl); !strings.Contains(why, "max_nodes 2") {
		t.Fatalf("hostWaits %q", why)
	}
	// 33,000 MiB: no smaller set fits beside the host, and four is over 3
	h, p, pl = fewestHarness(t, 33000, 7600, withMaxNodes(3))
	if ch := h.c.chooseHost(p, pl, false); ch.refused == "" || !strings.Contains(ch.refused, "max_nodes 3") {
		t.Fatalf("cap 3, 33,000 MiB: host %q on %v (%q)", ch.node, nodeIDsOf(ch.pl), ch.refused)
	}
}

// A running load within a new cap is not stale; one over it is.
func TestMaxNodes_Stale(t *testing.T) {
	h := autoHarness(t)
	h.request("m")
	in := h.c.insts["m"]
	if in == nil || len(in.placement.Nodes) != 2 {
		t.Fatalf("placement %+v", in)
	}
	for _, tc := range []struct {
		cap   int
		stale bool
	}{{2, false}, {3, false}, {1, true}} {
		q := *h.cfg.Profiles["m"]
		q.MaxNodes = tc.cap
		h.cfg.Profiles["m"] = &q
		if got := h.c.staleProfile(in); got != tc.stale {
			t.Fatalf("max_nodes %d on a 2-node load: stale %v, want %v", tc.cap, got, tc.stale)
		}
	}
}
