package scheduler

import (
	"fmt"
	"math"
	"strings"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// The self-check of a projected load (plan item 6). Once a load planned
// with a projection is ready, the buffers its load log put on each device
// (model + KV + compute, instance.LoadLog) are compared with the figures
// the load was charged from (model + context + compute, a draft model's
// included). On every device the two must agree within
// max(1 % of the projected figure, selfCheckFloorMiB). When they do not, the
// key is marked: a warning (log and history), and the projection's row
// keeps the logged figures (needstore.ProjectionDoc.SelfCheck), so every
// later plan of the key uses them in the row's device order. The key holds
// the llama build, so a new build projects again and starts over. A load
// whose log does not name every node of its placement is not checked.

// selfCheckFloorMiB is the smallest disagreement that counts.
const selfCheckFloorMiB = 32

// selfCheckTolerance is how far a logged figure may be from projected.
func selfCheckTolerance(projected int) int {
	return max(projected/100, selfCheckFloorMiB)
}

// selfChecked is line i of row as a load logged it, when a self-check
// marked the row; ok is false otherwise.
func selfChecked(row *projRow, i int) (needstore.ProjectionFigures, bool) {
	if row == nil {
		return needstore.ProjectionFigures{}, false
	}
	sc := row.Doc.SelfCheck
	if sc == nil || len(sc.Devices) != len(row.Doc.Devices) || i < 0 || i >= len(sc.Devices) {
		return needstore.ProjectionFigures{}, false
	}
	return sc.Devices[i], true
}

// chargedOn is what line i of row charges for the device's model, context
// and compute buffers: the logged figures of a marked row, else the
// projected ones with a draft model's.
func chargedOn(row *projRow, i int) int {
	if l, ok := selfChecked(row, i); ok {
		return l.ModelMiB + l.ContextMiB + l.ComputeMiB
	}
	d := row.Doc.Devices[i]
	sum := d.ModelMiB + d.ContextMiB + d.ComputeMiB
	if dr := d.Draft; dr != nil {
		sum += dr.ModelMiB + dr.ContextMiB + dr.ComputeMiB
	}
	return sum
}

// ceilMiB is a logged figure rounded up.
func ceilMiB(f float64) int { return int(math.Ceil(f - 1e-6)) }

// selfCheck compares in's load log with the projection it was charged from
// (healthy calls it once, when the load is ready).
func (c *schedCore) selfCheck(in *inst) {
	row := in.projRow
	if in.prof.Kind != core.KindLlama || in.child == nil || row == nil || row.oracle || len(in.projOrder) != len(row.Doc.Devices) ||
		len(in.projOrder) != len(in.placement.Nodes) {
		return
	}
	parts, seen := c.loadPartsByNode(in, in.child.Load())
	for _, s := range seen {
		if !s {
			c.log.Info("projection self-check skipped: the load log does not name every node of the load", "profile", in.prof.Name, "key", shortKey(row.Key))
			return
		}
	}
	logged := make([]needstore.ProjectionFigures, len(in.projOrder))
	perNode := make([]map[string]any, 0, len(in.projOrder))
	var bad []string
	for i, j := range in.projOrder { // line i of the row is placement node j
		node := c.nodeName(in.placement.Nodes[j].ID)
		l := needstore.ProjectionFigures{ModelMiB: ceilMiB(parts[j].ModelMiB), ContextMiB: ceilMiB(parts[j].KVMiB), ComputeMiB: ceilMiB(parts[j].ComputeMiB)}
		logged[i] = l
		got, want := l.ModelMiB+l.ContextMiB+l.ComputeMiB, chargedOn(row, i)
		tol := selfCheckTolerance(want)
		perNode = append(perNode, map[string]any{"node": node, "device": row.Doc.Devices[i].Name, "projected_mib": want, "logged_mib": got,
			"logged_model_mib": l.ModelMiB, "logged_context_mib": l.ContextMiB, "logged_compute_mib": l.ComputeMiB, "tolerance_mib": tol})
		if d := got - want; d > tol || -d > tol {
			bad = append(bad, fmt.Sprintf("%s logged %d MiB, projected %d (%+d, tolerance %d)", node, got, want, d, tol))
		}
	}
	if len(bad) == 0 {
		c.log.Debug("projection self-check: the load log agrees with the projection", "profile", in.prof.Name, "key", shortKey(row.Key), "per_node", perNode)
		return
	}
	reason := strings.Join(bad, "; ")
	marked := *row
	marked.Doc.SelfCheck = &needstore.ProjectionSelfCheck{At: c.now, Profile: in.prof.Name, Reason: reason, Devices: logged}
	c.putProjection(&marked)
	in.projRow = &marked
	c.log.Warn("projection self-check failed: the load log disagrees with llama.cpp's projection; this key is planned with the logged figures until the llama build changes",
		"profile", in.prof.Name, "key", shortKey(row.Key), "reason", reason, "per_node", perNode, "llama_build", row.Doc.LlamaBuild)
	c.recordInst(in, history.TProjection, history.Warn,
		fmt.Sprintf("The load log of %s disagrees with the memory llama.cpp projected for it (%s); loads of this projection are planned with the logged figures until the llama build changes.",
			in.prof.Name, reason),
		map[string]any{"key": row.Key, "self_check": "failed", "per_node": perNode, "llama_build": row.Doc.LlamaBuild})
}

// shortKey is a projection key cut for logs.
func shortKey(k string) string {
	if len(k) > 12 {
		return k[:12]
	}
	return k
}
