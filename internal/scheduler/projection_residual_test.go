package scheduler

import (
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// projectedDevHarness is devHarness with profile e split 1:1, the setting
// forced and a projection kept for e: 2000 model + 300 context + 200
// compute on each node, 96 MiB of the 4096 MiB file on the host.
func projectedDevHarness(t *testing.T) *harness {
	t.Helper()
	return projectedDevHarnessWith(t, false)
}

// projectedDevHarnessWith is projectedDevHarness; fileLoad: worker_model_dir
// is on (the workers read their share from their own model directory; it is
// part of the projection's key).
func projectedDevHarnessWith(t *testing.T, fileLoad bool) *harness {
	t.Helper()
	h := devHarness(t)
	h.cfg.Defaults.WorkerModelDir = fileLoad
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionForced
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", "aaaaaaa1"
	h.c.proj.oracle = nil // these tests make their projections
	h.cfg.Defaults.DeviceOverheadMiB = 600
	h.cfg.Profiles["e"].TensorSplit = []int{1, 1}
	p, pl := h.cfg.Profiles["e"], h.forcedPlacement("e")
	in, err := h.c.projectionInput(p, pl, 1<<32)
	if err != nil {
		t.Fatal(err)
	}
	fig := needstore.ProjectionFigures{ModelMiB: 2000, ContextMiB: 400, ComputeMiB: 1800}
	h.c.putProjection(&projRow{Projection: needstore.Projection{Key: in.key, Shape: in.shape, Doc: needstore.ProjectionDoc{
		Schema: needstore.ProjectionSchema, Key: in.keyDoc, Profile: "e", Argv: in.stored,
		Devices: []needstore.ProjectionDevice{{Name: in.devices[0], Kind: in.kinds[0], Node: "a", ProjectionFigures: fig}, {Name: in.devices[1], Kind: in.kinds[1], Node: "b", ProjectionFigures: fig}},
		Host:    needstore.ProjectionFigures{ModelMiB: 96}, LlamaBuild: "aaaaaaa1", ModelBytes: 1 << 32, MeasuredAt: t0}}})
	availReported(h)
	return h
}

// availReported: the consoles report MemAvailable (15000 MiB, the average
// the same), as agents do; the residual is read on it.
func availReported(h *harness) {
	for _, id := range []core.NodeID{"a", "b"} {
		h.view.modify(id, func(n *core.Node) {
			n.MemAvailableMiB, n.MemAvailableAvgMiB, n.MemAvailableAvgKnown = 15000, 15000, true
		})
	}
	h.viewChanged()
}

// availDrops: the consoles' MemAvailable (and its average) fall by what each
// gave up (a load on shared memory takes it from MemAvailable).
func availDrops(h *harness, used map[core.NodeID]int) {
	for id, u := range used {
		h.view.modify(id, func(n *core.Node) { n.MemAvailableMiB -= u; n.MemAvailableAvgMiB = n.MemAvailableMiB })
	}
	h.viewChanged()
}

// projectedLoad loads e on a and b with no bytes measured on the wire
// (workers that read their share from their own model directory), the
// log putting log MiB on each (none when 0), and the nodes giving up used
// MiB of MemAvailable; the device free figure does not move (read only
// before the launch, as an integrated device's is).
func projectedLoad(h *harness, log float64, used map[core.NodeID]int) {
	h.t.Helper()
	if !h.cfg.Defaults.WorkerModelDir {
		h.t.Fatalf("projectedLoad needs worker_model_dir on (projectedDevHarnessWith)")
	}
	w := h.request("e")
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: WorkerResult{LaunchIDs: map[core.NodeID]string{}}})
	in := h.inst("e")
	in.peerSent, in.sentBytes = map[string]int64{}, 0
	if log > 0 {
		setLoad(h, "e", rpcDev(addrA, log, 0, 0), rpcDev(addrB, log, 0, 0))
	}
	h.healthy("e")
	h.release(h.granted(w))
	for _, id := range []core.NodeID{"a", "b"} {
		h.view.modify(id, func(n *core.Node) { n.FreeAvgMiB, n.FreeAvgKnown = n.FreeMiB, true })
	}
	availDrops(h, used)
}

