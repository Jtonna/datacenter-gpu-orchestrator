package scheduler

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// Automatic pre-warm of the projections. Every production llama profile's
// planned placement is projected without a load (projectNow, as POST
// /api/projection does), so its first request does not wait for
// llama-fit-params: once at start when llama-fit-params is ready, when a
// profile is saved or changed (applyConfig), and when the llama build
// becomes known (buildsKnown). The profiles wanting one are a set, drained
// one per step and only while live is quiet:
//
//   - no queue entry has a waiting request and no load is starting (a
//     pre-warm never stops or delays a load or a queued request; a request
//     that arrives while a pre-warm pass runs waits for it as for any pass);
//   - no pass runs (at most one at a time);
//   - the view is fresh and the node set, with each node's device kind, has
//     not changed for prewarmSettle: agents register some seconds after a
//     start, and a placement over half the fleet is not the one a request
//     would get;
//   - projectNow would start a pass (a free node of each device kind of
//     the placement). A profile whose placement has no free nodes now stays
//     in the set and is tried again at a later quiet step.
//
// Every other answer (projected already, out of scope, a failed key, the
// need unknown, ...) takes the profile out of the set; the next trigger
// puts it back. No setting: a pass loads nothing and never evicts.

// prewarmSettle is how long the node set must stay the same before a
// pre-warm runs.
const prewarmSettle = 30 * time.Second

// prewarmState is the pre-warm queue (projection.go projState's sibling).
type prewarmState struct {
	seeded   bool                // the profiles were queued once the tool was ready
	pending  map[string]struct{} // profiles wanting a pre-warm
	nodeSig  string              // the node set and device kinds last seen
	since    time.Time           // when nodeSig last changed
	running  uint64              // the job of the pre-warm pass that runs, 0 when none
	starting bool                // projectNow is asked by the pre-warm (startPass words its record so)
	last     *PrewarmLast
}

// PrewarmLast is the last pre-warm tried, for GET /api/needs.
type PrewarmLast struct {
	Profile string
	// Outcome is ProjectStarted or why no pass ran for the profile.
	Outcome string
	At      time.Time
}

// PrewarmDoc is the pre-warm part of GET /api/needs' projection.
type PrewarmDoc struct {
	Pending []string
	// Waiting says why no pre-warm runs now ("" when one may).
	Waiting string `view:"omitempty"`
	Last    *PrewarmLast
}

// prewarmWanted: p is a production llama profile.
func prewarmWanted(p *core.Profile) bool {
	if p == nil || p.Kind != core.KindLlama {
		return false
	}
	s, _ := config.EffectiveStage(p)
	return s == config.StageProduction
}

// queuePrewarm puts the named profiles in the pre-warm set (those that are
// production llama profiles).
func (c *schedCore) queuePrewarm(names ...string) {
	for _, n := range names {
		if !prewarmWanted(c.cfg.Profiles[n]) {
			continue
		}
		if c.pre.pending == nil {
			c.pre.pending = map[string]struct{}{}
		}
		c.pre.pending[n] = struct{}{}
	}
}

// queuePrewarmAll queues every production llama profile.
func (c *schedCore) queuePrewarmAll() {
	c.queuePrewarm(slices.Sorted(maps.Keys(c.cfg.Profiles))...)
}

// prewarmConfig queues the profiles a new configuration adds or changes.
func (c *schedCore) prewarmConfig(old *config.Config) {
	for name, np := range c.cfg.Profiles {
		var op *core.Profile
		if old != nil {
			op = old.Profiles[name]
		}
		if op == nil || !sameLoad(op, np) {
			c.queuePrewarm(name)
		}
	}
}

// sameLoad: a and b load the same (staleProfile's comparison, the stage
// included: a profile that becomes production is pre-warmed).
func sameLoad(a, b *core.Profile) bool {
	x, y := *a, *b
	x.Description, y.Description = "", ""
	x.DisplayName, y.DisplayName = "", ""
	return reflect.DeepEqual(x, y)
}

