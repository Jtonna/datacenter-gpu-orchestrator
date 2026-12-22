package scheduler

import (
	"time"

	"fmt"
	"slices"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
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
	in.proj, in.projRow, in.projOrder = nil, nil, nil
	info, err := c.needAt(in.prof, len(in.placement.Nodes))
	if err != nil {
		return
	}
	shares, row := c.projectedShares(in.prof, in.placement, info)
	in.proj = shares
	if row != nil {
		if _, pin, _ := c.projectionFor(in.prof, in.placement, info.FileBytes); pin.key == row.Key {
			in.projRow, in.projOrder = row, pin.order
		}
	}
}

// residualReadings reads the runtime residual on every worker node of in:
// wait is true while a figure is not known or a node is moving.
//
// It does not use the bytes sent on the wire (the cold-load test of the
// per-device reading, deviceReadings): the projection already says what
// the node's model, context and compute buffers take, and each worker
// launch is a new process, so the node gives them up whichever way the
// weights arrive (pushed, or read by the worker from its own model
// directory). The load log is not needed either; when it names the node,
// its part beyond the projection is a lower bound.
//
// What the node gave up (givenUp) is read on the figure that leaves the
// page cache out: on a node whose device shares system memory, MemAvailable
// (the kernel counts reclaimable cache as available, so a model file the
// worker read and the OS keeps cached does not count as given up); on a
// device with memory of its own, the device's free figure (the page cache is
// not on the device).
//
// unsettled are the worker nodes given no reading because a load left them
// less than one free_average_window before this one was created
// (unsettledBase): their base may still show it.
func (c *schedCore) residualReadings(in *inst) (out []deviceReading, unsettled []core.NodeID, wait bool) {
	if len(in.proj) != len(in.placement.Nodes) || c.llamaBuild == "" {
		return nil, nil, false
	}
	if !c.fresh {
		return nil, nil, true
	}
	for _, i := range deviceWorkers(in) {
		id := in.placement.Nodes[i].ID
		if in.baseUnsettled[id] {
			unsettled = append(unsettled, id)
			continue
		}
		if _, ok := in.baseFree[id]; !ok {
			continue
		}
		n, ok := c.raw[id]
		if !ok || n.FreeUnknown || !n.Online || !n.FreeAvgKnown {
			return nil, nil, true
		}
		if d := n.FreeMiB - n.FreeAvgMiB; d > deviceMovingMiB || d < -deviceMovingMiB {
			return nil, nil, true
		}
		given, how, ok := c.givenUp(in, id, n)
		if !ok {
			return nil, nil, true
		}
		p := in.proj[i].device // self, else model + context + compute
		logPart := 0
		if logMiB, ok := c.reportedOn(in, id); ok {
			logPart = logMiB - p
		}
		if given < p/2 {
			// The figure did not follow the load (a device figure read only
			// before the launch): it gives no reading. The load log's part
			// beyond the projection, when there is one, still does.
			c.log.Info("device runtime: the node's figure did not follow the load; only the load log's part is read", "profile", in.prof.Name,
				"node", c.nodeName(id), "given_up_mib", given, "projected_mib", p, "figure", how, "log_part_mib", logPart)
			if logPart > 0 {
				out = append(out, deviceReading{id: id, mib: logPart, logPart: logPart})
			}
			continue
		}
		r := max(given-p, logPart)
		out = append(out, deviceReading{id: id, mib: max(r, 0), logPart: logPart, floored: r < 0})
	}
	return out, unsettled, false
}

// givenUp is what node id gave up for in since it was created, on the
// figure that leaves the page cache out (residualReadings), and which
// figure it is. ok is false while that figure is not known.
func (c *schedCore) givenUp(in *inst, id core.NodeID, n core.Node) (mib int, how string, ok bool) {
	if n.SharedMemory {
		base, have := in.baseAvail[id]
		if !have || !n.MemAvailableAvgKnown {
			return 0, "", false
		}
		return base - n.MemAvailableAvgMiB, "MemAvailable", true
	}
	return in.baseFree[id] - n.FreeAvgMiB, "device free", true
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
	cause := needstore.CauseLoad
	if r.floored {
		cause = needstore.CauseLoadFloored
	}
	outcome := e.Add(needstore.HostReading{MiB: r.mib, At: c.now, Cause: cause}, false)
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
	if r.floored {
		why = "the node gave up less than projected: kept at 0, the figure in force"
	}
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

// residualSettleAt is when in's runtime residuals are read: one full
// average window after ready; zero when there is nothing to read.
func (c *schedCore) residualSettleAt(in *inst) time.Time {
	if in.prof.Kind != core.KindLlama || in.child == nil || in.readyAt.IsZero() || in.devMeasured || in.proj == nil || len(deviceWorkers(in)) == 0 {
		return time.Time{}
	}
	return in.readyAt.Add(max(c.cfg.Defaults.FreeAverageWindow, 0))
}

// measureResiduals runs every step: it reads every settled projected
// load's runtime residuals once per cycle.
func (c *schedCore) measureResiduals() {
	for _, in := range c.insts {
		if in.state != stReady && in.state != stDraining {
			continue
		}
		at := c.residualSettleAt(in)
		if at.IsZero() || c.now.Before(at) {
			continue
		}
		rs, unsettled, wait := c.residualReadings(in)
		if wait {
			continue
		}
		in.devMeasured = true
		for _, id := range unsettled {
			// said, not silent (place-diag): the figure in force stays and
			// the node's next load whose base has settled reads it
			rt, src := c.runtimeOn(id)
			c.log.Info("device runtime: no reading on a node a load left just before this one", "profile", in.prof.Name, "node", c.nodeName(id),
				"window", c.cfg.Defaults.FreeAverageWindow, "in_force_mib", rt, "source", src)
			c.recordInst(in, history.TLearnedNeed, history.Info,
				fmt.Sprintf("No device runtime reading on %s for %s: a load left the node less than free_average_window (%s) before this one started, so the free figure it started from may still show it. The figure in force stays (%d MiB, %s); the next load there reads it.",
					c.nodeName(id), in.prof.Name, c.cfg.Defaults.FreeAverageWindow, rt, runtimeWords(src)),
				map[string]any{"node": c.nodeName(id), "no_reading": "base_unsettled", "runtime_in_force_mib": rt, "runtime_source": src})
		}
		for _, r := range rs {
			c.addResidual(in, r)
		}
	}
}
