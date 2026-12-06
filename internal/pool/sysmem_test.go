package pool

import (
	"strconv"
	"testing"
	"time"
)

// A discrete-GPU node (no shared memory) still reports MemAvailableMiB
// and MemAvailableAvgMiB from its heartbeat. Before the fix they were
// zero because they lived inside the shared-memory if-block.
func TestDiscreteGpuNodeReportsMemAvailable(t *testing.T) {
	r := newRig(t)
	const id = "02:00:00:00:00:70"
	r.p.Register(regReq(id))
	b := `{"agent_start_id":"s1","seq":1,"programs_ready":true,"model_source":{"kind":"share","reachable":true},` +
		`"mem_available_mib":45000,"devices":[{"name":"CUDA0","backend":"cuda","total_mib":16000,"free_mib":15000}]}`
	if res := r.p.Heartbeat(id, []byte(b)); res.Status != 200 {
		t.Fatalf("heartbeat %+v", res)
	}
	n, ok := r.node(id)
	if !ok {
		t.Fatal("node not found")
	}
	if n.MemAvailableMiB != 45000 {
		t.Fatalf("MemAvailableMiB %d, want 45000", n.MemAvailableMiB)
	}
	// SharedMemory must be false (discrete GPU, no shared tier)
	if n.SharedMemory {
		t.Fatalf("SharedMemory true, want false for dGPU")
	}
	// FreeMiB is the device free (15000), not the usable clamp
	if n.FreeMiB != 15000 {
		t.Fatalf("FreeMiB %d, want 15000", n.FreeMiB)
	}
}

// MemAvailableAvgMiB is set from the average window even for a
// discrete-GPU node.
func TestDiscreteGpuNodeMemAvailableAvg(t *testing.T) {
	r := newRig(t)
	r.cfg.Defaults.FreeAverageWindow = 30 * time.Second
	const id = "02:00:00:00:00:71"
	r.p.Register(regReq(id))
	hb := func(avail int) {
		b := `{"agent_start_id":"s1","seq":1,"programs_ready":true,"model_source":{"kind":"share","reachable":true},` +
			`"mem_available_mib":` + strconv.Itoa(avail) + `,` +
			`"devices":[{"name":"CUDA0","backend":"cuda","total_mib":16000,"free_mib":15000}]}`
		if res := r.p.Heartbeat(id, []byte(b)); res.Status != 200 {
			t.Fatalf("heartbeat %+v", res)
		}
	}
	hb(40000)
	r.clk.advance(1 * time.Second)
	hb(50000)
	n, ok := r.node(id)
	if !ok {
		t.Fatal("node not found")
	}
	if !n.MemAvailableAvgKnown {
		t.Fatal("MemAvailableAvgKnown false, want true")
	}
	// Average of 40000 and 50000 = 45000
	if n.MemAvailableAvgMiB != 45000 {
		t.Fatalf("MemAvailableAvgMiB %d, want 45000", n.MemAvailableAvgMiB)
	}
	// FreeAvgMiB is the device average (both 15000), still set
	if !n.FreeAvgKnown || n.FreeAvgMiB != 15000 {
		t.Fatalf("FreeAvgMiB %d known %v, want 15000 true", n.FreeAvgMiB, n.FreeAvgKnown)
	}
}

// A node carries its machine's system memory from the registration
// (mem_total_mib), for the reload-from-cache figure; 0 when not sent.
func TestNodeCarriesSystemMemory(t *testing.T) {
	r := newRig(t)
	req := regReq("02:00:00:00:00:70")
	req.MemTotalMiB = 15000
	r.p.Register(req)
	r.p.Heartbeat("02:00:00:00:00:70", hbBody("s1", "", true, "true"))
	if n, ok := r.node("02:00:00:00:00:70"); !ok || n.SystemMiB != 15000 {
		t.Fatalf("node %+v, want system memory 15000 MiB", n)
	}
	r.p.Register(regReq("02:00:00:00:00:71"))
	r.p.Heartbeat("02:00:00:00:00:71", hbBody("s1", "", true, "true"))
	if n, ok := r.node("02:00:00:00:00:71"); !ok || n.SystemMiB != 0 {
		t.Fatalf("node %+v, want system memory unknown", n)
	}
}
