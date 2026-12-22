package scheduler

import (
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

const projBuild = "aaaaaaa1"

// projFileBytes is the model file of the projection tests: 13,000 MiB.
const projFileBytes = int64(13000) << 20

// projHarness is agents membership with node_memory_projection forced, two
// shared-memory nodes and profile "loop": a model whose stored layers run
// more than once, forced onto a and b with split 6:43, its need estimated
// at 13,000 MiB. The tool is available at the build in use.
func projHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000), ps5("b", 4, 15000))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionForced
	h.c.agents = true
	h.c.llamaBuild, h.c.servedBuild = projBuild, projBuild
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", projBuild
	h.c.proj.oracle = nil // these tests make their projections
	h.cfg.Defaults.DeviceOverheadMiB = 600
	h.llama("loop", 0, func(p *core.Profile) {
		p.ForceNodes, p.TensorSplit, p.TTL = []string{"a", "b"}, []int{6, 43}, ptrDur(0)
	})
	h.needs["loop"] = NeedInfo{Need: placer.Estimated(13000), FileBytes: projFileBytes}
	return h
}

// forcedPlacement is p's forced placement as the load would get it.
func (h *harness) forcedPlacement(name string) core.Placement {
	h.t.Helper()
	h.c.raw = map[core.NodeID]core.Node{}
	for _, n := range h.view.Nodes() {
		h.c.raw[n.ID] = n
	}
	return h.c.hypotheticalPlacement(h.cfg.Profiles[name])
}

func (h *harness) projKey(name string, mod func(*core.Profile, *core.Placement)) string {
	h.t.Helper()
	p := *h.cfg.Profiles[name]
	pl := h.forcedPlacement(name)
	if mod != nil {
		mod(&p, &pl)
	}
	in, err := h.c.projectionInput(&p, pl, projFileBytes)
	if err != nil {
		h.t.Fatalf("projectionInput: %v", err)
	}
	return in.key
}

func TestProjectionKey_ChangesWithWhatChangesTheAnswer(t *testing.T) {
	h := projHarness(t)
	base := h.projKey("loop", nil)
	if again := h.projKey("loop", nil); again != base {
		t.Fatal("the key is not stable")
	}
	for name, mod := range map[string]func(*core.Profile, *core.Placement){
		"split weight": func(_ *core.Profile, pl *core.Placement) { pl.TensorSplit = []int{7, 42} },
		"ctx":          func(p *core.Profile, _ *core.Placement) { p.Ctx = 8192 },
		"parallel":     func(p *core.Profile, _ *core.Placement) { p.Parallel = 2 },
		"kv type":      func(p *core.Profile, _ *core.Placement) { p.KVQuant = "q8_0" },
		"flash attn":   func(p *core.Profile, _ *core.Placement) { p.FlashAttn = true },
		"extra args":   func(p *core.Profile, _ *core.Placement) { p.ExtraArgs = []string{"-ub", "256"} },
		"model":        func(p *core.Profile, _ *core.Placement) { p.Model = "other.gguf" },
	} {
		if h.projKey("loop", mod) == base {
			t.Errorf("%s: the key did not change", name)
		}
	}
	// another device kind on b (a laptop GPU in its place)
	h.view.modify("b", func(n *core.Node) { n.TotalMiB, n.SharedMemory, n.DeviceKind = 8000, false, "" })
	h.viewChanged()
	if h.projKey("loop", nil) == base {
		t.Error("device kinds: the key did not change")
	}
	h.view.modify("b", func(n *core.Node) { n.TotalMiB, n.SharedMemory = 16000, true })
	h.viewChanged()
	// env: worker_model_dir changes LLAMA_RPC_FILE_LOAD
	h.cfg.Defaults.WorkerModelDir = true
	if h.projKey("loop", nil) == base {
		t.Error("env: the key did not change")
	}
	h.cfg.Defaults.WorkerModelDir = false
	// llama build
	h.c.llamaBuild = "bbbbbbb2"
	if h.projKey("loop", nil) == base {
		t.Error("llama build: the key did not change")
	}
	h.c.llamaBuild = projBuild
	// model bytes
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	if in, _ := h.c.projectionInput(p, pl, projFileBytes+1); in.key == base {
		t.Error("model bytes: the key did not change")
	}
}

