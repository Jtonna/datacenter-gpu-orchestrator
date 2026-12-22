package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// selfCheckLoad loads e of projectedDevHarness (2000 model + 400 context +
// 1800 compute projected on each node) with the log putting these model,
// KV and compute MiB on a and on b.
func selfCheckLoad(h *harness, a, b [3]float64) {
	h.t.Helper()
	w := h.request("e")
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: evWorkersLaunchedNone()})
	setLoad(h, "e", rpcDev(addrA, a[0], a[1], a[2]), rpcDev(addrB, b[0], b[1], b[2]))
	h.healthy("e")
	h.release(h.granted(w))
}

func evWorkersLaunchedNone() WorkerResult { return WorkerResult{LaunchIDs: nil} }

// selfCheckEvents are the projection history events of a self-check.
func (h *harness) selfCheckEvents() []history.Event {
	var out []history.Event
	for _, e := range h.histTypes(history.TProjection) {
		if e.Data["self_check"] != nil {
			out = append(out, e)
		}
	}
	return out
}

// A log within max(1 %, 32 MiB) of the projection on every device leaves
// the key as it is.
func TestSelfCheck_AgreesWithinTheTolerance(t *testing.T) {
	h := projectedDevHarness(t)
	// 4200 projected: the tolerance is 42 MiB
	selfCheckLoad(h, [3]float64{2010, 400, 1830}, [3]float64{1990, 380, 1789})
	if ev := h.selfCheckEvents(); len(ev) != 0 {
		t.Fatalf("events %+v", ev)
	}
	for _, r := range h.c.proj.rows {
		if r.Doc.SelfCheck != nil {
			t.Fatalf("marked: %+v", r.Doc.SelfCheck)
		}
	}
	if got := h.c.needsProjection().Projections[0].SelfCheck; got != nil {
		t.Fatalf("needs %+v", got)
	}
}

// A device off by more marks the key: a warning (log and history) with
// both figure sets, the row keeps the logged figures (stored), and plans of
// the key use them from then on, in device order.
func TestSelfCheck_MismatchMarksTheKeyAndPlansWithTheLog(t *testing.T) {
	h := projectedDevHarness(t)
	st := openNeedStore(t)
	h.c.persist = true
	// a agrees (4230: +30), b is 900 MiB over
	selfCheckLoad(h, [3]float64{2010, 400, 1820}, [3]float64{2900, 400, 1800})
	ev := h.selfCheckEvents()
	if len(ev) != 1 || ev[0].Severity != history.Warn || !strings.Contains(ev[0].Summary, "b logged 5100 MiB, projected 4200 (+900, tolerance 42)") {
		t.Fatalf("events %+v", ev)
	}
	if len(h.logs.find("projection self-check failed: the load log disagrees with llama.cpp's projection; this key is planned with the logged figures until the llama build changes")) != 1 {
		t.Fatal("no warning logged")
	}
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d", len(h.c.proj.rows))
	}
	var row *projRow
	for _, r := range h.c.proj.rows {
		row = r
	}
	sc := row.Doc.SelfCheck
	if sc == nil || sc.Profile != "e" || len(sc.Devices) != 2 {
		t.Fatalf("mark %+v", sc)
	}
	byNode := map[string]needstore.ProjectionFigures{}
	for i, d := range row.Doc.Devices {
		byNode[d.Node] = sc.Devices[i]
	}
	if byNode["b"] != (needstore.ProjectionFigures{ModelMiB: 2900, ContextMiB: 400, ComputeMiB: 1800}) ||
		byNode["a"] != (needstore.ProjectionFigures{ModelMiB: 2010, ContextMiB: 400, ComputeMiB: 1820}) {
		t.Fatalf("logged %+v", byNode)
	}
	flushNeeds(h, st)
	stored, _, err := st.AllProjection()
	if err != nil || len(stored) != 1 || stored[0].Doc.SelfCheck == nil || len(stored[0].Doc.SelfCheck.Devices) != 2 {
		t.Fatalf("stored %+v %v", stored, err)
	}

	// the plan: the logged figures, the state and the reason
	h.step(evUnload{profile: "e", force: true})
	rep := h.c.dryPlan("e")
	if rep.Memory == nil || rep.Memory.Projection == nil {
		t.Fatalf("plan %+v", rep)
	}
	pp := rep.Memory.Projection
	if pp.State != ProjectionUsed || pp.SelfCheck != SelfCheckFailed || !strings.Contains(pp.Reason, "disagreed with llama.cpp's projection") {
		t.Fatalf("projection %+v", pp)
	}
	for _, n := range rep.Memory.Nodes {
		want := 2010
		if n.ID == "b" {
			want = 2900
		}
		if n.ProjectedModelMiB != want {
			t.Fatalf("node %s projected model %d, want the logged %d", n.ID, n.ProjectedModelMiB, want)
		}
	}
	// GET /api/needs
	nr := h.c.needsProjection().Projections[0].SelfCheck
	if nr == nil || nr.State != SelfCheckFailed || len(nr.Devices) != 2 || nr.Profile != "e" {
		t.Fatalf("needs %+v", nr)
	}

	// a later load is charged the logged figures (in placement order)
	p, pl := h.cfg.Profiles["e"], h.forcedPlacement("e")
	shares, _ := h.c.projectedShares(p, pl, h.needs["e"])
	if len(shares) != 2 || shares[0].model != 2010 || shares[1].model != 2900 || shares[1].device != 5100 {
		t.Fatalf("shares %+v", shares)
	}
}

// A new llama build changes the key: the mark is not used for it.
func TestSelfCheck_NewBuildStartsOver(t *testing.T) {
	h := projectedDevHarness(t)
	selfCheckLoad(h, [3]float64{2000, 400, 1800}, [3]float64{2900, 400, 1800})
	if len(h.selfCheckEvents()) != 1 {
		t.Fatal("not marked")
	}
	h.step(evUnload{profile: "e", force: true})
	h.c.llamaBuild, h.c.servedBuild, h.c.proj.build = "bbbbbbb2", "bbbbbbb2", "bbbbbbb2"
	p, pl := h.cfg.Profiles["e"], h.forcedPlacement("e")
	row, _, why := h.c.projectionFor(p, pl, 1<<32)
	if row != nil || why != noProjectionYet {
		t.Fatalf("row %v why %q", row, why)
	}
}

// A load whose log does not name every node is not checked.
func TestSelfCheck_SkippedWithoutEveryNode(t *testing.T) {
	h := projectedDevHarness(t)
	w := h.request("e")
	h.step(evWorkersLaunched{iid: h.lastLaunch().spec.IID, res: evWorkersLaunchedNone()})
	setLoad(h, "e", rpcDev(addrA, 9000, 0, 0))
	h.healthy("e")
	h.release(h.granted(w))
	if ev := h.selfCheckEvents(); len(ev) != 0 {
		t.Fatalf("events %+v", ev)
	}
}
