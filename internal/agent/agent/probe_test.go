package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/agenttest"
)

func probeReq(id string) agentproto.LaunchRequest {
	return agentproto.LaunchRequest{LaunchID: id, Role: "worker", Release: "0.1.0", Label: "projection: m.gguf",
		LeaseTTLS: 20, MinMemAvailableMiB: 1000, Worker: &agentproto.WorkerSpec{ExtraArgs: []string{}}}
}

// A probe (6.16) is taken while a worker launch runs: its own rpc-server on
// the probe port, its own state, lease and stop; the heartbeat still names
// the launch only, and the launch keeps running when the probe ends.
func TestProbeWhileALaunchRuns(t *testing.T) {
	e := newTenv(t)
	if req := e.a.RegisterRequest(); !req.HasCapability(agentproto.CapProbe) {
		t.Fatalf("capabilities %v", req.Capabilities)
	}
	e.start()
	e.waitReady()
	if w := e.do("POST", agentproto.PathLaunch, workerReq("ln-1"), fromPotluck); w.Code != 202 {
		t.Fatalf("launch: %d %s", w.Code, w.Body.String())
	}
	state := func(path string) agentproto.LaunchState {
		var st agentproto.LaunchState
		json.Unmarshal(e.do("GET", path, nil, fromPotluck).Body.Bytes(), &st)
		return st
	}
	agenttest.Eventually(t, 20*time.Second, "launch ready", func() bool { return state(agentproto.PathLaunch).State == "ready" })
	if w := e.do("POST", agentproto.PathProbe, probeReq("pr-1"), fromPotluck); w.Code != 202 {
		t.Fatalf("probe: %d %s", w.Code, w.Body.String())
	}
	agenttest.Eventually(t, 20*time.Second, "probe ready", func() bool { return state(agentproto.PathProbe).State == "ready" })
	if st := state(agentproto.PathProbe); st.Port != e.deps.ProbePort || st.LaunchID != "pr-1" {
		t.Fatalf("probe %+v", st)
	}
	if w := e.do("POST", agentproto.PathProbe+"/pr-1/lease", nil, fromPotluck); w.Code != 204 {
		t.Fatalf("lease %d", w.Code)
	}
	if lw := e.do("GET", agentproto.PathProbeLog+"?since=0", nil, fromPotluck); lw.Code != 200 || !strings.Contains(lw.Body.String(), "Starting RPC server") {
		t.Fatalf("probe log %d %q", lw.Code, lw.Body.String())
	}
	// one probe at a time; model_dir is refused
	if w := e.do("POST", agentproto.PathProbe, probeReq("pr-2"), fromPotluck); w.Code != 409 || !strings.Contains(w.Body.String(), `"busy"`) {
		t.Fatalf("second probe: %d %s", w.Code, w.Body.String())
	}
	dir := probeReq("pr-3")
	dir.Worker.ModelDir = true
	if w := e.do("POST", agentproto.PathProbe, dir, fromPotluck); w.Code != 400 {
		t.Fatalf("model_dir probe: %d %s", w.Code, w.Body.String())
	}
	agenttest.Eventually(t, 5*time.Second, "heartbeat names the launch", func() bool {
		hb := e.pl.lastBeat()
		return hb.Role == "worker" && hb.LaunchID != nil && *hb.LaunchID == "ln-1"
	})
	if w := e.do("DELETE", agentproto.PathProbe+"/ln-1", nil, fromPotluck); w.Code != 409 {
		t.Fatalf("stop of the launch's id on the probe route: %d", w.Code)
	}
	if w := e.do("DELETE", agentproto.PathProbe+"/pr-1", nil, fromPotluck); w.Code != 200 {
		t.Fatalf("stop %d", w.Code)
	}
	agenttest.Eventually(t, 20*time.Second, "probe exited", func() bool { return state(agentproto.PathProbe).State == "exited" })
	if st := state(agentproto.PathLaunch); st.State != "ready" || st.LaunchID != "ln-1" {
		t.Fatalf("launch after the probe: %+v", st)
	}
	if s := e.a.Status(); s.LastError != nil {
		t.Fatalf("last_error %v", *s.LastError)
	}
}

// A probe's rpc-server binds the node's address like a launch does: on
// v116.5 only the launch manager got the address, so every probe started as
// `rpc-server --host  --port 50053` and exited start_failed on every node.
func TestProbeCommandCarriesTheNodeAddress(t *testing.T) {
	startLog := filepath.Join(t.TempDir(), "starts.log")
	t.Setenv("FAKEPROG_START_LOG", startLog)
	e := newTenv(t)
	e.start()
	e.waitReady()
	if w := e.do("POST", agentproto.PathProbe, probeReq("pr-addr"), fromPotluck); w.Code != 202 {
		t.Fatalf("probe: %d %s", w.Code, w.Body.String())
	}
	state := func() agentproto.LaunchState {
		var st agentproto.LaunchState
		json.Unmarshal(e.do("GET", agentproto.PathProbe, nil, fromPotluck).Body.Bytes(), &st)
		return st
	}
	agenttest.Eventually(t, 20*time.Second, "probe ready", func() bool { return state().State == "ready" })
	want := fmt.Sprintf("--host 127.0.0.1 --port %d", e.deps.ProbePort)
	var line string
	agenttest.Eventually(t, 5*time.Second, "probe start logged", func() bool {
		b, _ := os.ReadFile(startLog)
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "rpc-server") && strings.Contains(l, fmt.Sprintf("--port %d", e.deps.ProbePort)) {
				line = l
				return true
			}
		}
		return false
	})
	if !strings.Contains(line, want) {
		t.Fatalf("probe command %q, want %q", line, want)
	}
	if w := e.do("DELETE", agentproto.PathProbe+"/pr-addr", nil, fromPotluck); w.Code != 200 {
		t.Fatalf("stop %d", w.Code)
	}
	agenttest.Eventually(t, 20*time.Second, "probe exited", func() bool { return state().State == "exited" })
}
