package instance

import (
	"slices"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// The two checkpoint cost flags: passed from the fleet-wide settings, left
// off at 0, and left to a profile that sets one itself (never twice).
func TestCheckpointArgs(t *testing.T) {
	both := CheckpointOptions{NearMinStep: 2048, Device: 2}
	for _, tc := range []struct {
		name  string
		o     CheckpointOptions
		extra []string
		want  []string
	}{
		{"settings", both, nil, []string{"--checkpoint-near-min-step", "2048", "--ctx-checkpoints-device", "2"}},
		{"both off", CheckpointOptions{}, nil, nil},
		{"device off", CheckpointOptions{NearMinStep: 2048}, nil, []string{"--checkpoint-near-min-step", "2048"}},
		{"profile sets device", both, []string{"--ctx-checkpoints-device", "0"}, []string{"--checkpoint-near-min-step", "2048"}},
		{"profile sets both", both, []string{"--checkpoint-near-min-step", "0", "--ctx-checkpoints-device", "0"}, nil},
	} {
		if got := CheckpointArgs(tc.o, core.Profile{ExtraArgs: tc.extra}); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A profile that keeps its checkpoints on the host carries the flag once, in
// its own part of the line, on both launch paths.
func TestCheckpointArgs_ProfileOverrideOnBothPaths(t *testing.T) {
	cfg, err := config.ParseWithOptions([]byte("profiles: {}\n"), config.Options{FileExists: func(string) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	p := core.Profile{Name: "x", Kind: core.KindLlama, Model: "m.gguf", Ctx: 7936, Parallel: 1, KVQuant: "f16",
		ExtraArgs: []string{"--ctx-checkpoints-device", "0"}}
	server, err := BuildArgs(p, core.Placement{Nodes: []core.PlacedNode{{ID: "a", Addr: "192.0.2.12:50052", BudgetMiB: 9000}}}, 9000, OptionsFromConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	for name, line := range map[string][]string{"server": server, "node": HostLaunchArgs(p, HostOptionsFromConfig(cfg))} {
		n := 0
		for i, a := range line {
			if a == "--ctx-checkpoints-device" {
				n++
				if line[i+1] != "0" {
					t.Errorf("%s: --ctx-checkpoints-device %s, want the profile's 0", name, line[i+1])
				}
			}
		}
		if n != 1 || !slices.Contains(line, "--checkpoint-near-min-step") {
			t.Errorf("%s: %v", name, line)
		}
	}
}

// A written 0 turns a flag off; an absent key keeps the default.
func TestCheckpointSettings_ZeroIsOff(t *testing.T) {
	cfg, err := config.ParseWithOptions([]byte("defaults:\n  ctx_checkpoints_device: 0\nprofiles: {}\n"), config.Options{FileExists: func(string) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	if o := CheckpointOptionsFromConfig(cfg); o.Device != 0 || o.NearMinStep != 2048 {
		t.Fatalf("options = %+v, want device 0 and near-min-step 2048", o)
	}
}

// The flags are not part of a measurement's shape: a profile that sets one
// keeps its measured figures.
func TestCheckpointFlagsNotInShapeKey(t *testing.T) {
	a := needstore.ShapeKey("llama", "m.gguf", 8192, 1, "q8_0", true, []string{"--temp", "0.7"})
	b := needstore.ShapeKey("llama", "m.gguf", 8192, 1, "q8_0", true, []string{"--ctx-checkpoints-device", "0", "--temp", "0.7", "--checkpoint-near-min-step", "0"})
	if a != b {
		t.Fatalf("shape keys differ:\n%s\n%s", a, b)
	}
}
