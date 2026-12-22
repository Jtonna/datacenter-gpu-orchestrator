package scheduler

import (
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// Helpers of the figures measured beside a projection (projresidual.go):
// the device runtime of a worker node, kept by the keep-the-higher rule of
// needstore.HostOverhead.

// hostOH is one measured figure: the stored row, and whether it was
// restored at start.
type hostOH struct {
	needstore.HostOverhead
	restored bool
}

// deviceMovingMiB: a node whose latest and average free figures differ by
// more than this is moving; its reading waits.
const deviceMovingMiB = 128

// deviceWorkers are the nodes of in's placement a runtime reading is taken
// on: every node but the host node and the scheduler's own.
func deviceWorkers(in *inst) []int {
	var out []int
	for i, pn := range in.placement.Nodes {
		if pn.Local || pn.ID == in.placement.Host {
			continue
		}
		out = append(out, i)
	}
	return out
}

// deviceReading is one worker node's reading.
type deviceReading struct {
	id      core.NodeID
	mib     int
	logPart int
	floored bool // a runtime residual below 0, kept at 0 (projresidual.go)
}

// tensorEntry is a figure read from a model's tensor list, valid while its
// first file keeps its size and modification time.
type tensorEntry struct {
	size int64
	mod  time.Time
	mib  int
}
