package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fitparams"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/scheduler"
)

// testLlamaBuild is the llama build of the tests' host program and of their
// llama-fit-params (testProjector).
const testLlamaBuild = "a01665d30"

// testProjector stands in for llama-fit-params: every llama load is
// projected before it is decided. The model buffers sum to the model file's
// size as o.Needs gives it for the profile of that model (else the file's
// size on disk, else 1000 MiB), split by --tensor-split (equal parts without
// one), with no context or compute buffers: a load's per-node figures are
// its file size split as the load is.
type testProjector struct {
	cfg   *config.Config
	needs scheduler.NeedProvider
}

// withTestProjector sets o's host build and llama-fit-params to the test
// projector's. Call it after o.Needs is set.
func withTestProjector(o *scheduler.Options, cfg *config.Config) {
	o.LlamaBuild, o.FitParamsBin, o.FitParamsBuild = testLlamaBuild, "llama-fit-params", testLlamaBuild
	o.Projector = testProjector{cfg: cfg, needs: o.Needs}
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

// Project implements scheduler.Projector.
func (t testProjector) Project(_ context.Context, argv, _ []string) (fitparams.Result, error) {
	var model, devices, split string
	for i := 0; i+1 < len(argv); i++ {
		switch argv[i] {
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
	total := t.modelMiB(model)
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

// modelMiB is the size the projector gives model's buffers.
func (t testProjector) modelMiB(model string) int {
	mib := func(b int64) int { return int((b + (1 << 20) - 1) >> 20) }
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
