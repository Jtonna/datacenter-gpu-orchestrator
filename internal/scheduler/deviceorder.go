package scheduler

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/gguf"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/instance"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/modelpath"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/supervise"
)

// The host's device last (release 0.1.13). llama.cpp puts a model's output
// layer on the last device of --device. Potluck named the host's own device
// first, so every decoded token's logits (n_vocab x 4 bytes, about 1 MB for
// qwen4's 248k vocabulary) came back from the last RPC worker over 1 GbE:
// about 8.5 ms of a 31.7 ms token. With the setting host_device_first off
// (the default) and the profile not asking for the old order, a split
// load names the host's device last instead (instance.LocalDeviceLast for a
// host on the scheduler's machine; HostSpec.HostDeviceLast for a host on a
// node whose agent advertises host_device_last). Potluck's own model is
// unchanged: the host stays placement node 0, the split is computed in
// placement order, and only the argv is reordered at the very end.
//
// llama.cpp gives the output layer one of the n_layer+1 split slots: it goes
// to the device whose cumulative split share passes n_layer/(n_layer+1). Named
// last, the host takes it only when its own share is above 1/(n_layer+1).
// A host with a smaller share (weight 0: a coordinating host; or a weight
// clamped to 1 against budgets in the thousands) keeps the old order, and the
// load is recorded as the old order (outputFitsHost).
//
// What moves in memory: the host's device now holds the output weights
// (output.weight, about 420 MiB for qwen4-35b) and the logits of the
// prompt-processing graph in its compute buffer (n_ubatch x n_vocab x 4 bytes,
// about 485 MiB for qwen4 at the default ubatch of 512); the last worker no
// longer does. So:
//   - per-node figures a load measured in one order are not used for the
//     other (learnedNeed.deviceOrder, needstore.Record.DeviceOrder): the
//     first load in the new order is planned on the estimate (or a
//     projection, whose key already holds the argv) and measures its own;
//   - an estimated share on the host's device is raised by both, read from
//     the model's GGUF tensor list and header (outputLayerOn); the figure
//     reaches the agent's pre-flight check as expect_mib.

// DeviceOrderHostLast marks a load whose host device was named last.
const DeviceOrderHostLast = "host_last"

// HostDeviceLastGate is implemented by a view that can say whether a node's
// agent names its own device last when asked (it advertises
// host_device_last). Without it no host on a node gets the new order.
type HostDeviceLastGate interface {
	CanHostDeviceLast(id core.NodeID) bool
}

// deviceOrderOf is the device order a load of p on pl runs with:
// DeviceOrderHostLast when the host's device is named last, "" for the
// order before (the host's device first, or no host device in the list).
func (c *schedCore) deviceOrderOf(p *core.Profile, pl core.Placement) string {
	if c.outputHostOf(p, pl) == "" {
		return ""
	}
	return DeviceOrderHostLast
}

// withDeviceOrder is pl as a command line of p is built from it: with
// HostDeviceFirst set when the scheduler keeps the old order for a
// placement whose local device instance.LocalDeviceLast would move, so the
// argv always agrees with deviceOrderOf.
func (c *schedCore) withDeviceOrder(p *core.Profile, pl core.Placement) core.Placement {
	if p != nil && c.deviceOrderOf(p, pl) == "" && instance.LocalDeviceLast(*p, pl, c.build) {
		pl.HostDeviceFirst = true
	}
	return pl
}

// outputHostOf is the node whose device takes the output layer because it
// is named last as the host's device: a host on a node whose agent can, or
// the scheduler's own node in a server-hosted placement, and only when its
// split share is big enough for llama.cpp to put the output layer there
// (outputFitsHost). "" when the order is the old one.
func (c *schedCore) outputHostOf(p *core.Profile, pl core.Placement) core.NodeID {
	if p == nil || p.Kind != core.KindLlama || len(pl.Nodes) < 2 || !instance.WantHostDeviceLast(*p, c.cfg.Defaults.HostDeviceFirst) {
		return ""
	}
	var h core.NodeID
	if n := hostOf(p, pl); n != "" {
		if g, ok := c.view.(HostDeviceLastGate); !ok || !g.CanHostDeviceLast(n) {
			return ""
		}
		h = n
	} else {
		if !instance.LocalDeviceLast(*p, pl, c.build) {
			return ""
		}
		for _, n := range pl.Nodes {
			if n.Local {
				h = n.ID
				break
			}
		}
	}
	if h == "" || !c.outputFitsHost(p, pl, h) {
		return ""
	}
	return h
}

// outputFitsHost reports whether llama.cpp would put the output layer on
// h's device when it is named last: h's split share is above
// 1/(n_layer+1). Without a share, or when the model's layer count cannot be
// read, the old order is kept (the order whose memory is known); a core
// without a sizer (tests) knows no layer count and only a zero share is
// refused.
func (c *schedCore) outputFitsHost(p *core.Profile, pl core.Placement, h core.NodeID) bool {
	i := slices.IndexFunc(pl.Nodes, func(n core.PlacedNode) bool { return n.ID == h })
	fracs := instance.SplitFractions(*p, pl)
	if i < 0 || len(fracs) != len(pl.Nodes) || fracs[i] <= 0 {
		return false
	}
	s, ok := c.needs.(OutputLayerSizer)
	if !ok {
		return true
	}
	o, err := s.OutputLayer(p)
	if err != nil {
		c.noteOutputErr(p, err, "the host's device is kept first until the model can be read")
		return false
	}
	if o.Layers <= 0 {
		return true
	}
	return fracs[i] > 1/float64(o.Layers+1)
}

