package scheduler

import (
	"fmt"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
)

// Values of PlanMemoryNode.RuntimeSource.
const (
	RuntimeFromSetting = "setting"  // device_overhead_mib, until a residual is measured
	RuntimeMeasured    = "measured" // the node's measured residual for the llama build in use
	// RuntimeOtherBuild: the highest residual the node measured on another
	// llama build (a build change keeps the node's figure until it is
	// measured again).
	RuntimeOtherBuild = "measured_other_build"
	// RuntimeSameKind: the highest residual measured on another node of the
	// same device kind, on any build (a node never measured borrows it).
	RuntimeSameKind = "measured_same_kind"
)

// projShare is one node's share from a projection (design 3.5):
//
//	share = model + context + compute + runtime
//
// scaled up to a measured need when the shares add up to less.
type projShare struct {
	model, context, compute int
	runtime                 int
	runtimeSrc              string
	// host is, on the node that hosts the load when its device memory is
	// its system memory, the host process's own buffers as llama.cpp
	// projects them (the tool's Host line), in share. 0 elsewhere.
	host  int
	share int
}

// projectedShares is the per-node figures of p on pl from its projection,
// in placement order, and the row they come from; nil when there is none.
// llama.cpp's buffers hold the compute buffer; what they leave out is the
// device runtime: the node's measured residual, else device_overhead_mib
// (runtimeOn). On the host node of a load hosted on a node whose memory is
// its system memory, the host process's own buffers (the Host line, the
// lazily read tensors charged host_lazy_resident_mib) join its share.
func (c *schedCore) projectedShares(p *core.Profile, pl core.Placement, info NeedInfo) ([]projShare, *projRow) {
	if len(pl.Nodes) == 0 {
		return nil, nil
	}
	row, in, why := c.projectionFor(p, pl, info.FileBytes)
	if row == nil || why != "" {
		if why == noProjectionYet {
			c.wantProjection(p, pl, in.key)
		}
		return nil, nil
	}
	out := make([]projShare, len(pl.Nodes))
	for i, d := range row.Doc.Devices { // --device order; in.order places line i
		j := in.order[i]
		rt, src := c.runtimeOn(pl.Nodes[j].ID)
		s := projShare{model: d.ModelMiB, context: d.ContextMiB, compute: d.ComputeMiB, runtime: rt, runtimeSrc: src}
		if i == in.hostedAt {
			if n, ok := c.node(pl.Nodes[j].ID); ok && n.SharedMemory {
				s.host = c.projectedHostMiB(p, row.Doc.Host)
			}
		}
		s.share = s.model + s.context + s.compute + s.runtime + s.host
		out[j] = s
	}
	return out, row
}

// runtimeOn is the device runtime a projected share adds on node id: the
// node's measured residual for the llama build in use; else the highest the
// node measured on any build; else the highest measured on a node of the
// same device kind, on any build; else device_overhead_mib.
func (c *schedCore) runtimeOn(id core.NodeID) (int, string) {
	if e := c.proj.residuals[residKey{id, c.llamaBuild}]; e != nil && c.llamaBuild != "" && (!e.restored || c.buildsAgree(e.LlamaBuild)) {
		return e.MiB, RuntimeMeasured
	}
	own, kin := -1, -1
	kind := c.kindOf(id)
	for k, e := range c.proj.residuals {
		switch {
		case k.node == id:
			own = max(own, e.MiB)
		case kind != "" && c.kindOf(k.node) == kind:
			kin = max(kin, e.MiB)
		}
	}
	switch {
	case own >= 0:
		return own, RuntimeOtherBuild
	case kin >= 0:
		return kin, RuntimeSameKind
	}
	return max(c.cfg.Defaults.DeviceOverheadMiB, 0), RuntimeFromSetting
}

// projectedText is the fit text of a projected share, as the plan and the
// refusals word it.
func (c *schedCore) projectedText(row *projRow, s projShare) string {
	t := fmt.Sprintf("projected by llama.cpp (build %s, %s) for this node set and split: model %d + context %d + compute %d + runtime %d MiB (%s)",
		shortBuild(row.Doc.LlamaBuild), dateOf(row.Doc.MeasuredAt), s.model, s.context, s.compute, s.runtime, runtimeWords(s.runtimeSrc))
	return t
}

func runtimeWords(src string) string {
	switch src {
	case RuntimeMeasured:
		return "measured on the node"
	case RuntimeOtherBuild:
		return "measured on the node on another llama build"
	case RuntimeSameKind:
		return "measured on a node of the same device kind"
	}
	return "device_overhead_mib"
}

// shortBuild is a commit cut to 8 characters for messages.
func shortBuild(b string) string {
	if len(b) > 8 {
		return b[:8]
	}
	return b
}
