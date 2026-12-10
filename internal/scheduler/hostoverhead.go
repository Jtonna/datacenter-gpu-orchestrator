package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
)

// The host overhead measured per node, shape and device count (phase 6,
// host: node).
//
// What a host process on a node takes there besides its device share is
// host_overhead_mib until it is measured. The first hosted load of a shape
// on a node, on a given device count, plans with the setting; once that load
// is ready and one full free_average_window has passed, the node's measured
// use (its free figure when the instance was created less its free figure
// now, the average when known) less what the load log put on the node's
// own devices is a reading for that shape, node and device count. A
// measurement is never used across device counts: a host holding half the
// model does other work than one holding all of it.
//
// The figure in force follows the keep-the-higher rule (needstore Add): a
// reading replaces it only when higher; it comes down only when the llama
// build or the model file changed, or when three consecutive readings are
// all lower (then to the highest of the three). A cycle that ends
// abnormally gives its highest reading of the cycle, by the same rule. One
// measured on a model file of another size is not used. Forgetting the
// shape forgets its host overheads. host_overhead_setting_only plans every
// host with the setting again (the figures are kept).
//
// What a plan charges when the shape has no usable figure on the node (the
// fallback ladder, placer design step 1). Before, it was the setting: after
// a llama change no figure was trusted, a profile that fit only with its
// measured figure was never started, so it was never measured again (qwen4
// on desktop-llm: 154 MiB measured, 1024 charged, 175 MiB short). Now:
//
//  1. the row of the shape, node and device count on the current build, as
//     before;
//  2. that row from another llama build: carried as carryMiB (the reading
//     plus 25 %, at least plus 256 MiB) until a load measures again; a
//     figure above the setting is still used as it is;
//  3. on a discrete-GPU node with no row for the shape: the highest figure
//     in force on that node over every shape and device count, carried the
//     same way. There the figure is the driver's share, which does not
//     follow the model (154 to 216 MiB on desktop-llm over three builds and
//     two models);
//  4. the setting (on a shared-memory node the setting plus the input
//     layer, hostinput.go).
//
// Rungs 2 and 3 are capped at rung 4, so no plan charges more than before.
// On a discrete-GPU node they keep the other rules of a below-setting figure
// (a normal cycle that served requests, the fill reserve on).
//
// On a discrete-GPU host node (core.Node.SharedMemory false), the averaged
// host overhead reading is not stored at settle time; instead the highest
// reading of the whole cycle is stored when the instance stops normally
// after serving at least one request (HostCauseCycleHigh). Shared-memory
// nodes behave exactly as before (the settled reading at measure time).
//
// A row copied from the release before device counts (needstore Pending)
// kept only its latest reading. Once, when its node is known, its readings
// are read back from the event history (the learnedNeed events that carry
// host_overhead_mib for that shape, node and device count, the device count
// being the event's node list) and the figure in force becomes the highest
// of them; a history line says why when that changes the figure.
//
// The agent does not report a process's memory, so the host process is not
// told apart by process but by subtraction, on the host node only. With
// host_no_mmap off, weights mapped from the share are page cache, which
// MemAvailable counts as available: the reading leaves them out, as the
// agent's watchdog does.

// Values of PlanReport.HostOverheadSource and PlanMemoryNode.HostOverheadSource.
const (
	HostOverheadFromSetting = "setting"  // host_overhead_mib
	HostOverheadMeasured    = "measured" // measured on that node for that shape and device count
	// HostOverheadWithInput: host_overhead_mib plus the model's input layer,
	// on a shared-memory node not measured yet (hostinput.go).
	HostOverheadWithInput = "setting_plus_input_layer"
	// HostCauseCycleHigh: the cause of a reading that is the highest of a
	// normal cycle on a discrete-GPU host node.
	HostCauseCycleHigh = "normal_cycle_high"
	// HostOverheadInputUnreadable: the model's input layer could not be
	// read, so a shared-memory node is not chosen as its host (hostinput.go).
	HostOverheadInputUnreadable = "input_layer_unreadable"
	// HostOverheadCarried: the shape's figure on that node measured on
	// another llama build, plus carryMiB's margin (rung 2).
	HostOverheadCarried = "carried_from_build"
	// HostOverheadNodeHighest: no figure for the shape on that
	// discrete-GPU node: the node's highest figure over all shapes, plus
	// carryMiB's margin (rung 3).
	HostOverheadNodeHighest = "node_highest"
)

