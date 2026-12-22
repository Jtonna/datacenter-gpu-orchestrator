package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/gguf"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/modelpath"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/supervise"
)

// Clock is the time source of the scheduler. The core only calls Now; the
// runner uses AfterFunc to wake itself at the core's next deadline.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f in its own goroutine once d has passed. The
	// returned function cancels the call if it has not happened yet.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

// RealClock is the wall clock.
type RealClock struct{}

// Now implements Clock.
func (RealClock) Now() time.Time { return time.Now() }

// AfterFunc implements Clock.
func (RealClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

// NeedInfo is a profile's memory need plus the model file size used for
// the load timeout (design 7.6).
type NeedInfo struct {
	Need      placer.Need
	FileBytes int64
	// DeviceMiB is, for an estimate, the compute buffer every device of the
	// placement holds on top of its share of Need, which grows with the
	// context (estimate.ComputeMiB); defaults.device_overhead_mib is the
	// fixed part. 0 for a configured need. It is counted once per device
	// (deviceCostOn), never spread over the split.
	DeviceMiB int

	// Set by the core (schedCore.need), not by a NeedProvider: where Need
	// comes from, and the figure the provider gave before the core applied
	// the estimate margin or a measurement learned this run.
	Source  NeedSource
	BaseMiB int
	// MeasuredAt is when a restored measurement was taken (NeedRestored).
	MeasuredAt time.Time
	// Devices is the device count Need is for, when a measurement of the
	// profile's shape is known (needcount.go); 0 otherwise. FromDevices is
	// the count the figure was measured on (0: not a measurement).
	Devices, FromDevices int
	// FromServer: Need is a measurement of the same shape hosted on the
	// scheduler's machine, used for a host: node profile that has none of
	// its own yet (the host overhead is added on the host node's share).
	FromServer bool
}

// NeedSource says where a need comes from, in the words the messages and the
// plan use.
type NeedSource string

const (
	// NeedConfigured is a command profile's needs_mib.
	NeedConfigured NeedSource = "measured, needs_mib"
	// NeedProjected is a llama profile's need as llama.cpp's projection
	// gives it (llama-fit-params): the sum of its per-device buffers on the
	// last projected placement of its shape. It sizes a placement; the fit
	// is decided per node on the placement's own projection (reserve.go).
	NeedProjected NeedSource = "projected by llama.cpp"
	// NeedFileSize is a llama profile not projected yet: the model file
	// (every shard) sizes the placement, and the projection that runs before
	// its first load there decides the fit.
	NeedFileSize NeedSource = "the model file's size, until llama.cpp projects it"
)

// NeedProvider gives a profile's memory need (design 7.2). An error is a
// load failure for that profile (502 and backoff), never a crash. It is
// called from the core goroutine; results that succeed are cached by the
// core for the life of the scheduler.
type NeedProvider interface {
	Need(p *core.Profile) (NeedInfo, error)
}

// NeedFunc adapts a function to NeedProvider.
type NeedFunc func(p *core.Profile) (NeedInfo, error)

// Need implements NeedProvider.
func (f NeedFunc) Need(p *core.Profile) (NeedInfo, error) { return f(p) }

// ConfigNeeds is the production NeedProvider: needs_mib when set (measured),
// else weights + KV from the model's GGUF header (estimated). For kind:
// command the need is needs_mib and the file size is 0.
type ConfigNeeds struct {
	Cfg *config.Config

	mu    sync.Mutex
	cache map[string]NeedInfo
	metas map[string]metaEntry // GGUF headers by path, kept across configuration writes
	// inputs: input-layer sizes by path (hostinput.go)
	inputs map[string]tensorEntry
	// outputs: output-layer sizes by path (deviceorder.go)
	outputs map[string]outputEntry
	// lazies: the tensors the llama fork reads on demand, by path (lazyinput.go)
	lazies map[string]lazyEntry
	reads  int // headers read (tests)
}

// metaEntry is a GGUF header read, valid while the file keeps its size and
// modification time.
type metaEntry struct {
	size int64
	mod  time.Time
	meta *gguf.Meta
}

// HeaderReady reports whether the GGUF header of model has been read (by a
// profile's need or by Warm). The derivation asks for the estimates of other
// contexts only then, so the core loop never waits on a header read for it.
func (c *ConfigNeeds) HeaderReady(model string) bool {
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	path, err := modelpath.Join(c.Cfg.ModelsDir, model)
	if err != nil {
		return false
	}
	_, ok := c.metas[path]
	return ok
}

// Warm reads the headers of models not read yet, off the core loop: the
// lock is not held during a read, so the core's own calls never wait on it.
func (c *ConfigNeeds) Warm(ctx context.Context, models []string) {
	for _, m := range models {
		if ctx.Err() != nil {
			return
		}
		var path string
		var ok bool
		var bad error
		func() {
			c.mu.Lock()
			defer supervise.Unlocked("scheduler", c.mu.Unlock)
			path, bad = modelpath.Join(c.Cfg.ModelsDir, m)
			_, ok = c.metas[path]
		}()
		if ok || bad != nil {
			continue
		}
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		meta, err := gguf.ReadMeta(path)
		if err != nil {
			continue
		}
		func() {
			c.mu.Lock()
			defer supervise.Unlocked("scheduler", c.mu.Unlock)
			c.reads++
			if c.metas == nil {
				c.metas = map[string]metaEntry{}
			}
			if _, ok := c.metas[path]; !ok {
				c.metas[path] = metaEntry{size: st.Size(), mod: st.ModTime(), meta: meta}
			}
		}()
	}
}

// metaOf is the header of the file at path, read once per version of the
// file: every profile and every derivation estimate of one model shares it.
func (c *ConfigNeeds) metaOf(path string) (*gguf.Meta, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if e, ok := c.metas[path]; ok && e.size == st.Size() && e.mod.Equal(st.ModTime()) {
		return e.meta, nil
	}
	c.reads++
	meta, err := gguf.ReadMeta(path)
	if err != nil {
		return nil, err
	}
	if c.metas == nil {
		c.metas = map[string]metaEntry{}
	}
	c.metas[path] = metaEntry{size: st.Size(), mod: st.ModTime(), meta: meta}
	return meta, nil
}

// DequantCellBytes is the f16 bytes per KV cell of the largest attention
// layer of p's model (n_embd_k_gqa + n_embd_v_gqa, times 2): an RPC
// worker's flash-attention dequant buffer per cell (projshares.go).
func (c *ConfigNeeds) DequantCellBytes(p *core.Profile) (int, error) {
	if p == nil || p.Kind != core.KindLlama {
		return 0, nil
	}
	path, err := modelpath.Join(c.Cfg.ModelsDir, p.Model)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	m, err := c.metaOf(path)
	if err != nil {
		return 0, err
	}
	best := 0
	for il := 0; il < m.TrunkLayers(); il++ {
		if !m.HasKV(il) {
			continue
		}
		k, err := m.NEmbdKGqa(il)
		if err != nil {
			return 0, err
		}
		v, err := m.NEmbdVGqa(il)
		if err != nil {
			return 0, err
		}
		best = max(best, (k+v)*2)
	}
	return best, nil
}

// Forget drops the cached need of profile name (scoped.go: a scoped name
// may come back with other settings).
func (c *ConfigNeeds) Forget(name string) {
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	delete(c.cache, name)
}

// Need implements NeedProvider.
func (c *ConfigNeeds) Need(p *core.Profile) (NeedInfo, error) {
	c.mu.Lock()
	defer supervise.Unlocked("scheduler", c.mu.Unlock)
	if info, ok := c.cache[p.Name]; ok {
		return info, nil
	}
	info, err := c.compute(p)
	if err != nil {
		return NeedInfo{}, err
	}
	if c.cache == nil {
		c.cache = map[string]NeedInfo{}
	}
	c.cache[p.Name] = info
	return info, nil
}

func (c *ConfigNeeds) compute(p *core.Profile) (NeedInfo, error) {
	if p.Kind == core.KindCommand {
		return NeedInfo{Need: placer.Measured(p.NeedsMiB)}, nil
	}
	path, err := modelpath.Join(c.Cfg.ModelsDir, p.Model)
	if err != nil {
		// a stored profile the path rule refuses is kept like a missing file (cfgsvc); its load is refused here
		return NeedInfo{}, fmt.Errorf("model file of profile %q: %w", p.Name, err)
	}
	// A llama profile's need is llama.cpp's projection (reserve.go). This
	// figure only sizes a placement before there is one: the model file,
	// every shard. needs_mib is not used for a llama profile.
	st, err := os.Stat(path)
	if err != nil {
		return NeedInfo{}, c.modelFileErr(p, err)
	}
	var all int64
	for _, f := range gguf.ShardPaths(path) {
		if fs, err := os.Stat(f); err == nil {
			all += fs.Size()
		}
	}
	if all < st.Size() {
		all = st.Size()
	}
	// FileBytes is the whole model, every shard: llama.cpp's model buffers
	// add up to it (fitparams' plausibility rule) and a projection is keyed
	// by it.
	return NeedInfo{Need: placer.Measured(int((all + (1 << 20) - 1) >> 20)), FileBytes: all, Source: NeedFileSize}, nil
}

// modelFileErr says why the model file of p cannot be read; a missing file
// is named plainly (a configuration may keep a profile whose file went
// missing: its load is refused here, at plan time).
func (c *ConfigNeeds) modelFileErr(p *core.Profile, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("model file %q is missing from models_dir %q: %w", p.Model, c.Cfg.ModelsDir, err)
	}
	return fmt.Errorf("model file: %w", err)
}
