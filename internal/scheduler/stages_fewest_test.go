package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// fewestHarness: three shared-memory workers the placer would use for a
// need of needMiB (none can host), and a discrete-GPU node outside them
// with gpuFree MiB of device memory and plenty of system RAM.
func fewestHarness(t *testing.T, needMiB, gpuFree int, mod ...func(*core.Profile)) (*harness, *core.Profile, core.Placement) {
	t.Helper()
	h := newHarness(t)
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.c.agents = true
	h.cfg.ExcludeNodes = []string{"server-a"}
	h.view.set(
		core.Node{ID: "server-a", Hostname: "server-a", Local: true, Online: true,
			TotalMiB: 80000, FreeMiB: 50000, Priority: 3, HeadroomMiB: 2000, SharedMemory: true, LinkMBs: 11},
		ps5("w1", 2, 12000),
		ps5("w2", 4, 12500),
		ps5("w3", 5, 13000),
		discreteGPUPC("pc", "192.0.2.10:50052", 46000, 45000, gpuFree),
	)
	h.llama("m", needMiB, append([]func(*core.Profile){func(p *core.Profile) { p.TTL = ptrDur(0) }}, mod...)...)
	v := hostGateView{fakeView: h.view, no: map[core.NodeID]string{
		"w1": "no host_launch", "w2": "no host_launch", "w3": "no host_launch",
	}}
	h.c.view = v
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range v.Nodes() {
		h.c.raw[n.ID] = n
	}
	pl := core.Placement{Nodes: []core.PlacedNode{
		{ID: "w1", Addr: "192.0.2.2:50052"}, {ID: "w2", Addr: "192.0.2.4:50052"}, {ID: "w3", Addr: "192.0.2.5:50052"},
	}}
	return h, h.cfg.Profiles["m"], pl
}

func nodeIDsOf(pl core.Placement) []core.NodeID {
	var out []core.NodeID
	for _, n := range pl.Nodes {
		out = append(out, n.ID)
	}
	return out
}

// Two workers beside the added host hold what took three on their own:
// the placement is the host and the two workers with the largest budgets.
func TestFewestStages_DropsAWorkerBesideTheHost(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600)
	ch := h.c.chooseHost(p, pl, false)
	if ch.node != "pc" {
		t.Fatalf("host = %q, want pc (%s)", ch.node, ch.why)
	}
	got := nodeIDsOf(ch.pl)
	if len(got) != 3 || got[0] != "pc" || !hasID(got, "w2") || !hasID(got, "w3") {
		t.Fatalf("nodes = %v, want pc, w3, w2 (the two largest budgets)", got)
	}
	if !strings.Contains(ch.why, "fewest stages") || !strings.Contains(ch.why, "3 nodes instead of 4") {
		t.Fatalf("why = %q", ch.why)
	}
	rows, ok := h.c.memoryRows(ch.prof, ch.pl, map[string]bool{p.Name: true})
	if !ok {
		t.Fatal("no memory rows")
	}
	for _, r := range rows {
		if r.RemainsMiB < 0 {
			t.Fatalf("%s short by %d", r.Node, -r.RemainsMiB)
		}
	}
}

// When no smaller set fits beside a host, every placed worker stays.
func TestFewestStages_KeepsTheSetWhenNoSmallerFits(t *testing.T) {
	h, p, pl := fewestHarness(t, 33000, 7600)
	ch := h.c.chooseHost(p, pl, false)
	if ch.node != "pc" || len(ch.pl.Nodes) != 4 {
		t.Fatalf("host %q on %v, want pc beside all three workers (%s)", ch.node, nodeIDsOf(ch.pl), ch.why)
	}
	if strings.Contains(ch.why, "fewest stages") || !strings.Contains(ch.why, "fewer stages not possible: 1 workers") ||
		!strings.Contains(ch.why, "2 workers (w3, w2): no host fits") {
		t.Fatalf("why = %q", ch.why)
	}
}

// A forced split has no weight for a set of another size: no change.
func TestFewestStages_NotWithAForcedSplit(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600, func(p *core.Profile) { p.TensorSplit = []int{1, 1, 1} })
	ch := h.c.chooseHost(p, pl, false)
	if len(ch.pl.Nodes) < 3 || strings.Contains(ch.why, "fewest stages") {
		t.Fatalf("nodes %v, why %q: a forced split keeps its set", nodeIDsOf(ch.pl), ch.why)
	}
}

// Among hosts that fit with the same number of workers, the most room
// wins, as in extraHosts: two discrete-GPU hosts by system RAM room.
func TestFewestStages_HostOrderIsRoom(t *testing.T) {
	a := hostCand{id: "a", share: 3000, ramRoom: 30000, gpuRoom: 100, room: 30000}
	b := hostCand{id: "b", share: 5100, ramRoom: 8000, gpuRoom: 200, room: 8000}
	if hostRoomCmp(a, b) >= 0 {
		t.Fatal("the most system RAM room must sort first, whatever the share")
	}
	x := hostCand{id: "x", share: 5200, room: 900}
	y := hostCand{id: "y", share: 3100, room: 4000}
	if hostRoomCmp(y, x) >= 0 {
		t.Fatal("the most room must sort first")
	}
}

