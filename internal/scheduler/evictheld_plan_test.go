package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// plan() records why it evicts nothing for a queued load (evictheld.go):
// each "no eviction" path of plan, set up for real, keeps its decision
// (plan returns false, nothing is claimed, the occupant stays loaded) and
// records its rule; the queue's wait reason is today's text followed by
// "; " and the held text; the log says it once per rule and model.

// heldCase is one "no eviction" path of plan: setup leaves profile queued
// with occupant loaded and not evicted.
type heldCase struct {
	name, profile, occupant, rule string
	text                          []string // parts of the held text, in order
	setup                         func(t *testing.T) *harness
}

// holdCase: busy is idle but in its hold; m waits for its node.
func holdCase(t *testing.T) *harness {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	h.release(h.ready("busy"))
	h.drain()
	h.request("m")
	h.drain()
	return h
}

// busyCase: busy has a request in flight and m has waited less than
// drain_after.
func busyCase(t *testing.T) (*harness, *grant) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	g := h.ready("busy")
	h.advance(time.Hour)
	h.drain()
	h.request("m")
	h.drain()
	return h, g
}

// noneLoadedCase: nothing of ours is loaded; m waits because something
// outside the scheduler uses the node's memory.
func noneLoadedCase(t *testing.T) *harness {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	h.view.modify("a", func(n *core.Node) { n.FreeMiB = 2000 })
	h.viewChanged()
	h.request("m")
	h.drain()
	return h
}

// noPlanCase: v is idle and evictable on a, busy holds b; m needs both
// nodes, so stopping v alone does not make room.
func noPlanCase(t *testing.T) *harness {
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000))
	h.llama("v", 8000, func(p *core.Profile) { p.ForceNodes = []string{"a"} })
	h.llama("busy", 8000, func(p *core.Profile) { p.ForceNodes = []string{"b"} })
	h.llama("m", 20000)
	h.release(h.ready("v"))
	h.ready("busy")
	h.advance(time.Minute)
	h.request("m")
	h.drain()
	return h
}

// tightCase: the tight-fit rule refuses evicting small (tightfit_test.go).
func tightCase(t *testing.T) *harness {
	h, _ := evictCase(t, 165)
	h.request("mid")
	h.drain()
	return h
}

// forcedPairCase (never_fits_test.go, AB1 shape): x idle on b, small just
// left a with the figure still showing it, two forced onto a and b with a
// need of 2 x need. A small need passes the reservation gate and waits for
// a's next figures; a large one is short on a even with x stopped.
func forcedPairCase(need int) func(t *testing.T) *harness {
	return func(t *testing.T) *harness {
		h := newHarness(t).nodes(psNode("a", 2, 12643), psNode("b", 4, 12643))
		liveTight(h)
		h.llama("x", 4000, func(p *core.Profile) { p.ForceNodes = []string{"b"} })
		h.viewChanged()
		h.release(h.ready("x"))
		h.view.modify("b", func(n *core.Node) { n.FreeMiB = n.TotalMiB - 4500 })
		h.advance(time.Minute)
		unloadLagging(h, "fleet")
		h.llama("two", 0, func(p *core.Profile) {
			p.ForceNodes, p.TensorSplit, p.LoadTimeout = []string{"a", "b"}, []int{1, 1}, time.Hour
		})
		h.needs["two"] = NeedInfo{Need: placer.Measured(2 * need), FileBytes: 20 << 30}
		h.request("two")
		h.drain()
		return h
	}
}

// staleCase (ts1_test.go): the eviction of v waits until the average free
// figure of the other node counts again after a change there.
func staleCase(t *testing.T) *harness {
	h := newHarness(t).nodes(psNode("a", 2, 12400), psNode("b", 2, 12400))
	h.cfg.Defaults.PlacementUsesReserved = true
	h.llama("v", 8000)
	h.llama("m", 20000)
	h.release(h.ready("v"))
	h.advance(time.Minute)
	vn := h.nodesOf("v")[0]
	other := core.NodeID("a")
	if vn == other {
		other = "b"
	}
	h.c.ns(other).heldChanged = h.c.now
	h.view.modify(vn, func(n *core.Node) { n.FreeMiB -= 8000 })
	h.view.modify(other, func(n *core.Node) { n.FreeAvgMiB, n.FreeAvgKnown = 800, true })
	h.viewChanged()
	h.request("m")
	h.drain()
	return h
}

