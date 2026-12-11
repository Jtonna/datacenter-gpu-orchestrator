package fitparams

import (
	"strings"
	"testing"
)

const mib = 1 << 20

// sample is a two-device projection of a 13,000 MiB model whose layers are
// not spread by the split fraction: 2684 + 10000 + 303 = 12987 MiB.
const sample = `RPC0 2684 150 111
RPC1 10000 1051 203
Host 303 0 12
`

func TestParseSample(t *testing.T) {
	p, err := Parse(sample, []string{"RPC0", "RPC1"}, 13000*mib)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Devices) != 2 || p.Devices[0] != (Device{Name: "RPC0", Figures: Figures{ModelMiB: 2684, ContextMiB: 150, ComputeMiB: 111, SelfMiB: 2945}}) ||
		p.Devices[1] != (Device{Name: "RPC1", Figures: Figures{ModelMiB: 10000, ContextMiB: 1051, ComputeMiB: 203, SelfMiB: 11254}}) ||
		p.Host != (Host{Figures: Figures{ModelMiB: 303, ComputeMiB: 12, SelfMiB: 315}}) || p.LazySplit || p.Build != "" || p.Raw != nil {
		t.Fatalf("got %+v", p)
	}
	if p.ModelMiB() != 12987 || p.Devices[1].TotalMiB() != 11254 {
		t.Fatalf("model %d total %d", p.ModelMiB(), p.Devices[1].TotalMiB())
	}
}

func TestParseAcceptsEndpointSuffixAndHostAnywhere(t *testing.T) {
	out := "Host 303 0 12\nRPC0[192.0.2.2:50052] 2684 150 111\n\nRPC1[192.0.2.3:50052] 10000 1051 203\n"
	p, err := Parse(out, []string{"RPC0", "RPC1"}, 13000*mib)
	if err != nil {
		t.Fatal(err)
	}
	if p.Devices[0].Name != "RPC0[192.0.2.2:50052]" {
		t.Fatalf("name %q", p.Devices[0].Name)
	}
}

func TestParseRejects(t *testing.T) {
	devs := []string{"RPC0", "RPC1"}
	for _, c := range []struct{ name, out, want string }{
		{"empty", "", "exactly one Host line, found 0"},
		{"missing Host", "RPC0 2684 150 111\nRPC1 10000 1051 203\n", "exactly one Host line, found 0"},
		{"two Host lines", sample + "Host 1 0 0\n", "found 2"},
		{"extra device line", "RPC0 2684 150 111\nRPC1 10000 1051 203\nRPC2 1 1 1\nHost 303 0 12\n", "expected 2 device lines"},
		{"missing device line", "RPC1 12684 1051 203\nHost 303 0 12\n", "expected 2 device lines"},
		{"three fields", "RPC0 2684 150\nRPC1 10000 1051 203\nHost 303 0 12\n", "found 3 fields"},
		{"five fields", "RPC0 2684 150 111 1\nRPC1 10000 1051 203\nHost 303 0 12\n", "found 5 fields"},
		{"negative", "RPC0 2684 -150 111\nRPC1 10000 1051 203\nHost 303 0 12\n", "not a whole number"},
		{"not an integer", "RPC0 2684.5 150 111\nRPC1 10000 1051 203\nHost 303 0 12\n", "not a whole number"},
		{"too large", "RPC0 2684 150 1048577\nRPC1 10000 1051 203\nHost 303 0 12\n", "not a whole number"},
		{"garbage line", "loading model...\n" + sample, "line 1"},
		{"wrong order", "RPC1 10000 1051 203\nRPC0 2684 150 111\nHost 303 0 12\n", "device line 1 is RPC1, expected RPC0"},
		{"wrong name", "RPC0 2684 150 111\nCUDA0 10000 1051 203\nHost 303 0 12\n", "expected RPC1"},
		{"model sum too low", "RPC0 1342 150 111\nRPC1 5000 1051 203\nHost 303 0 12\n", "sum to 6645 MiB but the model file is 13000 MiB"},
		{"model sum too high", "RPC0 5368 150 111\nRPC1 20000 1051 203\nHost 303 0 12\n", "outside -260/+3510 MiB"},
	} {
		_, err := Parse(c.out, devs, 13000*mib)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
}

func TestParseRejectsUnknownFileSize(t *testing.T) {
	if _, err := Parse(sample, []string{"RPC0", "RPC1"}, 0); err == nil {
		t.Fatal("accepted a run without the file size")
	}
}

func TestToleranceIsTwoPercentAtLeast128(t *testing.T) {
	for _, c := range []struct{ file, want int }{{1000, 128}, {6400, 128}, {13000, 260}, {100000, 2000}} {
		if got := Tolerance(c.file); got != c.want {
			t.Errorf("Tolerance(%d) = %d, want %d", c.file, got, c.want)
		}
	}
	// A small model at the edge of the floor.
	out := "CUDA0 872 10 10\nHost 0 0 0\n"
	if _, err := Parse(out, []string{"CUDA0"}, 1000*mib); err != nil {
		t.Fatalf("128 MiB off a 1000 MiB file must pass: %v", err)
	}
	out = "CUDA0 871 10 10\nHost 0 0 0\n"
	if _, err := Parse(out, []string{"CUDA0"}, 1000*mib); err == nil {
		t.Fatal("129 MiB off a 1000 MiB file must fail")
	}
}

// A tensor held twice (tied embeddings: on the host for input, on a device
// as the output layer) puts the sum above the file: accepted up to
// Tolerance + DuplicateSharePct. Seen on gemma-4-12b: 7317 MiB for a
// 6792 MiB file.
func TestParseAcceptsADuplicatedTensor(t *testing.T) {
	if _, err := Parse("RPC0 6792 200 100\nHost 525 0 10\n", []string{"RPC0"}, 6792<<20); err != nil {
		t.Fatal(err)
	}
}
