package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// hostReserveMiB is the system RAM reserve a discrete-GPU host keeps for
// checkpoints and the prompt cache (besides the input layer).
const hostReserveMiB = 4096

// A host chosen at load time. A profile without force_nodes whose
// host word is node, or says nothing while the setting auto_host is on, is
// placed as any automatic profile: the placer picks the nodes for the
// server-hosted need. A profile forced to two nodes or more that says
// nothing about its host is, with auto_host on, chosen for the same way
// among its forced nodes (forced-profile follow-up): so a forced split no
// longer runs a host on the scheduler's machine that holds no layers.
// host: node with force_nodes keeps its own rule (the first forced node,
// no fallback), host: server is never chosen for, and a profile forced to
// one node keeps the scheduler's machine unless it says host: node.
// At the start of the load the scheduler then picks one
// of those nodes to host it: a node that can host (its agent offers
// host_launch, it is not the scheduler's machine) and that keeps its
// reservation with the host process added (host_overhead_mib, or what was
// measured there, with the margin met). The node with the most room left
// wins; it becomes the first device, as the first forced node of a host:
// node profile is. When no node can, the scheduler's machine hosts, as
// before, and the load's history says why.
//
// The instance then runs a copy of the profile with Host = node (inst.prof;
// the configured profile is inst.baseProf), so everything after the start
// (memory accounting, expect_mib, the need shape host=node, the learned
// needs and host overheads it records, the load timeout, leases) is that of
// a forced host on a node. The configured profile keeps its server shape:
// the next load is planned as a server-hosted one and chooses again. For a
// forced profile the copy also lists the chosen node first in force_nodes,
// its tensor_split weight moved with it (and the placement's split the
// same way), so the copy is exactly a host: node profile forced to the
// chosen order: the host overhead rows of that node (usesHostRow), the
// worker order and the split the host launch passes all follow from it.

// autoHost: p's host is chosen at load time (see above).
func (c *schedCore) autoHost(p *core.Profile) bool {
	if p == nil || !c.agents || p.Kind != core.KindLlama || p.Host == core.HostNode {
		return false
	}
	switch p.HostWord {
	case core.HostNode:
		return len(p.ForceNodes) == 0 // with force_nodes: the first one (Host is node)
	case core.HostServer:
		return false
	}
	if len(p.ForceNodes) == 1 {
		return false // a single forced node: unchanged (host: node to host there)
	}
	return c.cfg.Defaults.AutoHost
}

// hostChoice is the outcome of chooseHost.
type hostChoice struct {
	prof *core.Profile  // the profile the instance runs: a copy with Host = node, or p
	pl   core.Placement // the placement: the host first and pl.Host set, or as given
	node core.NodeID    // the host; "" for the scheduler's machine
	why  string         // in words: which node hosts and why, or why none could
	// inputErr is the error that kept a shared-memory node from hosting: the
	// model's input layer could not be read (hostinput.go), so its figure is
	// not known and no figure would be a charge.
	inputErr error
	// room is what remains on the host node after its share, the host
	// process and the margin (MiB); overhead is the host process's figure.
	room, overhead int
	// refused is non-empty when the server is off and cannot host (the load
	// must not start, the request waits).
	refused string
}

// hostedCopy is p hosted on node id: the profile an auto-hosted instance
// runs. A forced profile's copy lists id first in force_nodes, with its
// tensor_split weight moved the same way.
func (c *schedCore) hostedCopy(p *core.Profile, id core.NodeID) *core.Profile {
	q := *p
	q.Host = core.HostNode
	if len(p.ForceNodes) == 0 {
		return &q
	}
	j := slices.IndexFunc(p.ForceNodes, func(f string) bool {
		if f == string(id) || f == c.nodeName(id) {
			return true
		}
		r, err := c.view.Resolve(f)
		return err == nil && r == id
	})
	q.ForceNodes = toFront(p.ForceNodes, j)
	if len(p.TensorSplit) == len(p.ForceNodes) {
		q.TensorSplit = toFront(p.TensorSplit, j)
	}
	return &q
}

// toFront is a copy of s with s[i] moved to the front, the rest in order
// (s itself when i is out of range).
func toFront[T any](s []T, i int) []T {
	if i < 0 || i >= len(s) {
		return s
	}
	out := make([]T, 0, len(s))
	out = append(out, s[i])
	out = append(out, s[:i]...)
	return append(out, s[i+1:]...)
}

