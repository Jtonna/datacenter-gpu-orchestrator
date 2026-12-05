package scheduler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
)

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
// a plan passes false, so it never moves the gate's mark).
func (c *schedCore) chooseHost(p *core.Profile, pl core.Placement, gate bool) hostChoice {
	out := hostChoice{prof: p, pl: pl}
	if !c.autoHost(p) {
		return out
	}
	server := func(why string) hostChoice {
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
	if why != "" {
		return server(why)
	}
	out.inputErr = inputErr
	// the most room first; the placement's order breaks a tie
	slices.SortStableFunc(cands, func(a, b hostCand) int { return b.room - a.room })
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
	return server("no placed node can host: " + strings.Join(nots, "; "))
}

// hostCand is one placed node that can host p, with the placement it would
// run on (the node first) and the hosted copy's room figures.
type hostCand struct {
	pl             core.Placement
	prof           *core.Profile
	id             core.NodeID
	room, overhead int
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
		if w, err := c.inputHostErr(p, pn.ID); err != nil {
			// the model's input layer cannot be read: a shared-memory node is
			// not chosen as its host, and the server-hosted fallback names it
			nots = append(nots, fmt.Sprintf("%s cannot host (%s)", name, w))
			if inputErr == nil {
				inputErr = err
			}
			continue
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
			q.HostReserveMiB = c.hostOverhead(hp, q, pn.ID)
		}
		rows, ok := c.memoryRows(hp, q, map[string]bool{p.Name: true})
		if !ok {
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
		cands = append(cands, hostCand{pl: q, prof: hp, id: pn.ID, room: r.RemainsMiB, overhead: r.HostOverheadMiB})
	}
	return cands, nots, "", inputErr
}

// hostChoiceWhy is ch.why in words, naming the input-layer error when a
// node was kept from hosting because its input layer could not be read.
func (c *schedCore) hostChoiceWhy(ch hostChoice) string {
	if ch.inputErr == nil {
		return ch.why
	}
	return ch.why + " (input layer unreadable: " + ch.inputErr.Error() + ")"
}

// inputHostErr is why node id cannot host p because its input layer could
// not be read, or "", nil when the question does not apply (no sizer, a
// discrete-GPU node) or the layer is readable. The figure decides whether a
// shared-memory node can host; a read that fails leaves no figure, and no
// figure must not read as a free input layer (hostinput.go, the C2 canary).
func (c *schedCore) inputHostErr(p *core.Profile, id core.NodeID) (string, error) {
	n, ok := c.raw[id]
	if !ok || !n.SharedMemory {
		return "", nil
	}
	s, ok := c.needs.(HostInputSizer)
	if !ok {
		return "", nil
	}
	// The failure is logged once per model path however many nodes and plans
	// ask (noteInputErr dedupes it).
	if _, err := s.HostInputMiB(p); err != nil {
		c.noteInputErr(p, err)
		return fmt.Sprintf("input layer unreadable: %v", err), err
	}
	return "", nil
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
