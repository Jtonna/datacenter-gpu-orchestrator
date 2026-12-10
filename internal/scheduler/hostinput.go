package scheduler

import (
	"os"
	"strings"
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
// Since llama potluck-llama-v0.4.0 the fork reads a per-layer token table
// over 4 GiB on demand from the mapped file (lazy read): the qwen4 host
// holds 0.2 to 1.1 GB of its 10,987 MiB. Such a tensor is charged
// host_lazy_resident_mib instead of its size (at most its size), unless the
// host runs without the mapping (host_no_mmap, -lm none or dio) or the
// profile turns lazy reading off (-lzm off): then it is loaded in full.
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
	size    int64
	mod     time.Time
	mib     int
	lazyMiB int // the part of mib read on demand (gguf.LazyInputBytes)
}

// HostInputMiB is what p's host holds of its model's input layer in MiB,
// over all its shards (read once per version of the file): the whole layer,
// with a tensor read on demand charged host_lazy_resident_mib (lazyCharge).
func (c *ConfigNeeds) HostInputMiB(p *core.Profile) (int, error) {
	e, err := c.hostInput(p)
	if err != nil {
		return 0, err
	}
	return e.mib - e.lazyMiB + c.lazyCharge(p, e.lazyMiB), nil
}

// lazyCharge is what a host of p holds of lazyMiB read on demand:
// host_lazy_resident_mib (at most lazyMiB), or all of it when p's host does
// not read lazily (lazyReads).
func (c *ConfigNeeds) lazyCharge(p *core.Profile, lazyMiB int) int {
	if lazyMiB <= 0 {
		return 0
	}
	if !lazyReads(p, c.Cfg.Defaults.HostNoMmap) {
		return lazyMiB
	}
	return min(max(c.Cfg.Defaults.HostLazyResidentMiB, 0), lazyMiB)
}

// lazyReads: a host of p reads a large per-layer token table on demand.
// Not with --no-mmap (host_no_mmap), a load mode without the mapping (-lm
// none or dio) or lazy reading off (-lzm off): then the tensor is loaded.
func lazyReads(p *core.Profile, noMmap bool) bool {
	if noMmap {
		return false
	}
	args := p.ExtraArgs
	for i := 0; i < len(args); i++ {
		name, val, eq := strings.Cut(args[i], "=")
		if name == "--no-mmap" {
			return false
		}
		if !eq && i+1 < len(args) {
			val = args[i+1]
		}
		switch name {
		case "-lm", "--load-mode":
			if val == "none" || val == "dio" {
				return false
			}
		case "-lzm", "--lazy-mode":
			if val == "off" {
				return false
			}
		}
	}
	return true
}

// hostInput reads p's model's input layer (every shard) once per version
// of its first file.
func (c *ConfigNeeds) hostInput(p *core.Profile) (tensorEntry, error) {
	if p == nil || p.Kind != core.KindLlama {
		return tensorEntry{}, nil
	}
	path, err := modelpath.Join(c.Cfg.ModelsDir, p.Model)
	if err != nil {
		return tensorEntry{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return tensorEntry{}, err
	}
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	if e, ok := c.inputs[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e, nil
	}
	var bytes, lazy int64
	for _, f := range gguf.ShardPaths(path) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			return tensorEntry{}, err
		}
		bytes += gguf.HostInputBytes(ts)
		lazy += gguf.LazyInputBytes(ts)
	}
	e := tensorEntry{size: st.Size(), mod: st.ModTime(), mib: int((bytes + (1 << 20) - 1) >> 20), lazyMiB: int(lazy >> 20)}
	if c.inputs == nil {
		c.inputs = map[string]tensorEntry{}
	}
	c.inputs[path] = e
	return e, nil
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
