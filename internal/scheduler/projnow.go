package scheduler

import (
	"context"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// Answers of Project besides why no pass can run.
const (
	ProjectStarted   = "started" // a pass started for the placement a request would take now
	ProjectRunning   = "running" // a pass for the profile runs already
	ProjectedAlready = "projected already"
)

// Project is POST /api/projection: llama.cpp's projection of the placement
// a request for model would take now, run without a load (a pre-warm). A
// pass needs one free node of each device kind of that placement; nothing
// is loaded and no load waits for it. The answer is ProjectStarted,
// ProjectRunning, ProjectedAlready or why no pass can run now.
func (s *Scheduler) Project(ctx context.Context, model string) (string, error) {
	p, _, ok := s.resolve(model)
	if !ok {
		return "", errUnknown(model)
	}
	return ask(s, ctx, func(c *schedCore) string { return c.projectNow(p.Name) })
}

func (c *schedCore) projectNow(name string) string {
	p := c.profile(name)
	switch {
	case p == nil:
		return "no such profile"
	case p.Kind != core.KindLlama:
		return "not a llama profile: nothing to project"
	case c.passOf(p.Name) != nil:
		return ProjectRunning
	}
	if c.autoHost(p) {
		// the layouts hosted on a node are projected too: asking the host
		// choice notes each one it finds without a projection (missing)
		if pl, ok := c.projectionPlacement(p); ok {
			c.chooseHost(p, pl, false)
		}
	}
	switch {
	case c.projectionWaits(&entry{prof: p}):
		c.changed = true
		return ProjectStarted
	}
	if len(c.proj.missing[p.Name]) > 0 {
		return noPrewarmNodes // a hosted layout waits for free nodes
	}
	pl, ok := c.projectionPlacement(p)
	if !ok {
		return noPrewarmPlacement
	}
	if _, why := c.projectionWanted(p, pl); why != "" {
		return why
	}
	return noPrewarmNodes
}