func TestProjectionKey_IgnoresWhatDoesNotChangeDeviceMemory(t *testing.T) {
	h := projHarness(t)
	base := h.projKey("loop", nil)
	for name, mod := range map[string]func(*core.Profile, *core.Placement){
		"rpc address":     func(_ *core.Profile, pl *core.Placement) { pl.Nodes[0].Addr = "192.0.2.99:50052" },
		"cache ram":       func(p *core.Profile, _ *core.Placement) { p.ExtraArgs = []string{"--cache-ram", "0"} },
		"ctx checkpoints": func(p *core.Profile, _ *core.Placement) { p.ExtraArgs = []string{"--ctx-checkpoints", "4"} },
		"budget":          func(_ *core.Profile, pl *core.Placement) { pl.Nodes[0].BudgetMiB += 500 },
	} {
		if h.projKey("loop", mod) != base {
			t.Errorf("%s: the key changed", name)
		}
	}
	h.cfg.Defaults.CacheRAMMiB, h.cfg.Defaults.CtxCheckpoints = 0, 0
	h.c.build.CacheRAMMiB, h.c.build.CtxCheckpoints = 0, 0
	if h.projKey("loop", nil) != base {
		t.Error("cluster host-memory settings changed the key")
	}
}

// keyedRow is a projection of the spec example for p on its forced placement.
func (h *harness) keyedRow(name string, devs [2]needstore.ProjectionFigures) *projRow {
	h.t.Helper()
	p, pl := h.cfg.Profiles[name], h.forcedPlacement(name)
	in, err := h.c.projectionInput(p, pl, projFileBytes)
	if err != nil {
		h.t.Fatalf("%v", err)
	}
	return &projRow{Projection: needstore.Projection{Key: in.key, Shape: in.shape, Doc: needstore.ProjectionDoc{
		Schema: needstore.ProjectionSchema, Key: in.keyDoc, Profile: name, Argv: in.stored, Env: in.env,
		Devices: []needstore.ProjectionDevice{
			{Name: in.devices[0], Kind: in.kinds[0], Node: string(pl.Nodes[0].ID), ProjectionFigures: devs[0]},
			{Name: in.devices[1], Kind: in.kinds[1], Node: string(pl.Nodes[1].ID), ProjectionFigures: devs[1]}},
		Host: needstore.ProjectionFigures{ModelMiB: 303, ComputeMiB: 12}, LlamaBuild: projBuild, ModelBytes: projFileBytes, MeasuredAt: t0}}}
}

var loopFits = [2]needstore.ProjectionFigures{{ModelMiB: 2684, ContextMiB: 150, ComputeMiB: 111}, {ModelMiB: 10000, ContextMiB: 1051, ComputeMiB: 203}}

func TestProjectionFor_TrustAndScope(t *testing.T) {
	h := projHarness(t)
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	if row, _, why := h.c.projectionFor(p, pl, projFileBytes); row != nil || why != "no projection for this node set and split yet" {
		t.Fatalf("before: %v %q", row, why)
	}
	h.c.putProjection(h.keyedRow("loop", loopFits))
	if row, _, why := h.c.projectionFor(p, pl, projFileBytes); row == nil {
		t.Fatalf("not used: %q", why)
	}
	// the served release's build does not matter: the host program's does,
	// and it is in the key
	h.c.servedBuild = "bbbbbbb2"
	if row, _, _ := h.c.projectionFor(p, pl, projFileBytes); row == nil {
		t.Fatal("the served release's build hid the projection")
	}
	h.c.llamaBuild = "bbbbbbb2"
	if row, _, why := h.c.projectionFor(p, pl, projFileBytes); row != nil || why != noProjectionYet {
		t.Fatalf("another host build: %v %q", row, why)
	}
	h.c.llamaBuild = projBuild
	// a host on a node and a split from live budgets are in scope
	q := *p
	q.Host = core.HostNode
	if why := h.c.projectionScope(&q, pl); why != "" {
		t.Fatalf("a host on a node: %q", why)
	}
	q = *p
	q.TensorSplit = nil
	if why := h.c.projectionScope(&q, core.Placement{Nodes: pl.Nodes}); why != "" {
		t.Fatalf("a budget split: %q", why)
	}
}

