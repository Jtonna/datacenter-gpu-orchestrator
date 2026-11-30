package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fitparams"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
)

// projectedDevHarness is devHarness with profile e split 1:1, the setting
// forced and a projection kept for e: 2000 model + 300 context + 200
// compute on each node, 96 MiB of the 4096 MiB file on the host.
func projectedDevHarness(t *testing.T) *harness {
	t.Helper()
	h := devHarness(t)
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionForced
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", "aaaaaaa1"
	h.cfg.Profiles["e"].TensorSplit = []int{1, 1}
	p, pl := h.cfg.Profiles["e"], h.forcedPlacement("e")
	in, err := h.c.projectionInput(p, pl, 1<<32)
	if err != nil {
		t.Fatal(err)
	}
	fig := needstore.ProjectionFigures{ModelMiB: 2000, ContextMiB: 300, ComputeMiB: 200}
	h.c.putProjection(&projRow{Projection: needstore.Projection{Key: in.key, Shape: in.shape, Doc: needstore.ProjectionDoc{
		Schema: needstore.ProjectionSchema, Key: in.keyDoc, Profile: "e", Argv: in.stored,
		Devices: []needstore.ProjectionDevice{{Name: in.devices[0], Node: "a", ProjectionFigures: fig}, {Name: in.devices[1], Node: "b", ProjectionFigures: fig}},
		Host:    needstore.ProjectionFigures{ModelMiB: 96}, LlamaBuild: "aaaaaaa1", ModelBytes: 1 << 32, MeasuredAt: t0}}})
	h.viewChanged()
	return h
}

// A load planned with a projection gives a runtime residual on every worker,
// per node and llama build, and no per-device overhead reading:
// R = given up - projected (2500), never below the log's part (4350 - 2500).
func TestProjectionResidual_ReadInPlaceOfTheDeviceOverhead(t *testing.T) {
	h := projectedDevHarness(t)
	st := openNeedStore(t)
	h.c.persist = true
	e := h.cfg.Profiles["e"]
	twoConsoleLoad(h, 4600, 4300)
	if h.inst("e").proj == nil {
		t.Fatal("the load did not keep its projected figures")
	}
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if _, ok := devRow(h, shapeOf(e), "a", 2); ok {
		t.Fatal("a per-device overhead was read from a projected load")
	}
	a, b := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}], h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]
	if a == nil || b == nil || a.MiB != 2100 || b.MiB != 1850 || a.LogHostMiB != 1850 {
		t.Fatalf("a %+v b %+v", a, b)
	}
	// the next projected plan adds the residual, not device_overhead_mib
	if mib, src := h.c.runtimeOn("a"); mib != 2100 || src != RuntimeMeasured {
		t.Fatalf("runtime %d %s", mib, src)
	}
	flushNeeds(h, st)
	rows, err := st.AllResidual()
	if err != nil || len(rows) != 2 || rows[0].LlamaBuild != "aaaaaaa1" {
		t.Fatalf("stored %+v %v", rows, err)
	}
	// keep the higher
	h.c.addResidual(h.inst("e"), deviceReading{id: "a", mib: 900})
	if h.c.proj.residuals[residKey{"a", "aaaaaaa1"}].MiB != 2100 {
		t.Fatal("a lower reading lowered the figure at once")
	}
}

// Without the projection (setting off) the same load reads D as today.
func TestProjectionResidual_SettingOffReadsTheDeviceOverhead(t *testing.T) {
	h := projectedDevHarness(t)
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff
	e := h.cfg.Profiles["e"]
	twoConsoleLoad(h, 4600, 4300)
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if _, ok := devRow(h, shapeOf(e), "a", 2); !ok {
		t.Fatal("no per-device overhead read with the setting off")
	}
	if len(h.c.proj.residuals) != 0 || h.inst("e").proj != nil {
		t.Fatal("a residual with the setting off")
	}
}

// A residual reading never goes below 0 and an absurd one is not used.
func TestProjectionResidual_Bounds(t *testing.T) {
	h := projectedDevHarness(t)
	twoConsoleLoad(h, 1000, 1000) // gave up less than projected: R would be negative
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if a := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}]; a == nil || a.MiB != 1850 {
		t.Fatalf("a %+v: want the log's part", a)
	}
	h.c.addResidual(h.inst("e"), deviceReading{id: core.NodeID("b"), mib: needstore.MaxResidualMiB + 1})
	if b := h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]; b.MiB > needstore.MaxResidualMiB {
		t.Fatalf("absurd reading used: %+v", b)
	}
}

// The first projected load follows its pass at once, on the nodes the pass
// just released. Once the pass's launches are seen ended (and two readings
// since), the free figures the load starts from are a trusted base: a ready
// load gives a residual one average window later (a real-cluster run
// recorded none: the pass's release made every base "unsettled").
func TestProjectionResidual_FirstLoadAfterItsPass(t *testing.T) {
	h := devHarness(t)
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionForced
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", "aaaaaaa1"
	h.cfg.Profiles["e"].TensorSplit = []int{1, 1}
	h.viewChanged()
	w := h.request("e")
	ef := h.lastProject()
	fig := [3]int{2000, 300, 200}
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: fitPrint(h.passDevices(ef), [][3]int{fig, fig}, [3]int{96, 0, 0})}})
	h.advance(time.Second)
	if len(h.wlaunches) != 0 {
		t.Fatal("the load was sent before the pass's launches were seen ended")
	}
	h.passStopSeen()
	if len(h.wlaunches) != 1 {
		t.Fatalf("%d load launches after the pass's stop was seen", len(h.wlaunches))
	}
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: WorkerResult{LaunchIDs: map[core.NodeID]string{}}})
	in := h.inst("e")
	if in.proj == nil || in.baseUnsettled["a"] || in.baseUnsettled["b"] {
		t.Fatalf("proj %v unsettled %v", in.proj, in.baseUnsettled)
	}
	in.peerSent = map[string]int64{addrA: 3600 << 20, addrB: 3600 << 20}
	in.sentBytes = 2 * 3600 << 20
	setLoad(h, "e", rpcDev(addrA, 3600, 400, 350), rpcDev(addrB, 3600, 400, 350))
	h.healthy("e")
	h.release(h.granted(w))
	for id, used := range map[core.NodeID]int{"a": 4600, "b": 4300} {
		h.view.modify(id, func(n *core.Node) { n.FreeMiB -= used; n.FreeAvgMiB, n.FreeAvgKnown = n.FreeMiB, true })
	}
	h.viewChanged()
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	a, b := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}], h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]
	if a == nil || b == nil || a.MiB != 2100 || b.MiB != 1850 {
		t.Fatalf("a %+v b %+v", a, b)
	}
	if mib, src := h.c.runtimeOn("a"); mib != 2100 || src != RuntimeMeasured {
		t.Fatalf("runtime %d %s", mib, src)
	}
}
