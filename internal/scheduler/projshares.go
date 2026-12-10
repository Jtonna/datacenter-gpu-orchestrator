package scheduler

import (
	"fmt"
	"math"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
)

// Values of PlanMemoryNode.RuntimeSource.
const (
	RuntimeFromSetting = "setting"  // device_overhead_mib, until a residual is measured
	RuntimeMeasured    = "measured" // the node's measured residual for the llama build in use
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
	host   int
	share  int
	scaled bool // raised to the measured need
}

// projectedShares is the per-node figures of p on pl from a trusted
// projection, in placement order, and the row they come from; nil when
// there is none (the caller keeps its estimate). need is the need of the
// placement; scaleTo says it is measured (configured, learned, restored,
// derived or a stored peak), so shares adding up to less are raised to it,
// the projected skew kept. An estimated need never moves a projection: the
// projection replaces it per node, up or down.
//
// The estimator's compute buffer (NeedInfo.DeviceMiB) is never added: the
// projection holds the compute buffer. What it leaves out is the device
// runtime: the node's measured residual for this llama build when there is
// one, else device_overhead_mib (design 3.6).
func (c *schedCore) projectedShares(p *core.Profile, pl core.Placement, info NeedInfo, need int, scaleTo bool) ([]projShare, *projRow) {
	if !c.projectionOn() || len(c.proj.rows) == 0 || len(pl.Nodes) == 0 {
		return nil, nil
	}
	row, in, why := c.projectionFor(p, pl, info.FileBytes)
	if row == nil || why != "" {
		return nil, nil
	}
	out := make([]projShare, len(pl.Nodes))
	sum := 0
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
		out[j], sum = s, sum+s.share
	}
	if scaleTo && sum > 0 && sum < need {
		for i := range out {
			out[i].share = int(math.Ceil(float64(out[i].share)*float64(need)/float64(sum) - 1e-6))
			out[i].scaled = true
		}
	}
	return out, row
}

// runtimeOn is the device runtime a projected share adds on node id: the
// node's measured residual for the llama build in use, else
// device_overhead_mib.
func (c *schedCore) runtimeOn(id core.NodeID) (int, string) {
	if e := c.proj.residuals[residKey{id, c.llamaBuild}]; e != nil && c.llamaBuild != "" && (!e.restored || c.buildsAgree(e.LlamaBuild)) {
		return e.MiB, RuntimeMeasured
	}
	return max(c.cfg.Defaults.DeviceOverheadMiB, 0), RuntimeFromSetting
}

// projectedText is the fit text of a projected share, as the plan and the
// refusals word it.
func (c *schedCore) projectedText(row *projRow, s projShare) string {
	t := fmt.Sprintf("projected by llama.cpp (build %s, %s) for this node set and split: model %d + context %d + compute %d + runtime %d MiB (%s)",
		shortBuild(row.Doc.LlamaBuild), dateOf(row.Doc.MeasuredAt), s.model, s.context, s.compute, s.runtime, runtimeWords(s.runtimeSrc))
	if s.scaled {
		t += ", raised to the measured need"
	}
	return t
}

func runtimeWords(src string) string {
	if src == RuntimeMeasured {
		return "measured on the node"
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
