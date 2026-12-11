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
// machine that is its RAM, outside every node's figures; on a shared-memory
// host it is the node's one memory, the same memory as its device share. The
// load log of qwen4-35b shows it: the scheduler's own host held 11,259 MiB of
// it (per_layer_token_embd 10,987 + token_embd 273), and the shared-memory
// host of the C2 canary allocated the same 11 GB beside its 7.2 GB share: it ran out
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
// memory is its system memory: the MiB, and whether the node's host charge
// depends on a readable figure. The second result is false when id's GPU
// memory is not its system memory, when the core has no sizer, or when the
// input layer cannot be read: then no figure is known, and the caller must
// not treat that as a free input layer (the C2 canary: a failed read
// planned the console host with only host_overhead_mib and the load ran it
// out of memory). The error is logged once per model path.
func (c *schedCore) hostInputOn(p *core.Profile, id core.NodeID) (mib int, readable bool) {
	n, ok := c.raw[id]
	if !ok || !n.SharedMemory {
		return 0, false
	}
	s, ok := c.needs.(HostInputSizer)
	if !ok {
		return 0, false
	}
	mib, err := s.HostInputMiB(p)
	if err != nil {
		c.noteInputErr(p, err)
		return 0, false
	}
	return max(mib, 0), true
}

// inputUnreadableOn reports whether id is a shared-memory node of this core
// with a sizer whose input-layer read of p fails: then the node's host
// charge has no figure and the node must not host p (hostauto.go).
func (c *schedCore) inputUnreadableOn(p *core.Profile, id core.NodeID) bool {
	n, ok := c.raw[id]
	if !ok || !n.SharedMemory {
		return false
	}
	s, ok := c.needs.(HostInputSizer)
	if !ok {
		return false
	}
	_, err := s.HostInputMiB(p)
	if err != nil {
		c.noteInputErr(p, err) // log once per model path
		return true
	}
	return false
}

// noteInputErr logs one model path's input-layer read failure once: the
// plans read the figure several times a step and every node asks.
func (c *schedCore) noteInputErr(p *core.Profile, err error) {
	if p == nil || p.Model == "" {
		return
	}
	if c.inputErrs == nil {
		c.inputErrs = map[string]bool{}
	}
	if c.inputErrs[p.Model] {
		return
	}
	c.inputErrs[p.Model] = true
	// The message is the short, stable form the tests match on; the
	// consequence is an attribute, as elsewhere in the package.
	c.log.Warn("model input layer cannot be read",
		"profile", p.Name, "model", p.Model, "err", err,
		"effect", "shared-memory nodes are not chosen as its host")
}
