package scheduler

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
)

// fewerStages is the fewest-stages rule. A load split over nodes runs one
// pipeline stage per node, and each stage costs a network hop per token and
// a relay per prompt batch, so the set with the fewest nodes that fits is
// the faster one. The placer sizes a set on its workers alone; a node added
// as the host then takes a share of the model too, so a smaller set of
// workers may fit beside that host.
//
// ch hosts p on len(ch.pl.Nodes) nodes. fewerStages tries, for w from 1
// while w+1 < that count, the w nodes of pl with the largest budgets plus a
// node outside them as the host, and takes the first w where a host fits on
// llama.cpp's projection (extraHostCands: the host's row, every worker's
// row, the gate when gate is set, and the host's system RAM on a discrete
// GPU). Among the hosts that fit at that w the order is extraHosts' own:
// the most room (hostRoomCmp).
// ch is returned when no smaller set fits, and for a forced profile, a
// forced split, or a load the scheduler's machine hosts.
func (c *schedCore) fewerStages(p *core.Profile, pl core.Placement, ch hostChoice, gate bool) hostChoice {
	stages := len(ch.pl.Nodes)
	if ch.refused != "" || ch.node == "" || stages < 3 || len(p.ForceNodes) > 0 || len(p.TensorSplit) > 0 {
		return ch
	}
	workers := slices.Clone(pl.Nodes)
	budget := func(pn core.PlacedNode) int {
		if n, ok := c.node(pn.ID); ok {
			return c.liveBudget(pn.ID, n)
		}
		return pn.BudgetMiB
	}
	slices.SortStableFunc(workers, func(a, b core.PlacedNode) int {
		if d := cmp.Compare(budget(b), budget(a)); d != 0 {
			return d
		}
		return cmp.Compare(a.ID, b.ID)
	})
	// the bound: a set whose budgets with the largest outside node's are
	// below the need cannot fit, and is not projected (each layout tried
	// asks llama.cpp for a projection)
	need := 0
	if info, err := c.need(p); err == nil {
		need = info.Need.MiB
	}
	inPl := make(map[core.NodeID]bool, len(pl.Nodes))
	for _, pn := range pl.Nodes {
		inPl[pn.ID] = true
	}
	outside := 0
	for _, n := range c.raw {
		if n.Online && !n.Local && !inPl[n.ID] {
			outside = max(outside, c.liveBudget(n.ID, n))
		}
	}
	var notes []string // why each smaller set was not taken, shown in the host choice
	sum := 0
	for w := 1; w+1 < stages && w <= len(workers); w++ {
		sum += budget(workers[w-1])
		hostMax := outside // a node outside pl, or a placed node left out
		if w < len(workers) {
			hostMax = max(hostMax, budget(workers[w]))
		}
		if sum+hostMax < need {
			notes = append(notes, fmt.Sprintf("%d workers: budgets %d MiB with the largest host's %d are below the need %d", w, sum, hostMax, need))
			continue
		}
		q := pl
		q.Host = ""
		q.Nodes = slices.Clone(workers[:w])
		placed := make(map[core.NodeID]bool, w)
		for _, pn := range q.Nodes {
			placed[pn.ID] = true
		}
		cands, reasons := c.extraHostCands(p, q, placed, nil, gate)
		if len(cands) == 0 {
			if len(reasons) > stageReasons {
				reasons = append(reasons[:stageReasons:stageReasons], fmt.Sprintf("and %d more", len(reasons)-stageReasons))
			}
			notes = append(notes, fmt.Sprintf("%d workers (%s): no host fits: %s", w, strings.Join(nodeNames(c, q), ", "), strings.Join(reasons, "; ")))
			continue
		}
		slices.SortStableFunc(cands, hostRoomCmp) // the host order extraHosts uses
		best := cands[0]
		if gate {
			c.reserveGate(best.prof, best.pl, nil) // the gate's mark is the placement taken
		}
		return hostChoice{prof: best.prof, pl: best.pl, node: best.id, room: best.room, overhead: best.overhead,
			why: fmt.Sprintf("hosted on %s with %d workers: the fewest stages that fit (%d nodes instead of %d); its share is %d MiB and it keeps %d MiB",
				c.nodeName(best.id), w, w+1, stages, best.share, best.room)}
	}
	if gate {
		c.reserveGate(ch.prof, ch.pl, nil) // the mark is ch's again
	}
	if len(notes) > 0 {
		ch.why += "; fewer stages not possible: " + strings.Join(notes, "; ")
	}
	return ch
}

// stageReasons bounds the host reasons fewerStages shows per set.
const stageReasons = 4

// nodeNames is the names of pl's nodes, in order.
func nodeNames(c *schedCore, pl core.Placement) []string {
	out := make([]string, 0, len(pl.Nodes))
	for _, n := range pl.Nodes {
		out = append(out, c.nodeName(n.ID))
	}
	return out
}

// hostRoomCmp orders host candidates by room, the most first: for two
// discrete-GPU hosts system RAM room, then GPU room; otherwise room.
func hostRoomCmp(a, b hostCand) int {
	if a.ramRoom > 0 && b.ramRoom > 0 {
		if a.ramRoom == b.ramRoom {
			return b.gpuRoom - a.gpuRoom
		}
		return b.ramRoom - a.ramRoom
	}
	return b.room - a.room
}
