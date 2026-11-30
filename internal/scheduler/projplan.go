package scheduler

import (
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
)

// planProjection is the plan's projection section for p on pl, whose memory
// rows are rows (only with node_memory_projection on).
func (c *schedCore) planProjection(p *core.Profile, pl core.Placement, rows []PlanMemoryNode) *PlanProjection {
	for _, r := range rows {
		if r.Basis == BasisMeasured {
			return &PlanProjection{State: ProjectionNone, Reason: "per-node figures measured by a load on this node set and split are used; they rank above a projection"}
		}
	}
	if ps := c.passOf(p.Name); ps != nil {
		return &PlanProjection{State: ProjectionRunning, Reason: "llama-fit-params runs on these nodes now; the load is planned with its outcome"}
	}
	if why := c.projectionScope(p, pl); why != "" {
		return &PlanProjection{State: ProjectionNone, Reason: why + "; the per-node figures are estimated from the split fraction, as without the setting"}
	}
	var bytes int64
	if info, err := c.needAt(p, len(pl.Nodes)); err == nil {
		bytes = info.FileBytes
	}
	row, in, why := c.projectionFor(p, pl, bytes)
	if row != nil {
		pp := &PlanProjection{State: ProjectionUsed, MeasuredAt: row.Doc.MeasuredAt, LlamaBuild: row.Doc.LlamaBuild, ToolMS: row.Doc.ToolMS,
			HostModelMiB: row.Doc.Host.ModelMiB}
		if !slices.ContainsFunc(rows, func(r PlanMemoryNode) bool { return r.Basis == BasisProjected }) {
			// a stored peak or a measured need ranks above it on every node
			pp.State, pp.Reason = ProjectionNone, "a projection is kept for this node set and split, but measured figures rank above it here"
		}
		return pp
	}
	if in.key != "" {
		if f, ok := c.proj.failed[in.key]; ok {
			return &PlanProjection{State: ProjectionFailed, Reason: f.reason + "; the per-node figures are estimated from the split fraction", MeasuredAt: f.at}
		}
		if c.proj.rows[in.key] != nil {
			return &PlanProjection{State: ProjectionUntrusted, Reason: why + "; the per-node figures are estimated from the split fraction"}
		}
	}
	if tw := c.toolReady(); tw != "" {
		return &PlanProjection{State: ProjectionNone, Reason: tw + "; the per-node figures are estimated from the split fraction"}
	}
	if bytes <= 0 {
		return &PlanProjection{State: ProjectionNone, Reason: "the model file's size is not known; the per-node figures are estimated from the split fraction"}
	}
	if why == "" || strings.HasPrefix(why, "no projection") {
		// A plan never runs the pass (it only reads); say that the first
		// request does, and that this plan is not the one that request gets.
		return &PlanProjection{State: ProjectionNotRun, Reason: "no projection for this node set and split yet. This plan does not run it: " +
			"the first request for the profile runs it before loading, once every node of the set is free (it never stops a load for that). " +
			"The per-node figures here are estimated from the split fraction; the plan after the projection, which may differ, cannot be known until it has run"}
	}
	return &PlanProjection{State: ProjectionNotRun, Reason: why + "; until then the per-node figures are estimated from the split fraction"}
}

// ProjectionRow is one kept projection, for GET /api/needs.
type ProjectionRow struct {
	Key, Profile, Shape string
	Nodes               []string
	Devices             []ProjectionRowDevice
	HostModelMiB        int
	HostComputeMiB      int
	LlamaBuild, Release string
	ModelBytes          int64
	MeasuredAt          time.Time
	ToolMS              int64
	Argv                []string
	// Trusted: the build agrees with the host's and the served release's.
	Trusted, Restored bool
}

// ProjectionRowDevice is one device of a ProjectionRow.
type ProjectionRowDevice struct {
	Name, Node                       string
	ModelMiB, ContextMiB, ComputeMiB int
}

// ResidualRow is one node's measured device runtime residual, for GET
// /api/needs.
type ResidualRow struct {
	Node, LlamaBuild string
	MiB, LogPartMiB  int
	MeasuredAt       time.Time
	Profile          string
	Restored, InUse  bool
	// Cause is the reading in force's: load, or load_floored (the node
	// gave up less than projected; kept at 0).
	Cause string `view:"omitempty"`
}

// projectionRows lists the kept projections, by profile then key.
func (c *schedCore) projectionRows() []ProjectionRow {
	out := make([]ProjectionRow, 0, len(c.proj.rows))
	for _, r := range c.proj.rows {
		d := r.Doc
		pr := ProjectionRow{Key: r.Key, Profile: d.Profile, Shape: r.Shape, HostModelMiB: d.Host.ModelMiB, HostComputeMiB: d.Host.ComputeMiB,
			LlamaBuild: d.LlamaBuild, Release: d.Release, ModelBytes: d.ModelBytes, MeasuredAt: d.MeasuredAt, ToolMS: d.ToolMS,
			Argv: slices.Clone(d.Argv), Trusted: c.buildsAgree(d.LlamaBuild), Restored: r.restored, Devices: []ProjectionRowDevice{}}
		for _, dev := range d.Devices {
			name := c.nodeName(core.NodeID(dev.Node))
			pr.Nodes = append(pr.Nodes, name)
			pr.Devices = append(pr.Devices, ProjectionRowDevice{Name: dev.Name, Node: name, ModelMiB: dev.ModelMiB, ContextMiB: dev.ContextMiB, ComputeMiB: dev.ComputeMiB})
		}
		out = append(out, pr)
	}
	slices.SortFunc(out, func(a, b ProjectionRow) int { return strings.Compare(a.Profile+"\x00"+a.Key, b.Profile+"\x00"+b.Key) })
	return out
}

// residualRows lists the kept residuals, by node then build.
func (c *schedCore) residualRows() []ResidualRow {
	out := make([]ResidualRow, 0, len(c.proj.residuals))
	for k, e := range c.proj.residuals {
		out = append(out, ResidualRow{Node: c.nodeName(k.node), LlamaBuild: k.build, MiB: e.MiB, LogPartMiB: e.LogHostMiB,
			MeasuredAt: e.MeasuredAt, Profile: e.Profile, Restored: e.restored, InUse: k.build != "" && k.build == c.llamaBuild, Cause: e.Cause})
	}
	slices.SortFunc(out, func(a, b ResidualRow) int {
		return strings.Compare(a.Node+"\x00"+a.LlamaBuild, b.Node+"\x00"+b.LlamaBuild)
	})
	return out
}

// needsProjection is GET /api/needs' projection part; nil with the setting
// off, so the document is today's.
func (c *schedCore) needsProjection() *NeedsProjection {
	if !c.projectionOn() {
		return nil
	}
	return &NeedsProjection{Setting: c.cfg.Defaults.NodeMemoryProjection, ToolBin: c.proj.bin, ToolBuild: c.proj.build, ToolProblem: c.toolReady(),
		Projections: c.projectionRows(), Residuals: c.residualRows()}
}
