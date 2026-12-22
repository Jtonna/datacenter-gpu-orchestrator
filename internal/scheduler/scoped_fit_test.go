package scheduler

import (
	"path/filepath"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/ggufgen"
)

// A scoped load ALWAYS gets the fit check on the zones it names, whatever
// defaults.forced_fit_check says (reviewer's ruling); a production forced
// load keeps the configured rule.

// scopedFitHarness: one console "a" with free MiB, forced_fit_check off, the
// real need provider over a generated GGUF, production "w" at ctx 32768 with
// a written need of 700 MiB, and production "wbig", the same model forced
// onto "a" at 4 x ctx with no written need.
func scopedFitHarness(t *testing.T, free int) *harness {
	t.Helper()
	dir := t.TempDir()
	if err := ggufgen.Write(filepath.Join(dir, "w.gguf"), ggufgen.Spec{Blocks: 32, Embd: 4096, Heads: 32, HeadsKV: 8, Context: 4 * 32768}); err != nil { // trained context covers 4 x ctx: these test the fit formula, not the cap
		t.Fatal(err)
	}
	n := ps5("a", 2, free)
	n.TotalMiB = max(n.TotalMiB, free+1000)
	h := newHarness(t).nodes(n)
	h.cfg.Defaults.ForcedFitCheck = config.ForcedFitOff
	h.c.cfg.ModelsDir = dir
	h.c.needs = &ConfigNeeds{Cfg: h.c.cfg}
	h.llama("w", 700, func(p *core.Profile) { p.Model, p.Ctx = "w.gguf", 32768 })
	h.llama("wbig", 0, func(p *core.Profile) { p.Model, p.Ctx, p.ForceNodes = "w.gguf", 4*32768, []string{"a"} })
	h.viewChanged()
	return h
}

var scoped4x = ScopedLoad{Model: "w", Scope: "x4", Nodes: []string{"a"}, Ctx: ptrInt(4 * 32768)}

// The same load fits and starts when the need fits.
func TestScoped_FitCheckedLoadStartsWhenItFits(t *testing.T) {
	h := scopedFitHarness(t, 60000)
	w := h.scopedLoad(scoped4x)
	if a, ok := h.peek(w); ok && a.err != nil {
		t.Fatalf("refused: %v", a.err)
	}
	h.wantState("w@x4", "starting")
}