// A load planned with a projection gives a runtime residual on every worker,
// per node and llama build, and no per-device overhead reading:
// R = given up - projected (4200), never below the log's part (4350 - 4200).
func TestProjectionResidual_ReadInPlaceOfTheDeviceOverhead(t *testing.T) {
	h := projectedDevHarness(t)
	st := openNeedStore(t)
	h.c.persist = true
	twoConsoleLoad(h, 4600, 4300)
	availDrops(h, map[core.NodeID]int{"a": 4600, "b": 4300})
	if h.inst("e").proj == nil {
		t.Fatal("the load did not keep its projected figures")
	}
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	a, b := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}], h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]
	if a == nil || b == nil || a.MiB != 400 || b.MiB != 150 || a.LogHostMiB != 150 {
		t.Fatalf("a %+v b %+v", a, b)
	}
	// the next projected plan adds the residual, not device_overhead_mib
	if mib, src := h.c.runtimeOn("a"); mib != 400 || src != RuntimeMeasured {
		t.Fatalf("runtime %d %s", mib, src)
	}
	flushNeeds(h, st)
	rows, err := st.AllResidual()
	if err != nil || len(rows) != 2 || rows[0].LlamaBuild != "aaaaaaa1" {
		t.Fatalf("stored %+v %v", rows, err)
	}
	// keep the higher
	h.c.addResidual(h.inst("e"), deviceReading{id: "a", mib: 100})
	if h.c.proj.residuals[residKey{"a", "aaaaaaa1"}].MiB != 400 {
		t.Fatal("a lower reading lowered the figure at once")
	}
}

// A residual reading never goes below 0 and an absurd one is not used.
func TestProjectionResidual_Bounds(t *testing.T) {
	h := projectedDevHarness(t)
	twoConsoleLoad(h, 1000, 1000) // gave up less than projected: R would be negative
	availDrops(h, map[core.NodeID]int{"a": 1000, "b": 1000})
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if a := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}]; a == nil || a.MiB != 150 {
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
	h.c.proj.oracle = nil // these tests make their projections
	h.cfg.Defaults.DeviceOverheadMiB = 600
	h.cfg.Profiles["e"].TensorSplit = []int{1, 1}
	availReported(h)
	w := h.request("e")
	ef := h.lastProject()
	fig := [3]int{2000, 400, 1800}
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
	availDrops(h, map[core.NodeID]int{"a": 4600, "b": 4300})
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	a, b := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}], h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]
	if a == nil || b == nil || a.MiB != 400 || b.MiB != 150 {
		t.Fatalf("a %+v b %+v", a, b)
	}
	if mib, src := h.c.runtimeOn("a"); mib != 400 || src != RuntimeMeasured {
		t.Fatalf("runtime %d %s", mib, src)
	}
}

// worker_model_dir on: the workers read their share from their own model
// directory, so almost nothing crosses the wire, and the load log is not
// needed. The residual is what the node gave up on MemAvailable (the page
// cache the read leaves behind counts as available, so it does not inflate
// it) less the projected model + context + compute (4200).
func TestProjectionResidual_FileLoadWorkersWithoutWireBytes(t *testing.T) {
	h := projectedDevHarnessWith(t, true)
	projectedLoad(h, 0, map[core.NodeID]int{"a": 4390, "b": 4300})
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	a, b := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}], h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]
	if a == nil || b == nil || a.MiB != 190 || b.MiB != 100 || a.Cause != needstore.CauseLoad {
		t.Fatalf("a %+v b %+v", a, b)
	}
	if mib, src := h.c.runtimeOn("a"); mib != 190 || src != RuntimeMeasured {
		t.Fatalf("runtime %d %s", mib, src)
	}
}

