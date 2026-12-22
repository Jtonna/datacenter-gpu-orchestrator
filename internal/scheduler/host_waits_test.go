package scheduler

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// hostWaitsHarness: agents membership, local node excluded (server off),
// two consoles, and one free PC with room for the model.
func hostWaitsHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t).nodes(
		core.Node{ID: "host-1", Hostname: "host-1", Local: true, Online: true,
			TotalMiB: 80000, FreeMiB: 50000, Priority: 3, HeadroomMiB: 2000, SharedMemory: true, LinkMBs: 11},
		ps5("a", 2, 15000),
		ps5("b", 4, 15000),
		core.Node{ID: "pc", Hostname: "pc", Online: true, Addr: "192.0.2.10:50052",
			TotalMiB: 46000, FreeMiB: 45000, Priority: 1, HeadroomMiB: 1000, SharedMemory: false, LinkMBs: 11, MemAvailableMiB: 30000},
	)
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.cfg.ExcludeNodes = []string{"host-1"}
	h.c.agents = true
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range h.view.Nodes() {
		h.c.raw[n.ID] = n
	}
	h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{
		"a": "its agent does not advertise host_launch",
		"b": "its agent does not advertise host_launch",
	}}
	h.llama("m", 8000, func(p *core.Profile) {
		p.TTL = ptrDur(0)
	})
	return h
}

// hostWaitsWithBusy: same as hostWaitsHarness but with "other" running
// on the PC, occupying it so that "m" cannot host there.
// The "other" instance is made non-evictable so plan() cannot evict it.
func hostWaitsWithBusy(t *testing.T) *harness {
	t.Helper()
	h := hostWaitsHarness(t)
	h.autoProbe, h.autoStart, h.autoExit, h.autoFetch = false, false, false, false

	// Run a second profile "other" that will land on the PC.
	h.llama("other", 8000, func(p *core.Profile) {
		p.TTL = ptrDur(0)
	})

	// Create a minimal ready instance for "other" on the PC.
	// Make inFlight > 0 so it's not evictable (plan() can't evict it).
	in := &inst{
		prof:     h.cfg.Profiles["other"],
		state:    stReady,
		phase:    phRunning,
		created:  h.c.now,
		iid:      1,
		inFlight: 1, // non-zero → not evictable
		placement: core.Placement{
			Nodes: []core.PlacedNode{{ID: "pc", Addr: "192.0.2.10:50052"}},
			Host:  "pc",
		},
		child: &fakeChild{},
	}
	// Set the node's holder field so the invariant passes.
	ns := h.c.ns("pc")
	ns.holder = "other"

	h.c.insts["other"] = in
	return h
}

// Test: server off, the only fitting PC is busy with a non-evictable instance
// -> the request waits in the queue (not answered with an error).
func TestHostWaits_ServerOff_PCBusy_WaitsNotAnswered(t *testing.T) {
	h := hostWaitsWithBusy(t)

	// Now request model "m": the PC is busy and not evictable,
	// so nothing can host.
	w := h.request("m")

	// The request should be pending (waiting in queue), not answered with
	// an error.
	h.pending(w)

	// The entry should exist and be unclaimed.
	e := h.entry("m")
	if e.claimed() {
		t.Fatalf("entry should not be claimed, got claim=%v", e.claim)
	}
	if len(e.waiters) != 1 {
		t.Fatalf("entry has %d waiters, want 1", len(e.waiters))
	}

	// The held reason should mention host_waits.
	if e.held.rule != heldHostWaits {
		t.Fatalf("held rule = %q, want %q", e.held.rule, heldHostWaits)
	}
	if !strings.Contains(e.held.text, "no node can host") {
		t.Fatalf("held text should mention no node can host: %s", e.held.text)
	}
}