func hasID(ids []core.NodeID, id core.NodeID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// A need measured on a larger node count is above what a smaller set takes
// (it holds every device's fixed costs): the bound uses what llama.cpp
// projects for the set, so a smaller set is still tried. (11 Dec, live: a
// 4-node learned need of 34,561 MiB skipped the 2-worker set by 31 MiB.)
func TestFewestStages_BoundUsesTheProjectionNotAnOldNeed(t *testing.T) {
	h, p, pl := fewestHarness(t, 40000, 7600)
	h.c.proj.oracle = func(p *core.Profile, q core.Placement, in projInput) *projRow {
		row := needOracle(h.c, p, q, in)
		if row != nil {
			for i := range row.Doc.Devices {
				row.Doc.Devices[i].ModelMiB = row.Doc.Devices[i].ModelMiB * 26 / 40
			}
		}
		return row
	}
	ch := h.c.chooseHost(p, pl, false)
	if ch.node != "pc" || len(ch.pl.Nodes) != 3 || !strings.Contains(ch.why, "fewest stages") {
		t.Fatalf("host %q on %v: want pc beside two workers (%s)", ch.node, nodeIDsOf(ch.pl), ch.why)
	}
}

// An extra host settling after its own unload is not free, so no load is
// placed on it (11 Dec, live: v116.1 panicked "placed for qwen4-35b while
// settling" when a load came seconds after an unload). A discrete one is
// waited for, at most settleWaitBound, rather than taking a slower host;
// once it is free again it is taken, and past the bound it is left out.
func TestFewestStages_NoExtraHostWhileSettling(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600)
	// pc2: a second discrete host with less room, the slower layout a load
	// would otherwise take (the alienware-llm of the gate)
	pc2 := discreteGPUPC("pc2", "192.0.2.11:50052", 30000, 29000, 7500)
	v := h.c.view.(hostGateView)
	v.fakeView.set(append(v.fakeView.Nodes(), pc2)...)
	h.c.raw[pc2.ID] = pc2
	h.c.ns("pc").settle = setWaiting
	h.c.ns("pc").heldChanged = h.c.now
	ch := h.c.chooseHost(p, pl, false)
	if hasID(nodeIDsOf(ch.pl), "pc") && ch.refused == "" {
		t.Fatalf("a load placed on settling pc: %v (%s)", nodeIDsOf(ch.pl), ch.why)
	}
	if !strings.HasPrefix(ch.refused, hostSettlePending) {
		t.Fatalf("refused = %q, want the settle wait (%s)", ch.refused, ch.why)
	}
	// free again within the bound: taken
	h.c.now = h.c.now.Add(5 * time.Second)
	h.c.ns("pc").settle = setNone
	ch = h.c.chooseHost(p, pl, false)
	if ch.refused != "" || ch.node != "pc" || len(ch.pl.Nodes) != 3 {
		t.Fatalf("after the settle: host %q on %v, refused %q (%s)", ch.node, nodeIDsOf(ch.pl), ch.refused, ch.why)
	}
	// a later settle waits afresh, and past the bound pc is left out
	h.c.ns("pc").settle = setWaiting
	h.c.ns("pc").heldChanged = h.c.now
	if ch = h.c.chooseHost(p, pl, false); !strings.HasPrefix(ch.refused, hostSettlePending) {
		t.Fatalf("second settle: refused = %q, want a fresh wait", ch.refused)
	}
	h.c.now = h.c.now.Add(settleWaitBound)
	ch = h.c.chooseHost(p, pl, false)
	if strings.HasPrefix(ch.refused, hostSettlePending) || hasID(nodeIDsOf(ch.pl), "pc") && ch.refused == "" {
		t.Fatalf("past the bound: host %q on %v, refused %q", ch.node, nodeIDsOf(ch.pl), ch.refused)
	}
	if !strings.Contains(ch.why+ch.refused, "pc left out: still settling after 1m0s") {
		t.Fatalf("why = %q refused = %q, want pc's reason", ch.why, ch.refused)
	}
}

// Rule B at the same stage count: a set hosted on one of its own
// shared-memory nodes is weighed against an outside discrete host beside one
// worker fewer, and the latter wins on fewer shared-memory nodes (11 Dec
// canary: three shared-memory nodes, one of them the host, were kept where
// the discrete host beside two of them fit).
func TestFewestStages_FewerSharedNodesAtTheSameCount(t *testing.T) {
	h, p, pl := fewestHarness(t, 26000, 7600)
	v := h.c.view.(hostGateView)
	delete(v.no, "w3") // w3 can host
	h.c.view = v
	ch := c3(h, p, pl)
	if ch.node != "pc" || len(ch.pl.Nodes) != 3 || c3shared(h, ch) != 2 {
		t.Fatalf("host %q on %v: want pc beside two workers (%s)", ch.node, nodeIDsOf(ch.pl), ch.why)
	}
	if !strings.Contains(ch.why, "as many stages as the placed set (3 nodes) with fewer shared-memory nodes (2 instead of 3)") {
		t.Fatalf("why = %q", ch.why)
	}
}

// c3 is the choice for pl as hosted on its own node w3 (3 stages), passed
// through the rule.
func c3(h *harness, p *core.Profile, pl core.Placement) hostChoice {
	q := pl
	q.Host = "w3"
	q.Nodes = []core.PlacedNode{pl.Nodes[2], pl.Nodes[0], pl.Nodes[1]}
	return h.c.fewerStages(p, pl, hostChoice{prof: p, pl: q, node: "w3", why: "hosted on w3"}, false)
}

func c3shared(h *harness, ch hostChoice) int { return h.c.sharedNodes(ch.pl) }
