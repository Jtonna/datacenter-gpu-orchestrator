package scheduler

import (
	"fmt"
	"strings"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// A profile's max_nodes (core.Profile.MaxNodes) caps how many nodes one load
// of it may use, every node of the placement counted: the node that hosts
// the llama-server and every RPC worker. The scheduler's machine hosting a
// load is not a node and is not counted. The cap holds on every path that
// makes a placement:
//   - the placer's pool sizes stop at it (placer.Request.MaxNodes), and the
//     fail-fast capacity check counts only that many nodes, so a need that
//     no set of that many nodes can hold is refused at once;
//   - a host added outside the placed nodes (extraHostCands, also for the
//     fewest-stages rule) is not offered when it would take the set past it;
//   - the final host choice (chooseHost) is refused when its placement is
//     over it, so the request waits with the reason (hostWaits) and a load
//     never starts on more nodes (startInstance requeues a refused choice).
//
// Forced profiles list their nodes: config validation refuses force_nodes
// longer than max_nodes.

// poolLimit is the most nodes an automatic placement of p may use: the
// setting max_pool (at least 1), or p's max_nodes when that is lower.
func (c *schedCore) poolLimit(p *core.Profile) int {
	k := max(c.cfg.Defaults.MaxPool, 1)
	if p != nil && p.MaxNodes > 0 && p.MaxNodes < k {
		return p.MaxNodes
	}
	return k
}

// overCap says why a placement of n nodes is over p's max_nodes, or "".
func (c *schedCore) overCap(p *core.Profile, n int) string {
	if p == nil || p.MaxNodes <= 0 || n <= p.MaxNodes {
		return ""
	}
	return fmt.Sprintf("the profile's max_nodes %d allows at most %d nodes (the host and every worker counted), this placement needs %d", p.MaxNodes, p.MaxNodes, n)
}

// capHostChoice refuses ch when its placement has more nodes than p's
// max_nodes allows.
func (c *schedCore) capHostChoice(p *core.Profile, ch hostChoice) hostChoice {
	if ch.refused != "" {
		return ch
	}
	if why := c.overCap(p, len(ch.pl.Nodes)); why != "" {
		ch.refused = "max_nodes: " + why
		ch.why = ch.refused
	}
	return ch
}

// maxNodesNote is the plan's words for p's max_nodes: empty without one.
func (c *schedCore) maxNodesNote(p *core.Profile) string {
	if p == nil || p.MaxNodes <= 0 {
		return ""
	}
	pool := max(c.cfg.Defaults.MaxPool, 1)
	if p.MaxNodes >= pool {
		return fmt.Sprintf("max_nodes %d: at most %d nodes, the host and every worker counted (max_pool %d already allows no more)", p.MaxNodes, p.MaxNodes, pool)
	}
	return fmt.Sprintf("max_nodes %d: at most %d nodes, the host and every worker counted (below max_pool %d)", p.MaxNodes, p.MaxNodes, pool)
}

// notAddedAsHost marks the reason extraHostCands gives a host it left out for
// the cap.
const notAddedAsHost = ": not added as the host: "

// capBlockedHost: ch was refused and the cap is why an outside host was not
// tried (an automatic profile without a forced split).
func (c *schedCore) capBlockedHost(p *core.Profile, ch hostChoice) bool {
	if p == nil || p.MaxNodes <= 0 || len(p.ForceNodes) > 0 || len(p.TensorSplit) > 0 {
		return false
	}
	return strings.Contains(ch.refused, notAddedAsHost)
}

// chooseHostWithinCap is chooseHost again when the cap kept an outside host
// from being tried: the placer sized the placement on its workers alone, so
// with the cap reached there was no room for a host beside them, but fewer
// workers beside that host may fit (the fewest-stages rule, stages.go). The
// choice is made as if p had no cap, then held to it; the first choice
// (refused) stands when that one is over the cap too.
func (c *schedCore) chooseHostWithinCap(p *core.Profile, pl core.Placement, gate bool, first hostChoice) hostChoice {
	u := *p
	u.MaxNodes = 0
	alt := c.fewerStages(&u, pl, c.chooseHostAs(&u, pl, gate), gate)
	if alt.refused != "" || c.overCap(p, len(alt.pl.Nodes)) != "" {
		if gate {
			c.reserveGate(p, pl, nil) // the gate's mark is the placed set again (checkGated)
		}
		return first
	}
	// the instance runs the configured cap: the hosted copy carries it again
	if alt.prof == &u {
		alt.prof = p
	} else if alt.prof != nil {
		q := *alt.prof
		q.MaxNodes = p.MaxNodes
		alt.prof = &q
	}
	return alt
}
