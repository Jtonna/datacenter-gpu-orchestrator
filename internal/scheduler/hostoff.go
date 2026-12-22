package scheduler

import "github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"

// serverOff reports whether the scheduler's own machine is
// switched off: its node is excluded by config (exclude_nodes) or paused
// by an operator (the view's unplaced list carries UnplacedPaused or a
// similar reason).  A server that is off must never host.

// localNode returns the local node from c.raw (the node whose Local is
// true), or the configured name if none is in the view.
func (c *schedCore) localNode() (core.NodeID, bool) {
	for id, n := range c.raw {
		if n.Local {
			return id, true
		}
	}
	return "", false
}

// serverOff returns true when the scheduler's machine is excluded or
// paused (the "switched off" state).
func (c *schedCore) serverOff() bool {
	if !c.agents {
		// membership fleet: no node can launch a host process, so the
		// scheduler's machine is the only host and exclude_nodes keeps
		// only layers off it (the rule before agents)
		return false
	}
	id, ok := c.localNode()
	if !ok {
		return false
	}
	if c.excluded(c.raw[id]) {
		return true
	}
	// paused by an operator; other unplaced reasons (host_machine: the
	// scheduler's own agent is never a worker) and a short agent hold are
	// not "switched off"
	return c.unplaced[id] == UnplacedPaused
}

// hostWaits returns a non-empty refusal reason when the profile cannot start
// because no node can host it (the scheduler's machine is off and no placed
// or free node fits). It returns chooseHost(p, pl, false).refused when
// c.autoHost(p) is true, or "" otherwise.
func (c *schedCore) hostWaits(p *core.Profile, pl core.Placement) string {
	// host: server profiles that would be server-hosted: refuse when off.
	if p != nil && !c.autoHost(p) && serverHosted(p, pl) && c.serverOff() {
		return c.serverName() + " is switched off"
	}
	// Placement uses the local node: refuse when the server is off.
	for _, n := range pl.Nodes {
		if n.Local && c.serverOff() {
			return c.serverName() + " is switched off"
		}
	}
	if !c.autoHost(p) {
		return ""
	}
	ch := c.chooseHost(p, pl, false)
	return ch.refused
}
