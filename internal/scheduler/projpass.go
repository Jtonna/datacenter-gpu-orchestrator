package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/supervise"
)

// The projection pass (design 5.2). Before the first load of a placement
// that has no trusted per-node figures, while every node of it is free, the
// entry waits and the pass runs as a background job: a worker launch on
// each remote node WITHOUT expect_mib (the agent then makes no fit check;
// nothing is loaded on the workers), llama-fit-params against them, then
// the launches are stopped. The outcome comes back as an event; the next
// step plans the load again, with the projection if there is one, and the
// real load sends the projected expect_mib to its own, new launches. The
// pass's launches are never reused for the load (decision 4).
//
// A pass never evicts: a placement whose nodes are held keeps today's
// estimate and refusal, which then says so (decision 2). A failed run is
// remembered per key and not repeated until the key changes.

type (
	effProject struct {
		job  uint64
		spec WorkerLaunchSpec // the pass's worker launches; none for a placement of local devices only
		argv []string
		env  []string
	}
	evProjected struct {
		job uint64
		res fitparams.Result
		err error // the worker launches or the tool failed
		// unstopped are the nodes whose pass launch was not confirmed
		// ended (the agent may still be stopping it and would refuse the
		// load's launch as busy); stopUnknown: none is known to have ended.
		unstopped   []core.NodeID
		stopUnknown bool
		// stopFrom is when the stop of the pass's launches began: their end
		// is seen (core.Node.StopSeenAt) after it but before this event, so
		// the release is dated from it (justReleased waits for a stop seen
		// after the release and two readings since). Zero when unknown.
		stopFrom time.Time
		// probeFailed are the probed nodes whose probe failed: refused, its
		// port not reachable, or ended before the tool ran. err then says
		// so, and the key is not marked failed (probeFailedPass).
		probeFailed []core.NodeID
	}
)

// WorkerStopWaiter is a WorkerLauncher that can stop a load's launches and
// wait for the agents to report them ended (pool.Pool.StopWait). The
// projection pass uses it: the load that follows is sent to the same nodes
// at once, and an agent runs one launch at a time.
type WorkerStopWaiter interface {
	// StopWait stops every launch of iid (plain stop) and returns the nodes
	// whose launch was not confirmed ended.
	StopWait(iid uint64) []core.NodeID
}

// passStopHold is how long a node whose pass launch was not confirmed
// stopped takes no new load: the lease of a launch (20 s, agent contract
// 6.2) is no longer renewed, so the agent ends it by then at the latest.
const passStopHold = 25 * time.Second

// probeCooldown is how long a node whose probe failed gets no probe.
const probeCooldown = 10 * time.Minute

// passBusyWindow: within this long after a pass ended on a node, a busy
// refusal of a launch there is the pass's launch still stopping, not a
// failed load (agents.go workersLaunched).
const passBusyWindow = time.Minute

func (effProject) isEffect() {}
func (evProjected) isEvent() {}

// Projector runs llama-fit-params (Options.Projector).
type Projector interface {
	// Project runs argv with the scheduler's environment plus env and
	// returns its output; fitparams.Run's errors.
	Project(ctx context.Context, argv, env []string) (fitparams.Result, error)
}

// ExecProjector is the real Projector: the program runs with the
// scheduler's environment, every LLAMA_ARG_* variable removed (they would
// override the command line), env applied, under fitparams.Timeout.
type ExecProjector struct{}

// Project implements Projector.
func (ExecProjector) Project(ctx context.Context, argv, env []string) (fitparams.Result, error) {
	return fitparams.Run(ctx, argv, projectionEnv(os.Environ(), env), fitparams.Timeout)
}