// chooseHost picks the host of an auto-hosted load of p on pl (autoHost).
// gate: also run the reservation gate on the chosen placement (a real start;
// a plan passes false, so it never moves the gate's mark). A choice whose
// placement has more nodes than the profile's max_nodes is refused
// (maxnodes.go): the request waits with that reason.
func (c *schedCore) chooseHost(p *core.Profile, pl core.Placement, gate bool) hostChoice {
	ch := c.capHostChoice(p, c.fewerStages(p, pl, c.chooseHostAs(p, pl, gate), gate)) // stages.go, maxnodes.go
	if ch.refused == "" || !c.capBlockedHost(p, ch) {
		return ch
	}
	return c.chooseHostWithinCap(p, pl, gate, ch) // maxnodes.go
}

// chooseHostAs is chooseHost on pl's own nodes: a placed node hosts, or a
// node outside pl is added as the host, or the scheduler's machine hosts.
func (c *schedCore) chooseHostAs(p *core.Profile, pl core.Placement, gate bool) hostChoice {
	out := hostChoice{prof: p, pl: pl}
	if !c.autoHost(p) {
		return out
	}
	refuse := func(why string) hostChoice {
		out.refused = why
		return out
	}
	server := func(why string) hostChoice {
		if c.serverOff() {
			return refuse("server is off and cannot host: " + why)
		}
		// pl.Host stays "": the scheduler's machine runs its own host child;
		// a host launch goes to a node's agent only (hostOf, hostPlacementError)
		out.why = "hosted on " + c.serverName() + ": " + why
		return out
	}
	if len(pl.Nodes) == 0 {
		return server("no node is placed")
	}
	for _, n := range pl.Nodes {
		if n.Local {
			return server("the placement uses the scheduler's machine, whose device only its own llama-server can use")
		}
	}
	cands, nots, why, inputErr := c.hostCands(p, pl)
	if why == hostProjectionPending {
		// the hosted placement is projected first (projectionWaits runs the
		// pass the memory rows asked for); falling back to the server now
		// would decide the host before its figures are known
		return refuse(why)
	}
	if why != "" {
		return server(why)
	}
	out.inputErr = inputErr
	// the most room first; for discrete-GPU nodes ramRoom is primary and
	// gpuRoom is the tie-break; for shared-memory nodes room is the GPU room.
	slices.SortStableFunc(cands, func(a, b hostCand) int {
		switch {
		case a.ramRoom > 0 && b.ramRoom > 0: // both discrete-GPU; a mixed pair compares room
			// both discrete-GPU: RAM room primary
			ar, br := a.ramRoom, b.ramRoom
			if ar == br {
				return b.gpuRoom - a.gpuRoom
			}
			return br - ar
		default:
			// all shared-memory: use room as before
			return b.room - a.room
		}
	})
	for _, k := range cands {
		if gate {
			if why := c.reserveGate(k.prof, k.pl, nil); why != "" {
				nots = append(nots, fmt.Sprintf("%s: %s", c.nodeName(k.id), why))
				continue
			}
		}
		return hostChoice{prof: k.prof, pl: k.pl, node: k.id, room: k.room, overhead: k.overhead,
			why: fmt.Sprintf("hosted on %s: it offers host_launch and keeps %d MiB after its share, the host process (%d MiB) and the margin", c.nodeName(k.id), k.room, k.overhead)}
	}
	if gate && len(cands) > 0 {
		c.reserveGate(p, pl, nil) // the gate's mark is the server-hosted placement again (checkGated)
	}
	// No placed node can host: try extra (non-placed) online idle nodes.
	extra, extraReasons := c.extraHosts(p, pl, nots, gate)
	if extra != nil {
		return hostChoice{prof: extra.prof, pl: extra.pl, node: extra.id, room: extra.room, overhead: extra.overhead,
			why: fmt.Sprintf("hosted on %s: no placed node can host (%s); it keeps %d MiB", c.nodeName(extra.id), strings.Join(extraReasons, "; "), extra.room)}
	}
	// No extra host fits. If the server is on, it hosts as before.
	if !c.serverOff() {
		return server("no placed node can host: " + strings.Join(extraReasons, "; "))
	}
	// Server is off and nothing fits: refuse (do not fall back to the server).
	out.why = "none of the placed nodes or extra hosts can host: " + strings.Join(extraReasons, "; ")
	out.refused = out.why
	return out
}

