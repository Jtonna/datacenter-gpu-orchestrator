package instance

import (
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/llamaflags"
)

func twoRemotes() core.Placement {
	return core.Placement{Nodes: []core.PlacedNode{remote("a", "192.0.2.2:50052", 14000), remote("b", "192.0.2.3:50052", 7000)}, TensorSplit: []int{6, 43}}
}

func TestProjectArgsTwoRemotes(t *testing.T) {
	p := llamaProfile()
	p.KVQuant, p.FlashAttn = "q8_0", true
	p.ExtraArgs = []string{"--no-webui", "--threads", "4", "--cache-ram", "0"}
	argv, devices, err := ProjectArgs(p, twoRemotes(), testOpts, "llama-fit-params")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"llama-fit-params", "--model", "/models/g.gguf", "--n-gpu-layers", "999", "--fit", "off",
		"--ctx-size", "8192", "--parallel", "1", "--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1",
		"--tensor-split", "6,43", "-ctk", "q8_0", "-ctv", "q8_0", "--flash-attn", "on", "--threads", "4", "--fit-print", "on"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv\n got: %q\nwant: %q", argv, want)
	}
	if !reflect.DeepEqual(devices, []string{"RPC0", "RPC1"}) {
		t.Fatalf("devices %q", devices)
	}
}

// The projection runs with the real load's order: the local device last,
// and devices names the --device list as passed (DeviceOrder maps it back).
func TestProjectArgsLocalDeviceLast(t *testing.T) {
	pl := core.Placement{Nodes: []core.PlacedNode{remote("a", "192.0.2.2:50052", 100), local(200), remote("b", "192.0.2.3:50052", 300)}}
	argv, devices, err := ProjectArgs(llamaProfile(), pl, testOpts, "fit")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(devices, []string{"RPC0", "RPC1", "CUDA0"}) || !strings.Contains(RenderCommand(argv), "--device RPC0,RPC1,CUDA0 --tensor-split 100,300,200") {
		t.Fatalf("devices %q argv %q", devices, argv)
	}
	if o := DeviceOrder(llamaProfile(), pl, testOpts); !reflect.DeepEqual(Unpermute(devices, o), []string{"RPC0", "CUDA0", "RPC1"}) {
		t.Fatalf("placement order of the devices: %q", Unpermute(devices, o))
	}
}

func TestProjectArgsLocalDeviceKeepsPlacementOrderWithHostDeviceFirst(t *testing.T) {
	pl := core.Placement{Nodes: []core.PlacedNode{remote("a", "192.0.2.2:50052", 100), local(200), remote("b", "192.0.2.3:50052", 300)}}
	o := testOpts
	o.HostDeviceFirst = true
	argv, devices, err := ProjectArgs(llamaProfile(), pl, o, "fit")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(devices, []string{"RPC0", "CUDA0", "RPC1"}) || !strings.Contains(RenderCommand(argv), "--device RPC0,CUDA0,RPC1 --tensor-split 100,200,300") {
		t.Fatalf("devices %q argv %q", devices, argv)
	}
}

func TestProjectArgsRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra []string
		bin   string
		kind  core.Kind
		want  string
	}{
		{"projector", []string{"--mmproj", "p.gguf"}, "fit", core.KindLlama, "second model file (--mmproj)"},
		{"draft", []string{"-md", "d.gguf"}, "fit", core.KindLlama, "second model file (-md)"},
		{"fit on", []string{"--fit", "on"}, "fit", core.KindLlama, "set --fit"},
		{"fit print", []string{"--fit_print", "off"}, "fit", core.KindLlama, "set --fit_print"},
		{"no program", nil, "", core.KindLlama, "no llama-fit-params program"},
		{"command kind", nil, "fit", core.KindCommand, "only a kind: llama"},
	} {
		p := llamaProfile()
		p.ExtraArgs, p.Kind, p.Cmd = c.extra, c.kind, "x ${PORT}"
		_, _, err := ProjectArgs(p, twoRemotes(), testOpts, c.bin)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
}

