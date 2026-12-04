package scheduler

import (
	"os"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/gguf"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/modelpath"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/supervise"
)

// The host's input layer (auto-host canary C2, 2026-12-04). llama.cpp keeps
// a model's input layer (token embeddings, per-layer token tables: every
// tensor that is neither in a block nor the output layer) in the host
// process's own memory, never on a GPU or RPC device. On the scheduler's
// machine that is its RAM, outside every node's figures; on a console host
// it is the console's memory, the same memory as its device share. The
// load log of qwen4-35b shows it: the OMEN host held 11,259 MiB of it
// (per_layer_token_embd 10,987 + token_embd 273), and the console host of
// the C2 canary allocated the same 11 GB beside its 7.2 GB share: it ran out
// at 37 % of the load, 2.8 GB below the plan, which had charged the host
// 1,024 MiB (host_overhead_mib) for all of it.
//
// So a host on a shared-memory node is charged its input layer besides
// host_overhead_mib until that shape is measured there (hostOverheadOf).
// The figure is exact: the model's GGUF tensor list (every shard), sizes
// from the data offsets. A discrete-GPU node keeps the setting: the input
// layer, like expert layers offloaded to the CPU, sits in its system RAM,
// which no figure of that node counts.

// HostInputSizer is a NeedProvider that knows how much of a profile's
// model is its input layer (ConfigNeeds, from the GGUF tensor list).
type HostInputSizer interface {
	HostInputMiB(p *core.Profile) (int, error)
}

// tensorEntry is a model's input-layer size, valid while its first file
// keeps its size and modification time.
type tensorEntry struct {
	size int64
	mod  time.Time
	mib  int
}

// HostInputMiB is the input layer of p's model in MiB, over all its shards,
// read once per version of the file.
func (c *ConfigNeeds) HostInputMiB(p *core.Profile) (int, error) {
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
	if e, ok := c.inputs[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.mib, nil
	}
	var bytes int64
	for _, f := range gguf.ShardPaths(path) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			return 0, err
		}
		bytes += gguf.HostInputBytes(ts)
	}
	mib := int((bytes + (1 << 20) - 1) >> 20)
	if c.inputs == nil {
		c.inputs = map[string]tensorEntry{}
	}
	c.inputs[path] = tensorEntry{size: st.Size(), mod: st.ModTime(), mib: mib}
	return mib, nil
}

// hostInputOn is the input layer p's host holds on node id when id's GPU
// memory is its system memory; 0 elsewhere, or when it cannot be read.
func (c *schedCore) hostInputOn(p *core.Profile, id core.NodeID) int {
	n, ok := c.raw[id]
	if !ok || !n.SharedMemory {
		return 0
	}
	s, ok := c.needs.(HostInputSizer)
	if !ok {
		return 0
	}
	mib, err := s.HostInputMiB(p)
	if err != nil {
		return 0
	}
	return max(mib, 0)
}
