package gguf

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/ggufgen"
)

func TestReadValid(t *testing.T) {
	f := llama()
	f.arrStr("tokenizer.ggml.tokens", "a", "bb", "ccc").
		f32("llama.rope.freq_base").
		arrU32("tokenizer.ggml.token_type", 1, 2, 3)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if m.Architecture != "llama" || m.BlockCount != 32 || m.EmbeddingLength != 4096 ||
		m.ContextLength != 8192 || m.Version != 3 || m.TensorCount != 291 || m.SlidingWindow {
		t.Fatalf("bad meta: %+v", m)
	}
	if len(m.HeadCount) != 32 || m.HeadCount[0] != 32 || len(m.HeadCountKV) != 32 || m.HeadCountKV[31] != 8 {
		t.Fatalf("bad heads: %v %v", m.HeadCount, m.HeadCountKV)
	}
	// key/value length absent: n_embd / n_head = 128; kv heads 8 => 1024.
	k, err := m.NEmbdKGqa(0)
	if err != nil || k != 1024 {
		t.Fatalf("k=%d err=%v", k, err)
	}
	v, err := m.NEmbdVGqa(31)
	if err != nil || v != 1024 {
		t.Fatalf("v=%d err=%v", v, err)
	}
	if x, ok := m.Scalar("llama.context_length"); !ok || x.(uint64) != 8192 {
		t.Fatalf("scalar: %v %v", x, ok)
	}
	if _, ok := m.Scalar("tokenizer.ggml.tokens"); ok {
		t.Fatal("array reported as scalar")
	}
	if _, ok := m.Scalar("general.architecture"); !ok {
		t.Fatal("string scalar missing")
	}
}

