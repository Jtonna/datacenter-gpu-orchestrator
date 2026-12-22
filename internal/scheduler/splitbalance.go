package scheduler

import (
	"slices"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/instance"
)

// balancedSplit is the split that leaves every device of pl the same
// memory after all of its charges, at layer granularity. A split from
// budgets weighs each node by its budget, but llama.cpp places whole layers
// and every device also carries charges that do not follow its share
// (compute buffer, runtime, checkpoints, the host process, fill and
// margin), so one node can end short while its neighbour keeps a gigabyte.
//
// rows are pl's memory rows on the split it has now (from llama.cpp's
// projection). From them each device's cost per layer (its model buffers
// without the output layer, and its projected context, over the layers it
// holds) and its fixed charge (the rest of what it takes) follow; layers then
// move one at a time from the device with the least left to the one where
// a layer costs the least of what is left, while the smallest remainder
// grows. The output layer stays on the device that holds it.
//
// The answer is split weights in placement order: layer counts, plus one for
// the output layer's slot, summing to n_layer+1, so llama.cpp places exactly
// those layers. ok is false when nothing would change or the figures are
// missing (no projection, the layer count unknown, one node, or a placement
// with the scheduler's own device, whose order this does not model). The
// caller projects the new split before it trusts it.
func (c *schedCore) balancedSplit(p *core.Profile, pl core.Placement, rows []PlanMemoryNode) ([]int, bool) {
	n := len(pl.Nodes)
	if p == nil || p.Kind != core.KindLlama || n < 2 || len(rows) != n || len(p.TensorSplit) > 0 {
		return nil, false
	}
	for _, pn := range pl.Nodes {
		if pn.Local {
			return nil, false
		}
	}
	s, ok := c.needs.(OutputLayerSizer)
	if !ok {
		return nil, false
	}
	o, err := s.OutputLayer(p)
	if err != nil || o.Layers < n {
		return nil, false
	}
	layers, out := splitLayers(instance.SplitFractions(*p, pl), o.Layers, c.deviceOrderOf(p, pl) == DeviceOrderHostLast)
	if layers == nil {
		return nil, false
	}
	per := make([]float64, n)
	rem := make([]float64, n)
	for i, r := range rows {
		if layers[i] == 0 || r.ProjectedModelMiB <= 0 {
			return nil, false
		}
		w := r.WeightsMiB
		if i == out {
			w -= max(o.WeightMiB, 0)
		}
		per[i] = float64(max(w, 0)+max(r.ProjectedContextMiB, 0)) / float64(layers[i])
		rem[i] = float64(r.RemainsMiB)
	}
	got := slices.Clone(layers)
	for range 2 * o.Layers {
		lo := 0
		for i := range rem {
			if rem[i] < rem[lo] {
				lo = i
			}
		}
		if got[lo] <= 1 {
			break
		}
		low := rem[lo]
		best, bestMin := -1, low
		for j := range rem {
			if j == lo {
				continue
			}
			m := min(rem[lo]+per[lo], rem[j]-per[j])
			for k := range rem {
				if k != lo && k != j {
					m = min(m, rem[k])
				}
			}
			if m > bestMin {
				best, bestMin = j, m
			}
		}
		if best < 0 {
			break
		}
		got[lo]--
		got[best]++
		rem[lo] += per[lo]
		rem[best] -= per[best]
	}
	if slices.Equal(got, layers) {
		return nil, false
	}
	w := got
	w[out]++ // the output layer's slot
	return w, true
}

// splitLayers is how llama.cpp places n_layer layers and the output layer
// (n_layer+1 slots) for split fractions fr in placement order: slot il goes
// to the first device, in --device order, whose cumulative share passes
// il/(n_layer+1). hostLast: the devices are named with placement node 0
// last (deviceorder.go). It returns each placement node's layer count, the
// output slot excluded, and the node that takes the output slot.
func splitLayers(fr []float64, nLayer int, hostLast bool) (layers []int, out int) {
	n := len(fr)
	if n == 0 || nLayer <= 0 {
		return nil, -1
	}
	order := make([]int, n) // --device position -> placement index
	for i := range order {
		order[i] = i
	}
	if hostLast {
		order = append(order[1:], 0)
	}
	cum := make([]float64, n)
	sum := 0.0
	for _, f := range fr {
		sum += f
	}
	if sum <= 0 {
		return nil, -1
	}
	acc := 0.0
	for k, i := range order {
		acc += fr[i]
		cum[k] = acc / sum
	}
	layers = make([]int, n)
	out = -1
	for il := 0; il <= nLayer; il++ {
		x := float64(il) / float64(nLayer+1)
		k := 0
		for k < n-1 && cum[k] <= x {
			k++
		}
		if il == nLayer {
			out = order[k]
			continue
		}
		layers[order[k]]++
	}
	return layers, out
}

// minRemains is the smallest remainder of rows.
func minRemains(rows []PlanMemoryNode) int {
	m := 0
	for i, r := range rows {
		if i == 0 || r.RemainsMiB < m {
			m = r.RemainsMiB
		}
	}
	return m
}
