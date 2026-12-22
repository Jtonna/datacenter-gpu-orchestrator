package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/scheduler"
)

// testLlamaBuild is the llama build of the tests' host program and of their
// llama-fit-params (testProjector).
const testLlamaBuild = "a01665d30"

// testProjector stands in for llama-fit-params: every llama load is
// projected before it is decided. The model buffers sum to the model file's
// size as o.Needs gives it for the profile of that model (else the file's
// size on disk, else 1000 MiB), split by --tensor-split (equal parts without
// one), with no context or compute buffers: a load's per-node figures are
// its file size split as the load is. When o.Needs is a NeedFunc, the size
// it last gave for the model at that context (seen) comes first: it also
// covers profiles added after the start (the configuration service) and
// profiles of one model with different needs_mib.
type testProjector struct {
	cfg   *config.Config
	needs scheduler.NeedProvider
	seen  *sync.Map // seenKey(model, ctx) -> FileBytes
}

// withTestProjector sets o's host build and llama-fit-params to the test
// projector's. Call it after o.Needs is set.
func withTestProjector(o *scheduler.Options, cfg *config.Config) {
	o.LlamaBuild, o.FitParamsBin, o.FitParamsBuild = testLlamaBuild, "llama-fit-params", testLlamaBuild
	tp := testProjector{cfg: cfg, needs: o.Needs, seen: &sync.Map{}}
	if nf, ok := o.Needs.(scheduler.NeedFunc); ok {
		o.Needs = scheduler.NeedFunc(func(p *core.Profile) (scheduler.NeedInfo, error) {
			info, err := nf(p)
			if err == nil && info.FileBytes > 0 {
				tp.seen.Store(seenKey(p.Model, strconv.Itoa(p.Ctx)), info.FileBytes)
			}
			return info, err
		})
	}
	o.Projector = tp
}

// needsMiBFile is a need provider's file size for p: its needs_mib (1000
// MiB when it has none), so the projection of the tests' loads is their
// needs_mib.
func needsMiBFile(p *core.Profile) int64 {
	if p.NeedsMiB > 0 {
		return int64(p.NeedsMiB) << 20
	}
	return 1000 << 20
}

// testNeed is the tests' need provider figure for p, as production gives
// it: a command profile's needs_mib; a llama profile's model file size
// (needsMiBFile), which sizes a placement until llama.cpp projects it.
func testNeed(p *core.Profile) (scheduler.NeedInfo, error) {
	if p.Kind == core.KindCommand {
		return scheduler.NeedInfo{Need: placer.Measured(p.NeedsMiB)}, nil
	}
	b := needsMiBFile(p)
	return scheduler.NeedInfo{Need: placer.Measured(int(b >> 20)), FileBytes: b}, nil
}

// Project implements scheduler.Projector.
func (t testProjector) Project(_ context.Context, argv, _ []string) (fitparams.Result, error) {
	var model, devices, split, ctx string
	for i := 0; i+1 < len(argv); i++ {
		switch argv[i] {
		case "--ctx-size", "-c":
			ctx = argv[i+1]
		case "--model", "-m":
			model = argv[i+1]
		case "--device", "-dev":
			devices = argv[i+1]
		case "--tensor-split", "-ts":
			split = argv[i+1]
		}
	}
	names := strings.Split(devices, ",")
	if devices == "" {
		return fitparams.Result{}, fmt.Errorf("test projector: no --device in %q", argv)
	}
	total := t.modelMiB(model, ctx)
	weights := make([]float64, len(names))
	sum := 0.0
	for i := range weights {
		weights[i] = 1
		if parts := strings.Split(split, ","); split != "" && i < len(parts) {
			if w, err := strconv.ParseFloat(parts[i], 64); err == nil {
				weights[i] = w
			}
		}
		sum += weights[i]
	}
	var out strings.Builder
	left := total
	for i, n := range names {
		mib := int(float64(total) * weights[i] / sum)
		if i == len(names)-1 {
			mib = left
		}
		left -= mib
		fmt.Fprintf(&out, "%s %d 0 0\n", n, mib)
	}
	out.WriteString("Host 0 0 0\n")
	return fitparams.Result{Stdout: out.String(), Took: time.Millisecond}, nil
}

// seenKey keys testProjector.seen.
func seenKey(model, ctx string) string { return filepath.Base(model) + "@" + ctx }

// modelMiB is the size the projector gives model's buffers at ctx.
func (t testProjector) modelMiB(model, ctx string) int {
	mib := func(b int64) int { return int((b + (1 << 20) - 1) >> 20) }
	if b, ok := t.seen.Load(seenKey(model, ctx)); ok {
		return mib(b.(int64))
	}
	if t.cfg != nil && t.needs != nil {
		for _, p := range t.cfg.Profiles {
			if filepath.Base(p.Model) != filepath.Base(model) {
				continue
			}
			if info, err := t.needs.Need(p); err == nil && info.FileBytes > 0 {
				return mib(info.FileBytes)
			}
		}
	}
	if st, err := os.Stat(model); err == nil && st.Size() > 0 {
		return mib(st.Size())
	}
	return 1000
}