// carryMiB is a figure measured elsewhere (another llama build, another
// shape on the same discrete-GPU node) as a plan uses it until a load
// measures again: the figure plus 25 %, at least plus 256 MiB. The terms it
// is used for are small (0 to 320 MiB observed), so the margin costs tens of
// MiB where the setting cost hundreds.
func carryMiB(mib int) int {
	return max((mib*5+3)/4, mib+256)
}

// HostOverheadStore keeps the measured host overheads (needstore.Store).
// A NeedStore without it keeps them for the run only.
type HostOverheadStore interface {
	AllHost() ([]needstore.HostOverhead, error)
	PutHost(needstore.HostOverhead) error
}

// hostKey is a measured host overhead's key.
type hostKey struct {
	shape   string
	node    core.NodeID
	devices int
}

// hostOH is one measured host overhead: the stored row, and whether it was
// restored at start (its llama build then decides whether it is trusted).
type hostOH struct {
	needstore.HostOverhead
	restored bool
}

func (c *schedCore) hostOverheadAt(shape string, id core.NodeID, devices int) (*hostOH, bool) {
	e := c.hostOHs[hostKey{shape, id, devices}]
	return e, e != nil
}

// putHostOverhead keeps e under its key and queues it for the store.
func (c *schedCore) putHostOverhead(e *hostOH) {
	if c.hostOHs == nil {
		c.hostOHs = map[hostKey]*hostOH{}
	}
	c.hostOHs[hostKey{e.Shape, core.NodeID(e.Node), e.Devices}] = e
	c.changed = true
	if c.persist {
		row := e.HostOverhead
		row.Readings = slices.Clone(row.Readings)
		c.needOps = append(c.needOps, needOp{shape: e.Shape, host: &row})
	}
}

// restoreHostOverheads reads the stored figures (restoreNeeds).
func (c *schedCore) restoreHostOverheads(st NeedStore) {
	hs, ok := st.(HostOverheadStore)
	if !ok {
		return
	}
	rows, err := hs.AllHost()
	if err != nil {
		c.log.Warn("stored host overheads cannot be read; hosts on a node plan with host_overhead_mib", "err", err)
		return
	}
	for _, r := range rows {
		if c.hostOHs == nil {
			c.hostOHs = map[hostKey]*hostOH{}
		}
		c.hostOHs[hostKey{r.Shape, core.NodeID(r.Node), r.Devices}] = &hostOH{HostOverhead: r, restored: true}
	}
	if len(rows) > 0 {
		c.log.Info("measured host overheads restored", "rows", len(rows))
	}
}

// discreteHost returns true when id is in c.raw and its SharedMemory is
// false (a discrete-GPU host node). false when the node is not in c.raw.
func (c *schedCore) discreteHost(id core.NodeID) bool {
	n, ok := c.raw[id]
	return ok && !n.SharedMemory
}

// discreteLowerRefused returns "" when the below-setting measured figure e
// may be used on a discrete-GPU host node (as it is, or carried from
// another llama build). When c.discreteHost(id) && e.MiB < setting, it
// returns the first reason that applies, in this order: wrong cause,
// reserve off. Otherwise it returns "". Another llama build is not a
// reason: such a figure is carried (hostOverheadOf).
func (c *schedCore) discreteLowerRefused(id core.NodeID, e *hostOH, setting int) string {
	if !(c.discreteHost(id) && e.MiB < setting) {
		return ""
	}
	if e.Cause != HostCauseCycleHigh {
		return "below host_overhead_mib on a discrete-GPU node: used only from a normal cycle that served requests"
	}
	if !c.reserveOn() {
		return "below host_overhead_mib on a discrete-GPU node: used only while fill_reserve_kib_per_token is on"
	}
	return ""
}

