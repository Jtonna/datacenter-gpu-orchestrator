package scheduler

import (
	"errors"
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/placer"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/testutil/ggufgen"
)

// inputNeeds is the harness's need provider with a fixed input layer per
// model file (HostInputSizer).
type inputNeeds struct {
	NeedProvider
	mib map[string]int
}

func (n inputNeeds) HostInputMiB(p *core.Profile) (int, error) { return n.mib[p.Model], nil }

// errSizer is a HostInputSizer that cannot read the input layer of any
// model (the C2 bug's cause: a shard that cannot be read).
type errSizer struct {
	NeedProvider
	err error
}

func (e errSizer) HostInputMiB(p *core.Profile) (int, error) { return 0, e.err }

// c2Console is a console of the C2 canary (2026-12-04): 14,947 MiB, about
// 13.6 GB available, 1,024 MiB headroom.
func c2Console(id string, n int) core.Node {
	nd := ps5(id, n, 12632)
	nd.TotalMiB, nd.HeadroomMiB, nd.FreeAvgMiB, nd.FreeAvgKnown = 14947, 1024, 12632, true
	return nd
}

// c2Harness: three C2 consoles, auto_host on, the live margin settings, and
// qwen4-35b as measured live (need 25,946 MiB over three devices, the two
// shards 36,239,364,384 bytes, 128k context, q8 KV), whose input layer is
// inputMiB (live: per_layer_token_embd 10,987 + token_embd 273 MiB).
func c2Harness(t *testing.T, inputMiB int) *harness {
	t.Helper()
	h := newHarness(t).nodes(c2Console("ps5-a", 2), c2Console("ps5-b", 4), c2Console("ps5-c", 5))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.AutoHost = true
	h.cfg.Defaults.MarginMeasuredMiB, h.cfg.Defaults.MarginEstimatedPercent = 300, 5
	h.c.agents = true
	h.llama("qwen4-35b", 25946, func(p *core.Profile) {
		p.Model, p.Ctx, p.KVQuant, p.TTL = "Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf", 131072, "q8_0", ptrDur(0)
	})
	h.needs["qwen4-35b"] = NeedInfo{Need: placer.Measured(25946), FileBytes: 24719106144 + 11520258240}
	h.c.needs = inputNeeds{NeedProvider: h.c.needs, mib: map[string]int{"Qwen4-35B-A3B-UD-Q4_K_XL-00001-of-00002.gguf": inputMiB}}
	return h
}

// The C2 canary again: before this fix the plan charged the console host
// 1,024 MiB and chose it (the load then ran out of memory at 37 %). With
// the input layer counted, no console can host qwen4-35b: on the host, its
// share and 12.3 GB of host process do not fit, and shrinking its share
// pushes the workers past their room. The scheduler's machine hosts.
func TestHostInput_C2Qwen4FallsBackToTheServer(t *testing.T) {
	// the old charge: a console is chosen, as live
	h := c2Harness(t, 0)
	h.viewChanged()
	if r := h.c.dryPlan("qwen4-35b"); r.Host != core.HostNode || r.HostOverheadMiB != 1024 {
		t.Fatalf("without the input layer a console hosts (the C2 plan): %+v", r)
	}

	h = c2Harness(t, 11260)
	h.viewChanged()
	r := h.c.dryPlan("qwen4-35b")
	if !r.HostAuto || r.Host != core.HostServer || !strings.Contains(r.HostChoice, "no placed node can host") ||
		!strings.Contains(r.HostChoice, HostOverheadWithInput) {
		t.Fatalf("plan %+v", r)
	}
	h.request("qwen4-35b")
	in := h.c.insts["qwen4-35b"]
	if in == nil || in.placement.Host != "" || in.baseProf != nil || !strings.Contains(in.hostAuto, "12284 MiB") {
		t.Fatalf("server-hosted, why: %+v", in)
	}
}

// The same consoles and model with a small input layer (515 MiB, as
// qwen3.6): a console hosts, and its split weight is its room less the
// host process, so its share is below each worker's and all three rows
// keep their margin.
func TestHostInput_SmallInputLayerFitsWithAReducedHostShare(t *testing.T) {
	h := c2Harness(t, 515)
	h.request("qwen4-35b")
	in := h.c.insts["qwen4-35b"]
	if in == nil || in.placement.Host == "" {
		t.Fatalf("%+v", in)
	}
	want := h.cfg.Defaults.HostOverheadMiB + 515
	if in.placement.HostReserveMiB != want {
		t.Fatalf("host reserve %d, want %d", in.placement.HostReserveMiB, want)
	}
	rows, ok := h.c.memoryRows(in.prof, in.placement, map[string]bool{"qwen4-35b": true})
	if !ok || len(rows) != 3 {
		t.Fatal(rows)
	}
	if rows[0].HostOverheadMiB != want || rows[0].HostOverheadSource != HostOverheadWithInput {
		t.Fatalf("host row %+v", rows[0])
	}
	host := rows[0].WillTakeMiB - rows[0].HostOverheadMiB
	for _, w := range rows[1:] {
		if host >= w.WillTakeMiB {
			t.Fatalf("the host's share %d is below a worker's %d", host, w.WillTakeMiB)
		}
	}
	for _, r := range rows {
		if r.RemainsMiB < 0 {
			t.Fatalf("row %+v", r)
		}
	}
	// the launch carries the reduced split: the host's weight is the smallest
	h.workersUpAll()
	hs := h.lastHost()
	if len(hs.TensorSplit) != 3 || hs.TensorSplit[0] >= hs.TensorSplit[1] || hs.TensorSplit[0] >= hs.TensorSplit[2] {
		t.Fatalf("host split %v", hs.TensorSplit)
	}
	if in.hostTarget.ExpectMiB <= 0 {
		t.Fatalf("host target %+v", in.hostTarget)
	}
}