func TestProjection_ForgottenWithTheShapeAndDroppedForAnotherFile(t *testing.T) {
	h := projHarness(t)
	h.c.persist = true
	row := h.keyedRow("loop", loopFits)
	h.c.putProjection(row)
	h.c.proj.failed = map[string]projFail{"k": {shape: row.Shape, reason: "x"}}
	ops := h.c.takeNeedOps()
	if len(ops) != 1 || ops[0].proj == nil || ops[0].proj.Key != row.Key || ops[0].shapeDelete() {
		t.Fatalf("ops %+v", ops)
	}
	if !h.c.forgetShape(row.Shape) {
		t.Fatal("forgetShape found nothing")
	}
	if len(h.c.proj.rows) != 0 || len(h.c.proj.failed) != 0 {
		t.Fatalf("left %v %v", h.c.proj.rows, h.c.proj.failed)
	}
	if ops := h.c.takeNeedOps(); len(ops) != 1 || !ops[0].shapeDelete() {
		t.Fatalf("delete ops %+v", ops)
	}
	h.c.putProjection(h.keyedRow("loop", loopFits))
	h.c.takeNeedOps()
	h.c.checkModelBytes(h.cfg.Profiles["loop"], NeedInfo{FileBytes: projFileBytes + 1})
	if len(h.c.proj.rows) != 0 {
		t.Fatal("a projection of another model file was kept")
	}
	if ops := h.c.takeNeedOps(); len(ops) != 1 || ops[0].projDel == "" {
		t.Fatalf("drop ops %+v", ops)
	}
}

// A store with projections restores them at start; the writer applies
// writes and deletes and a shape delete makes the shape's queued writes moot.
func TestProjection_StoreRoundTripThroughTheCore(t *testing.T) {
	h := projHarness(t)
	st := &memProjStore{}
	h.c.restoreNeeds(st)
	h.c.putProjection(h.keyedRow("loop", loopFits))
	applyNeedOps(st, h.c.takeNeedOps(), nil)
	if len(st.rows) != 1 {
		t.Fatalf("stored %+v", st.rows)
	}
	h2 := projHarness(t)
	h2.c.restoreNeeds(st)
	h2.c.servedBuild = projBuild // restoreNeeds reads it from the release, which the harness has not
	p, pl := h2.cfg.Profiles["loop"], h2.forcedPlacement("loop")
	if row, _, why := h2.c.projectionFor(p, pl, projFileBytes); row == nil || !row.restored {
		t.Fatalf("not restored: %q", why)
	}
	w := newNeedWriter(st, nil)
	w.queue([]needOp{{shape: "S", proj: &needstore.Projection{Key: "k"}}, {shape: "S"}})
	if len(w.order) != 1 || !w.pending[w.order[0]].shapeDelete() {
		t.Fatalf("pending %v", w.order)
	}
}

// memProjStore is a NeedStore with projections, in memory.
type memProjStore struct {
	rows   []needstore.Projection
	resids []needstore.Residual
}

func (m *memProjStore) All() ([]needstore.Record, []needstore.Skipped, error) { return nil, nil, nil }
func (m *memProjStore) Put(needstore.Record) error                            { return nil }
func (m *memProjStore) Delete(string) error                                   { return nil }
func (m *memProjStore) AllProjection() ([]needstore.Projection, []needstore.Skipped, error) {
	return m.rows, nil, nil
}
func (m *memProjStore) PutProjection(p needstore.Projection) error {
	m.rows = append(m.rows, p)
	return nil
}
func (m *memProjStore) DeleteProjection(string) error              { return nil }
func (m *memProjStore) AllResidual() ([]needstore.Residual, error) { return m.resids, nil }
func (m *memProjStore) PutResidual(r needstore.Residual) error {
	m.resids = append(m.resids, r)
	return nil
}
