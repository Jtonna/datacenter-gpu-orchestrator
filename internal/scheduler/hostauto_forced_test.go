package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// forcedAutoHarness: agents membership, auto_host on, three consoles, and
// m (16000 MiB) forced to nodes with split (no host word).
func forcedAutoHarness(t *testing.T, nodes []string, split []int, mod ...func(*core.Profile)) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000), ps5("c", 5, 15000))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.c.agents = true
	h.llama("m", 16000, append([]func(*core.Profile){func(p *core.Profile) {
		p.ForceNodes, p.TensorSplit, p.TTL = nodes, split, ptrDur(0)
	}}, mod...)...)
	return h
}

// A forced two-console profile that says nothing about its host is hosted
// on one of its forced nodes when auto_host is on: the one with the most
// room, here the second forced node. The hosted copy lists that node first
// in force_nodes and its tensor split moves with it; the configured profile
// is unchanged and the instance is not stale.
func TestAutoHostForced_TwoNodesTheMostRoomHosts(t *testing.T) {
	// split 1:3: a takes the smaller share, so a (listed first) hosts
	h := forcedAutoHarness(t, []string{"a", "b"}, []int{1, 3})
	w := h.request("m")
	in := h.c.insts["m"]
	if in == nil || in.placement.Host != "a" || in.hostAuto == "" || !slices.Equal(in.prof.ForceNodes, []string{"a", "b"}) {
		t.Fatalf("%+v", in)
	}
	h.release(h.grantedAfterHost(w))

	// split 3:1: b takes the smaller share and hosts, though listed second
	h = forcedAutoHarness(t, []string{"a", "b"}, []int{3, 1})
	w = h.request("m")
	in = h.c.insts["m"]
	if in == nil || in.placement.Host != "b" || in.placement.Nodes[0].ID != "b" {
		t.Fatalf("b (less of the split) hosts: %+v", in)
	}
	if !slices.Equal(in.prof.ForceNodes, []string{"b", "a"}) || !slices.Equal(in.prof.TensorSplit, []int{1, 3}) ||
		!slices.Equal(in.placement.TensorSplit, []int{1, 3}) {
		t.Fatalf("hosted copy %v %v, placement split %v", in.prof.ForceNodes, in.prof.TensorSplit, in.placement.TensorSplit)
	}
	if cfg := h.cfg.Profiles["m"]; in.baseProf != cfg || !slices.Equal(cfg.ForceNodes, []string{"a", "b"}) || cfg.Host != "" {
		t.Fatalf("configured profile %+v", cfg)
	}
	if h.c.staleProfile(in) {
		t.Fatal("an auto-hosted forced instance is not stale")
	}
	rs, _ := h.c.reservedShares(in.prof, in.placement)
	if rs == nil || rs[0].Host != h.cfg.Defaults.HostOverheadMiB || rs[1].Host != 0 {
		t.Fatalf("reservation %+v", rs)
	}
	if l := h.lastLaunch(); len(l.spec.Workers) != 1 || l.spec.Workers[0].Node != "a" {
		t.Fatalf("a is the only worker: %+v", l.spec.Workers)
	}
	h.workersUpAll()
	hs := h.lastHost()
	// the host's own device first: b's weight 1 of 4
	if hs.Node != "b" || len(hs.TensorSplit) != 2 || hs.TensorSplit[0] != 0.25 {
		t.Fatalf("host launch %+v", hs)
	}
	hc := h.hostChoiceOf()
	if hc["on_node"] != true || hc["host"] != "b" {
		t.Fatalf("host_choice %+v", hc)
	}
	h.healthy("m")
	h.release(h.granted(w))
}

// grantedAfterHost brings the last load's workers and host up and grants w.
func (h *harness) grantedAfterHost(w *waiter) *grant {
	h.t.Helper()
	h.workersUpAll()
	h.healthy("m")
	return h.granted(w)
}

