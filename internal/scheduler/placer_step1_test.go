package scheduler

import (
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/estimate"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/gguf"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/testutil/ggufgen"
)

// Placer design step 1: the fallback ladder of the host and device
// overheads, the lazily read input layer and the compute buffer that
// follows -ub.

func TestCarryMiB(t *testing.T) {
	for _, c := range []struct{ in, want int }{{0, 256}, {154, 410}, {300, 556}, {1024, 1280}, {2000, 2500}} {
		if got := carryMiB(c.in); got != c.want {
			t.Errorf("carryMiB(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

// Rung 3: a discrete-GPU node with no row for the shape is charged the
// node's highest figure, carried (desktop-llm: 154 -> 410 MiB).
func TestHostOverhead_NodeHighestOnDiscrete(t *testing.T) {
	h := discreteOH(t)
	reserveOnSettings(h)
	h.viewChanged()
	q := h.c.cfg.Profiles["q"]
	other := measured("another-shape", "a", 3, 154, h.clk.Now(), "bbbbbbb2")
	other.Cause, other.Readings[0].Cause, other.Profile = HostCauseCycleHigh, HostCauseCycleHigh, "qwen4-35b"
	h.c.putHostOverhead(other)

	r := h.c.dryPlan("q")
	if r.HostOverheadMiB != 410 || r.HostOverheadSource != HostOverheadNodeHighest {
		t.Fatalf("got %d %q, want 410 %q", r.HostOverheadMiB, r.HostOverheadSource, HostOverheadNodeHighest)
	}
	if n := h.c.hostOverheadNote(q, "a", 1); !strings.Contains(n, "highest measured figure (154 MiB, qwen4-35b)") {
		t.Fatalf("note %q", n)
	}
	// Not from a figure of the wrong cause.
	other.Cause = needstore.CauseLoad
	if r := h.c.dryPlan("q"); r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("load cause: %d %q", r.HostOverheadMiB, r.HostOverheadSource)
	}
	if n := h.c.hostOverheadNote(q, "a", 1); !strings.Contains(n, "not measured for this shape on this node yet") {
		t.Fatalf("note %q", n)
	}
	other.Cause = HostCauseCycleHigh
	// Not on another node.
	if _, ok := h.c.nodeHighestHost("b"); ok {
		t.Fatal("node b has no figure")
	}
	// Capped at the setting.
	h.cfg.Defaults.HostOverheadMiB = 400
	if r := h.c.dryPlan("q"); r.HostOverheadMiB != 400 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("capped: %d %q", r.HostOverheadMiB, r.HostOverheadSource)
	}
	h.cfg.Defaults.HostOverheadMiB = 1024
	// host_overhead_setting_only still wins.
	h.cfg.Defaults.HostOverheadSettingOnly = true
	if r := h.c.dryPlan("q"); r.HostOverheadMiB != 1024 || r.HostOverheadSource != HostOverheadFromSetting {
		t.Fatalf("setting only: %d %q", r.HostOverheadMiB, r.HostOverheadSource)
	}
}

// Rung 3 is for discrete-GPU nodes only: a console's host process holds
// the input layer, which follows the model.
func TestHostOverhead_NodeHighestNotOnSharedMemory(t *testing.T) {
	h := ohHarness(t)
	reserveOnSettings(h)
	other := measured("another-shape", "a", 3, 154, h.clk.Now(), "aaaaaaa1")
	other.Cause, other.Readings[0].Cause = HostCauseCycleHigh, HostCauseCycleHigh
	h.c.putHostOverhead(other)
	if r := h.c.dryPlan("q"); r.HostOverheadSource == HostOverheadNodeHighest {
		t.Fatalf("shared-memory node: %d %q", r.HostOverheadMiB, r.HostOverheadSource)
	}
}

// Item 2: a device overhead restored from another llama build is carried,
// capped at the setting; one above the setting is used as it is.
func TestDeviceOverhead_CarriedFromAnotherBuild(t *testing.T) {
	h := ohHarness(t)
	h.c.llamaBuild, h.c.servedBuild = "aaaaaaa1", "aaaaaaa1"
	q := h.c.cfg.Profiles["q"]
	setting := h.cfg.Defaults.DeviceOverheadMiB
	put := func(mib int, build string) {
		e := measured(shapeOf(q), "b", 2, mib, h.clk.Now(), build)
		e.restored = true
		h.c.devOHs = map[hostKey]*hostOH{{shapeOf(q), "b", 2}: e}
	}
	for _, c := range []struct {
		mib   int
		build string
		want  int
		src   string
	}{
		{200, "bbbbbbb2", 456, DeviceOverheadCarried},
		{setting - 100, "bbbbbbb2", setting, DeviceOverheadFromSetting}, // the carry would charge more than the setting
		{setting + 300, "bbbbbbb2", setting + 300, DeviceOverheadMeasured},
		{200, "aaaaaaa1", 200, DeviceOverheadMeasured},
	} {
		put(c.mib, c.build)
		got, src, _ := h.c.deviceOverheadOf(q, "b", 2)
		if got != c.want || src != c.src {
			t.Errorf("%d on %s: got %d %q, want %d %q", c.mib, c.build, got, src, c.want, c.src)
		}
	}
}

// Item 3: the per-layer token table over 4 GiB is read on demand.
func TestLazyInputBytes(t *testing.T) {
	ts := []gguf.Tensor{
		{Name: "token_embd.weight", Bytes: 5 << 30},
		{Name: "per_layer_token_embd.weight", Bytes: 10987 << 20},
		{Name: "blk.0.ffn_up.weight", Bytes: 1 << 30},
	}
	if got := gguf.LazyInputBytes(ts); got != 10987<<20 {
		t.Fatalf("%d", got)
	}
	ts[1].Bytes = 4 << 30 // at the threshold: loaded
	if got := gguf.LazyInputBytes(ts); got != 0 {
		t.Fatalf("at 4 GiB: %d", got)
	}
}

func TestLazyCharge(t *testing.T) {
	cn := &ConfigNeeds{Cfg: newHarness(t).cfg}
	cn.Cfg.Defaults.HostLazyResidentMiB = 1280
	p := &core.Profile{Kind: core.KindLlama}
	if got := cn.lazyCharge(p, 10987); got != 1280 {
		t.Fatalf("default: %d", got)
	}
	if got := cn.lazyCharge(p, 900); got != 900 {
		t.Fatalf("at most the tensor: %d", got)
	}
	if got := cn.lazyCharge(p, 0); got != 0 {
		t.Fatalf("none: %d", got)
	}
	for _, args := range [][]string{{"--no-mmap"}, {"-lzm", "off"}, {"--lazy-mode=off"}, {"-lm", "none"}, {"--load-mode", "dio"}} {
		p.ExtraArgs = args
		if got := cn.lazyCharge(p, 10987); got != 10987 {
			t.Errorf("%v: %d, want the whole tensor", args, got)
		}
	}
	p.ExtraArgs = []string{"-lm", "mmap", "-lzm", "auto"}
	if got := cn.lazyCharge(p, 10987); got != 1280 {
		t.Fatalf("mmap: %d", got)
	}
	p.ExtraArgs = nil
	cn.Cfg.Defaults.HostNoMmap = true
	if got := cn.lazyCharge(p, 10987); got != 10987 {
		t.Fatalf("host_no_mmap: %d", got)
	}
}

// HostInputMiB charges the lazy part as host_lazy_resident_mib (qwen4:
// 273 MiB loaded + 10,987 read on demand -> 273 + 1280).
func TestHostInput_LazyPartCharged(t *testing.T) {
	dir := t.TempDir()
	cn := &ConfigNeeds{Cfg: newHarness(t).cfg}
	cn.Cfg.ModelsDir = dir
	cn.Cfg.Defaults.HostLazyResidentMiB = 1280
	if err := ggufgen.Write(dir+"/q4.gguf", ggufgen.Spec{Tensors: []ggufgen.Tensor{{Name: "token_embd.weight", Bytes: 1 << 20}}}); err != nil {
		t.Fatal(err)
	}
	p := &core.Profile{Kind: core.KindLlama, Model: "q4.gguf"}
	e, err := cn.hostInput(p)
	if err != nil {
		t.Fatal(err)
	}
	if e.mib != 1 || e.lazyMiB != 0 {
		t.Fatalf("read %+v", e)
	}
	e.mib, e.lazyMiB = 273+10987, 10987 // as qwen4's file reads
	for k := range cn.inputs {          // the one cached entry
		cn.inputs[k] = e
	}
	if got, err := cn.HostInputMiB(p); err != nil || got != 273+1280 {
		t.Fatalf("%d %v", got, err)
	}
	cn.Cfg.Defaults.HostNoMmap = true
	if got, _ := cn.HostInputMiB(p); got != 273+10987 {
		t.Fatalf("no mmap: %d", got)
	}
}

// Item 4: the compute buffer follows -ub (at most -b).
func TestCompute_FollowsUBatch(t *testing.T) {
	if got := estimate.ComputeMiBAt(131072, 512); got != estimate.ComputeMiB(131072) || got != 512 {
		t.Fatalf("512: %d", got)
	}
	if got := estimate.ComputeMiBAt(131072, 1024); got != 1024 {
		t.Fatalf("1024: %d", got)
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{nil, 512}, {[]string{"-ub", "1024"}, 1024}, {[]string{"--ubatch-size=256"}, 256},
		{[]string{"-ub", "1024", "-b", "768"}, 768},
	} {
		p := &core.Profile{ExtraArgs: c.args}
		if got := ubatchOf(p); got != c.want {
			t.Errorf("%v: %d, want %d", c.args, got, c.want)
		}
	}
}
