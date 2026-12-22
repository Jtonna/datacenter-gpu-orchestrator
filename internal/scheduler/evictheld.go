package scheduler

import (
	"fmt"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

const heldPrefix = "eviction held back: "

// heldReason explains why plan() evicted nothing for a queued entry on its
// latest pass.
type heldReason struct {
	rule string
	key  string // rule + ":" + model names joined with ","
	text string
}

// Rule names for heldReason.rule.
const (
	heldNoEvictable  = "no_evictable"
	heldNoPlan       = "no_plan"
	heldTightFit     = "tight_fit"
	heldGate         = "reservation_gate"
	heldJustReleased = "just_released"
	heldAverageStale = "average_stale"
	heldHostMemory   = "host_memory"
	heldHostWaits    = "host_waits"
)

// whyNotEvictable returns, for profile p, a human-readable sentence explaining
// why the instance in is not evictable for p at the given clock, or "" when
// evictables(p, clock) would offer it.
//
// It checks in exactly the same order as evictables' skip logic:
//
//  1. state != stReady
//  2. not past hold
//  3. busy and clock < drain_after
//  4. onNoAuto
//  5. no node of placement passes the evictables filter
//
// When in is evictable it returns "".
//
// DESIGN: mirrors the logic that evictables() uses to skip an instance, so
// plan() can explain the same reasons without duplicating the predicates.
func (c *schedCore) whyNotEvictable(p *core.Profile, in *inst, clock time.Duration) string {
	name := in.prof.Name
	if in.state != stReady {
		return name + " is " + in.state.String()
	}
	if c.now.Sub(in.readyAt) < c.hold(in) {
		return fmt.Sprintf("%s is in its hold (ready %s of %s)",
			name, c.now.Sub(in.readyAt).Round(time.Second), c.hold(in))
	}
	if in.inFlight > 0 && clock < c.cfg.Defaults.DrainAfter {
		return fmt.Sprintf("%s is busy (%d in flight) and the request has waited %s of drain_after %s",
			name, in.inFlight, clock.Round(time.Second), c.cfg.Defaults.DrainAfter)
	}
	if c.onNoAuto(p, in) {
		return name + " runs on a zone that takes a model only when named (no_auto_nodes)"
	}
	// Check that none of the instance's placement nodes passes the filter.
	for _, pn := range in.placement.Nodes {
		n, ok := c.node(pn.ID)
		if ok && c.eligible(pn.ID) && !c.noNewLoad(pn.ID) && !(localOnly(p) && !n.Local) {
			return "" // at least one node is acceptable
		}
	}
	return name + " uses no zone this load may take"
}

// noEvictableText returns a sentence and the set of names for the case where
// evictables(p, clock) is empty.
//
// When no other instance is loaded, the names slice is nil and the text says
// there is no loaded model to evict. Otherwise the text gives, for each other
// loaded instance, why evictables does not offer it.
//
// DESIGN: plan() calls this after observing len(ev) == 0 to word the reason.
func (c *schedCore) noEvictableText(p *core.Profile, clock time.Duration) (text string, names []string) {
	var sentences []string
	for _, in := range c.sortedInsts() {
		if in.prof.Name == p.Name {
			continue
		}
		reason := c.whyNotEvictable(p, in, clock)
		if reason == "" {
			continue
		}
		sentences = append(sentences, reason)
		names = append(names, in.prof.Name)
	}
	if len(sentences) == 0 {
		return heldPrefix + "no loaded model to evict", nil
	}
	return heldPrefix + "no loaded model can be evicted for it now: " + strings.Join(sentences, "; "), names
}

// victimsWords returns a comma-separated list of <name> with per-instance
// status (idle time when inFlight==0, or busy count), for the held-back text
// of an eviction plan() found but did not start.
//
// When c.insts[name] is nil the name is printed bare.
func (c *schedCore) victimsWords(victims []string) string {
	parts := make([]string, 0, len(victims))
	for _, name := range victims {
		in := c.insts[name]
		if in == nil {
			parts = append(parts, name)
			continue
		}
		if in.inFlight == 0 {
			parts = append(parts, fmt.Sprintf("%s (idle %s)", name, c.now.Sub(in.lastUsed).Round(time.Second)))
		} else {
			parts = append(parts, fmt.Sprintf("%s (busy, %d in flight)", name, in.inFlight))
		}
	}
	return strings.Join(parts, ", ")
}

// noteHeld records that plan() evicted nothing for entry e under the given
// rule and text, and logs once (per rule+names key) so the same reason is not
// repeated every step.
//
// It sets e.held and, when the key has not been logged for this entry, adds
// an info log.  It never sets c.changed and mutates nothing else.
func (c *schedCore) noteHeld(e *entry, rule string, names []string, text string) {
	key := rule + ":" + strings.Join(names, ",")
	if e.heldLogged == nil {
		e.heldLogged = make(map[string]bool)
	}
	if !e.heldLogged[key] {
		e.heldLogged[key] = true
		c.log.Info("eviction held back", "profile", e.prof.Name, "rule", rule, "reason", text,
			"waited", e.clock.Round(time.Second), "waiters", len(e.waiters))
	}
	e.held = heldReason{rule: rule, key: key, text: text}
}
