package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fitparams"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/instance"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/placer"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/testutil/ggufgen"
)

// deviceLastView is a view whose agents advertise host_device_last (or not,
// per node in no).
type deviceLastView struct {
	*fakeView
	no map[core.NodeID]bool
}

func (v deviceLastView) CanHostDeviceLast(id core.NodeID) bool { return !v.no[id] }

// A host on a node is asked for its own device last only when its agent
// advertises host_device_last, and neither the setting nor the profile asks
// for the old order. Workers and the split stay host first on the wire.
func TestDeviceOrder_HostLaunchAsksOnlyAnAgentThatCan(t *testing.T) {
	for _, tc := range []struct {
		name    string
		gate    bool
		no      bool
		setting bool
		profile bool
		want    bool
	}{
		{"agent advertises it", true, false, false, false, true},
		{"older agent", true, true, false, false, false},
		{"view without the gate", false, false, false, false, false},
		{"setting host_device_first", true, false, true, false, false},
		{"profile host_device_first", true, false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hostHarness(t)
			if tc.gate {
				h.c.view = deviceLastView{fakeView: h.view, no: map[core.NodeID]bool{"a": tc.no}}
			}
			h.cfg.Defaults.HostDeviceFirst = tc.setting
			h.cfg.Profiles["m"].HostDeviceFirst = tc.profile
			h.request("m")
			h.workersUp()
			hs := h.lastHost()
			if hs.HostDeviceLast != tc.want {
				t.Fatalf("HostDeviceLast %v, want %v", hs.HostDeviceLast, tc.want)
			}
			if hs.Node != "a" || !slices.Equal(hs.Workers, []string{"192.0.2.4:50052"}) || len(hs.TensorSplit) != 2 {
				t.Fatalf("the wire keeps the host first: %+v", hs)
			}
			want := ""
			if tc.want {
				want = DeviceOrderHostLast
			}
			if in := h.c.insts["m"]; in == nil || in.deviceOrder != want {
				t.Fatalf("instance device order %+v", in)
			}
		})
	}
}

