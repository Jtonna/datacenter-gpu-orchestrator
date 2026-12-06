package scheduler

import "github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"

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
	id, ok := c.localNode()
	if !ok {
		return false
	}
	if c.excluded(c.raw[id]) {
		return true
	}
	if c.unplaced[id] != "" {
		return true
	}
	if c.agentHeld(id) {
		return true
	}
	return false
}