// A reading above needstore.MaxResidualMiB (1536) is not the runtime: it is
// discarded, and a borrows b's figure (same device kind) instead.
func TestProjectionResidual_AboveTheBoundIsDiscarded(t *testing.T) {
	h := projectedDevHarnessWith(t, true)
	projectedLoad(h, 0, map[core.NodeID]int{"a": 4200 + needstore.MaxResidualMiB + 1, "b": 4400})
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if a := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}]; a != nil {
		t.Fatalf("a reading above the bound was kept: %+v", a)
	}
	if b := h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]; b == nil || b.MiB != 200 {
		t.Fatalf("b %+v", b)
	}
	if mib, src := h.c.runtimeOn("a"); mib != 200 || src != RuntimeSameKind {
		t.Fatalf("runtime on a %d %s, want b's 200 (same kind)", mib, src)
	}
}

// The runtime in force: the node's figure for the build in use, else its
// highest on any build, else the highest of its device kind on any build,
// else device_overhead_mib. Wiping every figure leaves the setting.
func TestProjectionResidual_RuntimeFallbackChain(t *testing.T) {
	h := projectedDevHarnessWith(t, true)
	if mib, src := h.c.runtimeOn("a"); mib != h.cfg.Defaults.DeviceOverheadMiB || src != RuntimeFromSetting {
		t.Fatalf("nothing measured: %d %s", mib, src)
	}
	h.c.proj.residuals = map[residKey]*hostOH{}
	h.c.proj.residuals[residKey{"b", "oldbuild"}] = &hostOH{HostOverhead: needstore.HostOverhead{MiB: 150}}
	h.c.proj.residuals[residKey{"b", "olderbuild"}] = &hostOH{HostOverhead: needstore.HostOverhead{MiB: 210}}
	if mib, src := h.c.runtimeOn("a"); mib != 210 || src != RuntimeSameKind {
		t.Fatalf("same kind: %d %s", mib, src)
	}
	if mib, src := h.c.runtimeOn("b"); mib != 210 || src != RuntimeOtherBuild {
		t.Fatalf("own, other build: %d %s", mib, src)
	}
	h.c.proj.residuals[residKey{"a", "oldbuild"}] = &hostOH{HostOverhead: needstore.HostOverhead{MiB: 90}}
	if mib, src := h.c.runtimeOn("a"); mib != 90 || src != RuntimeOtherBuild {
		t.Fatalf("own beats kind: %d %s", mib, src)
	}
	h.c.proj.residuals[residKey{"a", h.c.llamaBuild}] = &hostOH{HostOverhead: needstore.HostOverhead{MiB: 40}}
	if mib, src := h.c.runtimeOn("a"); mib != 40 || src != RuntimeMeasured {
		t.Fatalf("this build: %d %s", mib, src)
	}
}

// A node that gave up less than projected gives a residual of 0, stored and
// shown as floored (cause load_floored), never a negative one. A figure that
// did not follow the load at all (less than half the projection) gives no
// reading.
func TestProjectionResidual_FlooredAtZero(t *testing.T) {
	h := projectedDevHarnessWith(t, true)
	st := openNeedStore(t)
	h.c.persist = true
	projectedLoad(h, 2400, map[core.NodeID]int{"a": 4100, "b": 800}) // the log's 2400 is below 4200 too
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	a := h.c.proj.residuals[residKey{"a", "aaaaaaa1"}]
	if a == nil || a.MiB != 0 || a.Cause != needstore.CauseLoadFloored {
		t.Fatalf("a %+v", a)
	}
	if b := h.c.proj.residuals[residKey{"b", "aaaaaaa1"}]; b != nil {
		t.Fatalf("b's figure did not follow the load, yet a reading was kept: %+v", b)
	}
	flushNeeds(h, st)
	rows, err := st.AllResidual()
	if err != nil || len(rows) != 1 || rows[0].MiB != 0 || rows[0].Cause != needstore.CauseLoadFloored {
		t.Fatalf("stored %+v %v", rows, err)
	}
	if rs := h.c.residualRows(); len(rs) != 1 || rs[0].Cause != needstore.CauseLoadFloored {
		t.Fatalf("rows %+v", rs)
	}
}