func TestProjectArgsPassesPlacementErrors(t *testing.T) {
	_, _, err := ProjectArgs(llamaProfile(), core.Placement{}, testOpts, "fit")
	if err == nil || !strings.Contains(err.Error(), "no nodes") {
		t.Fatalf("err %v", err)
	}
}

// ProjectArgs is BuildArgs without the program, --host and --port and the
// server-only flags, in the same order with the same values, plus one
// --fit-print on at the end: checked over random profiles and placements.
func TestProjectArgsIsBuildArgsLessStripList(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	pool := [][]string{
		{"--threads", "4"}, {"--no-webui"}, {"--jinja"}, {"--alias", "x"}, {"-b", "512"}, {"-ub", "256"},
		{"--override-kv", "a.b=int:3"}, {"--cache-ram", "64"}, {"-ctxcp", "2"}, {"--reasoning-format", "none"},
		{"--metrics"}, {"--temp", "0.5"}, {"--no-mmap"}, {"--threads-http", "2"}, {"--swa-full"},
	}
	for iter := 0; iter < 500; iter++ {
		p := llamaProfile()
		p.Ctx = 1024 * (1 + rng.Intn(64))
		p.Parallel = rng.Intn(4)
		p.KVQuant = []string{"f16", "q8_0", "q4_0", ""}[rng.Intn(4)]
		p.FlashAttn = rng.Intn(2) == 0
		for _, i := range rng.Perm(len(pool))[:rng.Intn(6)] {
			p.ExtraArgs = append(p.ExtraArgs, pool[i]...)
		}
		var pl core.Placement
		for n := 0; n < 1+rng.Intn(4); n++ {
			if n == 1 && rng.Intn(3) == 0 {
				pl.Nodes = append(pl.Nodes, local(1+rng.Intn(9000)))
				continue
			}
			pl.Nodes = append(pl.Nodes, remote("n"+strconv.Itoa(n), "192.0.2."+strconv.Itoa(n+2)+":50052", 1+rng.Intn(16000)))
		}
		build, err := BuildArgs(p, pl, 5801, testOpts)
		if err != nil {
			t.Fatal(err)
		}
		argv, _, err := ProjectArgs(p, pl, testOpts, "fit")
		if err != nil {
			t.Fatal(err)
		}
		if argv[0] != "fit" || !reflect.DeepEqual(argv[len(argv)-2:], FitPrintArgs) {
			t.Fatalf("argv %q", argv)
		}
		if strings.Count(strings.Join(argv, " "), "--fit-print") != 1 || strings.Contains(strings.Join(argv, " "), "--fit on") {
			t.Fatalf("argv %q", argv)
		}
		if !reflect.DeepEqual(build[:5], []string{"llama-server-rpc", "--host", "127.0.0.1", "--port", "5801"}) {
			t.Fatalf("build %q", build)
		}
		// Walk BuildArgs: every argument is either the next of ProjectArgs or
		// a server-only flag (and its value when it takes one).
		got, rest := argv[1:len(argv)-2], build[5:]
		j := 0
		for i := 0; i < len(rest); i++ {
			if j < len(got) && rest[i] == got[j] {
				j++
				continue
			}
			if !llamaflags.IsServerOnly(rest[i]) {
				t.Fatalf("iter %d: %q dropped but not server-only\nbuild %q\nproj  %q", iter, rest[i], build, argv)
			}
			if i+1 < len(rest) && !strings.HasPrefix(rest[i+1], "-") || rest[i] == "-lv" {
				i++ // its value
			}
		}
		if j != len(got) {
			t.Fatalf("iter %d: projection has arguments BuildArgs lacks: %q", iter, got[j:])
		}
		for _, a := range got {
			if llamaflags.IsServerOnly(a) {
				t.Fatalf("iter %d: server-only %q kept: %q", iter, a, argv)
			}
		}
	}
}