// Three forced consoles: the host is the forced node with the most room
// after its share and the host process; a tie keeps the forced order. The
// host is first, the others keep their order as workers.
func TestAutoHostForced_ThreeNodes(t *testing.T) {
	// equal free, split 2:1:1: a's share is the biggest, b and c tie: b
	h := forcedAutoHarness(t, []string{"a", "b", "c"}, []int{2, 1, 1})
	h.request("m")
	in := h.c.insts["m"]
	if in == nil || in.placement.Host != "b" {
		t.Fatalf("%+v", in)
	}
	if !slices.Equal(placementIDs(in.placement), []string{"b", "a", "c"}) || !slices.Equal(in.prof.ForceNodes, []string{"b", "a", "c"}) ||
		!slices.Equal(in.prof.TensorSplit, []int{1, 2, 1}) || !slices.Equal(in.placement.TensorSplit, []int{1, 2, 1}) {
		t.Fatalf("order %v %v %v %v", placementIDs(in.placement), in.prof.ForceNodes, in.prof.TensorSplit, in.placement.TensorSplit)
	}
	if l := h.lastLaunch(); len(l.spec.Workers) != 2 || l.spec.Workers[0].Node != "a" || l.spec.Workers[1].Node != "c" {
		t.Fatalf("workers %+v", l.spec.Workers)
	}
	// more room on c: c hosts
	h = forcedAutoHarness(t, []string{"a", "b", "c"}, []int{2, 1, 1})
	h.view.set(ps5("a", 2, 15000), ps5("b", 4, 15000), ps5("c", 5, 15500))
	h.request("m")
	if in := h.c.insts["m"]; in == nil || in.placement.Host != "c" || !slices.Equal(in.prof.ForceNodes, []string{"c", "a", "b"}) {
		t.Fatalf("%+v", in)
	}
}

// No forced node can host: the scheduler's machine hosts, as before, with
// the reason in the history; force_nodes and the split are as configured.
func TestAutoHostForced_FallsBackToTheServer(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		setup      func(h *harness)
	}{
		{"no agent can host", "cannot host", func(h *harness) {
			h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{"a": "no host_launch", "b": "no host_launch"}}
		}},
		{"no room for the host process", "no room for the host", func(h *harness) {
			h.cfg.Defaults.HostOverheadMiB = 8000
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := forcedAutoHarness(t, []string{"a", "b"}, []int{1, 1})
			tt.setup(h)
			w := h.request("m")
			in := h.c.insts["m"]
			if in == nil || in.placement.Host != "" || in.prof != h.cfg.Profiles["m"] || in.baseProf != nil {
				t.Fatalf("server-hosted: %+v", in)
			}
			if !strings.Contains(in.hostAuto, tt.want) {
				t.Fatalf("why: %q", in.hostAuto)
			}
			if !slices.Equal(placementIDs(in.placement), []string{"a", "b"}) || !slices.Equal(in.placement.TensorSplit, []int{1, 1}) {
				t.Fatalf("placement %+v", in.placement)
			}
			if l := h.lastLaunch(); len(l.spec.Workers) != 2 {
				t.Fatalf("both nodes are workers: %+v", l.spec.Workers)
			}
			h.workersUpAll()
			if len(h.hosts) != 0 {
				t.Fatal("no host launch")
			}
			hc := h.hostChoiceOf()
			if hc["on_node"] != false || !strings.Contains(hc["why"].(string), tt.want) {
				t.Fatalf("host_choice %+v", hc)
			}
			h.healthy("m")
			h.release(h.granted(w))
		})
	}
}

// Who is chosen at load time among forced profiles: with auto_host on, a
// multi-node forced profile that says nothing; never host: server, never a
// single forced node, never with auto_host off. host: node with force_nodes
// keeps its rule (first node, no choice: TestAutoHost_ForcedHostIsUnchanged).
func TestAutoHostForced_WhoIsChosen(t *testing.T) {
	for _, tt := range []struct {
		name   string
		auto   bool
		nodes  []string
		word   string
		onNode bool
		choice bool
	}{
		{"two nodes, said nothing, auto_host on", true, []string{"a", "b"}, "", true, true},
		{"two nodes, said nothing, auto_host off", false, []string{"a", "b"}, "", false, false},
		{"two nodes, host: server, auto_host on", true, []string{"a", "b"}, core.HostServer, false, false},
		{"one node, said nothing, auto_host on", true, []string{"a"}, "", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := forcedAutoHarness(t, tt.nodes, nil, func(p *core.Profile) { p.HostWord = tt.word; p.NeedsMiB = 8000 })
			h.cfg.Defaults.AutoHost = tt.auto
			h.request("m")
			in := h.c.insts["m"]
			if in == nil {
				t.Fatal("no instance")
			}
			if (in.placement.Host != "") != tt.onNode || (in.hostAuto != "") != tt.choice {
				t.Fatalf("host %q why %q", in.placement.Host, in.hostAuto)
			}
		})
	}
	// host: node with force_nodes: the first node, never a choice
	h := forcedAutoHarness(t, []string{"a", "b"}, []int{3, 1}, func(p *core.Profile) { p.HostWord, p.Host = core.HostNode, core.HostNode })
	if h.c.autoHost(h.cfg.Profiles["m"]) {
		t.Fatal("host: node + force_nodes is not chosen at load time")
	}
	h.request("m")
	if in := h.c.insts["m"]; in == nil || in.placement.Host != "a" || in.hostAuto != "" || in.baseProf != nil {
		t.Fatalf("%+v", in)
	}
}

