package scheduler

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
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
// GPU). Among the hosts that fit at that w, the set with the fewest
// shared-memory nodes wins (stageCmp: such a node is the scarce pool, and as
// the host it carries the host process and the CPU-side tensors in the same
// memory), then the most room (hostRoomCmp).
//
// A set is decided only on every host it could have: while a host's layout
// waits for its projection the choice is refused with hostProjectionPending
// (the request waits, and the pass for it runs: projectionWaits), at most
// stageWaitBound per layout; past that, and for a layout that cannot be
// projected (no tool, a failed pass), the host is left out with its reason
// and the set is decided on the hosts checked.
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
	// A need measured on another node count holds that count's per-device
	// costs (a 4-node load's figure is above what 3 nodes take), so what
	// llama.cpp projects for ch's own set bounds it: the model's buffers and
	// context there, without fill or margin.
	if rows, ok := c.memoryRows(ch.prof, ch.pl, map[string]bool{p.Name: true}); ok {
		proj := 0
		for _, r := range rows {
			proj += r.WeightsMiB + r.ContextMiB
		}
		if proj > 0 && (need == 0 || proj < need) {
			need = proj
		}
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
	for k, t := range c.stageWait {
		if c.now.Sub(t) > 10*stageWaitBound {
			delete(c.stageWait, k) // long decided: a later wait starts afresh
		}
	}
	// rule B at the same stage count: when ch hosts on one of its own
	// shared-memory nodes, an outside host beside stages-1 workers is as many
	// stages, and is taken when it has fewer shared-memory nodes (11 Dec: a
	// 3-node set hosted on one of its own shared-memory nodes was never
	// weighed against a discrete host beside two of them)
	chShared := c.sharedNodes(ch.pl)
	equal := inPl[ch.node] && chShared > 0
	var notes []string // why each smaller set was not taken, shown in the host choice
	sum := 0
	for w := 1; (w+1 < stages || (equal && w+1 == stages)) && w <= len(workers); w++ {
		same := w+1 == stages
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
		cands, reasons, pending := c.extraHostCands(p, q, placed, nil, gate)
		waiting, settling := 0, 0
		for id, key := range pending {
			bound := stageWaitBound
			if strings.HasPrefix(key, settlePrefix) {
				bound = settleWaitBound
			}
			since, ok := c.stageWait[key]
			if !ok {
				if c.stageWait == nil {
					c.stageWait = map[string]time.Time{}
				}
				since = c.now
				c.stageWait[key] = since
			}
			if c.now.Sub(since) >= bound {
				if bound == settleWaitBound {
					reasons = append(reasons, fmt.Sprintf("%s left out: still settling after %s", c.nodeName(id), bound))
				} else {
					reasons = append(reasons, fmt.Sprintf("%s left out: its layout was not projected within %s", c.nodeName(id), bound))
				}
				continue
			}
			waiting++
			if bound == settleWaitBound {
				settling++
			}
		}
		if waiting > 0 {
			if gate {
				c.reserveGate(ch.prof, ch.pl, nil) // the mark is ch's again
			}
			ch.refused = fmt.Sprintf("%s (%d of the hosts beside %d workers; at most %s each)", hostProjectionPending, waiting, w, stageWaitBound)
			if settling == waiting {
				ch.refused = fmt.Sprintf("%s (%d of the hosts beside %d workers; at most %s each)", hostSettlePending, waiting, w, settleWaitBound)
			}
			return ch
		}
		if len(cands) == 0 {
			if len(reasons) > stageReasons {
				reasons = append(reasons[:stageReasons:stageReasons], fmt.Sprintf("and %d more", len(reasons)-stageReasons))
			}
			notes = append(notes, fmt.Sprintf("%d workers (%s): no host fits: %s", w, strings.Join(nodeNames(c, q), ", "), strings.Join(reasons, "; ")))
			continue
		}
		slices.SortStableFunc(cands, c.stageCmp)
		if same {
			kept := cands[:0:0]
			for _, k := range cands {
				if c.sharedNodes(k.pl) < chShared {
					kept = append(kept, k)
				}
			}
			if len(kept) == 0 {
				notes = append(notes, fmt.Sprintf("%d workers beside another host: no host with fewer than %d shared-memory nodes fits", w, chShared))
				continue
			}
			cands = kept
		}
		best := cands[0]
		var others []string
		for _, k := range cands[1:] {
			others = append(others, fmt.Sprintf("%s (%d shared-memory nodes, keeps %d MiB)", c.nodeName(k.id), c.sharedNodes(k.pl), k.room))
		}
		if len(reasons) > stageReasons {
			reasons = append(reasons[:stageReasons:stageReasons], fmt.Sprintf("and %d more", len(reasons)-stageReasons))
		}
		if gate {
			c.reserveGate(best.prof, best.pl, nil) // the gate's mark is the placement taken
		}
		why := fmt.Sprintf("hosted on %s with %d workers: the fewest stages that fit (%d nodes instead of %d), %d of them shared-memory; its share is %d MiB and it keeps %d MiB",
			c.nodeName(best.id), w, w+1, stages, c.sharedNodes(best.pl), best.share, best.room)
		if same {
			why = fmt.Sprintf("hosted on %s with %d workers: as many stages as the placed set (%d nodes) with fewer shared-memory nodes (%d instead of %d); its share is %d MiB and it keeps %d MiB",
				c.nodeName(best.id), w, w+1, c.sharedNodes(best.pl), chShared, best.share, best.room)
		}
		if len(others) > 0 {
			why += "; other hosts that fit: " + strings.Join(others, ", ")
		}
		if len(reasons) > 0 {
			why += "; not: " + strings.Join(reasons, "; ")
		}
		return hostChoice{prof: best.prof, pl: best.pl, node: best.id, room: best.room, overhead: best.overhead, why: why}
	}
	if gate {
		c.reserveGate(ch.prof, ch.pl, nil) // the mark is ch's again
	}
	if len(notes) > 0 {
		ch.why += "; fewer stages not possible: " + strings.Join(notes, "; ")
	}
	return ch
}

// hostSettlePending is fewerStages' refusal while it waits only for discrete
// hosts settling after their own unload.
const hostSettlePending = "waiting for a host that is settling after its last unload"

// stageWaitBound is the longest fewerStages waits for one hosted layout's
// projection before it decides without that host: a pass takes 20 to 90 s.
const stageWaitBound = 3 * time.Minute

// stageCmp orders host candidates of one stage count: fewer shared-memory
// nodes in the set first, then hostRoomCmp.
func (c *schedCore) stageCmp(a, b hostCand) int {
	if d := c.sharedNodes(a.pl) - c.sharedNodes(b.pl); d != 0 {
		return d
	}
	return hostRoomCmp(a, b)
}

// sharedNodes is how many of pl's nodes have memory shared with their
// system (core.Node.SharedMemory).
func (c *schedCore) sharedNodes(pl core.Placement) int {
	n := 0
	for _, pn := range pl.Nodes {
		if nd, ok := c.node(pn.ID); ok && nd.SharedMemory {
			n++
		}
	}
	return n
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