// hostProjectionPending is hostCands' why when a node that can host has no
// projection of the placement hosted on it yet, but one can be made: the
// load waits for that pass instead of falling back to the server.
const hostProjectionPending = "waiting for llama.cpp's projection of the placement hosted on a node"

// hostCand is one placed node that can host p, with the placement it would
// run on (the node first) and the hosted copy's room figures.
type hostCand struct {
	pl               core.Placement
	prof             *core.Profile
	id               core.NodeID
	room, overhead   int
	ramRoom, gpuRoom int // for sorting discrete-GPU hosts: RAM room first, GPU tie-break
	share            int // the host's share of the model file (MiB): the layers its device runs
}

// hostCands evaluates every placed node of pl as a host candidate of p.
// nots collects why a node cannot host (the server-hosted fallback names
// them); inputErr is the first input-layer read error that kept a node from
// hosting (hostinput.go); why is non-empty when the question cannot be
// answered at all (the memory need is not known) and the placement must
// fall back to the scheduler's machine.
func (c *schedCore) hostCands(p *core.Profile, pl core.Placement) (cands []hostCand, nots []string, why string, inputErr error) {
	for i, pn := range pl.Nodes {
		name := c.nodeName(pn.ID)
		if g, ok := c.view.(HostGate); ok {
			if ok, why := g.CanHost(pn.ID); !ok {
				nots = append(nots, fmt.Sprintf("%s cannot host (%s)", name, why))
				continue
			}
		}
		q := pl
		q.Nodes = toFront(pl.Nodes, i)
		if len(pl.TensorSplit) == len(pl.Nodes) {
			q.TensorSplit = toFront(pl.TensorSplit, i) // a forced split: the weight moves with its node
		}
		q.Host = pn.ID
		hp := c.hostedCopy(p, pn.ID)
		if len(q.TensorSplit) == 0 && len(hp.TensorSplit) == 0 {
			// a split from the budgets: the host weighs its room after the
			// host process, so its layers and the process fit together
			// (and the output layer when its device is named last, deviceorder.go)
			q.HostReserveMiB = c.hostOverhead(hp, q, pn.ID) + c.outputLayerOn(hp, q, pn.ID)
		}
		rows, ok := c.memoryRows(hp, q, map[string]bool{p.Name: true})
		if !ok {
			if c.projectionPending(hp, q) {
				return nil, nil, hostProjectionPending, inputErr
			}
			return nil, nil, "the memory need is not known, so no node's room for the host can be checked", inputErr
		}
		r := rows[0]
		if r.RemainsMiB < 0 {
			nots = append(nots, fmt.Sprintf("%s has no room for the host (short by %d MiB with the host process's %d MiB (%s) and the margin)", name, -r.RemainsMiB, r.HostOverheadMiB, r.HostOverheadSource))
			continue
		}
		if w, short := shortWorker(rows[1:]); short > 0 {
			nots = append(nots, fmt.Sprintf("%s as host leaves %s short by %d MiB (its share grows when the host's shrinks for the host process's %d MiB (%s))", name, w, short, r.HostOverheadMiB, r.HostOverheadSource))
			continue
		}
		// Discrete-GPU hosts also need system RAM for the input layer and
		// host reserve (checkpoints/prompt cache).  Shared-memory nodes use
		// the row's room as before.
		n, _ := c.node(pn.ID)
		if !n.SharedMemory {
			// For discrete-GPU nodes, also check system RAM against the
			// projected host buffers. Without a projection the reservation
			// gate waits for one.
			if in, ok := c.hostRAMNeed(hp, q); ok {
				memAvailable := n.MemAvailableMiB
				if n.MemAvailableAvgKnown {
					memAvailable = n.MemAvailableAvgMiB
				}
				if memAvailable == 0 {
					nots = append(nots, fmt.Sprintf("%s cannot host (system RAM unknown)", name))
					continue
				}
				ramNeed := in + hostReserveMiB
				ramRoom := memAvailable - ramNeed
				if ramRoom < 0 {
					nots = append(nots, fmt.Sprintf("%s has %d MiB RAM free, needs %d MiB (projected host buffers %d + %d reserve)", name, memAvailable, ramNeed, in, hostReserveMiB))
					continue
				}
				cands = append(cands, hostCand{pl: q, prof: hp, id: pn.ID, room: ramRoom, overhead: r.HostOverheadMiB, ramRoom: ramRoom, gpuRoom: r.FreeNowMiB})
				continue
			}
		}
		cands = append(cands, hostCand{pl: q, prof: hp, id: pn.ID, room: r.RemainsMiB, overhead: r.HostOverheadMiB})
	}
	return cands, nots, "", inputErr
}

