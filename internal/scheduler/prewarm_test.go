package scheduler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
)

// prewarmHarness is projHarness with loop a production profile.
func prewarmHarness(t *testing.T) *harness {
	t.Helper()
	h := projHarness(t)
	h.cfg.Profiles["loop"].Stage = config.StageProduction
	h.viewChanged()
	return h
}

// At start, once the tool is ready and the node set has settled, a
// production profile is projected without a load and without a request.
func TestPrewarm_AtStartAfterTheNodesSettle(t *testing.T) {
	h := prewarmHarness(t)
	if len(h.projects) != 0 {
		t.Fatal("a pre-warm ran before the node set settled")
	}
	d := h.c.prewarmDoc()
	if !slices.Equal(d.Pending, []string{"loop"}) || !strings.Contains(d.Waiting, "node set changed") {
		t.Fatalf("doc %+v", d)
	}
	h.advance(prewarmSettle + time.Second)
	if len(h.projects) != 1 {
		t.Fatalf("%d passes", len(h.projects))
	}
	ef := h.lastProject()
	ev := h.histTypes(history.TProjection)
	if len(ev) != 1 || !strings.Contains(ev[0].Summary, "pre-warm") || ev[0].Data["prewarm"] != true {
		t.Fatalf("history %+v", ev)
	}
	d = h.c.prewarmDoc()
	if len(d.Pending) != 0 || d.Last == nil || d.Last.Profile != "loop" || d.Last.Outcome != ProjectStarted {
		t.Fatalf("doc %+v", d)
	}
	if np := h.c.needsProjection(); np.Prewarm == nil || np.Prewarm.Last == nil {
		t.Fatalf("needs %+v", np)
	}
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef), Took: time.Second}})
	if len(h.c.proj.rows) != 1 || len(h.wlaunches) != 0 || len(h.c.insts) != 0 {
		t.Fatalf("rows %d launches %d insts %d", len(h.c.proj.rows), len(h.wlaunches), len(h.c.insts))
	}
	// nothing more to do: no second pass
	h.advance(time.Minute)
	if len(h.projects) != 1 {
		t.Fatalf("%d passes", len(h.projects))
	}
}

// A test-stage profile is not pre-warmed.
func TestPrewarm_NotForTestProfiles(t *testing.T) {
	h := projHarness(t) // loop: forced nodes, no stage said: a test profile
	h.viewChanged()
	h.advance(prewarmSettle + time.Minute)
	if len(h.projects) != 0 || len(h.c.prewarmDoc().Pending) != 0 {
		t.Fatalf("passes %d doc %+v", len(h.projects), h.c.prewarmDoc())
	}
}

// A changed profile is queued again and, the key changed, projected again;
// so is every profile when the llama build becomes known.
func TestPrewarm_OnConfigChangeAndBuild(t *testing.T) {
	h := prewarmHarness(t)
	h.advance(prewarmSettle + time.Second)
	ef := h.lastProject()
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef), Took: time.Second}})
	h.passStopSeen()
	h.advance(time.Minute)

	// an unchanged configuration queues nothing
	h.step(evConfig{cfg: cloneCfg(h.c.cfg)})
	if len(h.c.prewarmDoc().Pending) != 0 {
		t.Fatalf("doc %+v", h.c.prewarmDoc())
	}
	nc := cloneCfg(h.c.cfg)
	np := *nc.Profiles["loop"]
	np.Ctx = 8192
	nc.Profiles["loop"] = &np
	h.step(evConfig{cfg: nc})
	if len(h.projects) != 2 {
		t.Fatalf("%d passes after the change", len(h.projects))
	}
	ef = h.lastProject()
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef), Took: time.Second}})

	h.c.buildsKnown(projBuild, projBuild)
	if d := h.c.prewarmDoc(); !slices.Equal(d.Pending, []string{"loop"}) {
		t.Fatalf("doc after the build %+v", d)
	}
}

// Never while a request waits, a load starts or a pass runs; a profile whose
// nodes are not free stays queued and runs once they are.
func TestPrewarm_OnlyWhenQuiet(t *testing.T) {
	h := prewarmHarness(t)
	h.view.modify("a", func(n *core.Node) { n.Paused = true })
	h.viewChanged()
	h.advance(prewarmSettle + time.Second)
	if len(h.projects) != 0 {
		t.Fatal("a pre-warm ran on a paused node")
	}
	if d := h.c.prewarmDoc(); !slices.Equal(d.Pending, []string{"loop"}) || d.Last != nil {
		t.Fatalf("doc %+v", d)
	}
	// a waiting request holds it
	h.c.entries["x"] = &entry{prof: h.c.cfg.Profiles["loop"], waiters: []*waiter{{id: 99}}}
	if why := h.c.prewarmWaits(); why != "a request waits in the queue" {
		t.Fatalf("waits %q", why)
	}
	delete(h.c.entries, "x")
	h.c.proj.passes = map[uint64]*projPass{7: {job: 7, profile: "other"}}
	if why := h.c.prewarmWaits(); why != "a projection pass runs" {
		t.Fatalf("waits %q", why)
	}
	delete(h.c.proj.passes, 7)

	h.view.modify("a", func(n *core.Node) { n.Paused = false })
	h.viewChanged()
	if len(h.projects) != 1 {
		t.Fatalf("%d passes once the node is free", len(h.projects))
	}
}
