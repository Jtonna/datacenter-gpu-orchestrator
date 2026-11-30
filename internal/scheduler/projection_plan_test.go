package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
)

// The plan says whether the rows are projected and, when not, why; a
// projected row shows the figures it is built from.
func TestProjectionPlan_StatesAndRows(t *testing.T) {
	h := loopTight(t)
	rep := h.c.dryPlan("loop")
	if rep.Memory.Projection == nil || rep.Memory.Projection.State != ProjectionNotRun ||
		!strings.Contains(rep.Memory.Projection.Reason, "This plan does not run it: the first request for the profile runs it") ||
		!strings.Contains(rep.Memory.Projection.Reason, "once every node of the set is free") ||
		!strings.Contains(rep.Memory.Projection.Reason, "cannot be known until it has run") {
		t.Fatalf("before: %+v", rep.Memory.Projection)
	}
	h.c.putProjection(h.keyedRow("loop", loopFits))
	rep = h.c.dryPlan("loop")
	pp, b := rep.Memory.Projection, rep.Memory.Nodes[1]
	if pp.State != ProjectionUsed || pp.LlamaBuild != projBuild || pp.HostModelMiB != 303 || pp.MeasuredAt.IsZero() {
		t.Fatalf("used: %+v", pp)
	}
	if b.ProjectedModelMiB != 10000 || b.ProjectedContextMiB != 1051 || b.ProjectedComputeMiB != 203 || b.RuntimeMiB != 600 ||
		b.RuntimeSource != RuntimeFromSetting || b.DeviceOverheadMiB != 0 {
		t.Fatalf("row b %+v", b)
	}
	if !strings.HasPrefix(rep.Memory.Note, "weights are the model buffer llama.cpp projects") {
		t.Fatalf("note %q", rep.Memory.Note)
	}
	// a failure is said
	h2 := loopTight(t)
	h2.request("loop")
	ef := h2.lastProject()
	h2.step(evProjected{job: ef.job, err: &fitParamsErr{"exit status 1"}})
	if pp := h2.c.dryPlan("loop").Memory.Projection; pp.State != ProjectionFailed || !strings.Contains(pp.Reason, "exit status 1") {
		t.Fatalf("failed: %+v", pp)
	}
}

type fitParamsErr struct{ s string }

func (e *fitParamsErr) Error() string { return e.s }

// Out of scope placements say why in the plan (decision 6 for a host on a
// node), and the setting off leaves the section out.
func TestProjectionPlan_OutOfScopeAndOff(t *testing.T) {
	h := loopTight(t)
	h.cfg.Profiles["loop"].Host = core.HostNode
	pp := h.c.dryPlan("loop").Memory.Projection
	if pp == nil || pp.State != ProjectionNone || !strings.Contains(pp.Reason, "node") {
		t.Fatalf("host on a node: %+v", pp)
	}
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff
	if pp := h.c.dryPlan("loop").Memory.Projection; pp != nil {
		t.Fatalf("off: %+v", pp)
	}
	if d := h.c.needsProjection(); d != nil {
		t.Fatalf("needs with the setting off: %+v", d)
	}
}

// GET /api/needs' projection part lists the kept rows and residuals.
func TestProjectionPlan_NeedsRows(t *testing.T) {
	h := loopTight(t)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.c.proj.residuals = map[residKey]*hostOH{{"b", projBuild}: {HostOverhead: needstore.Residual{Node: "b", LlamaBuild: projBuild, MiB: 188}}}
	d := h.c.needsProjection()
	if d == nil || len(d.Projections) != 1 || len(d.Residuals) != 1 || !d.Projections[0].Trusted || !d.Residuals[0].InUse ||
		len(d.Projections[0].Devices) != 2 || d.Projections[0].Devices[1].ModelMiB != 10000 || d.ToolProblem != "" {
		t.Fatalf("%+v", d)
	}
}

// A refusal on a projected row names the projected parts, as the plan does,
// not "weights + context" with the compute buffer and the runtime lumped
// into the context; other rows keep today's words.
func TestProjectionRefusalWords(t *testing.T) {
	r := PlanMemoryNode{Basis: BasisProjected, WeightsMiB: 10000, ContextMiB: 1364, FillReserveMiB: 256,
		ProjectedModelMiB: 10000, ProjectedContextMiB: 560, ProjectedComputeMiB: 204, RuntimeMiB: 600, RuntimeSource: RuntimeFromSetting}
	if got, want := takeWords(r), "projected model 10000 + context 560 + compute 204 + runtime 600 (device_overhead_mib) + fill reserve 256"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	r.ContextMiB = 1500 // raised to a measured need
	if got := takeWords(r); !strings.Contains(got, ", raised to 11500 + fill reserve 256") {
		t.Fatalf("raised: %q", got)
	}
	e := PlanMemoryNode{Basis: BasisEstimated, WeightsMiB: 10000, ContextMiB: 1364, FillReserveMiB: 256}
	if got := takeWords(e); got != "weights 10000 + context 1364 + fill reserve 256" {
		t.Fatalf("estimated: %q", got)
	}
}