// extraHosts looks for online, not switched-off, not paused, idle nodes
// outside pl that pass CanHost and have room for p's host process. It
// returns the best candidate (most room) and reasons why each node was
// rejected. The reasons already include nots (why placed nodes failed).
func (c *schedCore) extraHosts(p *core.Profile, pl core.Placement, nots []string, gate bool) (*hostCand, []string) {
	placed := make(map[core.NodeID]bool, len(pl.Nodes))
	for _, pn := range pl.Nodes {
		placed[pn.ID] = true
	}
	extraCands, reasons, _ := c.extraHostCands(p, pl, placed, nots, gate)
	if extraCands == nil {
		return nil, reasons
	}
	// RAM room first for discrete-GPU, GPU room as tie-break; shared-memory
	// nodes use room as before.
	slices.SortStableFunc(extraCands, func(a, b hostCand) int {
		switch {
		case a.ramRoom > 0 && b.ramRoom > 0: // both discrete-GPU; a mixed pair compares room
			ar, br := a.ramRoom, b.ramRoom
			if ar == br {
				return b.gpuRoom - a.gpuRoom
			}
			return br - ar
		default:
			return b.room - a.room
		}
	})
	return &extraCands[0], reasons
}

// extraHostCands returns the host candidates among online idle nodes
// outside the placement and its reasons; reasons includes nots (why placed
// nodes failed). pending are the nodes whose hosted layout waits for its
// projection, by projection key (its reason says so too).
func (c *schedCore) extraHostCands(p *core.Profile, pl core.Placement,
	placed map[core.NodeID]bool, nots []string, gate bool) ([]hostCand, []string, map[core.NodeID]string) {
	var pending map[core.NodeID]string
	var cands []hostCand
	var reasons []string
	// Copy placed-node reasons so the refusal lists everything.
	if nots != nil {
		reasons = append(reasons, nots...)
	}
	for _, n := range c.raw {
		if placed[n.ID] || n.Local {
			continue
		}
		if !n.Online {
			reasons = append(reasons, fmt.Sprintf("%s is not online", c.nodeName(n.ID)))
			continue
		}
		if c.unplaced[n.ID] != "" {
			reasons = append(reasons, fmt.Sprintf("%s is unplaced (%s)", c.nodeName(n.ID), c.unplaced[n.ID]))
			continue
		}
		if c.excluded(n) {
			reasons = append(reasons, fmt.Sprintf("%s is excluded", c.nodeName(n.ID)))
			continue
		}
		if c.agentHeld(n.ID) {
			reasons = append(reasons, fmt.Sprintf("%s is agent-held", c.nodeName(n.ID)))
			continue
		}
		if !c.isIdle(n.ID) {
			reasons = append(reasons, fmt.Sprintf("%s is busy with another instance", c.nodeName(n.ID)))
			continue
		}
		// Idle is not free: a node settling after its last unload, claimed by
		// a waiting entry or running a projection pass takes no load
		// (startInstance refuses it).
		if ns := c.nodes[n.ID]; ns != nil && (ns.settle != setNone || ns.claim != "" || ns.projecting != 0) {
			why := "projecting"
			switch {
			case ns.settle != setNone:
				why = ns.settle.String()
			case ns.claim != "":
				why = "claimed by " + ns.claim
			}
			reasons = append(reasons, fmt.Sprintf("%s is not free (%s)", c.nodeName(n.ID), why))
			// A discrete-GPU host settling after its own unload is the host
			// rule B would rank first, and it is free again within seconds:
			// fewerStages waits for it (settleWaitBound) instead of taking a
			// slower host. A shared-memory node is the last choice anyway.
			if (ns.settle == setWaiting || ns.settle == setFetching) && ns.claim == "" && ns.projecting == 0 && !n.SharedMemory {
				if pending == nil {
					pending = map[core.NodeID]string{}
				}
				pending[n.ID] = settleKey(n.ID, ns.heldChanged)
			}
			continue
		}
		if g, ok := c.view.(HostGate); ok {
			if ok, why := g.CanHost(n.ID); !ok {
				reasons = append(reasons, fmt.Sprintf("%s cannot host (%s)", c.nodeName(n.ID), why))
				continue
			}
		}
		// The profile's max_nodes counts the host: an added host may not
		// take the placement past it (maxnodes.go).
		if why := c.overCap(p, len(pl.Nodes)+1); why != "" {
			reasons = append(reasons, c.nodeName(n.ID)+notAddedAsHost+why)
			continue
		}
		// A profile's forced split has no weight for an added node: no
		// extra host then. A split from the budgets is worked out again.
		if len(p.TensorSplit) > 0 {
			reasons = append(reasons, fmt.Sprintf("%s: forced split present, extra host not offered", c.nodeName(n.ID)))
			continue
		}
		q := pl
		q.TensorSplit = nil
		node, _ := c.node(n.ID)
		q.Nodes = make([]core.PlacedNode, 0, len(pl.Nodes)+1)
		q.Nodes = append(q.Nodes, core.PlacedNode{ID: n.ID, Addr: n.Addr, Local: n.Local, BudgetMiB: c.liveBudget(n.ID, node)})
		// The split is worked out again from the budgets, so every node is
		// weighed on the same live figure as the added host: a placed node's
		// budget may be unset or stale, and a steady split weight
		// (SplitMiB) cannot be mixed with the added node's budget.
		for _, pn := range pl.Nodes {
			pn.SplitMiB = 0
			if wn, ok := c.node(pn.ID); ok {
				pn.BudgetMiB = c.liveBudget(pn.ID, wn)
			}
			q.Nodes = append(q.Nodes, pn)
		}
		hp := c.hostedCopy(p, n.ID)
		q.Host = n.ID
		// the host's weight is its budget less this (instance.hostReserved),
		// so its layers and the host process fit together
		q.HostReserveMiB = c.hostOverhead(hp, q, n.ID) + c.outputLayerOn(hp, q, n.ID) // deviceorder.go
		// waits: q's projection is pending and a pass can run for it now
		// (else deciding without it beats waiting for nodes that may stay
		// busy); the host is then noted as waiting for it
		waits := func(q core.Placement) bool {
			key, ok := c.pendingKey(hp, q)
			if !ok {
				return false
			}
			if _, _, can := c.passStandIn(q); !can {
				return false
			}
			if pending == nil {
				pending = map[core.NodeID]string{}
			}
			pending[n.ID] = key
			reasons = append(reasons, fmt.Sprintf("%s: waiting for llama.cpp's projection of the layout it hosts", c.nodeName(n.ID)))
			return true
		}
		rows, ok := c.memoryRows(hp, q, map[string]bool{p.Name: true})
		if !ok {
			switch {
			case waits(q):
			case c.projectionPending(hp, q):
				reasons = append(reasons, fmt.Sprintf("%s: no free nodes to project the layout it hosts", c.nodeName(n.ID)))
			default:
				reasons = append(reasons, fmt.Sprintf("%s: need unknown, cannot check room", c.nodeName(n.ID)))
			}
			continue
		}
		// the split from budgets leaves the devices unequal room: the split
		// with equal room after all charges (splitbalance.go), once projected
		if w, ok := c.balancedSplit(hp, q, rows); ok {
			qb := q
			qb.TensorSplit = w
			if rb, ok := c.memoryRows(hp, qb, map[string]bool{p.Name: true}); ok {
				if minRemains(rb) > minRemains(rows) {
					q, rows = qb, rb
				}
			} else if waits(qb) {
				continue
			}
		}
		r := rows[0]
		if r.RemainsMiB < 0 {
			reasons = append(reasons, fmt.Sprintf("%s has no room for host (short by %d MiB)", c.nodeName(n.ID), -r.RemainsMiB))
			continue
		}
		if w, short := shortWorker(rows[1:]); short > 0 {
			reasons = append(reasons, fmt.Sprintf("%s as host leaves %s short by %d MiB", c.nodeName(n.ID), w, short))
			continue
		}
		if gate {
			if why := c.reserveGate(hp, q, nil); why != "" {
				reasons = append(reasons, fmt.Sprintf("%s: %s", c.nodeName(n.ID), why))
				continue
			}
		}
		// Discrete-GPU hosts also need system RAM for the projected host
		// buffers and the host reserve (checkpoints/prompt cache).
		if !node.SharedMemory {
			if in, ok := c.hostRAMNeed(hp, q); ok {
				memAvailable := node.MemAvailableMiB
				if node.MemAvailableAvgKnown {
					memAvailable = node.MemAvailableAvgMiB
				}
				if memAvailable == 0 {
					reasons = append(reasons, fmt.Sprintf("%s cannot host (system RAM unknown)", c.nodeName(n.ID)))
					continue
				}
				ramNeed := in + hostReserveMiB
				ramRoom := memAvailable - ramNeed
				if ramRoom < 0 {
					reasons = append(reasons, fmt.Sprintf("%s has %d MiB RAM free, needs %d MiB (projected host buffers %d + %d reserve)", c.nodeName(n.ID), memAvailable, ramNeed, in, hostReserveMiB))
					continue
				}
				cands = append(cands, hostCand{pl: q, prof: hp, id: n.ID, room: ramRoom, overhead: r.HostOverheadMiB, ramRoom: ramRoom, gpuRoom: r.FreeNowMiB, share: r.WeightsMiB})
				continue
			}
		}
		cands = append(cands, hostCand{pl: q, prof: hp, id: n.ID, room: r.RemainsMiB, overhead: r.HostOverheadMiB, share: r.WeightsMiB})
	}
	return cands, reasons, pending
}