// Test: server off, the only fitting PC is busy with another instance
// -> the other instance unloads -> the request starts with the PC as host.
func TestHostWaits_ServerOff_PCBusy_Unloads_StartsWithPC(t *testing.T) {
	h := hostWaitsWithBusy(t)

	// Request model "m": the PC is busy, so nothing can host.
	w := h.request("m")
	h.pending(w)

	// Verify the entry is in the queue with host_waits held reason.
	e := h.entry("m")
	if e.held.rule != heldHostWaits {
		t.Fatalf("held rule = %q, want %q", e.held.rule, heldHostWaits)
	}

	// Now unload "other" so the PC becomes free.
	// Clear the node holder, remove the instance.
	ns := h.c.ns("pc")
	ns.holder = ""
	delete(h.c.insts, "other")

	// Run the queue pass.
	h.step(evTick{})

	// The entry should now be deleted (startInstance was called).
	if h.c.entries["m"] != nil {
		t.Fatalf("entry for m still exists after unload")
	}
	in := h.c.insts["m"]
	if in == nil {
		t.Fatalf("no instance for m after the other unloaded")
	}
	// The host should be the PC.
	if in.placement.Host != "pc" {
		t.Fatalf("host = %q, want pc", in.placement.Host)
	}
}

// Test: server on (not excluded), nothing fits on placed nodes
// -> the server hosts (unchanged behavior).
func TestHostOn_ServerHostsWhenNoPlacedCanHost(t *testing.T) {
	h := newHarness(t).nodes(
		hostNode(8000),
		ps5("a", 2, 15000),
		ps5("b", 4, 15000),
	)
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.c.agents = true
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range h.view.Nodes() {
		h.c.raw[n.ID] = n
	}
	h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{
		"a": "its agent does not advertise host_launch",
		"b": "its agent does not advertise host_launch",
	}}
	h.llama("m", 8000, func(p *core.Profile) {
		p.TTL = ptrDur(0)
	})

	// Request "m": server is on, so it hosts.
	// Don't set autoProbe etc. since we want to check the phase right away.
	h.autoProbe, h.autoStart, h.autoExit, h.autoFetch = false, false, false, false
	w := h.request("m")
	h.pending(w)

	// The instance should be in the "workers" phase (agents mode skips preflight).
	in := h.c.insts["m"]
	if in == nil {
		t.Fatalf("no instance for m")
	}
	if in.phase != phWorkers {
		t.Fatalf("phase = %v, want %v", in.phase, phWorkers)
	}
	// The server hosts: placement.Host stays "" (a host launch goes to a
	// node's agent only; the scheduler's machine runs its own host child).
	if in.placement.Host != "" {
		t.Fatalf("host = %q, want \"\" (the server)", in.placement.Host)
	}
	if !strings.Contains(in.hostAuto, "hosted on") {
		t.Fatalf("why: %q", in.hostAuto)
	}
}

// Test: /api/status shows the waiting reason for host_waits.
func TestHostWaits_StatusShowsWaitingReason(t *testing.T) {
	h := hostWaitsWithBusy(t)

	// Request model "m".
	w := h.request("m")
	h.pending(w)

	// Check the status document.
	doc := h.c.statusDoc()
	if len(doc.Queue) != 1 {
		t.Fatalf("queue has %d entries, want 1", len(doc.Queue))
	}
	qe := doc.Queue[0]
	if qe.Profile != "m" {
		t.Fatalf("queue profile = %q, want m", qe.Profile)
	}
	if qe.Claimed {
		t.Fatalf("queue entry should not be claimed")
	}
	if !strings.Contains(qe.WaitReason, "no node can host") && !strings.Contains(qe.WaitReason, "host_waits") {
		t.Fatalf("WaitReason should mention host waits: %q", qe.WaitReason)
	}
}

// Test: dryPlan shows PlanQueue when no node can host.
func TestHostWaits_PlanShowsQueue(t *testing.T) {
	h := hostWaitsWithBusy(t)
	// Force the view to be fresh so capacity check passes.
	h.c.fresh = true

	r := h.c.dryPlan("m")
	if r.Action != PlanQueue {
		t.Fatalf("plan action = %v, want %v", r.Action, PlanQueue)
	}
	// The reason mentions host_waits or the reason from chooseHost.
	reason := strings.ToLower(r.Reason)
	if !strings.Contains(reason, "no node can host") && !strings.Contains(reason, "host_waits") && !strings.Contains(reason, "no placed node") && !strings.Contains(reason, "none of the placed") {
		t.Fatalf("plan reason should mention host waits: %q", r.Reason)
	}
}