// Where the host overhead comes from without a reading on the host node:
// a discrete-GPU node keeps the setting (the input layer is in its system
// RAM); a shared-memory node takes the setting plus the input layer, also
// when another console measured the shape (readings count on their own
// node only); its own reading wins.
func TestHostInput_UnmeasuredSources(t *testing.T) {
	h := c2Harness(t, 500)
	h.view.set(c2Console("a", 2), c2Console("b", 4), laptop("pc", 7000))
	h.viewChanged()
	p := hostedCopy3(h.cfg.Profiles["qwen4-35b"])
	if mib, src, _ := h.c.hostOverheadOf(p, "pc", 3); mib != 1024 || src != HostOverheadFromSetting {
		t.Fatalf("discrete: %d %s", mib, src)
	}
	if mib, src, _ := h.c.hostOverheadOf(p, "a", 3); mib != 1524 || src != HostOverheadWithInput {
		t.Fatalf("shared: %d %s", mib, src)
	}
	if h.c.hostOHs == nil {
		h.c.hostOHs = map[hostKey]*hostOH{}
	}
	oh := &hostOH{}
	oh.MiB = 2100
	h.c.hostOHs[hostKey{shapeOf(p), "b", 3}] = oh
	if mib, src, _ := h.c.hostOverheadOf(p, "a", 3); mib != 1524 || src != HostOverheadWithInput {
		t.Fatalf("b's reading is b's: %d %s", mib, src)
	}
	if mib, src, _ := h.c.hostOverheadOf(p, "b", 3); mib != 2100 || src != HostOverheadMeasured {
		t.Fatalf("b itself: %d %s", mib, src)
	}
	h.cfg.Defaults.HostOverheadSettingOnly = true
	if mib, src, _ := h.c.hostOverheadOf(p, "a", 3); mib != 1024 || src != HostOverheadFromSetting {
		t.Fatalf("setting only: %d %s", mib, src)
	}
}

func hostedCopy3(p *core.Profile) *core.Profile {
	q := *p
	q.Host = core.HostNode
	return &q
}

// A sizer that cannot read the input layer must never plan a host as if
// the layer were free: the node is treated as unable to host, the choice
// falls back to the scheduler's machine, and host_choice names the error
// (the C2 canary, 2026-12-04: the console was charged only
// host_overhead_mib and the load ran it out of memory).
func TestHostInput_UnreadableInputLayerNeverHosts(t *testing.T) {
	h := c2Harness(t, 0)
	boom := errors.New("shard 2 cannot be read")
	h.c.needs = errSizer{NeedProvider: h.c.needs, err: boom}
	h.viewChanged()
	r := h.c.dryPlan("qwen4-35b")
	if !r.HostAuto || r.Host != core.HostServer || r.HostNode != "" || !strings.Contains(r.HostChoice, boom.Error()) {
		t.Fatalf("plan %+v", r)
	}
	w := h.request("qwen4-35b")
	in := h.c.insts["qwen4-35b"]
	if in == nil || in.placement.Host != "" || in.baseProf != nil || !strings.Contains(in.hostAuto, boom.Error()) {
		t.Fatalf("server-hosted, why: %+v", in)
	}
	// the unreadable consoles drop out of the host choice only: all three
	// stay placed, as the workers of the server-hosted load
	if len(in.placement.Nodes) != 3 {
		t.Fatalf("placement %+v", in.placement.Nodes)
	}
	if l := h.lastLaunch(); len(l.spec.Workers) != 3 {
		t.Fatalf("worker launch %+v", l.spec.Workers)
	}
	h.workersUpAll() // the load begins; its loadStarted record carries the host choice
	hc := h.hostChoiceOf()
	if hc["on_node"] != false || !strings.Contains(hc["why"].(string), boom.Error()) {
		t.Fatalf("host_choice %+v", hc)
	}
	h.healthy("qwen4-35b")
	h.release(h.granted(w))
}

// The error is logged once per model path, not at every call that needs
// the figure (the plan reads it several times per step).
func TestHostInput_UnreadableIsLoggedOncePerModel(t *testing.T) {
	h := c2Harness(t, 0)
	h.c.needs = errSizer{NeedProvider: h.c.needs, err: errors.New("shard 2 cannot be read")}
	h.viewChanged()
	_ = h.c.dryPlan("qwen4-35b")
	_ = h.c.dryPlan("qwen4-35b")
	if n := len(h.logs.find("model input layer cannot be read", "profile", "qwen4-35b")); n != 1 {
		t.Fatalf("logged %d times, want once per model path", n)
	}
}

// ConfigNeeds reads the input layer from the model's GGUF tensor list,
// over every shard.
func TestHostInput_ConfigNeedsReadsTheShards(t *testing.T) {
	dir := t.TempDir()
	mib := uint64(1 << 20)
	if err := ggufgen.Write(dir+"/m-00001-of-00002.gguf", ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 3 * mib}, {Name: "blk.0.ffn_up.weight", Bytes: 2 * mib}, {Name: "output.weight", Bytes: mib}}}); err != nil {
		t.Fatal(err)
	}
	if err := ggufgen.Write(dir+"/m-00002-of-00002.gguf", ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "per_layer_token_embd.weight", Bytes: 5 * mib}}}); err != nil {
		t.Fatal(err)
	}
	cn := &ConfigNeeds{Cfg: &config.Config{ModelsDir: dir}}
	got, err := cn.HostInputMiB(&core.Profile{Kind: core.KindLlama, Model: "m-00001-of-00002.gguf"})
	if err != nil || got != 8 {
		t.Fatalf("%d %v", got, err)
	}
}
