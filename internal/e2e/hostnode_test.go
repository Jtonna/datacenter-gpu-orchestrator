package e2e

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/agenttest"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/fakeagent"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/progtree"
)

// loadLaunches is a's launches without the projection pass's (label
// "projection: <model>"): before a llama load the scheduler launches workers
// for llama-fit-params and stops them (scheduler/projpass.go).
func loadLaunches(a *fakeagent.Agent) []agentproto.LaunchRequest {
	var out []agentproto.LaunchRequest
	for _, l := range a.Launches() {
		if !strings.HasPrefix(l.Label, "projection: ") {
			out = append(out, l)
		}
	}
	return out
}

// TestAgentHostOnNode is phase 6, a console as host, end to end: the real
// llm-scheduler binary, a profile with host: node, and two fake agents. The
// first runs the host launch (a fake llama-server that wants the per-launch
// key), the second a worker launch. A request is answered through the
// proxy with the key; no host child runs on the scheduler's machine; the
// unload stops both launches and closes the host port.
func TestAgentHostOnNode(t *testing.T) {
	agentPort, workerPort := freeLoopbackPort(t), freeLoopbackPort(t)
	programs := progtree.Write(t, t.TempDir(), progtree.Tree{Release: agentproto.Release,
		Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b",
		Folders: map[string]map[string][]byte{
			"agent":              {"potluck-agent-linux-amd64": []byte("agent")},
			"linux-amd64-vulkan": {"llama-server": []byte("llama-server"), "rpc-server": []byte("rpc-server")},
		}})
	c := startCluster(t, options{
		defaults: "  membership: agents\n",
		args:     []string{"--programs-dir", programs},
		env: map[string]string{"LLM_SCHEDULER_TEST_AGENT_PORT": strconv.Itoa(agentPort),
			"LLM_SCHEDULER_TEST_WORKER_PORT": strconv.Itoa(workerPort)},
		profiles: `  hosted:
    model: hosted.gguf
    ctx: 4096
    needs_mib: 4000
    host: node
    force_nodes: [ps5-a, ps5-b]
    tensor_split: [1, 1]
`,
	})
	rpc := agenttest.Install(t, t.TempDir(), "rpc-server")
	var agents []*fakeagent.Agent
	for i, name := range []string{"ps5-a", "ps5-b"} {
		a := &fakeagent.Agent{ID: "02:00:00:00:00:0" + strconv.Itoa(i+1), Name: name, Addr: "127.0.0." + strconv.Itoa(i+2),
			AgentPort: agentPort, WorkerPort: workerPort, Potluck: c.url, RPCServer: rpc, MemAvail: 14000,
			GPUs:    []agentproto.GPU{{Vendor: "amd", Integrated: true}},
			Devices: []agentproto.Device{{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, SharesSystemMemory: true}}}
		if i == 0 {
			a.Capabilities, a.HostPort = []string{agentproto.CapHostLaunch}, fakeagent.AutoPort // binds port 0 at the launch
		}
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		agents = append(agents, a)
	}
	c.waitFor("both agents in the pool", 10*time.Second, func() bool {
		st := c.jsonGet("/api/status")
		n := 0
		for _, nd := range st["view"].(map[string]any)["nodes"].([]any) {
			if ag, ok := nd.(map[string]any)["agent"].(map[string]any); ok && ag["state"] == "active" && nd.(map[string]any)["free_mib"].(float64) > 0 {
				n++
			}
		}
		return n == 2
	})

	status, body := c.chat("hosted", false)
	if status != 200 {
		t.Fatalf("chat: %d %s", status, body)
	}
	host, worker := agents[0], agents[1]
	hl, wl := loadLaunches(host), loadLaunches(worker)
	if len(hl) != 1 || hl[0].Role != agentproto.RoleHost || hl[0].Host == nil || len(wl) != 1 || wl[0].Role != agentproto.RoleWorker {
		t.Fatalf("host %+v worker %+v", hl, wl)
	}
	if w := hl[0].Host.Workers; len(w) != 1 || w[0] != net.JoinHostPort(worker.Addr, strconv.Itoa(workerPort)) {
		t.Fatalf("workers %v", w)
	}
	key := hl[0].Host.APIKey
	auth := host.HostAuth()
	if len(key) < 32 || len(auth) == 0 || auth[len(auth)-1] != "Bearer "+key {
		t.Fatalf("key %q, host saw %q", key, auth)
	}
	for _, s := range c.starts() {
		if s.Mode == "serve" {
			t.Fatalf("a host child ran on the scheduler's machine: %v", s.Argv)
		}
	}
	// The key is never shown.
	if _, b := c.get("/api/status"); strings.Contains(b, key) {
		t.Fatal("the key is in /api/status")
	}
	if _, b := c.get("/running"); strings.Contains(b, key) {
		t.Fatal("the key is in /running")
	}

	if status, body := c.post("/api/unload", `{"model":"hosted"}`); status != 200 {
		t.Fatalf("unload: %d %s", status, body)
	}
	c.waitFor("both launches stopped", 15*time.Second, func() bool {
		for _, a := range agents {
			st := a.LaunchState()
			if st.State != agentproto.StateExited || st.Exit == nil || st.Exit.Reason != agentproto.ExitStopped {
				return false
			}
		}
		return true
	})
	if conn, err := net.DialTimeout("tcp", net.JoinHostPort(host.Addr, strconv.Itoa(host.HostPortNow())), 500*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("the host port is still open after the unload")
	}
}