// A forced profile over a PC (dedicated GPU memory) and a console: either
// may host; the host process is counted on the chosen host's row only, as
// for a forced host: node profile, whatever the node's memory kind.
func TestAutoHostForced_MixedNodeKinds(t *testing.T) {
	for _, tt := range []struct {
		name          string
		pcFree, aFree int
		want          core.NodeID
	}{
		{"the PC has the most room", 7900, 6500, "pc"},
		{"the console has the most room", 5500, 9500, "a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := forcedAutoHarness(t, []string{"pc", "a"}, []int{1, 1}, func(p *core.Profile) { p.NeedsMiB = 8000 })
			pc := laptop("pc", tt.pcFree)
			pc.MemAvailableMiB = tt.pcFree // a discrete-GPU host is ranked by its system RAM, which must be known
			h.view.set(pc, ps5("a", 2, tt.aFree))
			h.viewChanged()
			r := h.c.dryPlan("m")
			if !r.HostAuto || r.HostNode != tt.want || r.Memory == nil || len(r.Memory.Nodes) != 2 {
				t.Fatalf("plan %+v", r)
			}
			for _, row := range r.Memory.Nodes {
				// host_overhead_mib is in the host's device memory on a console
				// (shared memory); a discrete GPU's host takes it in system RAM
				want := 0
				if row.ID == tt.want && row.Shared {
					want = h.cfg.Defaults.HostOverheadMiB
				}
				if row.HostOverheadMiB != want {
					t.Fatalf("row %s host overhead %d, want %d", row.ID, row.HostOverheadMiB, want)
				}
			}
			h.request("m")
			in := h.c.insts["m"]
			if in == nil || in.placement.Host != tt.want || in.prof.ForceNodes[0] != string(tt.want) {
				t.Fatalf("%+v", in)
			}
			rs, _ := h.c.reservedShares(in.prof, in.placement)
			wantHost := h.cfg.Defaults.HostOverheadMiB
			if tt.want == "pc" {
				wantHost = 0
			}
			if rs == nil || rs[0].Host != wantHost || rs[1].Host != 0 {
				t.Fatalf("reservation %+v", rs)
			}
			if in.hostTarget.Node != tt.want || in.hostTarget.ExpectMiB <= 0 {
				t.Fatalf("host target %+v", in.hostTarget)
			}
		})
	}
}

// The plan of a forced profile shows the choice and the hosted rows.
func TestAutoHostForced_PlanShowsTheChoice(t *testing.T) {
	h := forcedAutoHarness(t, []string{"a", "b"}, []int{3, 1})
	h.viewChanged()
	r := h.c.dryPlan("m")
	if !r.HostAuto || r.Host != core.HostNode || r.HostNode != "b" || !strings.Contains(r.HostChoice, "host_launch") {
		t.Fatalf("%+v", r)
	}
	if r.Memory == nil || r.Memory.Nodes[0].ID != "b" || r.Memory.Nodes[0].HostOverheadMiB != h.cfg.Defaults.HostOverheadMiB {
		t.Fatalf("%+v", r.Memory)
	}
}

// A load on chosen zones is placed as force_nodes would be: with auto_host
// on and two zones, the host is chosen among them; the status still names
// the chosen zones and the instance is not stale.
func TestAutoHostForced_ChosenZones(t *testing.T) {
	h := autoHarness(t)
	h.loadOn("m", "a", "b")
	in := h.c.insts["m"]
	if in == nil || in.placement.Host == "" || in.hostAuto == "" || in.baseProf == nil {
		t.Fatalf("%+v", in)
	}
	st := h.c.instStatus(in)
	if st.StaleProfile || len(st.PinnedNodes) != 2 {
		t.Fatalf("status %+v", st)
	}
	h.c.prunePins()
	if _, ok := h.c.pins[in.baseProf]; !ok {
		t.Fatal("the pin is kept while its instance runs")
	}
}
