package pool

import (
	"context"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/scheduler"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/fakeagent"
)

// A probe (agent contract 6.16) goes to the /probe routes of an agent that
// advertises probe, beside the node's launch, which it leaves alone: the
// launch keeps running, and the probe's end is not the node's stop.
func TestProbeLaunchBesideALaunch(t *testing.T) {
	r := newRig(t)
	plain := r.agent(1)
	a := r.agent(2, func(a *fakeagent.Agent) { a.Capabilities, a.ProbePort = []string{agentproto.CapProbe}, freePort(t) })
	r.waitNode(plain.ID)
	r.waitNode(a.ID)
	if _, ok := r.p.ProbeAddr(core.NodeID(plain.ID)); ok {
		t.Fatal("a probe address for an agent without the capability")
	}
	if addr, ok := r.p.ProbeAddr(core.NodeID(a.ID)); !ok || addr != a.Addr+":50053" {
		t.Fatalf("probe address %q %v", addr, ok)
	}
	if res := r.p.Launch(context.Background(), spec(1, a), func(scheduler.WorkerReport) {}); res.Reason != "" {
		t.Fatalf("launch: %+v", res)
	}
	load := a.LaunchState().LaunchID
	ps := spec(2, a)
	ps.Label, ps.Workers[0].Probe = "projection: m.gguf", true
	if res := r.p.Launch(context.Background(), ps, func(scheduler.WorkerReport) {}); res.Reason != "" {
		t.Fatalf("probe: %+v", res)
	}
	if pr := a.Probes(); len(pr) != 1 || pr[0].Label != "projection: m.gguf" || pr[0].Worker.ModelDir {
		t.Fatalf("probes %+v", pr)
	}
	if n := len(a.Launches()); n != 1 {
		t.Fatalf("%d launches, want the load's only", n)
	}
	if un := r.p.StopWait(2); len(un) != 0 {
		t.Fatalf("probe not confirmed stopped on %v", un)
	}
	if st := a.ProbeState(); st.State != agentproto.StateExited {
		t.Fatalf("probe %+v", st)
	}
	if st := a.LaunchState(); st.LaunchID != load || st.State != agentproto.StateReady {
		t.Fatalf("the load's launch after the probe: %+v", st)
	}
	if n, _ := r.node(a.ID); !n.StopSeenAt.IsZero() {
		t.Fatalf("the probe's end was taken for the node's stop at %v", n.StopSeenAt)
	}
}