// TestAgentAutoHostOnNode is the host chosen at load time, end to
// end: auto_host on and a profile that says nothing about its host and has
// no force_nodes, too large for one console, so it is split over both. The
// console whose agent offers host_launch hosts it; the other is its worker;
// nothing is hosted on the scheduler's machine.
func TestAgentAutoHostOnNode(t *testing.T) {
	agentPort, workerPort := freeLoopbackPort(t), freeLoopbackPort(t)
	programs := progtree.Write(t, t.TempDir(), progtree.Tree{Release: agentproto.Release,
		Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b",
		Folders: map[string]map[string][]byte{
			"agent":              {"potluck-agent-linux-amd64": []byte("agent")},
			"linux-amd64-vulkan": {"llama-server": []byte("llama-server"), "rpc-server": []byte("rpc-server")},
		}})
	c := startCluster(t, options{
		ggufModels: true,
		// the projection makes it too large for one console: 20000 MiB of
		// context in all (needs_mib no longer sizes a llama profile), so
		// 10000 + 100 + 128 MiB on each of two consoles; a console with the
		// scheduler's 8 GB card would take about 12000 of it and not fit
		fit:      map[string]string{"split.gguf": "context=20000"},
		defaults: "  membership: agents\n  auto_host: true\n",
		args:     []string{"--programs-dir", programs},
		env: map[string]string{"LLM_SCHEDULER_TEST_AGENT_PORT": strconv.Itoa(agentPort),
			"LLM_SCHEDULER_TEST_WORKER_PORT": strconv.Itoa(workerPort)},
		profiles: `  split:
    model: split.gguf
    ctx: 4096
    needs_mib: 16000
`,
	})
	rpc := agenttest.Install(t, t.TempDir(), "rpc-server")
	var agents []*fakeagent.Agent
	for i, name := range []string{"ps5-a", "ps5-b"} {
		a := &fakeagent.Agent{ID: "02:00:00:00:00:0" + strconv.Itoa(i+1), Name: name, Addr: "127.0.0." + strconv.Itoa(i+2),
			AgentPort: agentPort, WorkerPort: workerPort, Potluck: c.url, RPCServer: rpc, MemAvail: 14000,
			GPUs:    []agentproto.GPU{{Vendor: "amd", Integrated: true}},
			Devices: []agentproto.Device{{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, SharesSystemMemory: true}}}
		if i == 1 { // only ps5-b can host, so the choice is not simply the first node
			a.Capabilities, a.HostPort = []string{agentproto.CapHostLaunch}, fakeagent.AutoPort
		}
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		agents = append(agents, a)
	}
	c.waitFor("both agents in the pool", 10*time.Second, func() bool {
		st := c.jsonGet("/api/status")
		n := 0
		for _, nd := range st["view"].(map[string]any)["nodes"].([]any) {
			if ag, ok := nd.(map[string]any)["agent"].(map[string]any); ok && ag["state"] == "active" && nd.(map[string]any)["free_mib"].(float64) > 0 {
				n++
			}
		}
		return n == 2
	})

	status, body := c.chat("split", false)
	if status != 200 {
		t.Fatalf("chat: %d %s", status, body)
	}
	worker, host := agents[0], agents[1]
	hl, wl := loadLaunches(host), loadLaunches(worker)
	if len(hl) != 1 || hl[0].Role != agentproto.RoleHost || hl[0].Host == nil || len(wl) != 1 || wl[0].Role != agentproto.RoleWorker {
		t.Fatalf("host %+v worker %+v", hl, wl)
	}
	if w := hl[0].Host.Workers; len(w) != 1 || w[0] != net.JoinHostPort(worker.Addr, strconv.Itoa(workerPort)) {
		t.Fatalf("workers %v", w)
	}
	if hl[0].Host.ExpectMiB <= 0 || len(hl[0].Host.TensorSplit) != 2 {
		t.Fatalf("host launch %+v", hl[0].Host)
	}
	for _, s := range c.starts() {
		if s.Mode == "serve" {
			t.Fatalf("a host child ran on the scheduler's machine: %v", s.Argv)
		}
	}
	if status, body := c.post("/api/unload", `{"model":"split"}`); status != 200 {
		t.Fatalf("unload: %d %s", status, body)
	}
	c.waitFor("both launches stopped", 15*time.Second, func() bool {
		for _, a := range agents {
			st := a.LaunchState()
			if st.State != agentproto.StateExited || st.Exit == nil || st.Exit.Reason != agentproto.ExitStopped {
				return false
			}
		}
		return true
	})
}

