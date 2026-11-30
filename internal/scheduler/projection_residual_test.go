package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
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