// otherBuild: e was restored from another llama build than the one that
// runs now (a figure measured in this run is always of the current build).
func (c *schedCore) otherBuild(e *hostOH) bool {
	return e.restored && !c.buildsAgree(e.LlamaBuild)
}

// hostOverheadOf is what hosting p on node id of a placement of devices
// devices takes: the figure, where it comes from (a HostOverhead* source)
// and, for one taken from a reading, the date of that reading. It walks the
// fallback ladder (top of this file): the shape's figure on this build;
// that figure from another build, carried; on a discrete-GPU node the
// node's highest figure, carried; else hostOverheadUnmeasured. A carried
// figure is never above what hostOverheadUnmeasured charges.
//
// On a discrete-GPU host node a figure below host_overhead_mib, as it is or
// carried, is used only when it came from a normal cycle
// (HostCauseCycleHigh) and the fill reserve is on (discreteLowerRefused);
// otherwise the plan uses host_overhead_mib, as before.
func (c *schedCore) hostOverheadOf(p *core.Profile, id core.NodeID, devices int) (int, string, time.Time) {
	setting := max(c.cfg.Defaults.HostOverheadMiB, 0)
	if c.cfg.Defaults.HostOverheadSettingOnly || id == "" {
		return setting, HostOverheadFromSetting, time.Time{}
	}
	e, ok := c.hostOverheadAt(shapeOf(p), id, devices)
	if ok && !c.otherModelFile(p, e) {
		if c.discreteLowerRefused(id, e, setting) != "" {
			return setting, HostOverheadFromSetting, time.Time{}
		}
		other := c.otherBuild(e) || (c.discreteHost(id) && !c.buildsAgree(e.LlamaBuild))
		if !other || e.MiB > setting {
			return e.MiB, HostOverheadMeasured, e.MeasuredAt // rung 1 (or a figure above the setting)
		}
		capMiB, src, at := c.hostOverheadUnmeasured(p, id, setting)
		if v := carryMiB(e.MiB); v < capMiB && src != HostOverheadInputUnreadable {
			return v, HostOverheadCarried, e.MeasuredAt // rung 2
		}
		return capMiB, src, at
	}
	capMiB, src, at := c.hostOverheadUnmeasured(p, id, setting)
	if top, ok := c.nodeHighestHost(id); ok && src == HostOverheadFromSetting {
		if v := carryMiB(top.MiB); v < capMiB {
			return v, HostOverheadNodeHighest, top.MeasuredAt // rung 3
		}
	}
	return capMiB, src, at
}

// nodeHighestHost is the highest host overhead in force on discrete-GPU
// node id over every shape and device count that a plan may use there
// (discreteLowerRefused), on any llama build; false when there is none or
// id is not a discrete-GPU node.
func (c *schedCore) nodeHighestHost(id core.NodeID) (*hostOH, bool) {
	if !c.discreteHost(id) || !c.reserveOn() {
		return nil, false
	}
	var top *hostOH
	for k, e := range c.hostOHs {
		if k.node != id || e.Cause != HostCauseCycleHigh || e.MiB <= 0 {
			continue
		}
		if top == nil || e.MiB > top.MiB {
			top = e
		}
	}
	return top, top != nil
}

// hostOverheadNote is the part of a refusal that says how the host overhead
// was charged when that was not the shape's own measurement on this build:
// "" for a measured figure. It names the figure it could not use and why,
// so a plan short only because of a fallback says so.
func (c *schedCore) hostOverheadNote(p *core.Profile, id core.NodeID, devices int) string {
	mib, src, _ := c.hostOverheadOf(p, id, devices)
	setting := max(c.cfg.Defaults.HostOverheadMiB, 0)
	switch src {
	case HostOverheadMeasured, HostOverheadInputUnreadable:
		return ""
	case HostOverheadWithInput:
		return fmt.Sprintf("; host overhead %d MiB is host_overhead_mib plus the input layer: not measured for this shape on this node yet", mib)
	case HostOverheadCarried:
		e, _ := c.hostOverheadAt(shapeOf(p), id, devices)
		return fmt.Sprintf("; host overhead %d MiB carried from %d MiB measured on llama %q, until a load measures it on this build", mib, e.MiB, shortBuild(e.LlamaBuild))
	case HostOverheadNodeHighest:
		top, _ := c.nodeHighestHost(id)
		return fmt.Sprintf("; host overhead %d MiB from the node's highest measured figure (%d MiB, %s), not yet measured for this shape", mib, top.MiB, top.Profile)
	}
	if c.cfg.Defaults.HostOverheadSettingOnly {
		return fmt.Sprintf("; host overhead charged at host_overhead_mib (%d MiB): host_overhead_setting_only is on", setting)
	}
	if e, ok := c.hostOverheadAt(shapeOf(p), id, devices); ok {
		why := c.discreteLowerRefused(id, e, setting)
		if c.otherModelFile(p, e) {
			why = "measured on a model file of another size"
		}
		if why != "" {
			return fmt.Sprintf("; host overhead charged at the setting: the measured %d MiB is not used (%s)", e.MiB, why)
		}
	}
	return fmt.Sprintf("; host overhead charged at the setting (%d MiB): not measured for this shape on this node yet", mib)
}