// OutputLayer is what a model puts on its output device: the output
// weights (WeightMiB), the vocabulary its logits cover (Vocab) and its
// layer count (Layers, <arch>.block_count, the n_layer of llama.cpp's split).
type OutputLayer struct {
	WeightMiB int
	Vocab     int64
	Layers    int
}

// OutputLayerSizer is a NeedProvider that knows a profile's output layer
// (ConfigNeeds, from the GGUF tensor list and header).
type OutputLayerSizer interface {
	OutputLayer(p *core.Profile) (OutputLayer, error)
}

// outputEntry is a model's output layer, valid while its first file keeps
// its size and modification time.
type outputEntry struct {
	tensorEntry
	out OutputLayer
}

// OutputLayer reads p's model output layer over all its shards
// (gguf.OutputBytes, gguf.OutputVocab) and its layer count from the
// header, once per version of the file.
func (c *ConfigNeeds) OutputLayer(p *core.Profile) (OutputLayer, error) {
	if p == nil || p.Kind != core.KindLlama {
		return OutputLayer{}, nil
	}
	path, err := modelpath.Join(c.Cfg.ModelsDir, p.Model)
	if err != nil {
		return OutputLayer{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return OutputLayer{}, err
	}
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	if e, ok := c.outputs[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.out, nil
	}
	var all []gguf.Tensor
	for _, f := range gguf.ShardPaths(path) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			return OutputLayer{}, err
		}
		all = append(all, ts...)
	}
	meta, err := c.metaOf(path)
	if err != nil {
		return OutputLayer{}, err
	}
	bytes := gguf.OutputBytes(all)
	out := OutputLayer{WeightMiB: int((bytes + (1 << 20) - 1) >> 20), Vocab: gguf.OutputVocab(all), Layers: int(meta.BlockCount)}
	if c.outputs == nil {
		c.outputs = map[string]outputEntry{}
	}
	c.outputs[path] = outputEntry{tensorEntry{size: st.Size(), mod: st.ModTime(), mib: out.WeightMiB}, out}
	return out, nil
}

// Default batch sizes of llama-server (common/common.h n_batch, n_ubatch).
const (
	defaultBatch  = 2048
	defaultUBatch = 512
)

// ubatchOf is the physical batch a launch of p runs with: -ub /
// --ubatch-size in its extra_args (default 512), at most its logical batch
// (-b / --batch-size, default 2048), as llama.cpp clamps it.
func ubatchOf(p *core.Profile) int {
	ub, b := defaultUBatch, defaultBatch
	args := p.ExtraArgs
	for i := 0; i < len(args); i++ {
		name, val, eq := strings.Cut(args[i], "=")
		if !eq {
			if i+1 >= len(args) {
				break
			}
			val = args[i+1]
		}
		v, err := strconv.Atoi(val)
		switch {
		case err != nil || v <= 0:
		case name == "-ub" || name == "--ubatch-size":
			ub = v
		case name == "-b" || name == "--batch-size":
			b = v
		}
	}
	return min(ub, b)
}

// logitsMiB is the output device's logits buffer for p: the prompt
// graph's result, n_ubatch rows of vocab f32 logits, rounded up.
func logitsMiB(p *core.Profile, vocab int64) int {
	if vocab <= 0 {
		return 0
	}
	bytes := int64(ubatchOf(p)) * vocab * 4
	return int((bytes + (1 << 20) - 1) >> 20)
}

// outputLayerOn is what an estimated share of p on node id of pl is raised
// by because the host's device is named last there: the output weights and
// the logits buffer (logitsMiB), on that node only; 0 on every other node,
// in the old order, or when the model cannot be read (then outputFitsHost
// keeps the old order anyway). Measured and projected shares already hold
// both and take nothing.
func (c *schedCore) outputLayerOn(p *core.Profile, pl core.Placement, id core.NodeID) int {
	if h := c.outputHostOf(p, pl); h == "" || h != id {
		return 0
	}
	s, ok := c.needs.(OutputLayerSizer)
	if !ok {
		return 0
	}
	o, err := s.OutputLayer(p)
	if err != nil {
		c.noteOutputErr(p, err, "the host's estimated share does not count the output layer until a load measures it")
		return 0
	}
	return max(o.WeightMiB, 0) + logitsMiB(p, o.Vocab)
}

// noteOutputErr logs one model's output-layer read failure once.
func (c *schedCore) noteOutputErr(p *core.Profile, err error, effect string) {
	if c.outputErrs == nil {
		c.outputErrs = map[string]bool{}
	}
	if c.outputErrs[p.Model] {
		return
	}
	c.outputErrs[p.Model] = true
	c.log.Warn("model output layer cannot be read", "profile", p.Name, "model", p.Model, "err", err, "effect", effect)
}

// outputText is the plan's words for an output-layer charge of mib.
func outputText(mib int) string {
	return fmt.Sprintf(" + %d MiB output layer and logits (the host's device is named last)", mib)
}