// The load log names devices, not positions: after the reorder the host's
// own device (printed last) still counts on the host node, and each worker
// by its endpoint, on both launch paths.
func TestDeviceOrder_LoadLogMapsDevicesToNodesInAnyOrder(t *testing.T) {
	h := hostHarness(t)
	in := &inst{prof: h.cfg.Profiles["m"], placement: core.Placement{Host: "a",
		Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.2:50052"}, {ID: "b", Addr: "192.0.2.4:50052"}}}}
	ll := instance.NewLoadLog()
	for _, line := range []string{ // --device RPC0,Vulkan0
		"load_tensors: RPC0[192.0.2.4:50052] model buffer size =  1000.00 MiB",
		"load_tensors:      Vulkan0 model buffer size =  2420.00 MiB",
		"llama_kv_cache: RPC0[192.0.2.4:50052] KV buffer size =   128.00 MiB",
		"llama_kv_cache:    Vulkan0 KV buffer size =   256.00 MiB",
		"llama_context:  Vulkan0 compute buffer size =  500.00 MiB",
	} {
		ll.Feed(line)
	}
	mib, seen := h.c.loadByNode(in, ll.Snapshot())
	if !seen[0] || !seen[1] || mib[0] != 2420+256+500 || mib[1] != 1128 {
		t.Fatal(mib, seen)
	}

	// A host on the scheduler's machine: CUDA0 printed last is the local node.
	h.c.build.LocalDevice = "CUDA0"
	in = &inst{prof: h.cfg.Profiles["m"], placement: core.Placement{
		Nodes: []core.PlacedNode{{ID: "host-1", Local: true}, {ID: "a", Addr: "192.0.2.2:50052"}, {ID: "b", Addr: "192.0.2.4:50052"}}}}
	ll = instance.NewLoadLog()
	for _, line := range []string{ // --device RPC0,RPC1,CUDA0
		"load_tensors: RPC0[192.0.2.2:50052] model buffer size =  3000.00 MiB",
		"load_tensors: RPC0[192.0.2.4:50052] model buffer size =  2000.00 MiB",
		"load_tensors:        CUDA0 model buffer size =  1420.00 MiB",
		"load_tensors:   CPU_Mapped model buffer size =   273.00 MiB",
	} {
		ll.Feed(line)
	}
	mib, seen = h.c.loadByNode(in, ll.Snapshot())
	if !seen[0] || !seen[1] || !seen[2] || mib[0] != 1420 || mib[1] != 3000 || mib[2] != 2000 {
		t.Fatal(mib, seen)
	}
}

// Per-node figures measured in one device order are not used for a load in
// the other: the output layer sits on another node there. The total is.
func TestDeviceOrder_PerNodeFiguresOfTheOtherOrderAreNotUsed(t *testing.T) {
	h := hostHarness(t)
	h.c.view = deviceLastView{fakeView: h.view}
	p := h.cfg.Profiles["m"]
	pl := core.Placement{Host: "a", Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.2:50052"}, {ID: "b", Addr: "192.0.2.4:50052"}}}
	fracs := instance.SplitFractions(*p, pl)
	put := func(order string) {
		h.c.learned = map[string]map[int]*learnedNeed{}
		h.c.putLearned(&learnedNeed{TotalMiB: 8000, key: needKeyOf(p), profile: "m", devices: 2, at: h.clk.Now(),
			placement: []core.NodeID{"a", "b"}, split: fracs, deviceOrder: order,
			Nodes: []learnedNode{{ID: "a", Fraction: fracs[0], MiB: 3000}, {ID: "b", Fraction: fracs[1], MiB: 5000}}})
	}
	if got := h.c.deviceOrderOf(p, pl); got != DeviceOrderHostLast {
		t.Fatalf("deviceOrderOf %q", got)
	}
	put("")
	if s := h.c.learnedShares(p, pl, fracs, 8000); s != nil {
		t.Fatalf("figures of the old order used: %v", s)
	}
	put(DeviceOrderHostLast)
	if s := h.c.learnedShares(p, pl, fracs, 8000); !slices.Equal(s, []int{3000, 5000}) {
		t.Fatalf("figures of the same order: %v", s)
	}
	// With the old order asked for, the old figures are the right ones.
	h.cfg.Defaults.HostDeviceFirst = true
	put("")
	if s := h.c.learnedShares(p, pl, fracs, 8000); !slices.Equal(s, []int{3000, 5000}) {
		t.Fatalf("old order: %v", s)
	}
}

// The order is stored with the per-node figures and read back.
func TestDeviceOrder_StoredWithTheLearnedNeed(t *testing.T) {
	h := hostHarness(t)
	h.c.persist = true
	p := h.cfg.Profiles["m"]
	l := &learnedNeed{TotalMiB: 8000, key: needKeyOf(p), profile: "m", devices: 2, at: h.clk.Now(),
		placement: []core.NodeID{"a", "b"}, deviceOrder: DeviceOrderHostLast}
	h.c.storeLearned(l)
	if len(h.c.needOps) == 0 || h.c.needOps[len(h.c.needOps)-1].rec.DeviceOrder != DeviceOrderHostLast {
		t.Fatalf("stored %+v", h.c.needOps)
	}
	back := learnedFromRecord(*h.c.needOps[len(h.c.needOps)-1].rec)
	if back.deviceOrder != DeviceOrderHostLast {
		t.Fatalf("read back %q", back.deviceOrder)
	}
}

// outputSizer is a NeedProvider with a fixed output layer (qwen4-like:
// 420 MiB of output weights, a 248,320 vocabulary, 40 layers).
type outputSizer struct {
	NeedProvider
	out OutputLayer
	err error
}

func (o outputSizer) OutputLayer(*core.Profile) (OutputLayer, error) { return o.out, o.err }

var qwen4Output = OutputLayer{WeightMiB: 420, Vocab: 248320, Layers: 40}

// qwen4Logits is 512 x 248,320 x 4 bytes in MiB, rounded up.
const qwen4Logits = 485

// An estimated share on the host's device carries the output weights and
// the logits buffer when its device is named last; the workers' shares do
// not change.
func TestDeviceOrder_EstimateChargesTheOutputLayerAndLogitsOnTheHost(t *testing.T) {
	expect := func(last bool, extra ...string) []int {
		h := hostHarness(t)
		if last {
			h.c.view = deviceLastView{fakeView: h.view}
		}
		h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output}
		p := h.cfg.Profiles["m"]
		p.ExtraArgs = extra
		h.needs["m"] = NeedInfo{Need: placer.Estimated(8000), FileBytes: 6 << 30}
		pl := core.Placement{Host: "a", Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.2:50052"}, {ID: "b", Addr: "192.0.2.4:50052"}}}
		h.c.raw = map[core.NodeID]core.Node{}
		for _, n := range h.view.Nodes() {
			h.c.raw[n.ID] = n
		}
		if got := h.c.outputLayerOn(p, pl, "b"); got != 0 {
			t.Fatalf("a worker takes no output layer: %d", got)
		}
		return h.c.expectShares(p, pl)
	}
	old, last := expect(false), expect(true)
	if len(old) != 2 || len(last) != 2 || last[0]-old[0] != 420+qwen4Logits || last[1] != old[1] {
		t.Fatalf("old %v, host last %v", old, last)
	}
	// -ub 256: half the logits (254,279,680 bytes, 243 MiB rounded up)
	old, last = expect(false, "-ub", "256"), expect(true, "-ub", "256")
	if last[0]-old[0] != 420+243 {
		t.Fatalf("-ub 256: old %v, host last %v", old, last)
	}
}

func TestDeviceOrder_UbatchOf(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 512},
		{[]string{"-ub", "1024"}, 1024},
		{[]string{"--ubatch-size=128"}, 128},
		{[]string{"-ub", "4096"}, 2048},            // clamped to the logical batch
		{[]string{"-b", "256", "-ub", "512"}, 256}, // likewise
		{[]string{"--batch-size", "4096", "-ub", "4096"}, 4096},
		{[]string{"-ub"}, 512},
		{[]string{"-ub", "x"}, 512},
	} {
		if got := ubatchOf(&core.Profile{ExtraArgs: tc.args}); got != tc.want {
			t.Errorf("%q: %d, want %d", tc.args, got, tc.want)
		}
	}
	if got := logitsMiB(&core.Profile{}, 248320); got != qwen4Logits {
		t.Errorf("logits %d", got)
	}
}

// The expect_mib a host on a node is sent (the agent's would_not_fit check
// and the shared-memory floor) carries the output layer and the logits.
func TestDeviceOrder_HostExpectMiBCarriesTheOutput(t *testing.T) {
	sent := func(last bool) (int64, int64) {
		h := hostHarness(t)
		if last {
			h.c.view = deviceLastView{fakeView: h.view}
		}
		h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output}
		h.request("m")
		h.workersUp()
		hs := h.lastHost()
		if hs.HostDeviceLast != last {
			t.Fatalf("HostDeviceLast %v", hs.HostDeviceLast)
		}
		return hs.ExpectMiB, hs.MinMemAvailableMiB
	}
	e0, m0 := sent(false)
	e1, m1 := sent(true)
	if e1-e0 < 420+qwen4Logits || m1-m0 < 420+qwen4Logits {
		t.Fatalf("expect_mib %d -> %d, min MemAvailable %d -> %d", e0, e1, m0, m1)
	}
}

