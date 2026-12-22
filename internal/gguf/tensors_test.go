package gguf_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/gguf"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/ggufgen"
)

// The output layer is every output* tensor; a model without output.weight
// (tied embeddings) has a copy of token_embd.weight on the output device.
func TestOutputBytes(t *testing.T) {
	ts := []gguf.Tensor{
		{Name: "token_embd.weight", Bytes: 1000},
		{Name: "per_layer_token_embd.weight", Bytes: 9000},
		{Name: "blk.0.attn_output.weight", Bytes: 64},
		{Name: "output_norm.weight", Bytes: 8},
		{Name: "output.weight", Bytes: 420},
	}
	if n := gguf.OutputBytes(ts); n != 428 {
		t.Fatalf("output layer %d, want 428", n)
	}
	tied := slices.DeleteFunc(slices.Clone(ts), func(x gguf.Tensor) bool { return x.Name == "output.weight" })
	if n := gguf.OutputBytes(tied); n != 1008 {
		t.Fatalf("tied output layer %d, want 1008", n)
	}
	if n := gguf.OutputBytes(nil); n != 0 {
		t.Fatalf("empty %d", n)
	}
}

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

// A split model whose second shard holds tensors that are not in a block
// (no "blk." prefix) and are not the output layer (qwen4's shard 2 holds
// the per-layer token tables): both shards read, the input layer sums
// them; a shard that cannot be read is an error, never a silent 0.
func TestReadTensorsSplitShardsWithNonBlockTensors(t *testing.T) {
	dir := t.TempDir()
	p1, p2 := filepath.Join(dir, "X-00001-of-00002.gguf"), filepath.Join(dir, "X-00002-of-00002.gguf")
	if err := ggufgen.Write(p1, ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 1000},
		{Name: "blk.0.attn_q.weight", Bytes: 64},
		{Name: "output_norm.weight", Bytes: 32},
		{Name: "output.weight", Bytes: 900}}}); err != nil {
		t.Fatal(err)
	}
	if err := ggufgen.Write(p2, ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "per_layer_token_embd.weight", Bytes: 5000},
		{Name: "blk.1.attn_q.weight", Bytes: 64}}}); err != nil {
		t.Fatal(err)
	}
	// shard 2 alone: read, non-block tensors counted
	ts, err := gguf.ReadTensors(p2)
	if err != nil || len(ts) != 2 {
		t.Fatalf("%+v %v", ts, err)
	}
	if n := gguf.HostInputBytes(ts); n != 5024 {
		t.Fatalf("shard 2 input %d, want 5024 (the n-gram tables)", n)
	}
	// both shards, summed over ShardPaths
	var total int64
	for _, f := range gguf.ShardPaths(p1) {
		ts, err := gguf.ReadTensors(f)
		if err != nil {
			t.Fatal(err)
		}
		total += gguf.HostInputBytes(ts)
	}
	if total != 1024+5024 {
		t.Fatalf("sum %d, want %d", total, 1024+5024)
	}
	// an unreadable second shard is an error, not 0: the sum over
	// ShardPaths of the real files stops at the first shard that cannot be
	// read, never a silent 0.
	b, err := os.ReadFile(p2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, b[:len(b)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	total, err = func() (int64, error) {
		var total int64
		for _, f := range gguf.ShardPaths(p1) {
			ts, err := gguf.ReadTensors(f)
			if err != nil {
				return 0, err
			}
			total += gguf.HostInputBytes(ts)
		}
		return total, nil
	}()
	if err == nil {
		t.Fatalf("sum %d with an unreadable shard: want an error", total)
	}
	os.Remove(p2)
	if _, err := gguf.ReadTensors(p2); err == nil {
		t.Fatal("missing shard: want an error")
	}
}

// A shard with zero tensors (a header only) reads as an empty list: no
// error, no input-layer bytes.
func TestReadTensorsZeroTensorShard(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "X-00002-of-00002.gguf")
	if err := ggufgen.Write(p, ggufgen.Spec{}); err != nil {
		t.Fatal(err)
	}
	ts, err := gguf.ReadTensors(p)
	if err != nil || len(ts) != 0 || gguf.HostInputBytes(ts) != 0 {
		t.Fatalf("%+v %v", ts, err)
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

// The tensor dimensions are read; the vocabulary is output.weight's ne[1],
// else token_embd.weight's (tied embeddings).
func TestReadTensorsDimsAndOutputVocab(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.gguf")
	spec := ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 1000, Dims: []uint64{64, 1000}},
		{Name: "blk.0.attn_q.weight", Bytes: 64},
		{Name: "output.weight", Bytes: 500, Dims: []uint64{64, 900}},
	}}
	if err := ggufgen.Write(path, spec); err != nil {
		t.Fatal(err)
	}
	ts, err := gguf.ReadTensors(path)
	if err != nil {
		t.Fatal(err)
	}
	if v := gguf.OutputVocab(ts); v != 900 {
		t.Fatalf("vocab %d", v)
	}
	for _, x := range ts {
		if x.Name == "blk.0.attn_q.weight" && (len(x.Dims) != 1 || x.Dims[0] != 64 || x.Bytes < 64) {
			t.Fatalf("%+v", x)
		}
	}
	tied := slices.DeleteFunc(ts, func(x gguf.Tensor) bool { return x.Name == "output.weight" })
	if v := gguf.OutputVocab(tied); v != 1000 {
		t.Fatalf("tied vocab %d", v)
	}
	if v := gguf.OutputVocab([]gguf.Tensor{{Name: "output.weight", Bytes: 1}}); v != 0 {
		t.Fatalf("no dims: %d", v)
	}
}