// hostCase (hostbudget_test.go): gemma-c needs gemma-4-12b's console, but
// with the busy qwen hosted on the same machine its conversation memory
// would not fit there, and qwen cannot be unloaded.
func hostCase(t *testing.T) *harness {
	h := budgetFleet(t, 24000)
	h.c.needs.(modelCkpts).by["gemma-c"] = gemmaCell
	h.llama("gemma-c", 12000, func(p *core.Profile) { p.ForceNodes, p.Parallel = []string{"ps5-1"}, 2 })
	h.viewChanged()
	loadIdle(h, gemmaA, 24000)
	h.ready(qwen)
	h.request("gemma-c")
	h.drain()
	return h
}

var heldCases = []heldCase{
	{"hold", "m", "busy", heldNoEvictable,
		[]string{"eviction held back: no loaded model can be evicted for it now: busy is in its hold (ready 0s of 30s)"}, holdCase},
	{"busy before drain_after", "m", "busy", heldNoEvictable,
		[]string{"eviction held back: no loaded model can be evicted for it now: busy is busy (1 in flight) and the request has waited 0s of drain_after 1m0s"},
		func(t *testing.T) *harness { h, _ := busyCase(t); return h }},
	{"none loaded", "m", "", heldNoEvictable,
		[]string{"eviction held back: no loaded model to evict"}, noneLoadedCase},
	{"no plan", "m", "v", heldNoPlan,
		[]string{"eviction held back: it does not fit even with every evictable model unloaded (v): placer: need 20000 MiB"}, noPlanCase},
	{"tight fit", "mid", "small", heldTightFit,
		[]string{"eviction held back: evicting small (idle ", ") was refused by the tight-fit rule: memory reservation: no eviction for a tight fit on a node a victim's memory is counted as freed on: node a would keep 165 MiB spare after stopping small"}, tightCase},
	{"reservation gate", "two", "x", heldGate,
		[]string{"eviction held back: evicting x (idle 1m10s) was refused by the reservation gate: memory reservation: short by ", " MiB on a even without the margin"}, forcedPairCase(9000)},
	{"just released", "two", "x", heldJustReleased,
		[]string{"eviction held back: evicting x (idle 1m10s) waits for the next figures of a: something of ours just left there and the figure may still show it"}, forcedPairCase(3000)},
	{"average stale", "m", "v", heldAverageStale,
		[]string{"eviction held back: evicting v (idle 1m0s) waits until the average free figure of its zones counts again after a release (at most free_average_window, 30s)"}, staleCase},
	{"host memory", "gemma-c", gemmaA, heldHostMemory,
		[]string{"eviction held back: evicting " + gemmaA + " (idle 2m0s) would not leave room for its conversation memory on the machine that hosts it; ", "this model may hold up to 22,528 MiB of conversation memory there"}, hostCase},
}

func inOrder(s string, parts []string) bool {
	for _, p := range parts {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return true
}

// Every "no eviction" path: plan returns false (as before this change),
// nothing is claimed, the occupant is still loaded and ready, and the rule
// and text are recorded and shown after today's wait reason.
func TestEvictHeld_EveryPathKeepsItsDecisionAndRecordsItsRule(t *testing.T) {
	for _, tc := range heldCases {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.setup(t)
			e := h.c.entries[tc.profile]
			if e == nil {
				t.Fatalf("%s is not queued", tc.profile)
			}
			if e.claimed() {
				t.Fatalf("%s claimed %v (victims %v)", tc.profile, e.claim, e.victims)
			}
			if tc.occupant != "" {
				if in := h.c.insts[tc.occupant]; in == nil || in.state != stReady {
					t.Fatalf("%s was evicted", tc.occupant)
				}
			}
			if e.held.rule != tc.rule || !inOrder(e.held.text, tc.text) {
				t.Fatalf("held %q %q\nwant %q with %q", e.held.rule, e.held.text, tc.rule, tc.text)
			}
			wr := h.waitReasonOf(tc.profile)
			if !strings.HasSuffix(wr, "; "+e.held.text) || strings.HasPrefix(wr, heldPrefix) {
				t.Fatalf("wait reason %q: want today's text, then the held text", wr)
			}
			if got := len(h.logs.find("eviction held back", "profile", tc.profile, "rule", tc.rule)); got != 1 {
				t.Fatalf("%d log records, want 1", got)
			}
			// the decision itself, asked again on the same state
			if h.c.plan(e) {
				t.Fatal("plan returned true")
			}
			if e.claimed() || (tc.occupant != "" && h.c.insts[tc.occupant].state != stReady) {
				t.Fatal("a second plan call evicted")
			}
			// more passes: same key, no new log line
			for range 3 {
				h.c.runPasses()
			}
			if got := len(h.logs.find("eviction held back", "profile", tc.profile)); got != 1 {
				t.Fatalf("%d log records after more passes, want 1", got)
			}
		})
	}
}

