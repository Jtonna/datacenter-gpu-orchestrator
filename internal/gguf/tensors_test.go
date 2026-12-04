package gguf_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/gguf"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/testutil/ggufgen"
)

// The tensor list is read from the infos, sizes from the data offsets;
// the input layer is what is neither in a block nor the output layer.
func TestReadTensorsAndHostInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.gguf")
	spec := ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 1000},
		{Name: "blk.0.attn_q.weight", Bytes: 64},
		{Name: "per_layer_token_embd.weight", Bytes: 5000},
		{Name: "output_norm.weight", Bytes: 32},
		{Name: "output.weight", Bytes: 900},
	}}
	if err := ggufgen.Write(path, spec); err != nil {
		t.Fatal(err)
	}
	ts, err := gguf.ReadTensors(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 5 {
		t.Fatalf("%+v", ts)
	}
	// 32-byte aligned: 1000 -> 1024, 5000 -> 5024; the last one to the end of the file (900 and its padding)
	got := map[string]int64{}
	for _, x := range ts {
		got[x.Name] = x.Bytes
	}
	if got["token_embd.weight"] != 1024 || got["blk.0.attn_q.weight"] != 64 || got["per_layer_token_embd.weight"] != 5024 || got["output.weight"] != 928 {
		t.Fatalf("%v", got)
	}
	if n := gguf.HostInputBytes(ts); n != 1024+5024 {
		t.Fatalf("host input %d", n)
	}
	// metadata reading is unchanged by the tensors
	if m, err := gguf.ReadMeta(path); err != nil || m.TensorCount != 5 {
		t.Fatal(m, err)
	}
	// a truncated file is an error, not a panic
	b, _ := os.ReadFile(path)
	if err := os.WriteFile(path, b[:len(b)/3], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gguf.ReadTensors(path); err == nil {
		t.Fatal("truncated: want an error")
	}
}

func TestShardPaths(t *testing.T) {
	d := filepath.Join("models", "q")
	got := gguf.ShardPaths(filepath.Join(d, "Qwen4-35B-00001-of-00002.gguf"))
	want := []string{filepath.Join(d, "Qwen4-35B-00001-of-00002.gguf"), filepath.Join(d, "Qwen4-35B-00002-of-00002.gguf")}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if got := gguf.ShardPaths("m.gguf"); !slices.Equal(got, []string{"m.gguf"}) {
		t.Fatal(got)
	}
}