// hostOverheadUnmeasured is the host overhead of p on node id with no
// usable reading there (a reading counts on its own node only). A
// discrete-GPU node: the setting. A shared-memory node: the setting plus
// the model's input layer (hostinput.go); when the input layer cannot be
// read the source says so, and chooseHost treats that node as unable to
// host (hostauto.go).
func (c *schedCore) hostOverheadUnmeasured(p *core.Profile, id core.NodeID, setting int) (int, string, time.Time) {
	in, readable := c.hostInputOn(p, id)
	if readable && in > 0 {
		return setting + in, HostOverheadWithInput, time.Time{}
	}
	if !readable && c.inputUnreadableOn(p, id) {
		// the input layer could not be read: never a free one (hostinput.go)
		return setting, HostOverheadInputUnreadable, time.Time{}
	}
	return setting, HostOverheadFromSetting, time.Time{}
}

// otherModelFile: e was measured on a model file of another size than p's.
func (c *schedCore) otherModelFile(p *core.Profile, e *hostOH) bool {
	base, ok := c.needs_[p.Name]
	return ok && e.ModelBytes > 0 && base.FileBytes > 0 && e.ModelBytes != base.FileBytes
}

// forgetHostOverheads drops shape's figures in memory (the store's rows go
// with the shape's delete); it reports whether there were any.
func (c *schedCore) forgetHostOverheads(shape string) bool {
	had := false
	for k := range c.hostOHs {
		if k.shape == shape {
			delete(c.hostOHs, k)
			had = true
		}
	}
	if had {
		c.changed = true
	}
	return had
}

func (c *schedCore) hasHostOverheads(shape string) bool {
	for k := range c.hostOHs {
		if k.shape == shape {
			return true
		}
	}
	return false
}

// hostReading is what the host took on its node now: the node's measured
// use less what the load log put on the node's own devices. avg uses the
// node's average free figure when known. ok is false when a figure is not
// known.
func (c *schedCore) hostReading(in *inst, avg bool) (mib, logHost int, ok bool) {
	id := in.placement.Host
	base, ok := in.baseFree[id]
	if !ok || !c.fresh {
		return 0, 0, false
	}
	n, ok := c.raw[id]
	if !ok || n.FreeUnknown || !n.Online {
		return 0, 0, false
	}
	free := n.FreeMiB
	if avg && n.FreeAvgKnown {
		free = n.FreeAvgMiB
	}
	dev, ok := c.reportedOn(in, id)
	if !ok {
		return 0, 0, false
	}
	ls := in.child.Load()
	mib = base - free - dev
	if c.countsHost(in.prof) && n.SharedMemory {
		// the host-memory term counts the checkpoints (hostmem.go): the
		// reading leaves out those held now, so they are not counted twice
		// (on a discrete-GPU node the checkpoints live in system RAM, not in
		// the GPU figure).
		mib -= int(ls.HostMem.HeldMiB())
	}
	return mib, int(ls.HostMiB() + 0.999), true
}

