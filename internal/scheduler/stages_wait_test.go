package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// stageWaitHarness is fewestHarness with the projection tool ready and no
// projection yet of the layout pc hosts beside two workers: the rule's
// smaller set waits for that pass.
func stageWaitHarness(t *testing.T) (*harness, *core.Profile, core.Placement) {
	t.Helper()
	h, p, pl := fewestHarness(t, 26000, 7600)
	h.c.llamaBuild, h.c.servedBuild = projBuild, projBuild
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", projBuild
	h.c.proj.oracle = func(p *core.Profile, q core.Placement, in projInput) *projRow {
		if q.Host == "pc" && len(q.Nodes) == 3 {
			return nil
		}
		return needOracle(h.c, p, q, in)
	}
	h.c.now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	h.c.fresh = true // the nodes are reachable: a pass can run on them
	if h.c.proj.failed == nil {
		h.c.proj.failed = map[string]projFail{}
	}
	return h, p, pl
}

// A smaller set is not decided while a host it could have waits for its
// projection: the choice waits, saying so.
func TestFewestStages_WaitsForAHostedLayout(t *testing.T) {
	h, p, pl := stageWaitHarness(t)
	ch := h.c.chooseHost(p, pl, false)
	if !strings.Contains(ch.refused, hostProjectionPending) {
		t.Fatalf("refused = %q, why = %q: want a wait for the projection", ch.refused, ch.why)
	}
	// once projected, the smaller set is taken
	h.c.proj.oracle = func(p *core.Profile, q core.Placement, in projInput) *projRow { return needOracle(h.c, p, q, in) }
	ch = h.c.chooseHost(p, pl, false)
	if ch.refused != "" || ch.node != "pc" || len(ch.pl.Nodes) != 3 {
		t.Fatalf("after the pass: host %q on %v, refused %q (%s)", ch.node, nodeIDsOf(ch.pl), ch.refused, ch.why)
	}
}

// The wait never makes a profile unstartable: past stageWaitBound, after a
// failed pass, or with no projection tool, the set is decided on the hosts
// that were checked and the left-out host is named with its reason.
func TestFewestStages_WaitFallsBack(t *testing.T) {
	decided := func(t *testing.T, h *harness, p *core.Profile, pl core.Placement, reason string) {
		t.Helper()
		ch := h.c.chooseHost(p, pl, false)
		if ch.refused != "" || ch.node == "" {
			t.Fatalf("refused %q (%s): want a decision", ch.refused, ch.why)
		}
		if len(ch.pl.Nodes) != 4 || !strings.Contains(ch.why, reason) {
			t.Fatalf("host %q on %v, why %q: want the full set and %q", ch.node, nodeIDsOf(ch.pl), ch.why, reason)
		}
	}
	t.Run("unanswered within the bound", func(t *testing.T) {
		h, p, pl := stageWaitHarness(t)
		if ch := h.c.chooseHost(p, pl, false); ch.refused == "" {
			t.Fatalf("no wait first (%s)", ch.why)
		}
		h.c.now = h.c.now.Add(stageWaitBound - time.Second)
		if ch := h.c.chooseHost(p, pl, false); ch.refused == "" {
			t.Fatalf("decided before the bound (%s)", ch.why)
		}
		h.c.now = h.c.now.Add(time.Second)
		decided(t, h, p, pl, "not projected within "+stageWaitBound.String())
	})
	t.Run("pass failed", func(t *testing.T) {
		h, p, pl := stageWaitHarness(t)
		if ch := h.c.chooseHost(p, pl, false); ch.refused == "" || len(h.c.stageWait) == 0 {
			t.Fatalf("no wait first (%s)", ch.why)
		}
		for k := range h.c.stageWait {
			h.c.proj.failed[k] = projFail{reason: "test: the pass failed", at: h.c.now}
		}
		decided(t, h, p, pl, "need unknown")
	})
	t.Run("no projection tool", func(t *testing.T) {
		h, p, pl := stageWaitHarness(t)
		h.c.proj.bin = ""
		decided(t, h, p, pl, "need unknown")
	})
}

// At one stage count the set with fewer shared-memory nodes wins, then the
// most room: a discrete host beats a shared-memory one with more room.
func TestFewestStages_FewerSharedNodesFirst(t *testing.T) {
	h, _, _ := fewestHarness(t, 26000, 7600)
	shared := hostCand{id: "w1", room: 9000, pl: core.Placement{Host: "w1",
		Nodes: []core.PlacedNode{{ID: "w1"}, {ID: "w2"}, {ID: "w3"}}}}
	discrete := hostCand{id: "pc", room: 700, pl: core.Placement{Host: "pc",
		Nodes: []core.PlacedNode{{ID: "pc"}, {ID: "w2"}, {ID: "w3"}}}}
	if h.c.stageCmp(discrete, shared) >= 0 {
		t.Fatal("fewer shared-memory nodes must sort first, whatever the room")
	}
	more := discrete
	more.room = 5000
	if h.c.stageCmp(more, discrete) >= 0 {
		t.Fatal("at equal shared-memory nodes the most room must sort first")
	}
}

// The host choice names the hosts that were not taken and why.
func TestFewestStages_ListsEveryCandidate(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600)
	ch := h.c.chooseHost(p, pl, false)
	if ch.node != "pc" || !strings.Contains(ch.why, "1 of them shared-memory") && !strings.Contains(ch.why, "2 of them shared-memory") {
		t.Fatalf("host %q, why %q", ch.node, ch.why)
	}
	if !strings.Contains(ch.why, "; not: ") || !strings.Contains(ch.why, "w1") {
		t.Fatalf("why %q: want the left-out candidates with reasons", ch.why)
	}
}