// llama.cpp puts the output layer on the host's device only when its split
// share is above 1/(n_layer+1); a smaller share keeps the old order, and the
// load is recorded as the old order and charged nothing extra.
func TestDeviceOrder_HostShareTooSmallKeepsTheOldOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		split  []int
		sizer  bool
		err    error
		want   bool
		charge bool
	}{
		{"even split", []int{1, 1}, true, nil, true, true},
		{"weight 0: a coordinating host", []int{0, 1}, true, nil, false, false},
		{"weight 0 without a sizer", []int{0, 1}, false, nil, false, false},
		{"1 against 100 with 40 layers (1/101 <= 1/41)", []int{1, 100}, true, nil, false, false},
		{"1 against 30 with 40 layers (1/31 > 1/41)", []int{1, 30}, true, nil, true, true},
		{"the model cannot be read", []int{1, 1}, true, errors.New("no file"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hostHarness(t)
			h.c.view = deviceLastView{fakeView: h.view}
			if tc.sizer {
				h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output, err: tc.err}
			}
			h.cfg.Profiles["m"].TensorSplit = tc.split
			p := h.cfg.Profiles["m"]
			pl := core.Placement{Host: "a", Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.2:50052"}, {ID: "b", Addr: "192.0.2.4:50052"}}}
			if got := h.c.deviceOrderOf(p, pl) == DeviceOrderHostLast; got != tc.want {
				t.Fatalf("host last %v, want %v", got, tc.want)
			}
			if got := h.c.outputLayerOn(p, pl, "a") > 0; got != (tc.charge && tc.sizer) {
				t.Fatalf("charged %v", got)
			}
			h.request("m")
			h.workersUp()
			if hs := h.lastHost(); hs.HostDeviceLast != tc.want {
				t.Fatalf("HostDeviceLast %v, want %v", hs.HostDeviceLast, tc.want)
			}
			want := ""
			if tc.want {
				want = DeviceOrderHostLast
			}
			if in := h.c.insts["m"]; in == nil || in.deviceOrder != want {
				t.Fatalf("recorded order %+v", in)
			}
		})
	}
}

