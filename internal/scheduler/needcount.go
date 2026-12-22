package scheduler

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/release"
)

// Measurements by device count (review SB1). A measured total includes one
// compute buffer and one device overhead per device, so a load on one node
// does not say what the same shape takes on three. Within a shape the
// learned needs are kept per device count (c.learned[shape][devices]), and
// the need of a placement of k devices is needFor (needrule.go) over them:
// its contract is written there as invariants and tested on random row
// sets. A restored measurement of another llama build is untrusted
// (trusted): it only ever raises the need (review SS2, TB1). Per-node
// figures (and peaks) are used only for the same node set and split
// (shareFor), inside the entry of their device count.

// count is the number of devices the measurement was taken on.
func (l *learnedNeed) count() int {
	switch {
	case l.devices > 0:
		return l.devices
	case len(l.placement) > 0:
		return len(l.placement)
	}
	return 1
}

// putLearned keeps l under its shape and device count.
func (c *schedCore) putLearned(l *learnedNeed) {
	s := l.key.shape()
	if c.learned[s] == nil {
		c.learned[s] = map[int]*learnedNeed{}
	}
	c.learned[s][l.count()] = l
}

// learnedAt is the measurement of p's shape on k devices, else nil.
func (c *schedCore) learnedAt(p *core.Profile, k int) *learnedNeed {
	l := c.learned[shapeOf(p)][k]
	if l == nil || l.key != needKeyOf(p) {
		return nil
	}
	return l
}

// serverTwin is p hosted on the scheduler's machine: the shape a host: node
// profile borrows measurements from until it has its own.
func serverTwin(p *core.Profile) *core.Profile {
	q := *p
	q.Host = ""
	return &q
}

// planLearnedOf is what planning uses: p's own measurements; for a host:
// node profile with none of its own, those of the same shape hosted on the
// scheduler's machine (server true). Recording always uses p's own shape.
func (c *schedCore) planLearnedOf(p *core.Profile) (ls []*learnedNeed, server bool) {
	if ls = c.learnedOf(p); len(ls) > 0 || p.Host != core.HostNode {
		return ls, false
	}
	if ls = c.learnedOf(serverTwin(p)); len(ls) > 0 {
		return ls, true
	}
	return nil, false
}

// planLearnedAt is learnedAt under the same rule as planLearnedOf.
func (c *schedCore) planLearnedAt(p *core.Profile, k int) *learnedNeed {
	if _, server := c.planLearnedOf(p); server {
		return c.learnedAt(serverTwin(p), k)
	}
	return c.learnedAt(p, k)
}

