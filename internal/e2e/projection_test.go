package e2e

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/agenttest"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/fakeagent"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/harness"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/progtree"
)

// projectionCluster is the real llm-scheduler in membership agents with
// node_memory_projection forced and fakellama as llama-fit-params (env
// scripts it), two fake agents ps5-a and ps5-b, and profile split forced on
// both with tensor_split 1:1 and needs_mib 4000.
func projectionCluster(t *testing.T, env map[string]string, mods ...func(*fakeagent.Agent)) (*cluster, []*fakeagent.Agent) {
	t.Helper()
	return projectionClusterWith(t, env, splitProfile, mods...)
}

// splitProfile is projectionCluster's profile.
const splitProfile = `  split:
    model: split.gguf
    ctx: 4096
    needs_mib: 4000
    force_nodes: [ps5-a, ps5-b]
    tensor_split: [1, 1]
`

// projectionClusterWith is projectionCluster with these profiles.
func projectionClusterWith(t *testing.T, env map[string]string, profiles string, mods ...func(*fakeagent.Agent)) (*cluster, []*fakeagent.Agent) {
	t.Helper()
	agentPort, workerPort := freeLoopbackPort(t), freeLoopbackPort(t)
	programs := progtree.Write(t, t.TempDir(), progtree.Tree{Release: agentproto.Release,
		Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b", // fakellama --version reports a01665d30
		Folders: map[string]map[string][]byte{
			"agent":              {"potluck-agent-linux-amd64": []byte("agent")},
			"linux-amd64-vulkan": {"llama-server": []byte("llama-server"), "rpc-server": []byte("rpc-server")},
		}})
	fake := harness.BuildFakeLlama(t)
	e := map[string]string{"LLM_SCHEDULER_TEST_AGENT_PORT": strconv.Itoa(agentPort), "LLM_SCHEDULER_TEST_WORKER_PORT": strconv.Itoa(workerPort)}
	for k, v := range env {
		e[k] = v
	}
	c := startCluster(t, options{
		defaults: "  membership: agents\n  node_memory_projection: forced\n  fit_params_bin: \"" + strings.ReplaceAll(fake, `\`, `/`) + "\"\n",
		args:     []string{"--programs-dir", programs},
		env:      e,
		profiles: profiles,
	})
	rpc := agenttest.Install(t, t.TempDir(), "rpc-server")
	var agents []*fakeagent.Agent
	for i, name := range []string{"ps5-a", "ps5-b"} {
		a := &fakeagent.Agent{ID: "02:00:00:00:00:0" + strconv.Itoa(i+1), Name: name, Addr: "127.0.0." + strconv.Itoa(i+2),
			AgentPort: agentPort, WorkerPort: workerPort, Potluck: c.url, RPCServer: rpc, MemAvail: 14000,
			GPUs:    []agentproto.GPU{{Vendor: "amd", Integrated: true}},
			Devices: []agentproto.Device{{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, SharesSystemMemory: true}}}
		for _, m := range mods {
			m(a)
		}
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		agents = append(agents, a)
	}
	c.waitFor("both agents in the pool", 10*time.Second, func() bool {
		n := 0
		for _, nd := range c.jsonGet("/api/status")["view"].(map[string]any)["nodes"].([]any) {
			if ag, ok := nd.(map[string]any)["agent"].(map[string]any); ok && ag["state"] == "active" && nd.(map[string]any)["free_mib"].(float64) > 0 {
				n++
			}
		}
		return n == 2
	})
	if fp, _ := c.jsonGet("/api/system")["programs"].(map[string]any)["fit_params"].(map[string]any); fp == nil || fp["available"] != true {
		t.Fatalf("fit_params %v", c.jsonGet("/api/system")["programs"])
	}
	return c, agents
}

// TestNodeMemoryProjectionBeforeTheFirstLoad is the projection pass end to
// end (design projected-node-memory 5.2). Before the first load of a forced
// split profile the scheduler launches workers on both agents WITHOUT
// expect_mib, runs the tool against them, stops them, and then loads with
// new launches whose expect_mib are the projected figures (not the split
// fraction's). GET /api/needs lists the projection. A second load runs no
// pass.
func TestNodeMemoryProjectionBeforeTheFirstLoad(t *testing.T) {
	// the model file is a few bytes: model sizes within 128 MiB of it
	c, agents := projectionCluster(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:10:100:50,RPC1:10:2000:400;Host:0:0:0"})
	if status, body := c.chat("split", false); status != 200 {
		t.Fatalf("chat: %d %s", status, body)
	}
	if n := c.countStarts("fit-print"); n != 1 {
		t.Fatalf("%d llama-fit-params runs, want 1", n)
	}
	for _, s := range c.allStarts() {
		if s.Mode == "fit-print" && !strings.Contains(strings.Join(s.Argv, " "), "--fit-print json") {
			t.Fatalf("tool argv %q", s.Argv)
		}
	}
	// the projection alone decides a llama load (needs_mib 4000 is ignored):
	// model + context + compute + runtime (device_overhead_mib 128, no
	// measured residual yet) + host terms (the Host line is 0 0 0):
	// a = 10 + 100 + 50 + 128 = 288, b = 10 + 2000 + 400 + 128 = 2538
	want := map[string]int64{"ps5-a": 288, "ps5-b": 2538}
	for _, a := range agents {
		ls := a.Launches()
		if len(ls) != 2 {
			t.Fatalf("%s: %d launches, want the pass's and the load's", a.Name, len(ls))
		}
		pass, load := ls[0], ls[1]
		if !strings.HasPrefix(pass.Label, "projection: ") || pass.Worker == nil || pass.Worker.ExpectMiB != 0 {
			t.Fatalf("%s: pass launch %+v", a.Name, pass)
		}
		if pass.LaunchID == load.LaunchID || load.Worker == nil || load.Worker.ExpectMiB != want[a.Name] {
			t.Fatalf("%s: load launch %+v (expect_mib want %d)", a.Name, load.Worker, want[a.Name])
		}
	}
	pr, _ := c.jsonGet("/api/needs")["projection"].(map[string]any)
	if rows, _ := pr["projections"].([]any); len(rows) != 1 {
		t.Fatalf("projection %v", pr)
	}

	// unload and load again: no second pass
	if status, body := c.post("/api/unload", `{"model":"split"}`); status != 200 {
		t.Fatalf("unload: %d %s", status, body)
	}
	c.waitFor("both worker launches stopped", 15*time.Second, func() bool {
		for _, a := range agents {
			if st := a.LaunchState(); st.State != agentproto.StateExited {
				return false
			}
		}
		return true
	})
	if status, body := c.chat("split", false); status != 200 {
		t.Fatalf("second chat: %d %s", status, body)
	}
	if n := c.countStarts("fit-print"); n != 1 {
		t.Fatalf("%d llama-fit-params runs after a second load, want 1", n)
	}
}

// A tool that fails refuses the llama load: there is no estimate to fall
// back on, so the request gets 503 (reason "no memory projection"), only
// the pass's workers were launched, nothing is kept, and the run is not
// repeated for the next request (same build, model file and arguments).
func TestNodeMemoryProjectionToolFailsRefusesTheLoad(t *testing.T) {
	c, agents := projectionCluster(t, map[string]string{"FAKELLAMA_FIT_EXIT": "1"})
	status, body := c.chat("split", false)
	if status != 503 || !strings.Contains(body, "no memory projection") {
		t.Fatalf("chat: %d %s, want 503 no memory projection", status, body)
	}
	// a failure with nothing on stdout is taken for a build before the JSON
	// form: the run is made once more with --fit-print on
	if n := c.countStarts("fit-print"); n != 2 {
		t.Fatalf("%d llama-fit-params runs, want 2 (json, then text)", n)
	}
	for _, a := range agents {
		ls := a.Launches()
		if len(ls) != 1 || !strings.HasPrefix(ls[0].Label, "projection: ") {
			t.Fatalf("%s: launches %+v, want only the pass's", a.Name, ls)
		}
	}
	pr, _ := c.jsonGet("/api/needs")["projection"].(map[string]any)
	if rows, _ := pr["projections"].([]any); len(rows) != 0 {
		t.Fatalf("a failed run was kept: %v", pr)
	}
	if status, body := c.chat("split", false); status != 503 {
		t.Fatalf("second chat: %d %s, want 503", status, body)
	}
	if n := c.countStarts("fit-print"); n != 2 {
		t.Fatalf("%d llama-fit-params runs after a second request, want still 2", n)
	}
}

// TestNodeMemoryProjectionLoadWaitsForThePassToStop: a worker takes a
// moment to exit, as a real one does, and its agent refuses a new launch as
// busy ("launch ... is stopping") meanwhile. The load after the pass must
// wait for the agents to report the pass's launches ended: the first request
// loads, with no failed worker launch, no failed load and no backoff.
func TestNodeMemoryProjectionLoadWaitsForThePassToStop(t *testing.T) {
	c, agents := projectionCluster(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:10:100:50,RPC1:10:2000:400;Host:0:0:0"},
		func(a *fakeagent.Agent) { a.StopAfter = 1500 * time.Millisecond })
	if status, body := c.chat("split", false); status != 200 {
		t.Fatalf("chat: %d %s", status, body)
	}
	if n := c.countStarts("fit-print"); n != 1 {
		t.Fatalf("%d llama-fit-params runs, want 1", n)
	}
	for _, a := range agents {
		if ls := a.Launches(); len(ls) != 2 || ls[1].Worker == nil || ls[1].Worker.ExpectMiB == 0 {
			t.Fatalf("%s: launches %+v, want the pass's then the load's", a.Name, ls)
		}
	}
	if ev := c.jsonGet("/api/history?type=workerLaunchFailed")["events"].([]any); len(ev) != 0 {
		t.Fatalf("worker launch failures: %v", ev)
	}
	for _, e := range c.jsonGet("/api/history?type=loadFinished&profile=split")["events"].([]any) {
		if d, _ := e.(map[string]any)["data"].(map[string]any); d["outcome"] != nil && d["outcome"] != "ready" {
			t.Fatalf("a load did not finish ready: %v", e)
		}
	}
	if b, _ := c.jsonGet("/api/status")["backoffs"].([]any); len(b) != 0 {
		t.Fatalf("backoffs %v", b)
	}
}

// TestNodeMemoryProjectionPreWarm: POST /api/projection runs the pass of
// the placement a request would take, without a load: the agents see only
// the pass's launches, the projection is kept, a second call answers
// "projected already", and the plan then decides on projected figures.
func TestNodeMemoryProjectionPreWarm(t *testing.T) {
	c, agents := projectionCluster(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:10:100:50,RPC1:10:2000:400;Host:0:0:0"})
	if st, body := c.post("/api/projection", `{"model":"split"}`); st != 200 || !strings.Contains(body, `"result":"started"`) {
		t.Fatalf("projection: %d %s", st, body)
	}
	c.waitFor("the projection kept", 20*time.Second, func() bool {
		pr, _ := c.jsonGet("/api/needs")["projection"].(map[string]any)
		rows, _ := pr["projections"].([]any)
		return len(rows) == 1
	})
	if n := c.countStarts("fit-print"); n != 1 {
		t.Fatalf("%d llama-fit-params runs, want 1", n)
	}
	for _, a := range agents {
		ls := a.Launches()
		if len(ls) != 1 || !strings.HasPrefix(ls[0].Label, "projection: ") {
			t.Fatalf("%s: launches %+v, want only the pass's", a.Name, ls)
		}
	}
	if len(c.runningModels()) != 0 {
		t.Fatalf("something loaded: %v", c.runningModels())
	}
	if st, body := c.post("/api/projection", `{"model":"split"}`); st != 200 || !strings.Contains(body, "projected already") {
		t.Fatalf("second projection: %d %s", st, body)
	}
	st, body := c.post("/api/plan", `{"model":"split"}`)
	if st != 200 || !strings.Contains(body, `"state":"used"`) {
		t.Fatalf("plan: %d %s", st, body)
	}
}

// TestNodeMemoryProjectionByProbeWhileLoaded: agents that take probes
// (agent contract 6.16). split is loaded on both nodes; the first request
// of split2, forced on the same nodes, gets its projection pass at once by
// a probe on each node, beside split's worker launches, which are still
// running when the probes arrive. No pass launch of split2 is sent as a
// launch.
func TestNodeMemoryProjectionByProbeWhileLoaded(t *testing.T) {
	probePort := freeLoopbackPort(t)
	var mu sync.Mutex
	atProbe := map[string]agentproto.LaunchState{}
	profiles := splitProfile + `  split2:
    model: split2.gguf
    ctx: 4096
    needs_mib: 4000
    force_nodes: [ps5-a, ps5-b]
    tensor_split: [1, 1]
`
	c, agents := projectionClusterWith(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:10:100:50,RPC1:10:2000:400;Host:0:0:0",
		"LLM_SCHEDULER_TEST_PROBE_PORT": strconv.Itoa(probePort)}, profiles,
		func(a *fakeagent.Agent) {
			a.Capabilities, a.ProbePort = []string{agentproto.CapProbe}, probePort
			a.Refuse = func(req agentproto.LaunchRequest) *agentproto.LaunchRefusal {
				if req.Label == "projection: split2.gguf" { // the node's launch when the probe arrives
					st := a.LaunchState()
					mu.Lock()
					atProbe[a.Name] = st
					mu.Unlock()
				}
				return nil
			}
		})
	if status, body := c.chat("split", false); status != 200 {
		t.Fatalf("chat split: %d %s", status, body)
	}
	for _, a := range agents {
		if n := len(a.Probes()); n != 0 {
			t.Fatalf("%s: %d probes for a pass on free nodes", a.Name, n)
		}
	}
	if status, body := c.chat("split2", false); status != 200 {
		t.Fatalf("chat split2: %d %s", status, body)
	}
	if n := c.countStarts("fit-print"); n != 2 {
		t.Fatalf("%d llama-fit-params runs, want 2", n)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range agents {
		pr := a.Probes()
		if len(pr) != 1 || pr[0].Label != "projection: split2.gguf" || pr[0].Worker == nil || pr[0].Worker.ExpectMiB != 0 || pr[0].Worker.ModelDir {
			t.Fatalf("%s: probes %+v", a.Name, pr)
		}
		ls := a.Launches()
		if len(ls) < 2 {
			t.Fatalf("%s: launches %+v", a.Name, ls)
		}
		for _, l := range ls {
			if l.Label == "projection: split2.gguf" {
				t.Fatalf("%s: split2's pass was sent as a launch", a.Name)
			}
		}
		// split's load launch (after its own pass's) was ready when the probe came
		if st := atProbe[a.Name]; st.LaunchID != ls[1].LaunchID || st.State != agentproto.StateReady {
			t.Fatalf("%s: the node's launch at the probe %+v, want split's load %s ready", a.Name, st, ls[1].LaunchID)
		}
		if st := a.ProbeState(); st.State != agentproto.StateExited {
			t.Fatalf("%s: probe not stopped: %+v", a.Name, st)
		}
	}
	pr, _ := c.jsonGet("/api/needs")["projection"].(map[string]any)
	if rows, _ := pr["projections"].([]any); len(rows) != 2 {
		t.Fatalf("projection %v", pr)
	}
}
