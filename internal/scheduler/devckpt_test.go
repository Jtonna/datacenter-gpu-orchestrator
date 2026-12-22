package scheduler

import (
	"slices"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// The cell over N x slots is spread by the devices' model buffers, each
// part rounded up: Qwen3.6 (cell 62.81 MiB, N 2) on a host with half the
// weights and two workers with a quarter each.
func TestDevCkptShares(t *testing.T) {
	got := devCkptShares(2*62.81, []int{8000, 4000, 4000})
	if !slices.Equal(got, []int{63, 32, 32}) {
		t.Fatalf("%v", got)
	}
	if got := devCkptShares(0, []int{1, 2}); !slices.Equal(got, []int{0, 0}) {
		t.Fatalf("off: %v", got)
	}
}

// N comes from the profile's own flag, else the setting; times the slots.
func TestDevCkptCopies(t *testing.T) {
	h := projHarness(t)
	h.c.cfg.Defaults.CtxCheckpointsDevice = 2
	p := &core.Profile{Parallel: 3}
	if got := h.c.devCkptCopies(p); got != 6 {
		t.Fatalf("setting: %d", got)
	}
	p.ExtraArgs = []string{"--ctx-checkpoints-device", "0"}
	if got := h.c.devCkptCopies(p); got != 0 {
		t.Fatalf("profile off: %d", got)
	}
	p.ExtraArgs = []string{"--ctx-checkpoints-device", "4"}
	p.Parallel = 0
	if got := h.c.devCkptCopies(p); got != 4 {
		t.Fatalf("profile 4, one slot: %d", got)
	}
}