// learnedOf is every measurement of p's shape, by device count.
func (c *schedCore) learnedOf(p *core.Profile) []*learnedNeed {
	key := needKeyOf(p)
	var out []*learnedNeed
	for _, l := range c.learned[key.shape()] {
		if l.key == key {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(a, b *learnedNeed) int { return a.count() - b.count() })
	return out
}

// displayCount is the device count p's need is shown for when no placement
// is given: its forced node count, else the count of its latest measurement
// (0 when there is none).
func (c *schedCore) displayCount(p *core.Profile) int {
	if len(p.ForceNodes) > 0 {
		return len(p.ForceNodes)
	}
	k := 0
	var at time.Time
	for _, l := range c.learnedOf(p) {
		if k == 0 || l.at.After(at) {
			k, at = l.count(), l.at
		}
	}
	return k
}

// displayLearned is the measurement shown for p (status, plans): the one on
// its display count, else nil.
func (c *schedCore) displayLearned(p *core.Profile) *learnedNeed {
	return c.learnedAt(p, c.displayCount(p))
}

// trusted: l was measured this run, or it was measured on the llama build
// that runs now on both sides: the host program's build and the build the
// served release names (the workers run the served release). It fails
// closed: when either build is not known, or they differ, no restored
// measurement is trusted (third review, TS3); an untrusted one only raises.
func (c *schedCore) trusted(l *learnedNeed) bool {
	if !l.restored {
		return true
	}
	return c.buildsAgree(l.build)
}

// buildsAgree reports whether b is the host program's llama build, both
// known. A projection is keyed by that build, so a build change needs a
// new pass and nothing else (no measurement is waited for).
func (c *schedCore) buildsAgree(b string) bool {
	return b != "" && c.llamaBuild != "" && release.SameCommit(b, c.llamaBuild)
}

// perDeviceCost is what one more device of a placement costs beside its
// projected buffers until the node's runtime is measured: device_overhead_mib.
func (c *schedCore) perDeviceCost(NeedInfo) int {
	return max(c.cfg.Defaults.DeviceOverheadMiB, 0)
}

// at is the need for a placement of k devices. The need of a llama profile
// is its projection's (reserve.go); this figure only sizes a placement, the
// same on every device count.
func (info NeedInfo) at(int) NeedInfo { return info }

// needAt is p's need for a placement of k devices.
func (c *schedCore) needAt(p *core.Profile, k int) (NeedInfo, error) {
	return c.need(p)
}

// LearnedRow is one stored measurement, for the admin listing (GET
// /api/needs): its shape, the device count it was measured on, the
// figure, where it came from, and the profiles configured now that use it.
type LearnedRow struct {
	Shape      string
	Kind       core.Kind
	Model      string
	Ctx        int
	Parallel   int
	KVQuant    string
	FlashAttn  bool
	ExtraArgs  []string
	Devices    int
	TotalMiB   int
	Placement  []core.NodeID
	MeasuredBy string
	MeasuredAt time.Time
	Release    string
	LlamaBuild string
	Restored   bool
	// Trusted is false for a restored measurement of another llama build:
	// it counts only where it is above the estimate.
	Trusted bool
	// UntrustedWhy says why it is not trusted ("" when it is).
	UntrustedWhy string
	Profiles     []string
}

// NeedsDoc is GET /api/needs: the two llama builds trust depends on ("" when
// not known yet) and every stored measurement.
type NeedsDoc struct {
	HostBuild   string
	Release     string
	ServedBuild string
	Rows        []LearnedRow
	// Projection is the node memory projections and the measured device
	// runtime residuals (projplan.go); nil with
	// defaults.node_memory_projection off.
	Projection *NeedsProjection
}

// NeedsProjection is the projection part of NeedsDoc.
type NeedsProjection struct {
	Setting                         string
	ToolBin, ToolBuild, ToolProblem string
	Projections                     []ProjectionRow
	Residuals                       []ResidualRow
	// Prewarm is the projection pre-warm queue (prewarm.go).
	Prewarm *PrewarmDoc
	// ProbeCooldowns are the nodes no probe is sent to for now, after a
	// failed probe (projpass.go).
	ProbeCooldowns []ProbeCooldownRow
}

// ProbeCooldownRow is a node in a probe cooldown: until when, and why.
type ProbeCooldownRow struct {
	Node   string
	Until  time.Time
	Reason string
}

// learnedRows lists every measurement, by shape and device count.
func (c *schedCore) learnedRows() []LearnedRow {
	users := map[string][]string{}
	for name, p := range c.cfg.Profiles {
		users[shapeOf(p)] = append(users[shapeOf(p)], name)
	}
	var out []LearnedRow
	for shape, ls := range c.learned {
		for _, l := range ls {
			r := LearnedRow{Shape: shape, Kind: l.key.kind, Model: l.key.model, Ctx: l.key.ctx, Parallel: l.key.parallel,
				KVQuant: l.key.kvQuant, FlashAttn: l.key.flashAttn, Devices: l.count(), TotalMiB: l.TotalMiB,
				Placement: slices.Clone(l.placement), MeasuredBy: l.profile, MeasuredAt: l.at, Release: l.release,
				LlamaBuild: l.build, Restored: l.restored, Trusted: c.trusted(l), UntrustedWhy: c.untrustedWhy(l),
				Profiles: slices.Sorted(slices.Values(users[shape]))}
			if l.key.extraArgs != "" {
				r.ExtraArgs = strings.Split(l.key.extraArgs, "\x00")
			}
			if r.Profiles == nil {
				r.Profiles = []string{}
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b LearnedRow) int {
		if a.Shape != b.Shape {
			return strings.Compare(a.Shape, b.Shape)
		}
		return a.Devices - b.Devices
	})
	return out
}

// forgetShape drops every measurement of a shape, in memory and in the
// store; it reports whether there was one.
func (c *schedCore) forgetShape(shape string) bool {
	had := len(c.learned[shape]) > 0 || c.hasProjections(shape)
	if had {
		c.dropLearned(shape, "", "forgotten by an operator") // and its host overheads
	}
	return had
}

// stampBuilds gives every restored measurement without a llama build (made
// by a release before builds were recorded) the build that runs now, when
// the release it was measured on names that build in its release.json and
// the build is the host program's and the served release's (buildsAgree).
// It is then trusted across a release bump that kept the llama build (the
// 0.1.6 rollout). Never by release name alone: a release whose release.json
// is missing or unreadable is not stamped, the served one included. The
// stamp is written back once and logged once.
func (c *schedCore) stampBuilds() {
	if !c.buildsAgree(c.llamaBuild) || c.releaseBuild == nil {
		return
	}
	stamped := 0
	from := map[string]bool{}
	for _, ls := range c.learned {
		for _, l := range ls {
			if !l.restored || l.build != "" || l.release == "" {
				continue
			}
			if !c.buildsAgree(c.releaseBuild(l.release)) {
				continue
			}
			l.build = c.llamaBuild
			c.storeLearned(l)
			stamped++
			from[l.release] = true
		}
	}
	if stamped > 0 {
		c.log.Info("stored memory needs stamped with the current llama build", "stamped", stamped,
			"llama_build", c.llamaBuild, "releases", slices.Sorted(maps.Keys(from)))
	}
}