// isIdle reports whether node id has no running instance.
func (c *schedCore) isIdle(id core.NodeID) bool {
	for _, in := range c.insts {
		if in.prof == nil {
			continue
		}
		// Check if this instance is placed on id.
		for _, pn := range in.placement.Nodes {
			if pn.ID == id {
				return false
			}
		}
		// Also check host.
		if in.placement.Host == id {
			return false
		}
	}
	return true
}

// hostChoiceWhy is ch.why in words, naming the input-layer error when a
// node was kept from hosting because its input layer could not be read.
func (c *schedCore) hostChoiceWhy(ch hostChoice) string {
	if ch.refused != "" {
		return ch.refused
	}
	if ch.inputErr == nil {
		return ch.why
	}
	return ch.why + " (input layer unreadable: " + ch.inputErr.Error() + ")"
}

// hostRAMNeed is what the host process of p hosted as pl takes in system
// RAM on a discrete-GPU host: llama.cpp's projected Host line (the lazily
// read tensors charged host_lazy_resident_mib) and host_overhead_mib. ok is
// false when there is no projection of pl yet (reserveGate waits for it).
func (c *schedCore) hostRAMNeed(p *core.Profile, pl core.Placement) (int, bool) {
	info, err := c.need(p)
	if err != nil {
		return 0, false
	}
	row, _, why := c.projectionFor(p, pl, info.FileBytes)
	if row == nil || why != "" {
		return 0, false
	}
	return c.projectedHostMiB(p, row.Doc) + c.hostExtraOn(hostOf(p, pl)), true
}

// asked is the profile the load of in was asked for: the configured, scoped
// or pinned profile, not the hosted copy the instance runs (prof).
func (in *inst) asked() *core.Profile {
	if in.baseProf != nil {
		return in.baseProf
	}
	return in.prof
}

// shortWorker is the first row that does not keep remains_mib >= 0, and by
// how much; "", 0 when every one does.
func shortWorker(rows []PlanMemoryNode) (string, int) {
	for _, r := range rows {
		if r.RemainsMiB < 0 {
			return r.Node, -r.RemainsMiB
		}
	}
	return "", 0
}

// settleKey is the stage-wait key of a discrete host settling after the
// release at at: one wait per settle, never carried to the next one.
func settleKey(id core.NodeID, at time.Time) string {
	return fmt.Sprintf("%s%s@%d", settlePrefix, id, at.UnixNano())
}

const settlePrefix = "settle:"

// settleWaitBound is the longest fewerStages waits for a settling discrete
// host before it decides without it (a settle takes a few seconds).
const settleWaitBound = 60 * time.Second