// A host on the scheduler's machine: the argv names the local device last
// and the load is recorded so, and the local node is charged the output;
// with a share too small for the output, the argv keeps the placement
// order and the load is recorded as the old order.
func TestDeviceOrder_ServerHostedLocalDevice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		split  []int
		dev    string
		order  string
		charge bool
	}{
		{"local named last", []int{1, 3}, "--device RPC0,CUDA0 --tensor-split 3,1", DeviceOrderHostLast, true},
		{"local share too small", []int{1, 100}, "--device CUDA0,RPC0 --tensor-split 1,100", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t).nodes(hostNode(7000), ps5("a", 2, 15000))
			h.cfg.Defaults.LocalDevice = "CUDA0"
			h.c.build.LocalDevice = "CUDA0"
			h.c.needs = outputSizer{NeedProvider: h.c.needs, out: qwen4Output}
			h.llama("loop", 4000, func(p *core.Profile) {
				p.ForceNodes, p.TensorSplit, p.TTL = []string{"host-1", "a"}, tc.split, ptrDur(0)
			})
			p := h.cfg.Profiles["loop"]
			pl := core.Placement{Nodes: []core.PlacedNode{{ID: "host-1", Local: true}, {ID: "a", Addr: "192.0.2.2:50052"}}}
			if got := h.c.outputLayerOn(p, pl, "host-1") > 0; got != tc.charge {
				t.Fatalf("local charged %v", got)
			}
			h.request("loop")
			in := h.c.insts["loop"]
			if in == nil || in.deviceOrder != tc.order {
				t.Fatalf("recorded order %+v", in)
			}
			ch := h.children[in.iid]
			if ch == nil {
				t.Fatal("no child started")
			}
			if s := instance.RenderCommand(ch.argv); !strings.Contains(s, tc.dev) {
				t.Fatalf("argv %s", s)
			}
		})
	}
}

// A projection with the local device named last: the tool prints the
// devices in --device order, the stored row is in placement order.
func TestDeviceOrder_ProjectionIsStoredInPlacementOrder(t *testing.T) {
	h := newHarness(t).nodes(hostNode(7000), ps5("a", 2, 15000))
	h.cfg.Defaults.Membership = config.MembershipAgents
	h.cfg.Defaults.WorkerProbeInterval = 0
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionForced
	h.c.agents = true
	h.c.build.LocalDevice = "CUDA0"
	h.c.llamaBuild, h.c.servedBuild = projBuild, projBuild
	h.c.proj.bin, h.c.proj.build = "llama-fit-params", projBuild
	h.llama("loop", 0, func(p *core.Profile) {
		p.ForceNodes, p.TensorSplit, p.TTL = []string{"host-1", "a"}, []int{1, 3}, ptrDur(0)
	})
	h.needs["loop"] = NeedInfo{Need: placer.Estimated(13000), FileBytes: projFileBytes}
	h.request("loop")
	if len(h.projects) == 0 {
		t.Fatal("no projection pass started")
	}
	ef := h.lastProject()
	ps := h.c.proj.passes[ef.job]
	if !slices.Equal(ps.in.devices, []string{"RPC0", "CUDA0"}) || !slices.Equal(ps.in.order, []int{1, 0}) {
		t.Fatalf("devices %q order %v", ps.in.devices, ps.in.order)
	}
	out := fitPrint(ps.in.devices, [][3]int{{10000, 1051, 203}, {2684, 150, 111}}, [3]int{316, 0, 12})
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: out, Took: time.Second}})
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d: %+v", len(h.c.proj.rows), h.c.proj.failed)
	}
	for _, row := range h.c.proj.rows {
		d := row.Doc.Devices
		if len(d) != 2 || d[0].Node != "host-1" || d[0].ModelMiB != 2684 || d[0].Name != "CUDA0" || d[1].Node != "a" || d[1].ModelMiB != 10000 {
			t.Fatalf("stored devices %+v", d)
		}
	}
}

// ConfigNeeds reads the output layer from the model's GGUF tensor list over
// every shard (weights, and the vocabulary from output.weight's ne[1]) and
// the layer count from the header, once per version of the file.
func TestDeviceOrder_ConfigNeedsReadsTheOutputLayer(t *testing.T) {
	dir := t.TempDir()
	mib := uint64(1 << 20)
	if err := ggufgen.Write(dir+"/m-00001-of-00002.gguf", ggufgen.Spec{Blocks: 40, Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 3 * mib, Dims: []uint64{2048, 248320}},
		{Name: "blk.0.ffn_up.weight", Bytes: 2 * mib}}}); err != nil {
		t.Fatal(err)
	}
	if err := ggufgen.Write(dir+"/m-00002-of-00002.gguf", ggufgen.Spec{Blocks: 40, Tensors: []ggufgen.Tensor{
		{Name: "output_norm.weight", Bytes: mib / 2},
		{Name: "output.weight", Bytes: 420 * mib, Dims: []uint64{2048, 248320}}}}); err != nil {
		t.Fatal(err)
	}
	cn := &ConfigNeeds{Cfg: &config.Config{ModelsDir: dir}}
	p := &core.Profile{Kind: core.KindLlama, Model: "m-00001-of-00002.gguf"}
	for range 2 { // the second read comes from the cache
		got, err := cn.OutputLayer(p)
		if err != nil || got != (OutputLayer{WeightMiB: 421, Vocab: 248320, Layers: 40}) {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if _, err := cn.OutputLayer(&core.Profile{Kind: core.KindLlama, Model: "missing.gguf"}); err == nil {
		t.Fatal("a missing file reads")
	}
}
