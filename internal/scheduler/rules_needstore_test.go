package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/bench"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// Learned needs survive a restart (needs.go): a measurement is written to
// the scheduler database by the shape of its load and restored before any
// request is planned; every profile of that shape uses it.

func openNeedStore(t *testing.T) *needstore.Store {
	t.Helper()
	db, err := bench.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := needstore.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// flushNeeds writes what the core queued for the store, as the runner's
// writer does after each step.
func flushNeeds(h *harness, st NeedStore) {
	h.t.Helper()
	applyNeedOps(st, h.c.takeNeedOps(), h.c.log)
}

func storedNeeds(t *testing.T, st *needstore.Store) map[string]needstore.Record {
	t.Helper()
	recs, skipped, err := st.All()
	if err != nil || len(skipped) != 0 {
		t.Fatalf("all: %v skipped %+v", err, skipped)
	}
	out := map[string]needstore.Record{}
	for _, r := range recs {
		out[r.Profile] = r
	}
	return out
}

// tooBigEstimate is one PS5 with a budget of 12000 MiB and a profile "f"
// forced onto it whose estimate (14000, 14700 with the margin) does not fit;
// what a load measures (11000) does.
func tooBigEstimate(t *testing.T, mode string) *harness {
	h := newHarness(t).nodes(psNode("a", 2, 12000))
	h.cfg.Defaults.ForcedFitCheck = mode
	h.cfg.Configured = true
	h.llama("f", 0, func(p *core.Profile) { p.ForceNodes, p.LoadTimeout = []string{"a"}, time.Hour })
	h.needs["f"] = NeedInfo{Need: placer.Estimated(14000), FileBytes: 1 << 30}
	// the host program and release 0.1.3's release.json name one llama
	// build: measurements are stored with it and trusted after a restart
	h.c.buildRelease, h.c.llamaBuild = "0.1.3", "aaaaaaa1"
	h.c.releaseBuild = func(rel string) string { return map[string]string{"0.1.3": "aaaaaaa1"}[rel] }
	return h
}

// measureF loads "f" with the fit check off and lets it measure 11000 MiB.
func measureF(t *testing.T, st NeedStore) *harness {
	h := tooBigEstimate(t, config.ForcedFitOff)
	h.c.restoreNeeds(st)
	flushNeeds(h, st)
	h.request("f")
	setLoad(h, "f", rpcDev(addrA, 10200, 500, 300))
	h.healthy("f")
	flushNeeds(h, st)
	return h
}

// restart is a new core on the same store, as at a scheduler start.
func restart(t *testing.T, st NeedStore, mod ...func(*harness)) *harness {
	h := tooBigEstimate(t, config.ForcedFitReject)
	for _, m := range mod {
		m(h)
	}
	h.advance(time.Hour) // the restart is later than the measurement
	h.c.restoreNeeds(st)
	h.viewChanged()
	return h
}

// sameShapeAsF adds profile "g": another name, the same shape as "f" (a
// different ttl and description do not change the need).
func sameShapeAsF(h *harness) {
	g := *h.cfg.Profiles["f"]
	g.Name, g.TTL = "g", ptrDur(time.Minute)
	h.cfg.Profiles["g"] = &g
	h.needs["g"] = h.needs["f"]
}

// badStore returns rows that cannot be used, or fails outright.
type badStore struct {
	recs    []needstore.Record
	skipped []needstore.Skipped
	err     error
}

func (b *badStore) All() ([]needstore.Record, []needstore.Skipped, error) {
	return b.recs, b.skipped, b.err
}
func (b *badStore) Put(needstore.Record) error { return nil }
func (b *badStore) Delete(string) error        { return nil }
