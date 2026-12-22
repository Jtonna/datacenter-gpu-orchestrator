package scheduler

import (
	"fmt"
	"slices"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// planProjection is the plan's projection section for p on pl, whose memory
// rows are rows (none when there is no projection of pl yet).
func (c *schedCore) planProjection(p *core.Profile, pl core.Placement, rows []PlanMemoryNode) *PlanProjection {
	if ps := c.passOf(p.Name); ps != nil {
		return &PlanProjection{State: ProjectionRunning, Reason: "llama-fit-params runs on nodes of these device kinds now; the load is planned with its outcome"}
	}
	if why := c.projectionScope(p, pl); why != "" {
		return &PlanProjection{State: ProjectionNone, Reason: why}
	}
	var bytes int64
	if info, err := c.needAt(p, len(pl.Nodes)); err == nil {
		bytes = info.FileBytes
	}
	row, in, why := c.projectionFor(p, pl, bytes)
	if row != nil {
		pp := &PlanProjection{State: ProjectionUsed, MeasuredAt: row.Doc.MeasuredAt, LlamaBuild: row.Doc.LlamaBuild, ToolMS: row.Doc.ToolMS,
			HostModelMiB: row.Doc.Host.ModelMiB}
		if row.Doc.LazySplit {
			pp.HostLazyMiB = row.Doc.Host.LazyMiB
		}
		if len(rows) > 0 && !slices.ContainsFunc(rows, func(r PlanMemoryNode) bool { return r.Basis == BasisProjected }) {
			pp.Reason = "a stored peak above the projection counts on every node"
		}
		if sc := row.Doc.SelfCheck; sc != nil {
			pp.SelfCheck, pp.SelfCheckAt = SelfCheckFailed, sc.At
			why := fmt.Sprintf("the load log of %s on %s disagreed with llama.cpp's projection (%s): the figures are the logged ones until the llama build changes",
				sc.Profile, dateOf(sc.At), sc.Reason)
			if pp.Reason != "" {
				why = pp.Reason + "; " + why
			}
			pp.Reason = why
		}
		return pp
	}
	if in.key != "" {
		if f, ok := c.proj.failed[in.key]; ok {
			return &PlanProjection{State: ProjectionFailed, Reason: f.reason + "; the load is refused until the llama build, the model file or the arguments change", MeasuredAt: f.at}
		}
	}
	if tw := c.toolReady(); tw != "" {
		return &PlanProjection{State: ProjectionNone, Reason: tw + "; no load is decided without a projection"}
	}
	if bytes <= 0 {
		return &PlanProjection{State: ProjectionNone, Reason: "the model file's size is not known; no load is decided without a projection"}
	}
	if why == "" || why == noProjectionYet {
		// A plan never runs the pass (it only reads); say that the first
		// request does.
		return &PlanProjection{State: ProjectionNotRun, Reason: "no projection for these device kinds and split yet. This plan does not run it: " +
			"the first request for the profile runs it before loading, once a node of each device kind is free (it never stops a load for that). " +
			"The fit cannot be known until it has run"}
	}
	return &PlanProjection{State: ProjectionNotRun, Reason: why + "; no load is decided without a projection"}
}

// ProjectionRow is one kept projection, for GET /api/needs.
type ProjectionRow struct {
	Key, Profile, Shape string
	Nodes               []string
	Devices             []ProjectionRowDevice
	HostModelMiB        int
	HostComputeMiB      int
	// From the tool's JSON form only (LazySplit): the host's output
	// buffer, the resident and lazily read parts of HostModelMiB, and the
	// build the tool named.
	HostOutputMiB, HostResidentMiB, HostLazyMiB int
	LazySplit                                   bool
	FitBuild                                    string
	LlamaBuild, Release                         string
	ModelBytes                                  int64
	MeasuredAt                                  time.Time
	ToolMS                                      int64
	Argv                                        []string
	// Trusted: the build agrees with the host's and the served release's.
	Trusted, Restored bool
	// SelfCheck is set when a load's log disagreed with the projection
	// (selfcheck.go); its devices are the logged figures, in Devices'
	// order, which plans use in place of the projected ones.
	SelfCheck *ProjectionSelfCheckRow
}

// ProjectionSelfCheckRow is a failed self-check of a ProjectionRow.
type ProjectionSelfCheckRow struct {
	State   string // SelfCheckFailed
	At      time.Time
	Profile string
	Reason  string
	Devices []ProjectionRowDevice
}

// SelfCheckFailed is the state of a projection a load's log disagreed with.
const SelfCheckFailed = "failed"

// ProjectionRowDevice is one device of a ProjectionRow.
type ProjectionRowDevice struct {
	Name, Node                       string
	ModelMiB, ContextMiB, ComputeMiB int
	// OutputMiB and SelfMiB: from the tool's JSON form only (0 otherwise).
	OutputMiB, SelfMiB int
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
			Argv: slices.Clone(d.Argv), Trusted: c.buildsAgree(d.LlamaBuild), Restored: r.restored, Devices: []ProjectionRowDevice{},
			HostOutputMiB: d.Host.OutputMiB, HostResidentMiB: d.Host.ResidentMiB, HostLazyMiB: d.Host.LazyMiB, LazySplit: d.LazySplit, FitBuild: d.FitBuild}
		for _, dev := range d.Devices {
			name := c.nodeName(core.NodeID(dev.Node))
			pr.Nodes = append(pr.Nodes, name)
			pr.Devices = append(pr.Devices, ProjectionRowDevice{Name: dev.Name, Node: name, ModelMiB: dev.ModelMiB, ContextMiB: dev.ContextMiB, ComputeMiB: dev.ComputeMiB,
				OutputMiB: dev.OutputMiB, SelfMiB: dev.SelfMiB})
		}
		if sc := d.SelfCheck; sc != nil && len(sc.Devices) == len(d.Devices) {
			pr.SelfCheck = &ProjectionSelfCheckRow{State: SelfCheckFailed, At: sc.At, Profile: sc.Profile, Reason: sc.Reason}
			for i, l := range sc.Devices {
				pr.SelfCheck.Devices = append(pr.SelfCheck.Devices, ProjectionRowDevice{Name: d.Devices[i].Name, Node: pr.Nodes[i],
					ModelMiB: l.ModelMiB, ContextMiB: l.ContextMiB, ComputeMiB: l.ComputeMiB})
			}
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

// needsProjection is GET /api/needs' projection part. Setting is always
// "forced": every llama placement is decided on a projection (the setting
// node_memory_projection is no longer read).
func (c *schedCore) needsProjection() *NeedsProjection {
	return &NeedsProjection{Setting: config.ProjectionForced, ToolBin: c.proj.bin, ToolBuild: c.proj.build, ToolProblem: c.toolReady(),
		Projections: c.projectionRows(), Residuals: c.residualRows(), Prewarm: c.prewarmDoc(), ProbeCooldowns: c.probeCooldownRows()}
}
