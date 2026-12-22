package scheduler

import (
	"os"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/gguf"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/modelpath"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/supervise"
)

// The lazy-tensor allowance (placer rewrite, slice A). llama-fit-params
// counts every tensor the host process holds in its Host line, but the
// llama fork reads a per-layer token table over 4 GiB on demand from the
// mapped file (its --lazy-mode auto): the qwen4 host keeps 0.2 to 1.1 GB of
// its 10,987 MiB resident. The host is charged the Host line less those
// tensors plus host_lazy_resident_mib (at most the tensors' size). A
// projection of the tool's JSON form (slice B: --fit-print json) reports
// them apart (model_mapped_lazy); for a row without that split (the text
// form of a build before it), the tensor sizes come from the model's GGUF
// tensor list, every shard, by the fork's own rule (gguf.LazyInputBytes).
// With host_no_mmap, --no-mmap, -lm none or dio, or -lzm off the host loads
// them, and the Host line is charged whole.

// LazySizer is a NeedProvider that knows how much of a profile's model the
// llama fork reads on demand (ConfigNeeds).
type LazySizer interface {
	LazyInputMiB(p *core.Profile) (int, error)
}

// lazyEntry is a model's lazily read MiB, valid while its first file keeps
// its size and modification time.
type lazyEntry struct {
	size int64
	mod  time.Time
	mib  int
}

// LazyInputMiB is what the llama fork reads on demand of p's model, in MiB
// rounded down, over every shard; read once per version of the file.
func (c *ConfigNeeds) LazyInputMiB(p *core.Profile) (int, error) {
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
	if e, ok := c.lazies[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.mib, nil
	}
	var bytes int64
	for _, f := range gguf.ShardPaths(path) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			return 0, err
		}
		bytes += gguf.LazyInputBytes(ts)
	}
	if c.lazies == nil {
		c.lazies = map[string]lazyEntry{}
	}
	e := lazyEntry{size: st.Size(), mod: st.ModTime(), mib: int(bytes >> 20)}
	c.lazies[path] = e
	return e.mib, nil
}

// lazyReads: a host of p reads a large per-layer token table on demand. Not
// with --no-mmap (host_no_mmap), a load mode without the mapping (-lm none
// or dio) or lazy reading off (-lzm off).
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

// lazyAllowance is the part of host line model MiB that is read on demand
// and the charge in its place: (lazy, allowance). (0, 0) when p's host does
// not read lazily or the model's tensors cannot be read (the Host line is
// then charged whole, the safe side).
func (c *schedCore) lazyAllowance(p *core.Profile, hostModelMiB int) (lazy, allowance int) {
	s, ok := c.needs.(LazySizer)
	if !ok || !lazyReads(p, c.cfg.Defaults.HostNoMmap) {
		return 0, 0
	}
	mib, err := s.LazyInputMiB(p)
	if err != nil || mib <= 0 {
		return 0, 0
	}
	lazy = min(mib, hostModelMiB)
	return lazy, min(max(c.cfg.Defaults.HostLazyResidentMiB, 0), lazy)
}

// projectedHostMiB is what the host process of p takes beside its device
// (on a shared-memory host node, or in a discrete host's system RAM):
// llama.cpp's Host line with the lazily read tensors charged
// host_lazy_resident_mib (at most their size).
//
// A row of the tool's JSON form (d.LazySplit) says which tensors are read
// lazily: the charge is the host's self (model_resident + context +
// compute + output, any draft included) + min(lazy, host_lazy_resident_mib),
// and the model's GGUF is not read; when p's host does not read lazily
// (lazyReads) the lazy part is charged whole. A row without the split (the
// text form, or a row written before it) is charged model + context +
// compute with the lazy tensors found in the GGUF tensor list
// (lazyAllowance).
func (c *schedCore) projectedHostMiB(p *core.Profile, d needstore.ProjectionDoc) int {
	return c.projectedHostMiBOn(p, d, false)
}

// projectedHostMiBOn is projectedHostMiB for a host on a shared-memory node
// when shared is set: there the lazily read tensors are charged whole, as
// before the allowance. A shared-memory host loading qwen4 ran its node
// 2.3 GB below the allowance's figure (11 Dec canary: 761 MiB left where
// the plan kept 767 after the charge), so the allowance waits for a measured
// peak on such a node; a discrete host reads them from its system RAM.
func (c *schedCore) projectedHostMiBOn(p *core.Profile, d needstore.ProjectionDoc, shared bool) int {
	h := d.Host
	if shared {
		if d.LazySplit {
			return hostSelfMiB(h) + max(h.LazyMiB, 0) + h.ScratchMiB + draftScratch(h.Draft)
		}
		return h.ModelMiB + h.ContextMiB + h.ComputeMiB
	}
	if d.LazySplit {
		lazy := max(h.LazyMiB, 0)
		if lazyReads(p, c.cfg.Defaults.HostNoMmap) {
			lazy = min(lazy, max(c.cfg.Defaults.HostLazyResidentMiB, 0))
		}
		return hostSelfMiB(h) + lazy + h.ScratchMiB + draftScratch(h.Draft)
	}
	lazy, allow := c.lazyAllowance(p, h.ModelMiB)
	return h.ModelMiB - lazy + allow + h.ContextMiB + h.ComputeMiB
}

// hostSelfMiB is a split Host line's resident part: its self, else (a self
// of 0) model_resident + context + compute + output.
func hostSelfMiB(h needstore.ProjectionFigures) int {
	if h.SelfMiB > 0 {
		return h.SelfMiB
	}
	return h.ResidentMiB + h.ContextMiB + h.ComputeMiB + h.OutputMiB
}
