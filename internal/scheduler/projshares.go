package scheduler

import (
	"fmt"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// Values of PlanMemoryNode.RuntimeSource.
const (
	RuntimeFromSetting = "setting"  // device_overhead_mib, until a residual is measured
	RuntimeMeasured    = "measured" // the node's measured residual for the llama build in use
	// RuntimeOtherBuild: the highest residual the node measured on another
	// llama build (a build change keeps the node's figure until it is
	// measured again).
	RuntimeOtherBuild = "measured_other_build"
	// RuntimeSameKind: the highest residual measured on another node of the
	// same device kind, on any build (a node never measured borrows it).
	RuntimeSameKind = "measured_same_kind"
	// RuntimeLocalDefault: a device in the host process whose projection
	// carries the backend's scratch: what the scratch leaves out, by
	// backend (cudaContextMiB per CUDA context, 0 otherwise), until the
	// node measures its own.
	RuntimeLocalDefault = "local_backend_default"
)

// cudaContextMiB is a CUDA context's memory beyond the scratch llama.cpp
// reports: the cuBLAS handle (about 66 MiB on the 5060 and 2070S). A draft
// context (MTP, a draft model) on the device has its own.
const cudaContextMiB = 66

// An RPC worker's flash-attention dequant buffer, which the tool cannot
// see (a remote backend's scratch): with a quantized KV cache, one buffer
// of (n_embd_k_gqa + n_embd_v_gqa) f16 values per KV cell of the largest
// attention layer, over n_ctx (every slot), plus workerDequantSplitMiB for
// split-k. workerDequantBytesPerCell stands in when the model's header
// cannot be read (qwen3.8's 4 KiB).
const (
	workerDequantBytesPerCell = 4096
	workerDequantSplitMiB     = 1
)

// DequantSizer gives the bytes per KV cell of a profile's worker dequant
// buffer (ConfigNeeds; deps.go).
type DequantSizer interface {
	DequantCellBytes(p *core.Profile) (int, error)
}

// workerDequantMiB is the dequant buffer of p on an RPC worker for a
// projection doc d; 0 without flash attention or a quantized cache.
func (c *schedCore) workerDequantMiB(p *core.Profile, d needstore.ProjectionDoc) int {
	if !d.FlashAttn || !d.KVQuant || d.NCtx <= 0 {
		return 0
	}
	per := workerDequantBytesPerCell
	if s, ok := c.needs.(DequantSizer); ok {
		if b, err := s.DequantCellBytes(p); err == nil && b > 0 {
			per = b
		}
	}
	return int((int64(d.NCtx)*int64(per)+(1<<20-1))>>20) + workerDequantSplitMiB
}

// projShare is one node's share from a projection (design 3.5):
//
//	share = device + runtime (+ host)
//
// where device is what llama.cpp says the device holds: its self (model +
// context + compute + output, as the tool's JSON form sums them) when the
// row has it, else model + context + compute; scaled up to a measured need
// when the shares add up to less.
type projShare struct {
	model, context, compute int
	output                  int // the output buffer; 0 on a row without it
	self                    int // the tool's self figure (JSON form); 0 on a row without it
	device                  int // what is charged for the device: self (+ scratch + dequant), else model + context + compute
	scratch                 int // the backend's run-time memory llama.cpp reports for the row and its draft (local backends)
	dequant                 int // an RPC worker's flash-attention dequant buffer (workerDequantBytesPerCell)
	ckpt                    int // the context checkpoints kept on the device (devckpt.go)
	runtime                 int
	runtimeSrc              string
	// host is, on the node that hosts the load when its device memory is
	// its system memory, the host process's own buffers as llama.cpp
	// projects them (the tool's Host line), in share. 0 elsewhere.
	host  int
	share int
}

// projectedShares is the per-node figures of p on pl from its projection,
// in placement order, and the row they come from; nil when there is none.
// llama.cpp's buffers hold the compute buffer; what they leave out is the
// device runtime: the node's measured residual, else device_overhead_mib
// (runtimeOn). On the host node of a load hosted on a node whose memory is
// its system memory, the host process's own buffers (the Host line, the
// lazily read tensors charged host_lazy_resident_mib) join its share.
func (c *schedCore) projectedShares(p *core.Profile, pl core.Placement, info NeedInfo) ([]projShare, *projRow) {
	if len(pl.Nodes) == 0 {
		return nil, nil
	}
	row, in, why := c.projectionFor(p, pl, info.FileBytes)
	if row == nil || why != "" {
		if why == noProjectionYet {
			c.wantProjection(p, pl, in.key)
		}
		return nil, nil
	}
	out := make([]projShare, len(pl.Nodes))
	models := make([]int, len(row.Doc.Devices))
	for i, d := range row.Doc.Devices {
		models[i] = d.ModelMiB
	}
	ckpts := devCkptShares(c.devCkptCellMiB(p), models)
	for i, d := range row.Doc.Devices { // --device order; in.order places line i
		j := in.order[i]
		rt, src := c.runtimeOn(pl.Nodes[j].ID)
		s := projShare{model: d.ModelMiB, context: d.ContextMiB, compute: d.ComputeMiB, output: d.OutputMiB,
			device: d.DeviceMiB(), runtime: rt, runtimeSrc: src}
		if row.Doc.ScratchKnown {
			s.scratch = d.ScratchMiB + draftScratch(d.Draft)
			if d.Backend == "RPC" {
				s.dequant = c.workerDequantMiB(p, row.Doc)
			} else if src == RuntimeFromSetting {
				// a device in the host process: its scratch is reported, so
				// the setting (sized for what a worker's process leaves out)
				// gives way to what the scratch leaves out
				s.runtime, s.runtimeSrc = 0, RuntimeLocalDefault
				if d.Backend == "CUDA" {
					s.runtime = cudaContextMiB
					if d.Draft != nil {
						s.runtime += cudaContextMiB
					}
				}
			}
		}
		if row.Doc.LazySplit { // the JSON form: self is the tool's own sum (in the text form it is the parts')
			s.self = d.SelfMiB
		}
		if l, ok := selfChecked(row, i); ok {
			// a load's log disagreed with the projection (selfcheck.go):
			// the logged buffers, plus the output buffer the log leaves out
			s.model, s.context, s.compute, s.self = l.ModelMiB, l.ContextMiB, l.ComputeMiB, 0
			s.device = l.ModelMiB + l.ContextMiB + l.ComputeMiB + d.OutputMiB
		}
		if i == in.hostedAt {
			if n, ok := c.node(pl.Nodes[j].ID); ok && n.SharedMemory {
				s.host = c.projectedHostMiBOn(p, row.Doc, true)
			}
		}
		s.ckpt = ckpts[i]
		s.device += s.scratch + s.dequant + s.ckpt
		s.share = s.device + s.runtime + s.host
		out[j] = s
	}
	return out, row
}

// runtimeOn is the device runtime a projected share adds on node id: the
// node's measured residual for the llama build in use; else the highest the
// node measured on any build; else the highest measured on a node of the
// same device kind, on any build; else device_overhead_mib.
func (c *schedCore) runtimeOn(id core.NodeID) (int, string) {
	if e := c.proj.residuals[residKey{id, c.llamaBuild}]; e != nil && c.llamaBuild != "" && (!e.restored || c.buildsAgree(e.LlamaBuild)) {
		return e.MiB, RuntimeMeasured
	}
	own, kin := -1, -1
	kind := c.kindOf(id)
	for k, e := range c.proj.residuals {
		switch {
		case k.node == id:
			own = max(own, e.MiB)
		case kind != "" && c.kindOf(k.node) == kind:
			kin = max(kin, e.MiB)
		}
	}
	switch {
	case own >= 0:
		return own, RuntimeOtherBuild
	case kin >= 0:
		return kin, RuntimeSameKind
	}
	return max(c.cfg.Defaults.DeviceOverheadMiB, 0), RuntimeFromSetting
}

// projectedText is the fit text of a projected share, as the plan and the
// refusals word it.
func (c *schedCore) projectedText(row *projRow, s projShare) string {
	parts := fmt.Sprintf("model %d + context %d + compute %d", s.model, s.context, s.compute)
	if s.output > 0 {
		parts += fmt.Sprintf(" + output %d", s.output)
	}
	if s.self > 0 && s.self != s.model+s.context+s.compute+s.output {
		parts += fmt.Sprintf(" (%d as llama.cpp sums them)", s.self)
	}
	if s.scratch > 0 {
		parts += fmt.Sprintf(" + backend scratch %d", s.scratch)
	}
	if s.dequant > 0 {
		parts += fmt.Sprintf(" + worker flash-attention dequant %d", s.dequant)
	}
	if s.ckpt > 0 {
		parts += fmt.Sprintf(" + device-held checkpoints %d", s.ckpt)
	}
	if sc := row.Doc.SelfCheck; sc != nil {
		return fmt.Sprintf("logged by a load of %s on %s (llama.cpp's projection, build %s, disagreed with its log) for this node set and split: %s + runtime %d MiB (%s)",
			sc.Profile, dateOf(sc.At), shortBuild(row.Doc.LlamaBuild), parts, s.runtime, runtimeWords(s.runtimeSrc))
	}
	return fmt.Sprintf("projected by llama.cpp (build %s, %s) for this node set and split: %s + runtime %d MiB (%s)",
		shortBuild(row.Doc.LlamaBuild), dateOf(row.Doc.MeasuredAt), parts, s.runtime, runtimeWords(s.runtimeSrc))
}

func runtimeWords(src string) string {
	switch src {
	case RuntimeMeasured:
		return "measured on the node"
	case RuntimeOtherBuild:
		return "measured on the node on another llama build"
	case RuntimeSameKind:
		return "measured on a node of the same device kind"
	case RuntimeLocalDefault:
		return "the backend's default beyond its reported scratch"
	}
	return "device_overhead_mib"
}

// draftScratch is a draft's scratch, 0 without a draft.
func draftScratch(d *needstore.ProjectionDraft) int {
	if d == nil {
		return 0
	}
	return d.ScratchMiB
}

// shortBuild is a commit cut to 8 characters for messages.
func shortBuild(b string) string {
	if len(b) > 8 {
		return b[:8]
	}
	return b
}