// prewarmWaits is why no pre-warm may start now, "" when one may.
func (c *schedCore) prewarmWaits() string {
	switch {
	case c.shutdown:
		return "the scheduler is shutting down"
	case c.toolReady() != "":
		return "llama-fit-params is not ready: " + c.toolReady()
	case len(c.proj.passes) > 0:
		return "a projection pass runs"
	case c.anyStarting():
		return "a load is starting"
	}
	for _, e := range c.entries {
		if len(e.waiters) > 0 {
			return "a request waits in the queue"
		}
	}
	if !c.fresh {
		return "the node view is not fresh"
	}
	if c.now.Before(c.pre.since.Add(prewarmSettle)) {
		return "the node set changed less than " + prewarmSettle.String() + " ago"
	}
	return ""
}

// prewarmNodeSig is the node set with each node's device kind.
func (c *schedCore) prewarmNodeSig() string {
	var b strings.Builder
	for _, id := range c.sortedNodeIDs() {
		if !c.eligible(id) {
			continue
		}
		b.WriteString(string(id))
		b.WriteByte('=')
		b.WriteString(c.kindOf(id))
		b.WriteByte(';')
	}
	return b.String()
}

// prewarm runs every step after the queue: it notes node set changes and
// starts at most one pre-warm pass when live is quiet.
func (c *schedCore) prewarm() {
	if sig := c.prewarmNodeSig(); sig != c.pre.nodeSig || c.pre.since.IsZero() {
		c.pre.nodeSig, c.pre.since = sig, c.now
	}
	if c.pre.running != 0 && c.proj.passes[c.pre.running] == nil {
		c.pre.running = 0
	}
	if !c.pre.seeded && c.toolReady() == "" {
		c.pre.seeded = true
		c.queuePrewarmAll()
	}
	if len(c.pre.pending) == 0 || c.prewarmWaits() != "" {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(c.pre.pending)) {
		p := c.cfg.Profiles[name]
		if !prewarmWanted(p) {
			delete(c.pre.pending, name)
			continue
		}
		c.pre.starting = true
		out := c.projectNow(name)
		c.pre.starting = false
		switch out {
		case ProjectStarted:
			delete(c.pre.pending, name)
			c.pre.last = &PrewarmLast{Profile: name, Outcome: out, At: c.now}
			if ps := c.passOf(name); ps != nil {
				c.pre.running = ps.job
			}
			return // one pass at a time
		case noPrewarmNodes, noPrewarmPlacement:
			continue // tried again at a later quiet step
		}
		delete(c.pre.pending, name)
		c.pre.last = &PrewarmLast{Profile: name, Outcome: out, At: c.now}
		c.log.Debug("no projection pre-warm for the profile", "profile", name, "why", out)
	}
}

// projectNow's answers that keep a profile in the pre-warm set.
const (
	noPrewarmNodes     = "no free node of each device kind of the placement for the pass now"
	noPrewarmPlacement = "no placement for the profile now"
)

// prewarmDeadline is when the node set has been the same for
// prewarmSettle, while a pre-warm waits only for that; zero otherwise.
func (c *schedCore) prewarmDeadline() time.Time {
	if len(c.pre.pending) == 0 || c.toolReady() != "" {
		return time.Time{}
	}
	return c.pre.since.Add(prewarmSettle)
}

// prewarmDoc is the pre-warm part of GET /api/needs.
func (c *schedCore) prewarmDoc() *PrewarmDoc {
	d := &PrewarmDoc{Pending: slices.Sorted(maps.Keys(c.pre.pending)), Waiting: c.prewarmWaits()}
	if d.Pending == nil {
		d.Pending = []string{}
	}
	if l := c.pre.last; l != nil {
		cp := *l
		d.Last = &cp
	}
	return d
}