// Test: server off + both consoles can host -> one console hosts (not waiting).
func TestHostWaits_ServerOff_ConsoleCanHost_Starts(t *testing.T) {
	h := hostWaitsHarness(t)
	h.autoProbe, h.autoStart, h.autoExit, h.autoFetch = false, false, false, false

	// Remove "a" from the no map so it can host.
	h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{
		"b": "its agent does not advertise host_launch",
	}}

	// Request "m": console "a" can host.
	w := h.request("m")
	h.pending(w)

	in := h.c.insts["m"]
	if in == nil {
		t.Fatalf("no instance for m")
	}
	// The host should be one of the consoles (a or b), not "pc".
	host := in.placement.Host
	if host != "a" && host != "b" {
		t.Fatalf("host = %q, want a or b", host)
	}
}

// Test: the waiter gets a 503 when queue_timeout expires while waiting for host.
func TestHostWaits_TimeoutWhileWaiting(t *testing.T) {
	h := hostWaitsWithBusy(t)

	// Set a short queue timeout.
	timeout := cloneCfg(h.c.cfg)
	timeout.Defaults.QueueTimeout = 5 * time.Second
	h.step(evConfig{cfg: timeout})

	// Request "m".
	w := h.request("m")
	h.pending(w)

	// Advance past queue_timeout.
	h.advance(6 * time.Second)

	// The waiter should now be answered with 503 (queue_timeout).
	err := h.failed(w, http.StatusServiceUnavailable, ReasonClusterBusy)
	if err == nil {
		t.Fatalf("waiter not answered on timeout")
	}
	if !strings.Contains(err.Message, "queue_timeout") {
		t.Fatalf("error message should mention queue_timeout: %s", err.Message)
	}
}

// ---- host: server profile when the server is off ----

// host: server profile with server off -> hostWaits returns "switched off",
// the queue does not start it, and the dry plan says queue.
func TestHostWaits_ServerOff_HostServer_Waits(t *testing.T) {
	t.Helper()
	h := hostWaitsHarness(t)
	h.autoProbe, h.autoStart, h.autoExit, h.autoFetch = false, false, false, false

	// Create a profile with HostWord == HostServer (the "bench-*" / "p-*"
	// style: explicitly host: server).
	h.llama("bench", 8000, func(p *core.Profile) {
		p.HostWord = core.HostServer
		p.TTL = ptrDur(0)
	})

	// Directly call hostWaits on that profile with the placement that
	// would put it on the scheduler's machine (server-hosted).
	p := h.cfg.Profiles["bench"]
	pl := core.Placement{
		Nodes: []core.PlacedNode{},
	}
	why := h.c.hostWaits(p, pl)
	if why == "" {
		t.Fatalf("hostWaits should return a reason when server is off and host: server, got empty")
	}
	// The dry plan (/api/plan) shows it queued with the reason, not start.
	h.c.fresh = true
	if r := h.c.dryPlan("bench"); r.Action != PlanQueue || !strings.Contains(r.Reason, "switched off") {
		t.Fatalf("plan = %v %q, want queue naming switched off", r.Action, r.Reason)
	}
	if !strings.Contains(why, "switched off") {
		t.Fatalf("hostWaits reason should mention switched off: %s", why)
	}

	// The queue should not start it.
	w := h.request("bench")
	if w == nil {
		t.Fatalf("no waiter for bench")
	}
	// The request should be pending (held in queue), not answered.
	h.pending(w)

	// Verify the entry is held by host_waits.
	e := h.entry("bench")
	if e.held.rule != heldHostWaits {
		t.Fatalf("held rule = %q, want %q", e.held.rule, heldHostWaits)
	}
	if !strings.Contains(e.held.text, "switched off") {
		t.Fatalf("held text should mention switched off: %s", e.held.text)
	}
}

