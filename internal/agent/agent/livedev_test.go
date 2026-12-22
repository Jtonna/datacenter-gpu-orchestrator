package agent

import (
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
)

// A discrete Nvidia device's free figure follows nvidia-smi (the exporter)
// at every heartbeat, idle or loaded, instead of the --list-devices read
// taken after the last launch; anything else keeps the list's figure.
func TestLiveDeviceFigures(t *testing.T) {
	age := int64(1500)
	idx0, idx1 := 0, 1
	const mib = 1 << 20
	st := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs: []agentproto.GPUStat{
			{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 5000 * mib, MemSource: agentproto.MemSourceNvidiaSMI},
			{ID: "nvidia:b", Vendor: "nvidia", Index: &idx1, MemTotalBytes: 8192 * mib, MemUsedBytes: 100 * mib, MemSource: agentproto.MemSourceNvidiaSMI},
		},
	}
	devs := []agentproto.Device{
		{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 7679, ReadAgeS: 871},
		{Name: "CUDA1", Backend: "cuda", TotalMiB: 8192, FreeMiB: 7679, ReadAgeS: 871, SharesSystemMemory: true}, // held to MemAvailable: as listed
		{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, ReadAgeS: 871},
	}
	got := liveDevices(devs, st)
	if got[0].FreeMiB != 8192-5000 || got[0].ReadAgeS != 1.5 {
		t.Fatalf("CUDA0 %+v", got[0])
	}
	if got[1].FreeMiB != 7679 || got[2].FreeMiB != 14000 || got[2].ReadAgeS != 871 {
		t.Fatalf("others changed: %+v", got)
	}
	if devs[0].FreeMiB != 7679 {
		t.Fatal("the input was changed")
	}
	// No live source (exporter down or stale): the list's figure stays.
	st.Sources[agentproto.SourceNvidia] = agentproto.Source{Status: "absent"}
	if got := liveDevices(devs, st); got[0].FreeMiB != 7679 || got[0].ReadAgeS != 871 {
		t.Fatalf("%+v", got[0])
	}
}

// Reserved memory left out: 8192 - 5000 - 300 = 2892 MiB.
func TestLiveDeviceReservedLeftOut(t *testing.T) {
	age := int64(1500)
	idx0 := 0
	const mib = 1 << 20
	r := int64(300 * mib)
	st := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 5000 * mib, MemSource: agentproto.MemSourceNvidiaSMI, MemReservedBytes: &r}},
	}
	devs := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 0}}
	got := liveDevices(devs, st)
	if got[0].TotalMiB != 8192 || got[0].FreeMiB != 2892 {
		t.Fatalf("CUDA0 %+v", got[0])
	}
}

// Reserved nil: free = total - used, as before.
func TestLiveDeviceNoReservedAsBefore(t *testing.T) {
	age := int64(1500)
	idx0 := 0
	const mib = 1 << 20
	st := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 5000 * mib, MemSource: agentproto.MemSourceNvidiaSMI}},
	}
	devs := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 0}}
	got := liveDevices(devs, st)
	if got[0].FreeMiB != 8192-5000 {
		t.Fatalf("FreeMiB %d", got[0].FreeMiB)
	}
}

// Reserved above free clamps to zero.
func TestLiveDeviceReservedAboveFreeIsZero(t *testing.T) {
	age := int64(1500)
	idx0 := 0
	const mib = 1 << 20
	r := int64(400 * mib)
	st := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 8000 * mib, MemSource: agentproto.MemSourceNvidiaSMI, MemReservedBytes: &r}},
	}
	devs := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 0}}
	got := liveDevices(devs, st)
	if got[0].FreeMiB != 0 {
		t.Fatalf("FreeMiB %d", got[0].FreeMiB)
	}
}

// Reserved still clamped to listed TotalMiB.
func TestLiveDeviceReservedStillClampedToListedTotal(t *testing.T) {
	age := int64(1500)
	idx0 := 0
	const mib = 1 << 20
	r := int64(100 * mib)
	st := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 2 * mib, MemSource: agentproto.MemSourceNvidiaSMI, MemReservedBytes: &r}},
	}
	devs := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 7900, FreeMiB: 0}}
	got := liveDevices(devs, st)
	if got[0].FreeMiB != 7900 {
		t.Fatalf("FreeMiB %d", got[0].FreeMiB)
	}
}

// Reserved ignored for non-CUDA, Vulkan, and CUDA when source not ok.
func TestLiveDeviceReservedIgnoredElsewhere(t *testing.T) {
	age := int64(1500)
	idx0 := 0
	const mib = 1 << 20
	r := int64(100 * mib)
	// SharesSystemMemory device: kept to list.
	st1 := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: agentproto.SourceOK, AgeMS: &age}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 100 * mib, MemSource: agentproto.MemSourceNvidiaSMI, MemReservedBytes: &r}},
	}
	devs1 := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 7679, SharesSystemMemory: true}}
	got1 := liveDevices(devs1, st1)
	if got1[0].FreeMiB != 7679 {
		t.Fatalf("SharesSystemMemory FreeMiB %d", got1[0].FreeMiB)
	}
	// Vulkan device: kept to list.
	devs2 := []agentproto.Device{{Name: "Vulkan0", Backend: "vulkan", TotalMiB: 14336, FreeMiB: 14000, ReadAgeS: 871}}
	got2 := liveDevices(devs2, st1)
	if got2[0].FreeMiB != 14000 || got2[0].ReadAgeS != 871 {
		t.Fatalf("Vulkan %+v", got2[0])
	}
	// CUDA device when nvidia source not ok: kept to list.
	st3 := agentproto.Stats{
		Sources: map[string]agentproto.Source{agentproto.SourceNvidia: {Status: "absent", AgeMS: nil}},
		GPUs:    []agentproto.GPUStat{{ID: "nvidia:a", Vendor: "nvidia", Index: &idx0, MemTotalBytes: 8192 * mib, MemUsedBytes: 100 * mib, MemSource: agentproto.MemSourceNvidiaSMI, MemReservedBytes: &r}},
	}
	devs3 := []agentproto.Device{{Name: "CUDA0", Backend: "cuda", TotalMiB: 8192, FreeMiB: 7679, ReadAgeS: 871}}
	got3 := liveDevices(devs3, st3)
	if got3[0].FreeMiB != 7679 || got3[0].ReadAgeS != 871 {
		t.Fatalf("CUDA source-not-ok %+v", got3[0])
	}
}