// The hold: once it is over, busy is evicted exactly as before, and the
// figures in the text move without a new log line.
func TestEvictHeld_HoldNamesTheIdleModel(t *testing.T) {
	h := holdCase(t)
	wr := h.waitReasonOf("m")
	if !strings.HasPrefix(wr, "placer: need 8000 MiB") ||
		!strings.Contains(wr, "; eviction held back: no loaded model can be evicted for it now: busy is in its hold (ready 0s of 30s)") {
		t.Fatalf("wait reason %q", wr)
	}
	h.advance(10 * time.Second)
	h.drain()
	if wr := h.waitReasonOf("m"); !strings.Contains(wr, "ready 10s of 30s") {
		t.Fatalf("after 10 s: %q", wr)
	}
	if n := len(h.logs.find("eviction held back", "profile", "m", "rule", heldNoEvictable)); n != 1 {
		t.Fatalf("%d log records, want 1", n)
	}
	h.advance(h.cfg.Defaults.MinHold)
	h.drain()
	if s := h.state("busy"); s == "ready" {
		t.Fatal("busy still ready after its hold")
	}
	if e := h.c.entries["m"]; e != nil && e.held.text != "" && !e.claimed() {
		t.Fatalf("a held reason is left after the eviction: %q", e.held.text)
	}
}

// Busy before drain_after: at drain_after busy becomes a draining victim
// as before, and the claimed entry shows no wait reason.
func TestEvictHeld_BusyNamesDrainAfter(t *testing.T) {
	h, g := busyCase(t)
	if wr := h.waitReasonOf("m"); !strings.Contains(wr, "busy is busy (1 in flight) and the request has waited 0s of drain_after 1m0s") {
		t.Fatalf("wait reason %q", wr)
	}
	h.advance(h.cfg.Defaults.DrainAfter + time.Second)
	h.drain()
	if s := h.state("busy"); s != "draining" {
		t.Fatalf("busy %s, want draining", s)
	}
	e := h.c.entries["m"]
	if e == nil || !e.claimed() {
		t.Fatal("m not claimed at drain_after")
	}
	if wr := h.waitReasonOf("m"); wr != "" {
		t.Fatalf("claimed entry has wait reason %q", wr)
	}
	h.release(g)
}

// The tight fit: today's text comes first ("forced nodes in use: a"), the
// rule and victim after it; small stays loaded.
func TestEvictHeld_TightFitNamesRuleAndVictim(t *testing.T) {
	h := tightCase(t)
	wr := h.waitReasonOf("mid")
	if !strings.HasPrefix(wr, "forced nodes in use: a; eviction held back: evicting small (idle ") ||
		!strings.Contains(wr, "was refused by the tight-fit rule: memory reservation: no eviction for a tight fit") {
		t.Fatalf("wait reason %q", wr)
	}
	if h.state("small") != "ready" {
		t.Fatal("small was stopped")
	}
	for range 3 {
		h.step(evTick{})
	}
	if n := len(h.logs.find("eviction held back", "profile", "mid", "rule", heldTightFit)); n != 1 {
		t.Fatalf("%d log records, want 1", n)
	}
}

// A pass that ends before plan (here: the scheduler is shutting down)
// leaves no held reason from an earlier pass.
func TestEvictHeld_ClearedWhenAPassDoesNotReachPlan(t *testing.T) {
	h := holdCase(t)
	e := h.c.entries["m"]
	if e.held.text == "" {
		t.Fatal("no held reason to start with")
	}
	h.c.shutdown = true
	h.c.evalEntry(e)
	if e.held != (heldReason{}) {
		t.Fatalf("held %+v after a pass that did not reach plan", e.held)
	}
}
