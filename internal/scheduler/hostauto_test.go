package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
)

// autoHarness: agents membership, two consoles with room for half of m
// each, and m placed automatically (no force_nodes) over both. auto_host
// is on unless mod says otherwise.
func autoHarness(t *testing.T, mod ...func(*core.Profile)) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.c.agents = true
	h.llama("m", 20000, append([]func(*core.Profile){func(p *core.Profile) { p.TTL = ptrDur(0) }}, mod...)...)
	return h
}

// hostChoiceOf is the host_choice of the last loadStarted record.
func (h *harness) hostChoiceOf() map[string]any {
	h.t.Helper()
	for i := len(h.histLog) - 1; i >= 0; i-- {
		if e := h.histLog[i]; e.Type == history.TLoadStarted {
			hc, _ := e.Data["host_choice"].(map[string]any)
			return hc
		}
	}
	h.t.Fatalf("no loadStarted record")
	return nil
}

// An unforced profile split over two consoles is hosted on one of them: the
// host launch goes there, the other is the only worker, and the instance
// runs the hosted copy (need shape host=node) while the configured profile
// is unchanged and not stale.
func TestAutoHost_UnforcedMultiNodeProfileIsHostedOnAPlacedNode(t *testing.T) {
	h := autoHarness(t)
	w := h.request("m")
	in := h.c.insts["m"]
	if in == nil || len(in.placement.Nodes) != 2 || in.placement.Host == "" || in.placement.Nodes[0].ID != in.placement.Host {
		t.Fatalf("placement %+v", in)
	}
	host := in.placement.Host
	l := h.lastLaunch()
	if len(l.spec.Workers) != 1 || l.spec.Workers[0].Node == host {
		t.Fatalf("one worker, not the host: %+v", l.spec.Workers)
	}
	if in.prof.Host != core.HostNode || in.baseProf != h.cfg.Profiles["m"] || h.cfg.Profiles["m"].Host != "" {
		t.Fatalf("prof %+v base %p cfg %p", in.prof, in.baseProf, h.cfg.Profiles["m"])
	}
	if needKeyOf(in.prof).host != core.HostNode || shapeOf(in.prof) == shapeOf(h.cfg.Profiles["m"]) {
		t.Fatal("the hosted load records under the host=node shape")
	}
	if h.c.staleProfile(in) {
		t.Fatal("an auto-hosted instance is not stale")
	}
	// the host node's launch figures carry the host process, as a forced host's
	if in.hostTarget.ExpectMiB <= 0 || in.hostTarget.Node != host {
		t.Fatalf("host target %+v", in.hostTarget)
	}
	rs, _ := h.c.reservedShares(in.prof, in.placement)
	if rs == nil || rs[0].Host != h.cfg.Defaults.HostOverheadMiB || rs[1].Host != 0 {
		t.Fatalf("reservation %+v", rs)
	}
	h.workersUpAll()
	hs := h.lastHost()
	if hs.Node != host || len(hs.Workers) != 1 || len(hs.TensorSplit) != 2 {
		t.Fatalf("host launch %+v", hs)
	}
	hc := h.hostChoiceOf()
	if hc["on_node"] != true || hc["host"] != string(host) || !strings.Contains(hc["why"].(string), "host_launch") {
		t.Fatalf("host_choice %+v", hc)
	}
	h.healthy("m")
	g := h.granted(w)
	if !strings.HasSuffix(g.Addr, ":50061") || g.APIKey != hs.APIKey {
		t.Fatalf("%+v", g)
	}
	h.release(g)
	// the next load chooses again from the configured profile
	if err := h.c.unload("m", false); err != nil {
		t.Fatal(err)
	}
	h.step(evTick{})
	h.wantState("m", "absent")
	if _, ok := h.c.pins[in.prof]; ok {
		t.Fatal("not a pin")
	}
}

// The node with the most room left hosts; a node whose agent cannot host
// is skipped.
func TestAutoHost_ANodeThatCannotHostIsSkipped(t *testing.T) {
	for _, no := range []core.NodeID{"a", "b"} {
		h := autoHarness(t)
		h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{no: "its agent does not advertise host_launch"}}
		h.request("m")
		in := h.c.insts["m"]
		if in == nil || in.placement.Host == "" || in.placement.Host == no {
			t.Fatalf("%s cannot host: %+v", no, in)
		}
	}
	h := autoHarness(t)
	h.view.set(ps5("a", 2, 15000), ps5("b", 4, 16000)) // b has more room
	h.request("m")
	if in := h.c.insts["m"]; in == nil || in.placement.Host != "b" {
		t.Fatalf("the most room hosts: %+v", in)
	}
}

