package scheduler

import (
	"fmt"
	"slices"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
)

// The device runtime residual (design 3.6). A load planned with a
// projection gives no per-device overhead reading (D): the projection
// already holds the compute buffer and the buffers the estimate leaves out,
// so D would count them twice. What the projection leaves out is the device
// runtime, read on every worker node of the load at the time D would be:
//
//	R = (the node's free figure when the instance was created - its average
//	     free figure now) - (model + context + compute projected there)
//
// never below the log's exact part (what the load log put on the node minus
// the same projected sum), and never below 0. It is kept per node and llama
// build (decision 9), by the keep-the-higher rule, and stored. Until a node
// has one, a projected share adds device_overhead_mib (decision 3).

// projAtCreate keeps on in the projected figures it was planned with
// (recordBaseFree); nil when it was not.
func (c *schedCore) projAtCreate(in *inst) {
	in.proj = nil
	if len(in.placement.Nodes) < 2 {
		return
	}
	info, err := c.needAt(in.prof, len(in.placement.Nodes))
	if err != nil {
		return
	}
	shares, _ := c.projectedShares(in.prof, in.placement, info, info.Need.WithMargin(), false)
	in.proj = shares
}

// residualReadings reads the runtime residual on every worker node of in,
// as deviceReadings reads D: wait is true while a figure is not known or a
// node is moving.
func (c *schedCore) residualReadings(in *inst) (out []deviceReading, wait bool) {
	if len(in.proj) != len(in.placement.Nodes) || c.llamaBuild == "" {
		return nil, false
	}
	for i := range in.placement.Nodes {
		if _, ok := c.reportedOn(in, in.placement.Nodes[i].ID); !ok {
			return nil, false // the log does not account for every node
		}
	}
	if !c.fresh {
		return nil, true
	}
	for _, i := range deviceWorkers(in) {
		id := in.placement.Nodes[i].ID
		start, ok := in.baseFree[id]
		if !ok || in.baseUnsettled[id] {
			continue
		}
		n, ok := c.raw[id]
		if !ok || n.FreeUnknown || !n.Online || !n.FreeAvgKnown {
			return nil, true
		}
		if d := n.FreeMiB - n.FreeAvgMiB; d > deviceMovingMiB || d < -deviceMovingMiB {
			return nil, true
		}
		logMiB, _ := c.reportedOn(in, id)
		if !coldLoad(in.peerSent[in.placement.Nodes[i].Addr], in.sentBytes > 0, float64(logMiB)) {
			continue // a cached reload: the node gave up almost nothing
		}
		p := in.proj[i].model + in.proj[i].context + in.proj[i].compute
		logPart := logMiB - p
		used := start - n.FreeAvgMiB - p
		out = append(out, deviceReading{id: id, mib: max(used, logPart, 0), logPart: logPart})
	}
	return out, false
}

// addResidual applies one reading by the keep-the-higher rule, stores the
// row and records it.
func (c *schedCore) addResidual(in *inst, r deviceReading) {
	if r.mib > needstore.MaxResidualMiB {
		c.log.Warn("device runtime reading out of range; the figure in force stays", "profile", in.prof.Name, "node", c.nodeName(r.id), "mib", r.mib)
		c.recordInst(in, history.TLearnedNeed, history.Warn,
			fmt.Sprintf("The device runtime of %s read %d MiB beyond what llama.cpp projected for %s, outside 0 to %d MiB: not used.",
				c.nodeName(r.id), r.mib, in.prof.Name, needstore.MaxResidualMiB),
			map[string]any{"node": c.nodeName(r.id), "runtime_reading_mib": r.mib})
		return
	}
	k := residKey{r.id, c.llamaBuild}
	e := c.proj.residuals[k]
	if e == nil {
		e = &hostOH{HostOverhead: needstore.Residual{Node: string(r.id), LlamaBuild: c.llamaBuild}}
	}
	was := e.MiB
	outcome := e.Add(needstore.HostReading{MiB: r.mib, At: c.now, Cause: needstore.CauseLoad}, false)
	e.LogHostMiB, e.Release, e.Profile, e.restored = r.logPart, c.buildRelease, in.prof.Name, false
	if c.proj.residuals == nil {
		c.proj.residuals = map[residKey]*hostOH{}
	}
	c.proj.residuals[k] = e
	c.changed = true
	if c.persist {
		row := e.HostOverhead
		row.Readings = slices.Clone(row.Readings)
		c.needOps = append(c.needOps, needOp{resid: &row})
	}
	c.log.Info("measured device runtime beyond the projection", "profile", in.prof.Name, "node", c.nodeName(r.id), "reading_mib", r.mib,
		"in_force_mib", e.MiB, "rule", outcome, "log_part_mib", r.logPart, "llama_build", c.llamaBuild)
	why := "the figure in force"
	if outcome == needstore.HostKept {
		why = fmt.Sprintf("the figure in force stays %d MiB (keep the higher)", was)
	} else if outcome == needstore.HostLowered {
		why = fmt.Sprintf("three consecutive lower readings: the figure in force is now %d MiB, the highest of them", e.MiB)
	}
	c.recordInst(in, history.TLearnedNeed, history.Info,
		fmt.Sprintf("Measured the device runtime of %s at %d MiB beyond what llama.cpp projected for %s (%s); projected loads on it add this in place of device_overhead_mib (%d).",
			c.nodeName(r.id), r.mib, in.prof.Name, why, c.cfg.Defaults.DeviceOverheadMiB),
		map[string]any{"node": c.nodeName(r.id), "runtime_mib": r.mib, "in_force_mib": e.MiB, "rule": outcome,
			"log_part_mib": r.logPart, "llama_build": c.llamaBuild, "setting_mib": c.cfg.Defaults.DeviceOverheadMiB})
}