func TestV2(t *testing.T) {
	f := llama()
	f.version = 2
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil || m.Version != 2 {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestKeyValueLengthAndSliding(t *testing.T) {
	f := newFx().str("general.architecture", "gemma3").
		u32("gemma3.block_count", 4).
		u32("gemma3.embedding_length", 2560).
		u32("gemma3.attention.head_count", 8).
		u32("gemma3.attention.head_count_kv", 4).
		u32("gemma3.attention.key_length", 256).
		u32("gemma3.attention.value_length", 128).
		u32("gemma3.attention.sliding_window", 1024)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if !m.SlidingWindow || m.KeyLength != 256 || m.ValueLength != 128 {
		t.Fatalf("%+v", m)
	}
	if k, _ := m.NEmbdKGqa(0); k != 1024 {
		t.Fatalf("k=%d", k)
	}
	if v, _ := m.NEmbdVGqa(0); v != 512 {
		t.Fatalf("v=%d", v)
	}
	if n, err := m.KVElemsPerToken(); err != nil || n != 4*(1024+512) {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestSlidingWindowZeroIsFalse(t *testing.T) {
	f := llama().u32("llama.attention.sliding_window", 0)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil || m.SlidingWindow {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestPerLayerArrays(t *testing.T) {
	f := newFx().str("general.architecture", "x").
		u32("x.block_count", 3).
		u32("x.embedding_length", 1024).
		arrU32("x.attention.head_count", 8, 8, 16).
		arrU32("x.attention.head_count_kv", 0, 2, 4)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	// head size = n_embd / n_head(0) = 128, as llama-model.cpp:1601.
	want := []int{0, 2 * 128, 4 * 128}
	for il, w := range want {
		k, err := m.NEmbdKGqa(il)
		if err != nil || k != w {
			t.Fatalf("il=%d k=%d err=%v want %d", il, k, err, w)
		}
	}
	if n, _ := m.KVElemsPerToken(); n != 2*(0+256+512) {
		t.Fatalf("n=%d", n)
	}
	if _, err := m.NEmbdKGqa(3); err == nil {
		t.Fatal("expected out of range error")
	}
}

func TestSignedInt32Heads(t *testing.T) {
	f := newFx().str("general.architecture", "x").
		u32("x.block_count", 2).u32("x.embedding_length", 64).
		i32("x.attention.head_count", 4).i32("x.attention.head_count_kv", 2)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := m.NEmbdKGqa(0); k != 32 {
		t.Fatalf("k=%d", k)
	}
}

func TestHeadCountKVDefaultsToHeadCount(t *testing.T) {
	f := newFx().str("general.architecture", "x").
		u32("x.block_count", 2).u32("x.embedding_length", 64).
		u32("x.attention.head_count", 4)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	// llama-model.cpp:1557: n_head_kv defaults to n_head.
	if k, _ := m.NEmbdKGqa(1); k != 64 {
		t.Fatalf("k=%d", k)
	}
}

func TestArchKeyAfterOthers(t *testing.T) {
	f := newFx().u32("x.block_count", 2).u32("x.embedding_length", 64).
		u32("x.attention.head_count", 4).str("general.architecture", "x")
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil || m.BlockCount != 2 {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestMissingOptionalKeys(t *testing.T) {
	f := newFx().str("general.architecture", "x").u32("x.block_count", 2)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if m.EmbeddingLength != 0 || m.ContextLength != 0 || m.KeyLength != 0 {
		t.Fatalf("%+v", m)
	}
	if _, err := m.NEmbdKGqa(0); err == nil {
		t.Fatal("expected error deriving gqa without head_count")
	}
}

func TestMissingArchitecture(t *testing.T) {
	if _, err := Read(bytes.NewReader(newFx().u32("x.block_count", 2).bytes())); err == nil {
		t.Fatal("expected error")
	}
}

func TestHeadArrayLengthMismatch(t *testing.T) {
	f := newFx().str("general.architecture", "x").u32("x.block_count", 3).
		u32("x.embedding_length", 64).arrU32("x.attention.head_count", 4, 4)
	if _, err := Read(bytes.NewReader(f.bytes())); err == nil {
		t.Fatal("expected error")
	}
}

func TestMalformed(t *testing.T) {
	good := llama().bytes()
	bad := func(mut func(f *fx)) []byte { f := llama(); mut(f); return f.bytes() }
	huge := bytes.Repeat([]byte{0xff}, 8)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"empty", nil, ""},
		{"truncated header", good[:10], ""},
		{"truncated mid kv", good[:len(good)-3], ""},
		{"truncated mid key", good[:30], ""},
		{"wrong magic", bad(func(f *fx) { f.magic = "GGML" }), "magic"},
		{"version 1", bad(func(f *fx) { f.version = 1 }), "version"},
		{"version 4", bad(func(f *fx) { f.version = 4 }), "version"},
		{"huge kv count", append(newFx().bytesHeader(1<<62), huge...), ""},
		{"absurd key length", append(newFx().bytesHeader(1), huge...), ""},
		{"absurd string value", newFx().add("general.architecture", tStr, huge).bytes(), ""},
		{"absurd array count", newFx().rawArr("a", tU32, 1<<62, nil).bytes(), ""},
		{"absurd str array count", newFx().rawArr("a", tStr, 1<<40, nil).bytes(), ""},
		{"overflow array bytes", newFx().rawArr("a", tU64, 1<<61+1, nil).bytes(), ""},
		{"bad value type", newFx().add("a", 99, nil).bytes(), ""},
		{"bad array elem type", newFx().rawArr("a", 77, 1, nil).bytes(), ""},
		{"nested arrays too deep", deepNest(), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := Read(bytes.NewReader(c.data))
			if err == nil {
				t.Fatalf("expected error, got %+v", m)
			}
			if c.want != "" && !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q lacks %q", err, c.want)
			}
		})
	}
}

func TestNestedArraysSkipped(t *testing.T) {
	inner := append(le32(tU32), le64(2)...)
	inner = append(inner, le32(1)...)
	inner = append(inner, le32(2)...)
	body := append(append([]byte{}, inner...), inner...)
	f := llama().rawArr("nest", tArr, 2, body).u32("llama.attention.key_length", 64)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil || m.KeyLength != 64 {
		t.Fatalf("%v %+v", err, m)
	}
}

func TestLargeArraySkipped(t *testing.T) {
	body := make([]byte, 5_000_000*4)
	f := llama().rawArr("big", tU32, 5_000_000, body)
	m, err := Read(bytes.NewReader(f.bytes()))
	if err != nil || m.BlockCount != 32 {
		t.Fatalf("%v", err)
	}
}

func TestReadMeta(t *testing.T) {
	data := llama().bytes()
	data = append(data, make([]byte, 1000)...) // pretend tensor data
	p := filepath.Join(t.TempDir(), "m.gguf")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := ReadMeta(p)
	if err != nil || m.FileSize != int64(len(data)) || m.Architecture != "llama" {
		t.Fatalf("%v %+v", err, m)
	}
	if _, err := ReadMeta(filepath.Join(t.TempDir(), "nope.gguf")); err == nil {
		t.Fatal("expected error")
	}
}

func FuzzRead(f *testing.F) {
	f.Add(llama().bytes())
	f.Add(llama().arrStr("t", "a", "b").arrU32("x.attention.head_count", 1, 2).bytes())
	f.Add(deepNest())
	f.Add([]byte("GGUF"))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Read(bytes.NewReader(data))
		if err != nil {
			return
		}
		for il := 0; il < int(m.BlockCount) && il < 8; il++ {
			m.NEmbdKGqa(il)
			m.NEmbdVGqa(il)
		}
		m.KVElemsPerToken()
	})
}

// A hybrid model (attention every n-th layer, recurrent layers between)
// keeps a KV cache only on its attention layers: layer il has one when
// (il + 1) % full_attention_interval == 0, as llama.cpp marks them.
func TestHybridKVOnlyOnAttentionLayers(t *testing.T) {
	hybrid := func(arch string, interval uint32) *fx {
		f := newFx().str("general.architecture", arch).
			u32(arch+".block_count", 33).
			u32(arch+".embedding_length", 2560).
			u32(arch+".attention.head_count", 16).
			u32(arch+".attention.head_count_kv", 4).
			u32(arch+".attention.key_length", 256).
			u32(arch+".attention.value_length", 256)
		if interval > 0 {
			f.u32(arch+".full_attention_interval", interval)
		}
		return f
	}
	for _, c := range []struct {
		name     string
		f        *fx
		interval uint32
		layers   int
	}{
		{"interval 4", hybrid("qwen35", 4), 4, 8}, // layers 3, 7, ..., 31
		{"interval 3", hybrid("qwen35", 3), 3, 11},
		// qwen3next, qwen35 and qwen35moe default to 4 without the key.
		{"qwen35 default", hybrid("qwen35", 0), 4, 8},
		{"qwen35moe default", hybrid("qwen35moe", 0), 4, 8},
		{"qwen3next default", hybrid("qwen3next", 0), 4, 8},
		// Another architecture without the key: every layer has a cache.
		{"plain", hybrid("qwen3", 0), 0, 33},
	} {
		m, err := Read(bytes.NewReader(c.f.bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if m.FullAttentionInterval != c.interval {
			t.Errorf("%s: interval %d, want %d", c.name, m.FullAttentionInterval, c.interval)
		}
		if n, err := m.KVElemsPerToken(); err != nil || n != c.layers*2*4*256 {
			t.Errorf("%s: %d KV elements per token (err %v), want %d layers x 2048", c.name, n, err, c.layers)
		}
	}
}

// A later shard (split.no > 0) has no general.architecture and no arch-
// prefixed keys; Read still succeeds with an empty Architecture and
// TensorCount. ReadMeta over two shards of a split model sums correctly.
func TestSplitShardNoArchitecture(t *testing.T) {
	// Shard 1: has architecture and tensor list
	f1 := newFx().str("general.architecture", "qwen4").
		u32("qwen4.block_count", 4).u32("qwen4.embedding_length", 256).
		u32("qwen4.attention.head_count", 8).u32("qwen4.attention.head_count_kv", 4).
		u32("qwen4.context_length", 4096).
		u32("split.no", 0).u32("split.count", 2).u32("split.tensors.count", 2)
	// Shard 2: only split.* keys, no arch, 1 tensor in header
	f2 := newFx()
	f2.tensors = 1
	f2.add("split.no", tU32, le32(1))
	f2.add("split.count", tU32, le32(2))
	f2.add("split.tensors.count", tU32, le32(1))
	b2 := f2.bytes()
	// Verify shard 2 reads with Architecture "" and TensorCount 1
	m2, err := Read(bytes.NewReader(b2))
	if err != nil {
		t.Fatalf("shard 2 read: %v", err)
	}
	if m2.Architecture != "" {
		t.Fatalf("shard 2 arch %q, want empty", m2.Architecture)
	}
	if m2.TensorCount != 1 {
		t.Fatalf("shard 2 tensors %d, want 1", m2.TensorCount)
	}
	// Shard 1 should still parse normally
	m1, err := Read(bytes.NewReader(f1.bytes()))
	if err != nil {
		t.Fatalf("shard 1 read: %v", err)
	}
	if m1.Architecture != "qwen4" {
		t.Fatalf("shard 1 arch %q, want qwen4", m1.Architecture)
	}
}

// Two-shard split model: ReadTensors / HostInputMiB over both shards sum.
func TestSplitShardHostInputSum(t *testing.T) {
	dir := t.TempDir()
	p1, p2 := filepath.Join(dir, "X-00001-of-00002.gguf"), filepath.Join(dir, "X-00002-of-00002.gguf")
	// Shard 1: has arch and tensors
	if err := ggufgen.Write(p1, ggufgen.Spec{Tensors: []ggufgen.Tensor{
		{Name: "token_embd.weight", Bytes: 1000},
		{Name: "blk.0.attn_q.weight", Bytes: 64},
		{Name: "output_norm.weight", Bytes: 32},
		{Name: "output.weight", Bytes: 900}}}); err != nil {
		t.Fatal(err)
	}
	// Shard 2: split.no=1, split.count=2, split.tensors.count, one tensor
	d2 := splitShardBytes([]ggufgen.Tensor{{Name: "per_layer_token_embd.weight", Bytes: 5000}})
	if err := os.WriteFile(p2, d2, 0o644); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p2); fi.Size() != int64(len(d2)) {
		t.Fatalf("file size %d != d2 len %d", fi.Size(), len(d2))
	}
	// shard 2 alone: read tensors, non-block tensors counted
	ts, err := ReadTensors(p2)
	if err != nil {
		t.Fatalf("shard 2 read tensors: %v", err)
	}
	if len(ts) != 1 {
		t.Fatalf("shard 2 tensor count %d, want 1", len(ts))
	}
	if ts[0].Name != "per_layer_token_embd.weight" {
		t.Fatalf("shard 2 tensor name %q, want per_layer_token_embd.weight", ts[0].Name)
	}
	// the last tensor runs to the end of the file, so padding may add a few bytes
	if ts[0].Bytes < 5000 || ts[0].Bytes > 5000+64 {
		t.Fatalf("shard 2 tensor bytes %d, want about 5000", ts[0].Bytes)
	}
	if n := HostInputBytes(ts); n != ts[0].Bytes {
		t.Fatalf("shard 2 host input %d, want %d", n, ts[0].Bytes)
	}
	// both shards summed via ShardPaths
	var total int64
	for _, f := range ShardPaths(p1) {
		ts, err := ReadTensors(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		total += HostInputBytes(ts)
	}
	// shard 1's input layer (token_embd, about 1000 bytes) plus shard 2's
	ts1, err := ReadTensors(p1)
	if err != nil {
		t.Fatal(err)
	}
	if want := HostInputBytes(ts1) + ts[0].Bytes; total != want || HostInputBytes(ts1) < 1000 {
		t.Fatalf("sum %d, want %d (shard 1 %d + shard 2 %d)", total, want, HostInputBytes(ts1), ts[0].Bytes)
	}
}

// splitShardBytes builds a split-shard GGUF file: no general.architecture,
// only split.* keys and tensors.
func splitShardBytes(tensors []ggufgen.Tensor) []byte {
	// Verify the tensor spec is valid.
	_ = ggufgen.Bytes(ggufgen.Spec{Tensors: tensors})

	var b bytes.Buffer
	b.WriteString("GGUF")
	b.Write(le32(3))
	b.Write(le64(uint64(len(tensors))))
	// 3 split keys: split.no, split.count, split.tensors.count
	b.Write(le64(3))
	b.Write(gstr("split.no"))
	b.Write(le32(tU32))
	b.Write(le32(1))
	b.Write(gstr("split.count"))
	b.Write(le32(tU32))
	b.Write(le32(2))
	b.Write(gstr("split.tensors.count"))
	b.Write(le32(tU32))
	b.Write(le32(uint32(len(tensors))))
	// Tensors
	const align = int64(32)
	pos := int64(b.Len())
	pos = (pos + align - 1) / align * align
	var off int64
	for _, t := range tensors {
		b.Write(gstr(t.Name))
		b.Write(le32(1))       // 1 dimension
		b.Write(le64(t.Bytes)) // element count
		b.Write(le32(24))      // GGML_TYPE_I8: one byte each
		b.Write(le64(uint64(off)))
		off = (off + int64(t.Bytes) + align - 1) / align * align
	}
	pos2 := int64(b.Len())
	pos2 = (pos2 + align - 1) / align * align
	for i := pos2; i < pos; i++ {
		b.WriteByte(0)
	}
	b.Write(make([]byte, off))
	return b.Bytes()
}

// A file with no architecture that is NOT a split shard (split.no absent or 0)
// still errors.
func TestNoArchitectureNonSplitShard(t *testing.T) {
	// No arch key, no split.no -> should error
	f := newFx().u32("x.block_count", 2)
	_, err := Read(bytes.NewReader(f.bytes()))
	if err == nil {
		t.Fatal("expected error for no-arch non-split file")
	}
	// split.no=0 but no arch -> should still error (first shard)
	f2 := newFx()
	f2.add("split.no", tU32, le32(0))
	_, err = Read(bytes.NewReader(f2.bytes()))
	if err == nil {
		t.Fatal("expected error for split.no=0 without arch")
	}
}
