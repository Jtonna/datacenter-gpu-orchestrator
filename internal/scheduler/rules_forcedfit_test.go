package scheduler

import (
	"net/http"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// defaults.forced_fit_check: a forced profile's memory need against the sum
// of the forced nodes' free memory at pre-flight (no tier headroom taken off).

// dedicatedPS5 is a ps5() on a dedicated-VRAM tier: free memory is used raw.
func dedicatedPS5(id string, n int, free int) core.Node {
	nd := ps5(id, n, free)
	nd.SharedMemory = false
	return nd
}

// forcedFitHarness has two dedicated-VRAM workers (a, b) whose pre-flight says 13824 MiB
// free in total (6912 each) and a forced profile "f" needing need MiB.
func forcedFitHarness(t *testing.T, mode string, need placer.Need) *harness {
	h := newHarness(t).nodes(dedicatedPS5("a", 2, 15000), dedicatedPS5("b", 4, 15000))
	h.cfg.Defaults.ForcedFitCheck = mode
	h.llama("f", 0, func(p *core.Profile) { p.ForceNodes = []string{"a", "b"} })
	h.needs["f"] = NeedInfo{Need: need, FileBytes: 1 << 30}
	h.prober.free["192.0.2.2:50052"] = 6912
	h.prober.free["192.0.2.4:50052"] = 6912
	return h
}

func TestForcedFit_OffStartsAnyway(t *testing.T) {
	h := forcedFitHarness(t, config.ForcedFitOff, placer.Measured(14336))
	w := h.request("f")
	h.wantState("f", "starting")
	h.pending(w)
	if n := len(h.logs.find("forced profile may not fit")); n != 0 {
		t.Fatalf("off mode logged %d warnings", n)
	}
}

func TestForcedFit_WarnLogsNumbersAndStarts(t *testing.T) {
	h := forcedFitHarness(t, config.ForcedFitWarn, placer.Measured(14336))
	w := h.request("f")
	h.wantState("f", "starting")
	h.pending(w)
	r := h.mustLog("forced profile may not fit", "profile", "f", "need_mib", 14336, "free_mib", 13824, "measured", true)
	h.mustHaveAttrs(r, "nodes")
	if r.Level.String() != "WARN" {
		t.Fatalf("level %v", r.Level)
	}
}

func TestForcedFit_FitDoesNotSubtractHeadroom(t *testing.T) {
	// 13824 free, headroom 1000 per node: the budgets sum to 11824, but a
	// need of 13000 is under the free figure, so the forced load goes ahead.
	h := forcedFitHarness(t, config.ForcedFitReject, placer.Measured(13000))
	w := h.request("f")
	h.wantState("f", "starting")
	h.pending(w)
}

func TestForcedFit_UsesPreflightFigureNotFleetFigure(t *testing.T) {
	// The fleet says 15000 each; the probe says 6912 each. Pre-flight wins.
	h := forcedFitHarness(t, config.ForcedFitReject, placer.Measured(20000))
	h.failed(h.request("f"), http.StatusServiceUnavailable, ReasonForcedDoesNotFit)
}

func TestForcedFit_NotForcedProfilesUnaffected(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.cfg.Defaults.ForcedFitCheck = config.ForcedFitReject
	h.llama("m", 8000)
	h.prober.free["192.0.2.2:50052"] = 9000
	w := h.request("m")
	h.wantState("m", "starting")
	h.pending(w)
}

// sharedHarness: one shared-memory PS5 "console-1" whose pre-flight says
// 14875 MiB free and whose tier headroom leaves a budget of 12380 MiB.
func sharedHarness(t *testing.T, mode string) *harness {
	n := ps5("console-1", 2, 14875)
	n.TotalMiB, n.HeadroomMiB = 14947, 14875-12380
	h := newHarness(t).nodes(n)
	h.cfg.Defaults.ForcedFitCheck = mode
	h.llama("f", 0, func(p *core.Profile) { p.ForceNodes = []string{"console-1"} })
	h.needs["f"] = NeedInfo{Need: placer.Estimated(13991), FileBytes: 1 << 30}
	h.prober.free["192.0.2.2:50052"] = 14875
	return h
}