// TestAgentAutoHostForcedOnNode is the host chosen at load time for a
// forced profile, end to end: auto_host on and a profile forced to two
// consoles with tensor_split 3:1 that says nothing about its host. Both
// agents can host; ps5-b, listed second but holding the smaller share, has
// the most room and hosts, its weight first in the host's split; ps5-a is
// its worker; nothing is hosted on the scheduler's machine.
func TestAgentAutoHostForcedOnNode(t *testing.T) {
	agentPort, workerPort := freeLoopbackPort(t), freeLoopbackPort(t)
	programs := progtree.Write(t, t.TempDir(), progtree.Tree{Release: agentproto.Release,
		Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b",
		Folders: map[string]map[string][]byte{
			"agent":              {"potluck-agent-linux-amd64": []byte("agent")},
			"linux-amd64-vulkan": {"llama-server": []byte("llama-server"), "rpc-server": []byte("rpc-server")},
		}})
	c := startCluster(t, options{
		ggufModels: true,
		// 12000 MiB of context split 3:1 by the projection: ps5-b's share is
		// the smaller one
		fit:      map[string]string{"forced.gguf": "context=12000"},
		defaults: "  membership: agents\n  auto_host: true\n",
		args:     []string{"--programs-dir", programs},
		env: map[string]string{"LLM_SCHEDULER_TEST_AGENT_PORT": strconv.Itoa(agentPort),
			"LLM_SCHEDULER_TEST_WORKER_PORT": strconv.Itoa(workerPort)},
		profiles: `  forced:
    model: forced.gguf
    ctx: 4096
    needs_mib: 12000
    force_nodes: [ps5-a, ps5-b]
    tensor_split: [3, 1]
`,
	})
	rpc := agenttest.Install(t, t.TempDir(), "rpc-server")
	var agents []*fakeagent.Agent
	for i, name := range []string{"ps5-a", "ps5-b"} {
		a := &fakeagent.Agent{ID: "02:00:00:00:00:0" + strconv.Itoa(i+1), Name: name, Addr: "127.0.0." + strconv.Itoa(i+2),
			AgentPort: agentPort, WorkerPort: workerPort, Potluck: c.url, RPCServer: rpc, MemAvail: 14000,
			GPUs:         []agentproto.GPU{{Vendor: "amd", Integrated: true}},
			Devices:      []agentproto.Device{{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, SharesSystemMemory: true}},
			Capabilities: []string{agentproto.CapHostLaunch}, HostPort: fakeagent.AutoPort}
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		agents = append(agents, a)
	}
	c.waitFor("both agents in the pool", 10*time.Second, func() bool {
		st := c.jsonGet("/api/status")
		n := 0
		for _, nd := range st["view"].(map[string]any)["nodes"].([]any) {
			if ag, ok := nd.(map[string]any)["agent"].(map[string]any); ok && ag["state"] == "active" && nd.(map[string]any)["free_mib"].(float64) > 0 {
				n++
			}
		}
		return n == 2
	})

	status, body := c.chat("forced", false)
	if status != 200 {
		t.Fatalf("chat: %d %s", status, body)
	}
	worker, host := agents[0], agents[1]
	hl, wl := loadLaunches(host), loadLaunches(worker)
	if len(hl) != 1 || hl[0].Role != agentproto.RoleHost || hl[0].Host == nil || len(wl) != 1 || wl[0].Role != agentproto.RoleWorker {
		t.Fatalf("host %+v worker %+v", hl, wl)
	}
	if w := hl[0].Host.Workers; len(w) != 1 || w[0] != net.JoinHostPort(worker.Addr, strconv.Itoa(workerPort)) {
		t.Fatalf("workers %v", w)
	}
	if ts := hl[0].Host.TensorSplit; len(ts) != 2 || ts[0] >= ts[1] {
		t.Fatalf("the host's own (smaller) weight first: %v", ts)
	}
	for _, s := range c.starts() {
		if s.Mode == "serve" {
			t.Fatalf("a host child ran on the scheduler's machine: %v", s.Argv)
		}
	}
	if status, body := c.post("/api/unload", `{"model":"forced"}`); status != 200 {
		t.Fatalf("unload: %d %s", status, body)
	}
	c.waitFor("both launches stopped", 15*time.Second, func() bool {
		for _, a := range agents {
			st := a.LaunchState()
			if st.State != agentproto.StateExited || st.Exit == nil || st.Exit.Reason != agentproto.ExitStopped {
				return false
			}
		}
		return true
	})
}