// host: server profile with server on -> hostWaits returns "", the queue
// starts it on the scheduler's machine.
func TestHostWaits_ServerOn_HostServer_Starts(t *testing.T) {
	t.Helper()
	h := newHarness(t).nodes(
		hostNode(8000),
		ps5("a", 2, 15000),
		ps5("b", 4, 15000),
	)
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.c.agents = true
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range h.view.Nodes() {
		h.c.raw[n.ID] = n
	}
	h.c.view = hostGateView{fakeView: h.view, no: map[core.NodeID]string{}}

	h.llama("bench", 8000, func(p *core.Profile) {
		p.HostWord = core.HostServer
		p.TTL = ptrDur(0)
	})
	h.autoProbe, h.autoStart, h.autoExit, h.autoFetch = false, false, false, false

	// hostWaits should return "" because the server is on.
	p := h.cfg.Profiles["bench"]
	pl := core.Placement{Nodes: []core.PlacedNode{}}
	why := h.c.hostWaits(p, pl)
	if why != "" {
		t.Fatalf("hostWaits should return empty when server is on, got %q", why)
	}

	// The queue should start it on the scheduler's machine. For a host: server
	// profile the workers are placed by the placer (on available consoles),
	// and the host process runs on the scheduler's machine (Host is "").
	w := h.request("bench")
	h.pending(w)
	in := h.c.insts["bench"]
	if in == nil {
		t.Fatalf("no instance for bench")
	}
	// For a host: server profile the host process runs on the scheduler's
	// machine (Host is ""), but the workers can be on consoles.
	if in.placement.Host != "" {
		t.Fatalf("host = %q, want empty (server-hosted)", in.placement.Host)
	}
	// The instance should be in the workers phase (agents mode).
	if in.phase != phWorkers {
		t.Fatalf("phase = %v, want %v", in.phase, phWorkers)
	}
}

// Auto-hosted profile is unaffected: it goes through chooseHost which
// handles the server-off case when no alternative node can host.
func TestHostWaits_AutoHost_Unaffected(t *testing.T) {
	t.Helper()
	h := hostWaitsHarness(t)
	// Server is off (host-1 excluded). The profile "m" is auto-host.
	p := h.cfg.Profiles["m"]
	pl := core.Placement{Nodes: []core.PlacedNode{}}
	// hostWaits delegates to chooseHost.refused for auto-hosted profiles.
	why := h.c.hostWaits(p, pl)
	// chooseHost returns refused when the server is off and nothing else fits.
	if why == "" {
		t.Fatalf("hostWaits should return a reason for auto-host when nothing fits")
	}
	if !strings.Contains(why, "server is off") {
		t.Fatalf("reason should mention server off: %s", why)
	}
}

// Placement with a Local node in it while server off -> hostWaits returns
// the refusal.
func TestHostWaits_LocalNodeInPlacement_ServerOff(t *testing.T) {
	t.Helper()
	h := hostWaitsHarness(t)
	h.cfg.Defaults.AutoHost = true
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range h.view.Nodes() {
		h.c.raw[n.ID] = n
	}

	// Any profile with the local node in the placement.
	p := h.cfg.Profiles["m"]
	pl := core.Placement{
		Nodes: []core.PlacedNode{{ID: "host-1", Addr: "127.0.0.1:50052", Local: true}},
	}
	why := h.c.hostWaits(p, pl)
	if why == "" {
		t.Fatalf("hostWaits should return a reason when placement uses local node and server is off")
	}
	if !strings.Contains(why, "switched off") {
		t.Fatalf("reason should mention switched off: %s", why)
	}
}

// Test: two requests wait, then the busy instance unloads and both get served.
func TestHostWaits_MultipleWaiters_UnloadServesAll(t *testing.T) {
	h := hostWaitsWithBusy(t)

	// Two requests for "m".
	w1 := h.request("m")
	w2 := h.request("m")
	h.pending(w1)
	h.pending(w2)

	// Both waiters should be in the queue.
	e := h.entry("m")
	if len(e.waiters) != 2 {
		t.Fatalf("entry has %d waiters, want 2", len(e.waiters))
	}

	// Unload "other".
	ns := h.c.ns("pc")
	ns.holder = ""
	delete(h.c.insts, "other")

	// Run the queue pass.
	h.step(evTick{})

	// The instance should be running.
	in := h.c.insts["m"]
	if in == nil {
		t.Fatalf("no instance for m after unload")
	}
	// Both waiters should still be attached to the instance
	// (they get admitted at healthy).
	if len(in.waiters) != 2 {
		t.Fatalf("instance has %d waiters, want 2", len(in.waiters))
	}
}