// devHarness: two consoles a and b (15000 free, headroom 1000); profile e,
// an estimate of 8000 MiB with a 100 MiB compute buffer per device, forced
// on both and hosted on the scheduler's machine (a and b are workers);
// profile e1 has e's shape forced on a alone.
func devHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000))
	h.cfg.Defaults.Membership = "agents"
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.c.agents = true
	h.c.llamaBuild, h.c.servedBuild = "aaaaaaa1", "aaaaaaa1"
	e := h.llama("e", 0, func(p *core.Profile) { p.ForceNodes, p.TTL, p.LoadTimeout = []string{"a", "b"}, ptrDur(0), time.Hour })
	h.llama("e1", 0, func(p *core.Profile) {
		p.ForceNodes, p.TTL, p.Model, p.LoadTimeout = []string{"a"}, ptrDur(0), e.Model, time.Hour
	})
	est := NeedInfo{Need: placer.Estimated(8000), FileBytes: 1 << 32, DeviceMiB: 100}
	h.needs["e"], h.needs["e1"] = est, est
	h.viewChanged()
	return h
}

// twoConsoleLoad loads e on a and b; the log puts 4350 MiB on each, and the
// nodes give up usedA and usedB (their averages follow at once).
func twoConsoleLoad(h *harness, usedA, usedB int) {
	h.t.Helper()
	loadOnTwo(h, usedA, usedB, 3600<<20, 3600<<20) // a cold load: the weights crossed the wire
}

// loadOnTwo is twoConsoleLoad with the bytes the host sent to a and b
// (measured on the wire).
func loadOnTwo(h *harness, usedA, usedB int, sentA, sentB int64) {
	h.t.Helper()
	w := h.request("e")
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: WorkerResult{LaunchIDs: map[core.NodeID]string{}}})
	in := h.inst("e") // its load has begun: the bytes the log progress would report
	in.peerSent = map[string]int64{addrA: sentA, addrB: sentB}
	in.sentBytes = sentA + sentB
	setLoad(h, "e", rpcDev(addrA, 3600, 400, 350), rpcDev(addrB, 3600, 400, 350))
	h.healthy("e")
	h.release(h.granted(w))
	for id, used := range map[core.NodeID]int{"a": usedA, "b": usedB} {
		h.view.modify(id, func(n *core.Node) { n.FreeMiB -= used; n.FreeAvgMiB, n.FreeAvgKnown = n.FreeMiB, true })
	}
	h.viewChanged()
}

// A worker node a load left just before this one started gives no reading
// (its base may still show that load), and it is said: a history record
// with the figure in force, not silence (place-diag's unsettled-base miss).
func TestProjectionResidual_UnsettledBaseIsSaid(t *testing.T) {
	h := projectedDevHarnessWith(t, true)
	w := h.request("e")
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: WorkerResult{LaunchIDs: map[core.NodeID]string{}}})
	in := h.inst("e")
	in.baseUnsettled["a"] = true
	in.peerSent, in.sentBytes = map[string]int64{}, 0
	h.healthy("e")
	h.release(h.granted(w))
	for _, id := range []core.NodeID{"a", "b"} {
		h.view.modify(id, func(n *core.Node) { n.FreeAvgMiB, n.FreeAvgKnown = n.FreeMiB, true })
	}
	availDrops(h, map[core.NodeID]int{"a": 4390, "b": 4300})
	h.advance(h.cfg.Defaults.FreeAverageWindow + time.Second)
	if h.c.proj.residuals[residKey{"a", "aaaaaaa1"}] != nil || h.c.proj.residuals[residKey{"b", "aaaaaaa1"}] == nil {
		t.Fatalf("residuals %+v", h.c.proj.residuals)
	}
	said := false
	for _, ev := range h.histTypes(history.TLearnedNeed) {
		if strings.Contains(ev.Summary, "No device runtime reading on") && strings.Contains(ev.Summary, "free_average_window") {
			said = true
		}
	}
	if !said {
		t.Fatalf("no record of the skipped reading: %+v", h.histTypes(history.TLearnedNeed))
	}
}