// hostSettleAt is when in's host overhead is read: one full average window
// after ready; zero when there is nothing to read.
func (c *schedCore) hostSettleAt(in *inst) time.Time {
	if in.placement.Host == "" || in.prof.Kind != core.KindLlama || in.child == nil || in.readyAt.IsZero() || in.hostMeasured {
		return time.Time{}
	}
	return in.readyAt.Add(max(c.cfg.Defaults.FreeAverageWindow, 0))
}

// measureHostOverheads runs every step: for every ready host on a node, it
// tracks the most the host took in the cycle, and reads its figure once the
// cycle has settled. It also corrects, once, the rows copied from the
// release before device counts (correctPending).
func (c *schedCore) measureHostOverheads() {
	c.correctPending()
	for _, in := range c.insts {
		if in.placement.Host == "" || in.child == nil || in.readyAt.IsZero() || (in.state != stReady && in.state != stDraining) {
			continue
		}
		if in.baseUnsettled[in.placement.Host] {
			if !in.hostMeasured {
				in.hostMeasured = true
				c.log.Debug("no host overhead reading: the base was taken just after a release on the host", "profile", in.prof.Name, "node", c.nodeName(in.placement.Host))
			}
			continue
		}
		if mib, _, ok := c.hostReading(in, false); ok {
			in.hostHigh = max(in.hostHigh, mib)
		}
		at := c.hostSettleAt(in)
		if at.IsZero() || c.now.Before(at) {
			continue
		}
		mib, logHost, ok := c.hostReading(in, true)
		if !ok {
			continue // tried again at the next step
		}
		in.hostMeasured = true
		id := in.placement.Host
		if mib < 0 || mib > needstore.MaxHostOverheadMiB {
			c.log.Warn("host overhead reading out of range; the figure in force stays", "profile", in.prof.Name, "node", c.nodeName(id), "mib", mib)
			c.recordInst(in, history.TLearnedNeed, history.Warn,
				fmt.Sprintf("The host overhead of %s on %s read %d MiB, outside 0 to %d MiB: not used.",
					in.prof.Name, c.nodeName(id), mib, needstore.MaxHostOverheadMiB),
				map[string]any{"node": c.nodeName(id), "host_overhead_reading_mib": mib})
			continue
		}
		if c.discreteHost(id) {
			c.log.Debug("host overhead on a discrete GPU: the cycle's highest reading is stored at a normal stop", "profile", in.prof.Name, "node", c.nodeName(id))
			continue
		}
		c.addHostReading(in, mib, logHost, needstore.CauseLoad)
	}
}

// addHostReading applies one reading of in's host overhead by the
// keep-the-higher rule, stores the row and records it.
func (c *schedCore) addHostReading(in *inst, mib, logHost int, cause string) {
	id, k, shape := in.placement.Host, len(in.placement.Nodes), shapeOf(in.prof)
	e, ok := c.hostOverheadAt(shape, id, k)
	if !ok {
		e = &hostOH{HostOverhead: needstore.HostOverhead{Shape: shape, Node: string(id), Devices: k}}
	}
	var bytes int64
	if base, ok := c.needs_[in.prof.Name]; ok {
		bytes = base.FileBytes
	}
	reset := ok && (e.LlamaBuild != c.llamaBuild || (e.ModelBytes > 0 && bytes > 0 && e.ModelBytes != bytes))
	was := e.MiB
	outcome := e.Add(needstore.HostReading{MiB: mib, At: c.now, Cause: cause}, reset)
	e.LogHostMiB, e.Release, e.LlamaBuild, e.ModelBytes, e.Profile, e.restored = logHost, c.buildRelease, c.llamaBuild, bytes, in.prof.Name, false
	c.putHostOverhead(e)
	c.log.Info("measured host overhead", "profile", in.prof.Name, "node", c.nodeName(id), "devices", k, "reading_mib", mib,
		"in_force_mib", e.MiB, "rule", outcome, "log_host_mib", logHost, "cause", cause)
	var why string
	switch outcome {
	case needstore.HostFirst, needstore.HostRaised:
		why = "the figure in force"
	case needstore.HostKept:
		why = fmt.Sprintf("the figure in force stays %d MiB (keep the higher)", was)
	case needstore.HostLowered:
		why = fmt.Sprintf("three consecutive lower readings: the figure in force is now %d MiB, the highest of them", e.MiB)
	case needstore.HostReset:
		why = "the llama build or the model file changed: the figure in force"
	}
	c.recordInst(in, history.TLearnedNeed, history.Info,
		fmt.Sprintf("Measured the host overhead of %s on %s at %d MiB (%s); %s. host_overhead_mib is %d.",
			in.prof.Name, c.nodeName(id), mib, plural(k, "device"), why, c.cfg.Defaults.HostOverheadMiB),
		map[string]any{"node": c.nodeName(id), "host_overhead_mib": mib, "in_force_mib": e.MiB, "rule": outcome, "devices": k,
			"log_host_mib": logHost, "llama_build": c.llamaBuild, "setting_mib": c.cfg.Defaults.HostOverheadMiB, "cause": cause})
}

