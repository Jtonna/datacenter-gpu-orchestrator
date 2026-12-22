package launch

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
)

// probeEnv is a probe manager (6.16): worker launches only, on the probe
// port, with a hard limit of 120 s.
func probeEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, true)
	e.cfg.ProbeOnly, e.cfg.WorkerPort, e.cfg.MaxLife = true, agentproto.PortProbe, agentproto.ProbeMaxLife*time.Second
	e.m = e.newManager()
	return e
}

func probeReq(id string) agentproto.LaunchRequest {
	return agentproto.LaunchRequest{LaunchID: id, Role: agentproto.RoleWorker, Release: "0.1.0",
		Label: "projection: m.gguf", LeaseTTLS: 20, MinMemAvailableMiB: 1000,
		Worker: &agentproto.WorkerSpec{ExtraArgs: []string{}}}
}

func (e *env) probeReady(id string) agentproto.LaunchState {
	e.t.Helper()
	if _, ref := e.m.Start(context.Background(), probeReq(id)); ref != nil {
		e.t.Fatalf("refused: %v", ref)
	}
	e.appendLog(id, "Starting RPC server v3.0.0\n")
	e.setProbe("192.0.2.101:50053", true)
	e.sockets.set(agentproto.PortProbe, true, false)
	return e.waitState(agentproto.StateReady)
}

// A probe runs rpc-server on the probe port, without --model-dir; a host
// launch or model_dir is refused; one probe at a time; a stop ends it.
func TestProbeStartLimitAndStop(t *testing.T) {
	e := probeEnv(t)
	e.run()
	host := hostReq("pr-h")
	if _, ref := e.m.Start(context.Background(), host); ref == nil || ref.Body.Reason != agentproto.ReasonInvalidRequest {
		t.Fatalf("host probe: %+v", ref)
	}
	withDir := probeReq("pr-d")
	withDir.Worker.ModelDir = true
	if _, ref := e.m.Start(context.Background(), withDir); ref == nil || ref.Body.Reason != agentproto.ReasonInvalidRequest {
		t.Fatalf("model_dir probe: %+v", ref)
	}
	st := e.probeReady("pr-1")
	if st.Port != agentproto.PortProbe {
		t.Fatalf("port %d", st.Port)
	}
	if got := strings.Join(e.runner.lastSpec().Args, " "); got != "--host 192.0.2.101 --port 50053" {
		t.Fatalf("args %q", got)
	}
	if _, ref := e.m.Start(context.Background(), probeReq("pr-2")); ref == nil || ref.Body.Reason != agentproto.ReasonBusy || ref.Body.LaunchID != "pr-1" {
		t.Fatalf("second probe: %+v", ref)
	}
	if _, err := e.m.Stop("pr-1", false); err != nil {
		t.Fatal(err)
	}
	e.waitState(agentproto.StateStopping)
	e.sockets.set(agentproto.PortProbe, false, false)
	if st := e.waitState(agentproto.StateExited); st.Exit.Reason != agentproto.ExitStopped {
		t.Fatalf("exit %+v", st.Exit)
	}
	if _, ref := e.m.Start(context.Background(), probeReq("pr-2")); ref != nil {
		t.Fatalf("next probe: %v", ref)
	}
}

// A probe ends after its hard limit even when its lease is renewed.
func TestProbeHardLimit(t *testing.T) {
	e := probeEnv(t)
	e.run()
	e.probeReady("pr-1")
	for range 5 { // 5 x 19 s = 95 s, the lease renewed every time
		e.clock.Advance(19 * time.Second)
		if !e.m.Renew("pr-1") {
			t.Fatal("renew")
		}
	}
	e.settle(5)
	if s := e.m.State().State; s != agentproto.StateReady {
		t.Fatalf("stopped before the limit: %s", s)
	}
	e.clock.Advance(19 * time.Second) // 114 s
	e.m.Renew("pr-1")
	e.settle(5)
	if s := e.m.State().State; s != agentproto.StateReady {
		t.Fatalf("stopped before the limit: %s", s)
	}
	e.clock.Advance(7 * time.Second) // 121 s, the lease good until 133 s
	st := e.waitState(agentproto.StateStopping)
	if st.StopReason != agentproto.ExitLeaseExpired || !strings.Contains(st.StopMessage, "hard limit") {
		t.Fatalf("stop %q %q", st.StopReason, st.StopMessage)
	}
	e.sockets.set(agentproto.PortProbe, false, false)
	if st := e.waitState(agentproto.StateExited); st.Exit.Reason != agentproto.ExitLeaseExpired {
		t.Fatalf("exit %+v", st.Exit)
	}
}
