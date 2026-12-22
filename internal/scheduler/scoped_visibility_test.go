package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// scopedMeasured loads m@e2 (ctx 8192 over production m's 4096) on node a,
// with a measured load of 11800 MiB, and returns the harness.
func scopedMeasured(t *testing.T) *harness {
	t.Helper()
	h := estHarness(t, 9000)
	h.c.cfg.Profiles["m"].Ctx = 4096
	h.needs["m@e2"] = NeedInfo{Need: placer.Estimated(9500), FileBytes: 1 << 30}
	w := h.scopedLoad(ScopedLoad{Model: "m", Scope: "e2", Ctx: ptrInt(8192)})
	if a, ok := h.peek(w); ok && a.err != nil {
		t.Fatal(a.err)
	}
	setLoad(h, "m@e2", rpcDev(addrA, 11000, 500, 300)) // measured 11800
	h.healthy("m@e2")
	return h
}

// The status names a scoped instance's production profile and scope, so a
// page can tell it apart; a production instance has neither.
func TestScopedVisibility_StatusNamesProductionAndScope(t *testing.T) {
	h := scopedMeasured(t)
	var got *InstanceStatus
	for i, in := range h.c.statusDoc().Instances {
		if in.Profile == "m@e2" {
			got = &h.c.statusDoc().Instances[i]
		}
	}
	if got == nil || got.Production != "m" || got.Scope != "e2" {
		t.Fatalf("scoped instance status %+v", got)
	}
	h = estHarness(t, 9000)
	h.request("m")
	h.healthy("m")
	for _, in := range h.c.statusDoc().Instances {
		if in.Profile == "m" && (in.Production != "" || in.Scope != "") {
			t.Fatalf("production instance status %+v", in)
		}
	}
}

// The learnedNeed event of a scoped load says it was a run-scoped load, and
// is filed under the production id with the scope.
func TestScopedVisibility_LearnedNeedSentence(t *testing.T) {
	h := scopedMeasured(t)
	e := h.one(history.TLearnedNeed)
	if e.Profile != "m" || e.Data["scope"] != "e2" ||
		!strings.HasPrefix(e.Summary, "Measured the memory need of run-scoped load e2 of m at 11800 MiB") || strings.Contains(e.Summary, "m@e2") {
		t.Fatalf("event profile %q scope %v summary %q", e.Profile, e.Data["scope"], e.Summary)
	}
}

// A scoped load at production's own shape is the same shape: one key, so
// its measurement is that shape's, as production's own load's would be
// (pinned, so the rule is explicit).
func TestScopedVisibility_SameShapeIsOneKey(t *testing.T) {
	h := estHarness(t, 9000)
	sp := mustScoped(t, h, ScopedLoad{Model: "m", Scope: "same"})
	if shapeOf(sp) != shapeOf(h.c.cfg.Profiles["m"]) {
		t.Fatal("same shape, two keys")
	}
	h.c.putLearned(&learnedNeed{TotalMiB: 9900, key: needKeyOf(sp), profile: sp.Name, devices: 1, at: h.c.now.Add(-time.Minute)})
	if l := h.c.learnedAt(h.c.cfg.Profiles["m"], 1); l == nil || l.TotalMiB != 9900 {
		t.Fatalf("learned %+v", l)
	}
}