// endHostCycle: a cycle that ended abnormally gives the most the host took
// in it as a reading (removeInst). On a discrete-GPU node a normal stop
// after serving at least one request stores the cycle's highest reading.
func (c *schedCore) endHostCycle(in *inst) {
	id := in.placement.Host
	if id == "" || in.readyAt.IsZero() || in.hostHigh <= 0 {
		return
	}
	if !normalStop(in) {
		cause := in.stopReason
		if cause == "" {
			cause = "failed"
		}
		logHost := 0
		if in.child != nil {
			logHost = int(in.child.Load().HostMiB() + 0.999)
		}
		c.addHostReading(in, min(in.hostHigh, needstore.MaxHostOverheadMiB), logHost, cause)
		return
	}
	if c.discreteHost(id) && in.served > 0 && in.hostHigh > 0 {
		logHost := 0
		if in.child != nil {
			logHost = int(in.child.Load().HostMiB() + 0.999)
		}
		c.addHostReading(in, min(in.hostHigh, needstore.MaxHostOverheadMiB), logHost, HostCauseCycleHigh)
	}
}

// HostReadingEvents returns the history's learnedNeed events (Options); the
// rows copied from the release before device counts read their readings
// from it once (correctPending). nil: no history.
type HostReadingEvents func() []history.Event

// correctPending gives every row copied from the release before device
// counts its readings from the event history, once its node is known: the
// readings of host_overhead_mib for the row's shape (from the event's
// profile), node (the first node of the event, the host) and device count
// (the event's node count), on the row's llama build when the event names
// one. The figure in force becomes the highest of them and of the row's
// own; a history line says why when that changes it.
func (c *schedCore) correctPending() {
	for _, e := range c.hostOHs {
		if !e.Pending() {
			continue
		}
		id := core.NodeID(e.Node)
		if _, known := c.raw[id]; !known {
			continue // its name is needed to match the events
		}
		if c.hostEvents == nil && c.hostEventsFn != nil {
			c.hostEvents = c.hostEventsFn()
			if c.hostEvents == nil {
				c.hostEvents = []history.Event{}
			}
		}
		name := c.nodeName(id)
		var rs []needstore.HostReading
		for _, ev := range c.hostEvents {
			mib, ok := numberOf(ev.Data["host_overhead_mib"])
			p := c.cfg.Profiles[ev.Profile]
			if !ok || p == nil || ev.Type != history.TLearnedNeed || len(ev.Nodes) != e.Devices || len(ev.Nodes) == 0 ||
				(ev.Nodes[0] != name && ev.Nodes[0] != e.Node) || shapeOf(p) != e.Shape {
				continue
			}
			if b, _ := ev.Data["llama_build"].(string); b != "" && e.LlamaBuild != "" && b != e.LlamaBuild {
				continue
			}
			cause, _ := ev.Data["cause"].(string)
			rs = append(rs, needstore.HostReading{MiB: mib, At: time.UnixMilli(ev.Ts).UTC(), Cause: cause})
		}
		slices.SortFunc(rs, func(a, b needstore.HostReading) int { return b.At.Compare(a.At) }) // newest first
		was, top := e.MiB, needstore.HostReading{MiB: e.MiB, At: e.MeasuredAt, Cause: e.Cause}
		for _, r := range rs {
			if r.MiB > top.MiB {
				top = r
			}
		}
		if len(rs) == 0 {
			rs = []needstore.HostReading{top}
		}
		if len(rs) > needstore.MaxHostReadings {
			rs = rs[:needstore.MaxHostReadings]
		}
		e.Readings = rs
		e.MiB, e.MeasuredAt, e.Cause = top.MiB, top.At, top.Cause
		c.putHostOverhead(e)
		if top.MiB != was {
			c.log.Info("host overhead corrected from the history: kept the higher of the readings", "node", name, "devices", e.Devices,
				"kept_mib", top.MiB, "was_mib", was)
			c.record(history.TLearnedNeed, history.Info, e.Profile,
				fmt.Sprintf("Kept the higher of the readings of the host overhead on %s (%s, the shape %s measured): %d MiB, not %d MiB. The release before kept only the latest reading.",
					name, plural(e.Devices, "device"), e.Profile, top.MiB, was),
				[]string{name}, "", map[string]any{"node": name, "devices": e.Devices, "kept_mib": top.MiB, "was_mib": was,
					"readings": len(rs)})
		}
	}
}