// projectionEnv is base without LLAMA_ARG_* and with set applied (names
// compared without case, as on Windows).
func projectionEnv(base, set []string) []string {
	out := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if len(k) >= len("LLAMA_ARG_") && strings.EqualFold(k[:len("LLAMA_ARG_")], "LLAMA_ARG_") {
			continue
		}
		drop := false
		for _, s := range set {
			sk, _, _ := strings.Cut(s, "=")
			drop = drop || strings.EqualFold(k, sk)
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

// projectionPlacement is the placement p's first decision would ask a
// projection of: its forced nodes, else the placer's choice over the free
// nodes (over every node when none fits there), hosted on its first node
// for a node-hosted profile. ok is false when there is none.
func (c *schedCore) projectionPlacement(p *core.Profile) (core.Placement, bool) {
	var pl core.Placement
	if len(p.ForceNodes) > 0 {
		pl = c.hypotheticalPlacement(p)
		if len(pl.Nodes) != len(p.ForceNodes) {
			return core.Placement{}, false
		}
	} else {
		req, _, err := c.request(p)
		if err != nil {
			return core.Placement{}, false
		}
		var perr error
		pl, perr = placer.Place(req, c.freeCandidates(p))
		if perr != nil || len(pl.Nodes) == 0 {
			return core.Placement{}, false
		}
	}
	if p.Host == core.HostNode {
		pl.Host = pl.Nodes[0].ID
	}
	return pl, len(pl.Nodes) > 0
}

// passStandIn is pl with every node that is busy either probed (agent
// contract 6.16: a probe runs beside the node's load, on the probe port,
// so the node itself is measured and nothing waits) or, where its agent
// cannot, swapped for a free node of the same device kind: a projection is
// keyed by device kind, so any node of the kind measures it. probes are
// the nodes the pass probes. ok is false when a kind has no free node left.
// A free node keeps the ordinary pass launch: the tested path, and the
// load that follows the pass goes to the same node.
func (c *schedCore) passStandIn(pl core.Placement) (q core.Placement, probes map[core.NodeID]bool, ok bool) {
	used := map[core.NodeID]bool{}
	for _, pn := range pl.Nodes {
		if c.isFree(pn.ID) {
			used[pn.ID] = true
		}
	}
	q = pl
	q.Nodes = slices.Clone(pl.Nodes)
	for i, pn := range pl.Nodes {
		if c.isFree(pn.ID) {
			continue
		}
		if addr, ok := c.probeAddr(pn.ID); ok {
			if probes == nil {
				probes = map[core.NodeID]bool{}
			}
			used[pn.ID], probes[pn.ID] = true, true
			q.Nodes[i].Addr = addr
			continue
		}
		n, ok := c.node(pn.ID)
		kind := c.kindOf(pn.ID)
		if !ok || kind == "" {
			return core.Placement{}, nil, false
		}
		found := false
		for _, id := range c.sortedNodeIDs() {
			m, ok := c.node(id)
			if !ok || used[id] || !c.isFree(id) || c.kindOf(id) != kind || m.Local != n.Local {
				continue
			}
			used[id], found = true, true
			q.Nodes[i] = core.PlacedNode{ID: id, Addr: m.Addr, Local: m.Local, BudgetMiB: c.liveBudget(id, m), SplitMiB: pn.SplitMiB}
			if pl.Host == pn.ID {
				q.Host = id
			}
			break
		}
		if !found {
			return core.Placement{}, nil, false
		}
	}
	return q, probes, true
}

// ProbeGate is implemented by a view whose nodes' agents may take a probe
// (agent contract 6.16, the pool): the probe's rpc address on the node,
// false when its agent does not advertise probe or is not active.
type ProbeGate interface {
	ProbeAddr(id core.NodeID) (string, bool)
}

// probeAddr is the address of a probe on busy node id, false when none
// may be sent there now: not an agent node, out of the pool's hands
// (unreachable, quarantined, paused, unplaced), its agent without the
// capability, or a probe of another pass running or not confirmed ended.
func (c *schedCore) probeAddr(id core.NodeID) (string, bool) {
	n, ok := c.node(id)
	if !ok || n.Local || !c.agents || !c.eligible(id) || n.Paused || c.unplaced[id] != "" {
		return "", false
	}
	if ns := c.nodes[id]; ns != nil && (ns.probing != 0 || c.now.Before(ns.probeHold) || c.now.Before(ns.probeCool)) {
		return "", false
	}
	g, ok := c.view.(ProbeGate)
	if !ok {
		return "", false
	}
	return g.ProbeAddr(id)
}

// projectionWanted is the pass input for p on pl, or why no pass runs
// there: out of scope, the tool not usable, the release not served, the
// model file's size unknown, per-node figures measured by a load already
// trusted, a trusted projection already kept, or a run that failed for
// this key.
func (c *schedCore) projectionWanted(p *core.Profile, pl core.Placement) (projInput, string) {
	if why := c.projectionScope(p, pl); why != "" {
		return projInput{}, why
	}
	if why := c.toolReady(); why != "" {
		return projInput{}, why
	}
	if c.loadGate != nil {
		if err := c.loadGate(); err != nil {
			return projInput{}, err.Error()
		}
	}
	info, err := c.needAt(p, len(pl.Nodes))
	if err != nil || info.Need.MiB <= 0 {
		return projInput{}, "the need is not known"
	}
	row, in, why := c.projectionFor(p, pl, info.FileBytes)
	switch {
	case row != nil:
		return projInput{}, "projected already"
	case in.key == "":
		return projInput{}, why
	}
	if f, ok := c.proj.failed[in.key]; ok {
		return projInput{}, "the projection failed on " + dateOf(f.at) + ": " + f.reason
	}
	return in, ""
}

// passOf is p's running pass, nil when none.
func (c *schedCore) passOf(name string) *projPass {
	for _, ps := range c.proj.passes {
		if ps.profile == name {
			return ps
		}
	}
	return nil
}

// projectionWaits is the queue step's projection: true while a pass for
// e's profile runs, or when one was just started (the entry waits for its
// outcome). A pass runs for the first placement a decision on the profile
// found no projection of (missing), else for the placement its decision
// would take first (projectionPlacement), on free nodes of the same device
// kinds (passStandIn). False when no pass is wanted or none can run now:
// the decision then refuses for want of a projection, with the reason.
func (c *schedCore) projectionWaits(e *entry) bool {
	p := e.prof
	if p.Kind != core.KindLlama {
		return false
	}
	if c.passOf(p.Name) != nil {
		return true
	}
	var wants []projWant
	for _, k := range slices.Sorted(maps.Keys(c.proj.missing[p.Name])) {
		wants = append(wants, c.proj.missing[p.Name][k])
	}
	if pl, ok := c.projectionPlacement(p); ok {
		wants = append(wants, projWant{prof: p, pl: pl})
	}
	for _, w := range wants {
		in, why := c.projectionWanted(w.prof, w.pl)
		if why != "" {
			continue
		}
		q, probes, ok := c.passStandIn(w.pl)
		if !ok {
			continue
		}
		if len(probes) > 0 || !slices.Equal(placementIDs(q), placementIDs(w.pl)) {
			// the stand-in's own input: its addresses, the same key
			qin, why := c.projectionWanted(w.prof, q)
			if why != "" || qin.key != in.key {
				continue
			}
			in = qin
		}
		c.startPassWith(p, q, in, probes)
		return true
	}
	return false
}

// startPass marks pl's nodes and emits the pass.
func (c *schedCore) startPass(p *core.Profile, pl core.Placement, in projInput) {
	c.startPassWith(p, pl, in, nil)
}

// startPassWith is startPass with the nodes in probes probed (agent
// contract 6.16): they are busy with a load, which keeps them; they are
// marked probing only, never projecting.
func (c *schedCore) startPassWith(p *core.Profile, pl core.Placement, in projInput, probes map[core.NodeID]bool) {
	job := c.next()
	ps := &projPass{job: job, profile: p.Name, in: in, started: c.now}
	spec := WorkerLaunchSpec{IID: job, Profile: p.Name, Label: "projection: " + path.Base(p.Model)}
	for _, pn := range pl.Nodes {
		ps.nodes = append(ps.nodes, pn.ID)
		if probes[pn.ID] {
			c.ns(pn.ID).probing = job
		} else {
			c.ns(pn.ID).projecting = job
		}
		if pn.Local || !c.agents {
			continue // fleet membership: the node's rpc-server is up already
		}
		n, _ := c.node(pn.ID)
		floor := int64(c.cfg.Defaults.WatchdogFloorMiB)
		if n.WatchdogFloorMiB > 0 {
			floor = int64(n.WatchdogFloorMiB)
		}
		// no expect_mib: the agent makes no fit check, and nothing is loaded
		spec.Workers = append(spec.Workers, WorkerTarget{Node: pn.ID, Addr: pn.Addr, MinMemAvailableMiB: floor, Probe: probes[pn.ID]})
	}
	if c.proj.passes == nil {
		c.proj.passes = map[uint64]*projPass{}
	}
	c.proj.passes[job] = ps
	c.setProjState(p.Name, ProjectionRunning, "")
	c.changed = true
	names := c.nodeNames(ps.nodes)
	c.log.Info("projecting node memory with llama-fit-params", "profile", p.Name, "nodes", names, "probed", len(probes), "key", in.key[:12], "argv", strings.Join(in.argv, " "))
	summary := fmt.Sprintf("Projecting the memory of %s on %s with llama-fit-params before its first load there.", p.Name, strings.Join(names, ", "))
	data := map[string]any{"key": in.key, "argv": in.stored, "env": in.env}
	if c.pre.starting { // prewarm.go
		summary = fmt.Sprintf("Projecting the memory of %s on %s with llama-fit-params ahead of any request (pre-warm); nothing is loaded.", p.Name, strings.Join(names, ", "))
		data["prewarm"] = true
	}
	c.record(history.TProjection, history.Info, p.Name, summary, names, "", data)
	c.effects = append(c.effects, effProject{job: job, spec: spec, argv: in.argv, env: in.env})
}

// projected takes a pass's outcome: the nodes are released as after a
// load (their figures may lag), the run is validated (fitparams.Parse) and
// kept, or its failure is remembered for the key.
func (c *schedCore) projected(e evProjected) {
	ps := c.proj.passes[e.job]
	if ps == nil {
		return
	}
	delete(c.proj.passes, e.job)
	for _, id := range ps.nodes {
		ns := c.nodes[id]
		if ns != nil && ns.probing == e.job {
			// a probe: the node's load and state are not touched; a probe
			// not confirmed ended is not followed by another until its
			// lease has run out
			ns.probing = 0
			if e.stopUnknown || slices.Contains(e.unstopped, id) {
				ns.probeHold = c.now.Add(passStopHold)
			}
			continue
		}
		if ns == nil || ns.projecting != e.job {
			continue
		}
		n, _ := c.node(id)
		ns.projecting = 0
		ns.passEnded = c.now
		if !c.agents {
			continue // fleet membership: the pass launched nothing there
		}
		ns.releasedAt, ns.expectStop, ns.heldChanged = c.now, !n.Local, c.now
		if !e.stopFrom.IsZero() && e.stopFrom.Before(c.now) {
			// the launch's end was seen before this event: a release dated
			// now would never see it and wait out the whole window
			ns.releasedAt = e.stopFrom
			ns.passEnded = e.stopFrom // passReleased compares the two
		}
		if !n.Local && (e.stopUnknown || slices.Contains(e.unstopped, id)) {
			// its launch may still be stopping: no load is sent there until
			// the lease has run out (the agent ends the launch by then)
			ns.agentHold = c.now.Add(passStopHold)
			c.log.Warn("projection pass launch not confirmed stopped; the node takes no new load until its lease has run out",
				"profile", ps.profile, "node", c.nodeName(id), "hold", passStopHold)
		}
	}
	c.changed = true
	names := c.nodeNames(ps.nodes)
	err := e.err
	if err != nil && len(e.probeFailed) > 0 {
		c.probeFailedPass(ps, e)
		return
	}
	var proj fitparams.Projection
	if err == nil {
		proj, err = fitparams.Parse(e.res.Stdout, ps.in.devices, ps.in.bytes)
	}
	if err == nil && proj.Build != "" && !fitparams.SameBuild(proj.Build, c.proj.build) {
		err = fmt.Errorf("the tool printed llama build %s, not the build %s checked at start", proj.Build, c.proj.build)
	}
	if err == nil && !c.buildsAgree(c.proj.build) {
		err = fmt.Errorf("the llama build in use changed during the run")
	}
	if err != nil {
		reason := err.Error()
		if c.proj.failed == nil {
			c.proj.failed = map[string]projFail{}
		}
		c.proj.failed[ps.in.key] = projFail{shape: ps.in.shape, reason: reason, at: c.now}
		c.setProjState(ps.profile, ProjectionFailed, reason)
		data := map[string]any{"key": ps.in.key, "reason": reason, "argv": ps.in.stored}
		if re, ok := err.(*fitparams.RunError); ok && re.Stderr != "" {
			data["stderr"] = re.Stderr
		} else if e.res.Stderr != "" {
			data["stderr"] = e.res.Stderr
		}
		c.log.Warn("node memory projection failed; loads of this placement are refused until the llama build, the model file or the arguments change", "profile", ps.profile, "nodes", names, "reason", reason)
		c.record(history.TProjection, history.Warn, ps.profile,
			fmt.Sprintf("The memory projection of %s on %s failed (%s); loads of it are refused, and the projection is not run again for these device kinds, split, model file and llama build.",
				ps.profile, strings.Join(names, ", "), reason), names, "", data)
		return
	}
	argv := ps.in.stored
	if e.res.TextFallback {
		argv, _ = fitparams.TextArgv(argv) // as run
	}
	host := storedFigures(proj.Host.Figures, proj.Host.Draft)
	host.ResidentMiB, host.LazyMiB = proj.Host.ResidentMiB, proj.Host.LazyMiB
	row := &projRow{Projection: needstore.Projection{Key: ps.in.key, Shape: ps.in.shape, Doc: needstore.ProjectionDoc{
		Schema: needstore.ProjectionSchema, Key: ps.in.keyDoc, Profile: ps.profile, Argv: argv, Env: ps.in.env,
		Host:       host,
		LlamaBuild: c.proj.build, Release: c.buildRelease, ModelBytes: ps.in.bytes, MeasuredAt: c.now, ToolMS: e.res.Took.Milliseconds(),
		LazySplit: proj.LazySplit, FitBuild: proj.Build, Fit: proj.Raw,
		ScratchKnown: proj.ScratchKnown, NCtx: proj.NCtx, FlashAttn: proj.FlashAttn, KVQuant: proj.KVQuant}}}
	perNode := make([]map[string]any, 0, len(proj.Devices))
	for i, d := range proj.Devices {
		// in --device order, by kind: the row serves any node set of these kinds
		node := ps.nodes[ps.in.order[i]]
		row.Doc.Devices = append(row.Doc.Devices, needstore.ProjectionDevice{Name: d.Name, Kind: ps.in.kinds[i], Node: string(node),
			ToolKind: d.Kind, Backend: d.Backend, ProjectionFigures: storedFigures(d.Figures, d.Draft)})
		pn := map[string]any{"node": c.nodeName(node), "kind": ps.in.kinds[i], "device": d.Name, "model_mib": d.ModelMiB, "context_mib": d.ContextMiB, "compute_mib": d.ComputeMiB}
		if proj.LazySplit {
			pn["output_mib"], pn["self_mib"] = d.OutputMiB, d.SelfMiB
		}
		perNode = append(perNode, pn)
	}
	c.putProjection(row)
	c.setProjState(ps.profile, ProjectionUsed, "")
	c.log.Info("node memory projected", "profile", ps.profile, "nodes", names, "per_node", perNode, "host_model_mib", proj.Host.ModelMiB,
		"host_lazy_mib", proj.Host.LazyMiB, "lazy_split", proj.LazySplit, "text_fallback", e.res.TextFallback, "tool_ms", e.res.Took.Milliseconds())
	data := map[string]any{"key": ps.in.key, "per_node": perNode, "host": proj.Host, "tool_ms": e.res.Took.Milliseconds(), "llama_build": c.proj.build}
	if e.res.TextFallback {
		data["text_fallback"] = true
	}
	c.record(history.TProjection, history.Info, ps.profile,
		fmt.Sprintf("Projected the memory of %s on %s with llama-fit-params; its loads on nodes of these device kinds are planned with these figures.",
			ps.profile, strings.Join(names, ", ")), names, "", data)
}

// probeFailedPass takes a pass that failed because of a probe: not the
// key's failure (the tool did not run, or ran against a probe that was
// gone), so nothing is remembered for the key. The failed nodes get no
// probe for probeCooldown; the next pass waits for a free node of their
// kind, as without probes.
func (c *schedCore) probeFailedPass(ps *projPass, e evProjected) {
	reason := e.err.Error()
	until := c.now.Add(probeCooldown)
	failed := c.nodeNames(e.probeFailed)
	for _, id := range e.probeFailed {
		ns := c.ns(id)
		ns.probeCool, ns.probeCoolWhy = until, reason
	}
	why := fmt.Sprintf("the probe on %s failed (%s); waiting for a free node of its kind", strings.Join(failed, ", "), reason)
	c.setProjState(ps.profile, ProjectionNotRun, why)
	c.log.Warn("projection probe failed; no probe is sent to the node for a while, and the pass waits for a free node of its kind",
		"profile", ps.profile, "nodes", failed, "reason", reason, "cooldown", probeCooldown)
	c.record(history.TProjection, history.Warn, ps.profile,
		fmt.Sprintf("The memory projection of %s could not run: the probe on %s failed (%s). No probe is sent there for %v; the projection waits for a free node of its kind.",
			ps.profile, strings.Join(failed, ", "), reason, probeCooldown), failed, "",
		map[string]any{"key": ps.in.key, "reason": reason, "probe_failed": failed, "cooldown_s": int(probeCooldown.Seconds())})
}

// probeCooldownRows lists the nodes in a probe cooldown, by name.
func (c *schedCore) probeCooldownRows() []ProbeCooldownRow {
	out := []ProbeCooldownRow{}
	for id, ns := range c.nodes {
		if c.now.Before(ns.probeCool) {
			out = append(out, ProbeCooldownRow{Node: c.nodeName(id), Until: ns.probeCool, Reason: ns.probeCoolWhy})
		}
	}
	slices.SortFunc(out, func(a, b ProbeCooldownRow) int { return strings.Compare(a.Node, b.Node) })
	return out
}

// storedFigures is a projection line as the store keeps it.
func storedFigures(f fitparams.Figures, d *fitparams.Draft) needstore.ProjectionFigures {
	out := needstore.ProjectionFigures{ModelMiB: f.ModelMiB, ContextMiB: f.ContextMiB, ComputeMiB: f.ComputeMiB, OutputMiB: f.OutputMiB, SelfMiB: f.SelfMiB, ScratchMiB: f.ScratchMiB}
	if d != nil {
		out.Draft = &needstore.ProjectionDraft{ModelMiB: d.ModelMiB, ContextMiB: d.ContextMiB, ComputeMiB: d.ComputeMiB, OutputMiB: d.OutputMiB, SelfMiB: d.SelfMiB, ScratchMiB: d.ScratchMiB}
	}
	return out
}

// nodeNames is ids by their names.
func (c *schedCore) nodeNames(ids []core.NodeID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = c.nodeName(id)
	}
	return out
}

// runProjection is the pass's background job: the worker launches (always
// stopped afterwards), then the tool.
func (s *Scheduler) runProjection(ctx context.Context, w WorkerLauncher, ef effProject) (res fitparams.Result, unstopped []core.NodeID, err error) {
	res, unstopped, _, _, err = s.runProjectionAt(ctx, w, ef)
	return res, unstopped, err
}

// runProjectionAt is runProjection; stopFrom is when the stop of the pass's
// launches began (zero when it launched none). The pool sees their end
// (core.Node.StopSeenAt) at or after it, before the outcome is posted.
// probeFailed are the probes (WorkerTarget.Probe) that failed: refused,
// not reachable from here before the tool runs, or gone (exited, or no
// longer reachable) when the tool failed; err then names them.
func (s *Scheduler) runProjectionAt(ctx context.Context, w WorkerLauncher, ef effProject) (res fitparams.Result, unstopped []core.NodeID, stopFrom time.Time, probeFailed []core.NodeID, err error) {
	if len(ef.spec.Workers) > 0 && w == nil {
		return fitparams.Result{}, nil, time.Time{}, nil, fmt.Errorf("worker launches without an agent pool")
	}
	probes := map[core.NodeID]string{}
	for _, wt := range ef.spec.Workers {
		if wt.Probe {
			probes[wt.Node] = wt.Addr
		}
	}
	var exitMu sync.Mutex
	exited := map[core.NodeID]bool{}
	if len(ef.spec.Workers) > 0 {
		// The launches are stopped before the outcome is posted, and the
		// agents' report that they ended is waited for: the load follows on
		// the same nodes at once (projection-pass-then-load fix).
		defer func() {
			if s.opts.Clock != nil { // a bare Scheduler (tests) has none
				stopFrom = s.opts.Clock.Now()
			}
			unstopped = stopPass(w, ef)
		}()
		lctx, cancel := context.WithTimeout(ctx, max(s.cfg.Load().Defaults.WorkerStartTimeout, time.Second)+5*time.Second)
		lr := w.Launch(lctx, ef.spec, func(r WorkerReport) {
			if r.Exit != nil {
				func() {
					exitMu.Lock()
					defer supervise.Unlocked("scheduler", exitMu.Unlock)
					exited[r.Node] = true
				}()
			}
		})
		cancel()
		if lr.Reason != "" {
			if _, ok := probes[lr.Node]; ok {
				return fitparams.Result{}, nil, time.Time{}, []core.NodeID{lr.Node}, fmt.Errorf("probe on %s: %s: %s", lr.Node, lr.Reason, lr.Message)
			}
			return fitparams.Result{}, nil, time.Time{}, nil, fmt.Errorf("worker launch on %s: %s: %s", lr.Node, lr.Reason, lr.Message)
		}
		// a probe's port must take a connection from here (a firewall may
		// let the agent's port through and drop the probe's)
		if bad, msg := s.probesDown(ctx, probes, nil); len(bad) > 0 {
			return fitparams.Result{}, nil, time.Time{}, bad, fmt.Errorf("probe not reachable: %s", msg)
		}
	}
	pr := s.opts.Projector
	if pr == nil {
		pr = ExecProjector{}
	}
	res, err = pr.Project(ctx, ef.argv, ef.env)
	if fitparams.RefusedJSON(ef.argv, res, err) && ctx.Err() == nil {
		// a tool of a build before the JSON form refuses --fit-print json:
		// once more with the text form (instance.FitPrintArgs)
		if text, ok := fitparams.TextArgv(ef.argv); ok {
			res, err = pr.Project(ctx, text, ef.env)
			res.TextFallback = true
		}
	}
	if err != nil && len(probes) > 0 && ctx.Err() == nil {
		// the tool failed: a probe that ended meanwhile is the cause, not
		// the key
		gone := func() map[core.NodeID]bool {
			exitMu.Lock()
			defer supervise.Unlocked("scheduler", exitMu.Unlock)
			return maps.Clone(exited)
		}()
		if bad, msg := s.probesDown(ctx, probes, gone); len(bad) > 0 {
			return res, nil, time.Time{}, bad, fmt.Errorf("probe ended before the tool finished: %s (tool: %v)", msg, err)
		}
	}
	return res, nil, time.Time{}, nil, err
}

// probesDown are the probes of probes that exited (gone) or whose address
// takes no connection from here, by node, and a message naming them.
func (s *Scheduler) probesDown(ctx context.Context, probes map[core.NodeID]string, gone map[core.NodeID]bool) ([]core.NodeID, string) {
	dial := s.opts.ProbeDial
	if dial == nil {
		dial = func(ctx context.Context, addr string) error {
			var d net.Dialer
			dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			c, err := d.DialContext(dctx, "tcp", addr)
			if err == nil {
				c.Close()
			}
			return err
		}
	}
	var bad []core.NodeID
	var msgs []string
	for _, id := range slices.Sorted(maps.Keys(probes)) {
		switch {
		case gone[id]:
			bad, msgs = append(bad, id), append(msgs, string(id)+": exited")
		default:
			if err := dial(ctx, probes[id]); err != nil {
				bad, msgs = append(bad, id), append(msgs, fmt.Sprintf("%s: %s: %v", id, probes[id], err))
			}
		}
	}
	return bad, strings.Join(msgs, "; ")
}

// stopPass stops the pass's launches and returns the nodes whose launch is
// not confirmed ended: with a launcher that cannot wait, every node.
func stopPass(w WorkerLauncher, ef effProject) []core.NodeID {
	if sw, ok := w.(WorkerStopWaiter); ok {
		return sw.StopWait(ef.job)
	}
	w.Stop(ef.job, nil)
	out := make([]core.NodeID, 0, len(ef.spec.Workers))
	for _, wt := range ef.spec.Workers {
		out = append(out, wt.Node)
	}
	return out
}

// afterPass: a projection pass ended on node id less than passBusyWindow
// ago.
func (c *schedCore) afterPass(id core.NodeID) bool {
	ns := c.nodes[id]
	return ns != nil && !ns.passEnded.IsZero() && c.now.Sub(ns.passEnded) < passBusyWindow
}

// passReleased: the last release of node id was a projection pass's.
func (c *schedCore) passReleased(id core.NodeID) bool {
	ns := c.nodes[id]
	return ns != nil && !ns.passEnded.IsZero() && ns.passEnded.Equal(ns.releasedAt)
}

// passSettling: node id was just released by a projection pass and its
// figures are not yet known to be taken after the pass's launch ended (the
// wait justReleased applies to a refusal: the stop seen and two readings
// since, or the free_average_window). The node takes no new load
// meanwhile (noNewLoad), so the load that follows the pass starts from a
// settled free figure: its launches are not refused as busy, and its base
// is one the runtime residual can be read against (projresidual.go).
func (c *schedCore) passSettling(id core.NodeID) bool {
	return c.passReleased(id) && c.nodes[id].expectStop && c.justReleased(id)
}

// projectionPending: pl of llama profile p has no projection yet only
// because none has run: llama-fit-params is ready, none failed for it and
// its input can be built. A request runs the projection before it decides;
// a plan shows the placement with the projection still to run.
func (c *schedCore) projectionPending(p *core.Profile, pl core.Placement) bool {
	_, ok := c.pendingKey(p, pl)
	return ok
}

// pendingKey is projectionPending with the projection's key.
func (c *schedCore) pendingKey(p *core.Profile, pl core.Placement) (string, bool) {
	if p.Kind != core.KindLlama || c.toolReady() != "" {
		return "", false
	}
	info, err := c.needAt(p, len(pl.Nodes))
	if err != nil {
		return "", false
	}
	row, in, why := c.projectionFor(p, pl, info.FileBytes)
	if row != nil || why != noProjectionYet {
		return "", false
	}
	if _, failed := c.proj.failed[in.key]; failed {
		return "", false
	}
	return in.key, true
}

// pendingPlanText is a plan's reason for a placement whose projection has
// not run yet.
const pendingPlanText = "placed before llama.cpp's projection of these nodes: a request runs llama-fit-params first and starts the load only if its figures fit"

// notProjectedWhy is why a llama placement is not decided yet: no
// projection of pl is kept. Every llama fit is decided on one; the pass that
// makes it runs when the placement's nodes are free (projectionWaits).
func (c *schedCore) notProjectedWhy(p *core.Profile, pl core.Placement) string {
	if info, err := c.needAt(p, len(pl.Nodes)); err == nil {
		if _, _, why := c.projectionFor(p, pl, info.FileBytes); why != "" && why != noProjectionYet {
			return "no llama.cpp projection of this placement: " + why
		}
	}
	if why := c.toolReady(); why != "" {
		return "no llama.cpp projection can be made: " + why
	}
	in, why := c.projectionWanted(p, pl)
	switch {
	case why != "" && strings.HasPrefix(why, "the projection failed"):
		return why
	case why != "":
		return "waiting for llama.cpp's projection of this placement: " + why
	case c.passOf(p.Name) != nil:
		return "waiting for llama.cpp's projection of this placement: it runs now"
	}
	_ = in
	return "waiting for llama.cpp's projection of this placement: it runs before the first load there, once one node of each device kind in it is free"
}

// projectionRefused is why a load of p is refused for want of a projection:
// the projection of the placement it would take failed (a failed key is not
// run again until the build, the model file or the arguments change), or
// llama-fit-params is missing. "" otherwise: a pass that has not run yet is
// waited for.
func (c *schedCore) projectionRefused(p *core.Profile) string {
	if p.Kind != core.KindLlama {
		return ""
	}
	pl, ok := c.projectionPlacement(p)
	if !ok {
		return ""
	}
	info, err := c.needAt(p, len(pl.Nodes))
	if err != nil {
		return ""
	}
	row, in, _ := c.projectionFor(p, pl, info.FileBytes)
	if row != nil {
		return ""
	}
	var ids []core.NodeID
	for _, pn := range pl.Nodes {
		ids = append(ids, pn.ID)
	}
	nodes := strings.Join(c.nodeNames(ids), ", ")
	if in.key == "" {
		if why := c.hostPlacementError(p, pl); why != "" {
			return fmt.Sprintf("profile %s: %s", p.Name, why) // no projection (and no load) can be made
		}
		if _, err := c.projectionInput(p, pl, info.FileBytes); errors.As(err, new(projArgsError)) {
			return fmt.Sprintf("profile %s: no memory projection can be made for its placement on %s: %v", p.Name, nodes, err)
		}
		return ""
	}
	if f, ok := c.proj.failed[in.key]; ok {
		return fmt.Sprintf("profile %s: llama.cpp's memory projection of its placement on %s failed on %s (%s); it is not run again until the llama build, the model file or the profile's arguments change",
			p.Name, nodes, dateOf(f.at), f.reason)
	}
	if c.proj.toolErr != "" {
		return fmt.Sprintf("profile %s: no memory projection can be made for its placement on %s: %s", p.Name, nodes, c.proj.toolErr)
	}
	return ""
}
