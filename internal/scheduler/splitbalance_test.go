package scheduler

import (
	"errors"
	"slices"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

var errTestNoModel = errors.New("test: model not readable")

// llama.cpp's placement of n_layer+1 slots for a split, in placement order
// and with the host's device named last.
func TestSplitLayers(t *testing.T) {
	layers, out := splitLayers([]float64{9, 14, 18}, 40, false)
	if !slices.Equal(layers, []int{9, 14, 17}) || out != 2 {
		t.Fatalf("placement order: %v, output on %d", layers, out)
	}
	// host (node 0) named last: it takes the last slots and the output
	layers, out = splitLayers([]float64{9, 14, 18}, 40, true)
	if !slices.Equal(layers, []int{8, 14, 18}) || out != 0 {
		t.Fatalf("host last: %v, output on %d", layers, out)
	}
}

// diagA is the forced layout of the 11 Dec diagnostic run: a discrete-GPU
// host and two shared-memory workers on a split from budgets that left one
// worker 207 MiB short while the other kept 961.
func diagA(t *testing.T) (*harness, *core.Profile, core.Placement, []PlanMemoryNode) {
	t.Helper()
	h := newHarness(t)
	h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output}
	h.llama("q", 26000)
	pl := core.Placement{Nodes: []core.PlacedNode{{ID: "d"}, {ID: "w1"}, {ID: "w2"}}, TensorSplit: []int{9, 14, 18}}
	rows := []PlanMemoryNode{
		{ID: "d", WeightsMiB: 5275, ProjectedModelMiB: 5275, ProjectedContextMiB: 354, RemainsMiB: 514},
		{ID: "w1", WeightsMiB: 8217, ProjectedModelMiB: 8217, ProjectedContextMiB: 708, RemainsMiB: 961},
		{ID: "w2", WeightsMiB: 9233, ProjectedModelMiB: 9233, ProjectedContextMiB: 708, RemainsMiB: -207},
	}
	return h, h.cfg.Profiles["q"], pl, rows
}

// One layer moves from the short worker to the one with room: both keep
// about 330 MiB, the output layer stays where it was.
func TestBalancedSplit_EqualRoomAfterAllCharges(t *testing.T) {
	h, p, pl, rows := diagA(t)
	w, ok := h.c.balancedSplit(p, pl, rows)
	if !ok || !slices.Equal(w, []int{9, 15, 17}) {
		t.Fatalf("split %v (%v), want [9 15 17]", w, ok)
	}
	if layers, out := splitLayers([]float64{9, 15, 17}, 40, false); out != 2 || !slices.Equal(layers, []int{9, 15, 16}) {
		t.Fatalf("llama.cpp places %v, output on %d", layers, out)
	}
}

// Nothing to balance from without a projection, a layer count, or room to
// gain; a profile's own split is never changed.
func TestBalancedSplit_KeepsTheSplit(t *testing.T) {
	h, p, pl, rows := diagA(t)
	r := slices.Clone(rows)
	r[2].ProjectedModelMiB = 0
	if _, ok := h.c.balancedSplit(p, pl, r); ok {
		t.Fatal("balanced without a projection")
	}
	r = slices.Clone(rows)
	r[0].RemainsMiB, r[1].RemainsMiB, r[2].RemainsMiB = 400, 420, 410
	if _, ok := h.c.balancedSplit(p, pl, r); ok {
		t.Fatal("moved a layer with the room already even")
	}
	q := *p
	q.TensorSplit = []int{1, 1, 1}
	if _, ok := h.c.balancedSplit(&q, pl, rows); ok {
		t.Fatal("changed a profile's own split")
	}
	h.c.needs = outputSizer{NeedProvider: h.c.needs, err: errTestNoModel}
	if _, ok := h.c.balancedSplit(p, pl, rows); ok {
		t.Fatal("balanced without the layer count")
	}
}

// A hosted layout takes the balanced split when its projection leaves more
// room on the tightest device than the split from budgets, and the launch
// gets that split.
func TestBalancedSplit_HostedLayoutTakesIt(t *testing.T) {
	h0, p0, pl0 := fewestHarness(t, 26000, 7600)
	ch0 := h0.c.chooseHost(p0, pl0, false)
	r0, _ := h0.c.memoryRows(ch0.prof, ch0.pl, map[string]bool{p0.Name: true})

	h, p, pl := fewestHarness(t, 26000, 7600)
	h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output}
	ch := h.c.chooseHost(p, pl, false)
	if ch.node != "pc" || len(ch.pl.Nodes) != 3 || len(ch.pl.TensorSplit) != 3 {
		t.Fatalf("host %q on %v split %v (%s)", ch.node, nodeIDsOf(ch.pl), ch.pl.TensorSplit, ch.why)
	}
	sum := 0
	for _, v := range ch.pl.TensorSplit {
		sum += v
	}
	if sum != qwen4Output.Layers+1 {
		t.Fatalf("split %v does not sum to n_layer+1", ch.pl.TensorSplit)
	}
	r1, _ := h.c.memoryRows(ch.prof, ch.pl, map[string]bool{p.Name: true})
	if minRemains(r1) <= minRemains(r0) {
		t.Fatalf("tightest device keeps %d, the split from budgets %d", minRemains(r1), minRemains(r0))
	}
}