func numberOf(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	}
	return 0, false
}

// HostOverheadRow is one measured host overhead in GET /api/needs. Used
// says whether plans use it now, as it is or carried from another llama
// build (not with host_overhead_setting_only, or on a discrete-GPU node
// with a below-setting figure from the wrong cause or without fill
// reserve); Profiles are the profiles of its shape. Why explains why a
// below-setting measured figure is not used; empty when the figure is used
// or when another rule decides.
type HostOverheadRow struct {
	Shape      string
	Node       core.NodeID
	NodeName   string
	Devices    int
	MiB        int
	LogHostMiB int
	MeasuredBy string
	MeasuredAt time.Time
	Release    string
	LlamaBuild string
	Cause      string
	Restored   bool
	Used       bool
	Why        string
	Readings   []needstore.HostReading
	Profiles   []string
}

// hostOverheadRows lists the measured host overheads by shape, node and
// device count.
func (c *schedCore) hostOverheadRows() []HostOverheadRow {
	users := map[string][]string{}
	for name, p := range c.cfg.Profiles {
		users[shapeOf(p)] = append(users[shapeOf(p)], name)
	}
	usersOf := func(k hostKey) []string {
		out := []string{}
		for _, name := range users[k.shape] {
			if c.usesHostRow(c.cfg.Profiles[name], k) {
				out = append(out, name)
			}
		}
		slices.Sort(out)
		return out
	}
	setting := max(c.cfg.Defaults.HostOverheadMiB, 0)
	out := []HostOverheadRow{}
	for k, e := range c.hostOHs {
		why := c.discreteLowerRefused(k.node, e, setting)
		r := HostOverheadRow{Shape: k.shape, Node: k.node, NodeName: c.nodeName(k.node), Devices: k.devices, MiB: e.MiB, LogHostMiB: e.LogHostMiB,
			MeasuredBy: e.Profile, MeasuredAt: e.MeasuredAt, Release: e.Release, LlamaBuild: e.LlamaBuild, Cause: e.Cause, Restored: e.restored,
			Used:     !c.cfg.Defaults.HostOverheadSettingOnly && why == "",
			Readings: slices.Clone(e.Readings), Profiles: usersOf(k), Why: why}
		if r.Readings == nil {
			r.Readings = []needstore.HostReading{}
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b HostOverheadRow) int {
		if a.Shape != b.Shape {
			return strings.Compare(a.Shape, b.Shape)
		}
		if a.Node != b.Node {
			return strings.Compare(string(a.Node), string(b.Node))
		}
		return a.Devices - b.Devices
	})
	return out
}

// usesHostRow: p (of the row's shape) can plan with the row of k. A profile
// with forced nodes is hosted on its first one, on as many devices as it
// forces; one without forced nodes may be placed on any node and count.
func (c *schedCore) usesHostRow(p *core.Profile, k hostKey) bool {
	if len(p.ForceNodes) == 0 {
		return true
	}
	first := p.ForceNodes[0]
	return len(p.ForceNodes) == k.devices && (first == string(k.node) || first == c.nodeName(k.node))
}