// No placed node can host: the scheduler's machine hosts, as before, and
// the load's history says why.
func TestAutoHost_FallsBackToTheServer(t *testing.T) {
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
			h := autoHarness(t)
			tt.setup(h)
			w := h.request("m")
			in := h.c.insts["m"]
			if in == nil || in.placement.Host != "" || in.prof != h.cfg.Profiles["m"] || in.baseProf != nil {
				t.Fatalf("server-hosted: %+v", in)
			}
			if !strings.Contains(in.hostAuto, tt.want) {
				t.Fatalf("why: %q", in.hostAuto)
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

// A single-node automatic placement is hosted on that node, with no
// worker launch at all.
func TestAutoHost_SingleNode(t *testing.T) {
	h := autoHarness(t)
	h.llama("small", 6000, func(p *core.Profile) { p.TTL = ptrDur(0) })
	h.request("small")
	in := h.c.insts["small"]
	if in == nil || len(in.placement.Nodes) != 1 || in.placement.Host != in.placement.Nodes[0].ID {
		t.Fatalf("%+v", in)
	}
	if l := h.lastLaunch(); len(l.spec.Workers) != 0 {
		t.Fatalf("no worker: %+v", l.spec.Workers)
	}
}

// Who opts in: host: node without force_nodes always; a profile that says
// nothing only with auto_host (forced to two nodes or more as well);
// host: server never; a forced host: node profile keeps its first node.
func TestAutoHost_WhoIsChosenAtLoadTime(t *testing.T) {
	for _, tt := range []struct {
		name   string
		auto   bool
		mod    func(*core.Profile)
		onNode bool
		choice bool
	}{
		{"said nothing, auto_host on", true, nil, true, true},
		{"said nothing, auto_host off", false, nil, false, false},
		{"host: node, auto_host off", false, func(p *core.Profile) { p.HostWord = core.HostNode }, true, true},
		{"host: server, auto_host on", true, func(p *core.Profile) { p.HostWord = core.HostServer }, false, false},
		// forced-profile follow-up: chosen among the forced nodes (hostauto_forced_test.go)
		{"forced, said nothing, auto_host on", true, func(p *core.Profile) { p.ForceNodes, p.TensorSplit = []string{"b", "a"}, []int{1, 1} }, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := autoHarness(t)
			h.cfg.Defaults.AutoHost = tt.auto
			if tt.mod != nil {
				tt.mod(h.cfg.Profiles["m"])
			}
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
	// fleet membership never chooses
	h := autoHarness(t)
	h.c.agents = false
	if h.c.autoHost(h.cfg.Profiles["m"]) {
		t.Fatal("agents only")
	}
}

// A forced host: node profile keeps its rule exactly: the first forced node
// hosts even when another has more room, and there is no fallback.
func TestAutoHost_ForcedHostIsUnchanged(t *testing.T) {
	h := hostHarness(t)
	h.cfg.Defaults.AutoHost = true
	h.view.set(ps5("a", 2, 15000), ps5("b", 4, 15500))
	h.request("m")
	if in := h.c.insts["m"]; in == nil || in.placement.Host != "a" || in.hostAuto != "" || in.baseProf != nil {
		t.Fatalf("%+v", in)
	}
	h2 := hostHarness(t)
	h2.cfg.Defaults.AutoHost = true
	h2.c.view = hostGateView{fakeView: h2.view, no: map[core.NodeID]string{"a": "no host_launch"}}
	w := h2.request("m")
	if e := h2.failed(w, 502, ReasonLoadFailed); !strings.Contains(e.Message, ReasonHostNotCapable) {
		t.Fatal(e.Message)
	}
}

// The plan shows the choice for its placement without moving the gate's
// mark, and the hosted copy's memory rows (the host process on the host).
func TestAutoHost_PlanShowsTheChoice(t *testing.T) {
	h := autoHarness(t)
	h.viewChanged()
	r := h.c.dryPlan("m")
	if !r.HostAuto || r.Host != core.HostNode || r.HostNode == "" || !strings.Contains(r.HostChoice, "host_launch") {
		t.Fatalf("%+v", r)
	}
	if r.Memory == nil || len(r.Memory.Nodes) != 2 || r.Memory.Nodes[0].ID != r.HostNode ||
		r.Memory.Nodes[0].HostOverheadMiB != h.cfg.Defaults.HostOverheadMiB || r.Memory.Nodes[1].HostOverheadMiB != 0 {
		t.Fatalf("%+v", r.Memory)
	}
	h.cfg.Defaults.HostOverheadMiB = 8000
	if r := h.c.dryPlan("m"); !r.HostAuto || r.Host != core.HostServer || !strings.Contains(r.HostChoice, "no room") {
		t.Fatalf("%+v", r)
	}
}

// The host process is not part of the split, so the split skew margin is
// figured without it: before the auto-host build it was taken off the margin, and
// remains_mib on a host node did not count the host process at all.
func TestHost_SkewMarginLeavesTheHostProcessCounted(t *testing.T) {
	h := hostHarness(t)
	h.viewChanged() // the nodes' device kinds
	p := h.cfg.Profiles["m"]
	pl := core.Placement{Host: "a", Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.2:50052", BudgetMiB: 14000}, {ID: "b", Addr: "192.0.2.4:50052", BudgetMiB: 14000}}}
	q := *p
	q.Host = ""
	srv := core.Placement{Nodes: pl.Nodes}
	with, ok1 := h.c.memoryRows(p, pl, map[string]bool{"m": true})
	without, ok2 := h.c.memoryRows(&q, srv, map[string]bool{"m": true})
	if !ok1 || !ok2 {
		t.Fatal("rows")
	}
	if with[0].MarginMiB != without[0].MarginMiB || without[0].RemainsMiB-with[0].RemainsMiB != h.cfg.Defaults.HostOverheadMiB {
		t.Fatalf("host row: with %+v\nwithout %+v", with[0], without[0])
	}
	if with[1].RemainsMiB != without[1].RemainsMiB {
		t.Fatal("the worker's row is unchanged")
	}
}
