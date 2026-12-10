package scheduler

import (
	"os"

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
// What moves in memory: the host's device now holds the output weights
// (output.weight, about 420 MiB for qwen4-35b) and the output part of the
// compute buffer; the last worker no longer does. So:
//   - per-node figures a load measured in one order are not used for the
//     other (learnedNeed.deviceOrder, needstore.Record.DeviceOrder): the
//     first load in the new order is planned on the estimate (or a
//     projection, whose key already holds the argv) and measures its own;
//   - an estimated share on the host's device is raised by the output
//     layer's size, read from the model's GGUF tensor list (outputLayerOn).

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

// outputHostOf is the node whose device takes the output layer because it
// is named last as the host's device: a host on a node whose agent can, or
// the scheduler's own node in a server-hosted placement. "" when the order
// is the old one.
func (c *schedCore) outputHostOf(p *core.Profile, pl core.Placement) core.NodeID {
	if p == nil || p.Kind != core.KindLlama || len(pl.Nodes) < 2 || !instance.WantHostDeviceLast(*p, c.cfg.Defaults.HostDeviceFirst) {
		return ""
	}
	if h := hostOf(p, pl); h != "" {
		if g, ok := c.view.(HostDeviceLastGate); ok && g.CanHostDeviceLast(h) {
			return h
		}
		return ""
	}
	if !instance.LocalDeviceLast(*p, pl, c.build) {
		return ""
	}
	for _, n := range pl.Nodes {
		if n.Local {
			return n.ID
		}
	}
	return ""
}

// OutputLayerSizer is a NeedProvider that knows how big a profile's output
// layer is (ConfigNeeds, from the GGUF tensor list).
type OutputLayerSizer interface {
	OutputLayerMiB(p *core.Profile) (int, error)
}

// OutputLayerMiB is the output layer of p's model in MiB over all its
// shards (gguf.OutputBytes), read once per version of the file.
func (c *ConfigNeeds) OutputLayerMiB(p *core.Profile) (int, error) {
	if p == nil || p.Kind != core.KindLlama {
		return 0, nil
	}
	path, err := modelpath.Join(c.Cfg.ModelsDir, p.Model)
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	if e, ok := c.outputs[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.mib, nil
	}
	var all []gguf.Tensor
	for _, f := range gguf.ShardPaths(path) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			return 0, err
		}
		all = append(all, ts...)
	}
	bytes := gguf.OutputBytes(all)
	mib := int((bytes + (1 << 20) - 1) >> 20)
	if c.outputs == nil {
		c.outputs = map[string]tensorEntry{}
	}
	c.outputs[path] = tensorEntry{size: st.Size(), mod: st.ModTime(), mib: mib}
	return mib, nil
}

// outputLayerOn is what an estimated share of p on node id of pl is raised
// by because the host's device is named last there: the output layer's
// MiB on that node, 0 on every other node, in the old order, or when the
// size cannot be read (logged once per model; the first load measures it).
// Measured and projected shares already hold it and take nothing.
func (c *schedCore) outputLayerOn(p *core.Profile, pl core.Placement, id core.NodeID) int {
	if h := c.outputHostOf(p, pl); h == "" || h != id {
		return 0
	}
	s, ok := c.needs.(OutputLayerSizer)
	if !ok {
		return 0
	}
	mib, err := s.OutputLayerMiB(p)
	if err != nil {
		if c.outputErrs == nil {
			c.outputErrs = map[string]bool{}
		}
		if !c.outputErrs[p.Model] {
			c.outputErrs[p.Model] = true
			c.log.Warn("model output layer cannot be read", "profile", p.Name, "model", p.Model, "err", err,
				"effect", "the host's estimated share does not count the output layer until a load measures it")
		}
		return 0
	}
	return max(mib, 0)
}
