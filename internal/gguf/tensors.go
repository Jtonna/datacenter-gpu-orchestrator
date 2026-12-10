package gguf

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Tensor is one tensor of a GGUF file: its name and the bytes its data
// takes in the file (the distance to the next tensor's data, or to the end
// of the file for the last one, so alignment padding is included).
type Tensor struct {
	Name  string
	Bytes int64
	// Dims are the tensor's dimensions as the file lists them (ggml ne:
	// ne[0] first), at most maxDims.
	Dims []uint64
}

const maxDims = 8

// countReader counts the bytes read from r.
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	return n, err
}

// ReadTensors reads the tensor list of the GGUF file at path: every
// tensor's name and size, without touching tensor data. Sizes come from
// the data offsets, so no table of tensor types is needed.
func ReadTensors(path string) ([]Tensor, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	out, err := readTensors(f, st.Size())
	if err != nil {
		return nil, fmt.Errorf("gguf: %s: %w", path, err)
	}
	return out, nil
}

func readTensors(r io.Reader, size int64) ([]Tensor, error) {
	cr := &countReader{r: r}
	p := &parser{r: bufio.NewReaderSize(cr, 64<<10)}
	m, err := readMeta(p)
	if err != nil {
		return nil, err
	}
	align := int64(32)
	if v, ok := m.scalars["general.alignment"].(uint64); ok && v > 0 && v <= 1<<20 {
		align = int64(v)
	}
	type info struct {
		name string
		off  int64
		dims []uint64
	}
	infos := make([]info, 0, min(m.TensorCount, 1<<16))
	for i := uint64(0); i < m.TensorCount; i++ {
		name, _, err := p.str(maxKeyLen)
		if err != nil {
			return nil, err
		}
		nd, err := p.u32()
		if err != nil {
			return nil, err
		}
		if nd > maxDims {
			return nil, fmt.Errorf("tensor %q: %d dimensions", name, nd)
		}
		dims := make([]uint64, nd)
		for d := range dims {
			if dims[d], err = p.u64(); err != nil {
				return nil, err
			}
		}
		if err := p.discard(4); err != nil { // type
			return nil, err
		}
		off, err := p.u64()
		if err != nil {
			return nil, err
		}
		if off > uint64(size) {
			return nil, fmt.Errorf("tensor %q: offset %d past the end of the file", name, off)
		}
		infos = append(infos, info{name, int64(off), dims})
	}
	pos := cr.n - int64(p.r.Buffered())
	start := (pos + align - 1) / align * align
	slices.SortStableFunc(infos, func(a, b info) int { return int(min(max(a.off-b.off, -1), 1)) })
	out := make([]Tensor, len(infos))
	for i, t := range infos {
		end := size - start
		if i+1 < len(infos) {
			end = infos[i+1].off
		}
		out[i] = Tensor{Name: t.name, Bytes: max(end-t.off, 0), Dims: t.dims}
	}
	return out, nil
}

// HostInputBytes is what the tensors of the model's input layer take: the
// tensors that are not in a block (blk.N.*) and are not the output layer
// (output*). llama.cpp keeps the input layer (token embeddings, per-layer
// token tables) in the host process's memory, never on a GPU or RPC device,
// so on a machine whose GPU memory is its system memory (a console) the
// host process holds them besides its device share.
func HostInputBytes(ts []Tensor) int64 {
	var n int64
	for _, t := range ts {
		if strings.HasPrefix(t.Name, "blk.") || strings.HasPrefix(t.Name, "output") {
			continue
		}
		n += t.Bytes
	}
	return n
}

// LazyReadMinBytes is the size above which the llama fork reads a tensor
// that a model marks for it on demand from the mapped file instead of
// loading it (llama-model-loader.cpp lazy_read::add, --lazy-mode auto).
const LazyReadMinBytes = 4 << 30

// LazyInputBytes is the part of the input layer the llama fork reads on
// demand (its default --lazy-mode auto, with the file mapped): the
// per-layer token table (per_layer_token_embd.weight, the one tensor the
// fork's models mark for it) when it is over LazyReadMinBytes. Such a tensor
// is mapped, not held; only the rows read stay resident.
func LazyInputBytes(ts []Tensor) int64 {
	var n int64
	for _, t := range ts {
		if t.Name == "per_layer_token_embd.weight" && t.Bytes > LazyReadMinBytes {
			n += t.Bytes
		}
	}
	return n
}

// OutputBytes is the size of a model's output layer as llama.cpp places it
// on the output device (the last device of --device): every tensor whose
// name starts with "output" (output.weight, output_norm.weight, ...). A
// model without output.weight ties its output to the token embeddings, and
// llama.cpp then loads a copy of token_embd.weight there, so that size is
// counted instead.
func OutputBytes(ts []Tensor) int64 {
	var n, embd int64
	tied := true
	for _, t := range ts {
		switch {
		case t.Name == "output.weight":
			tied = false
			n += t.Bytes
		case strings.HasPrefix(t.Name, "output"):
			n += t.Bytes
		case t.Name == "token_embd.weight":
			embd = t.Bytes
		}
	}
	if tied {
		n += embd
	}
	return n
}

// OutputVocab is the vocabulary size the output layer produces logits for:
// the second dimension (ne[1]) of output.weight, else of token_embd.weight
// (tied embeddings); 0 when neither lists one.
func OutputVocab(ts []Tensor) int64 {
	var embd int64
	for _, t := range ts {
		if len(t.Dims) < 2 {
			continue
		}
		switch t.Name {
		case "output.weight":
			return int64(t.Dims[1])
		case "token_embd.weight":
			embd = int64(t.Dims[1])
		}
	}
	return embd
}

var shardName = regexp.MustCompile(`^(.*)-(\d{5})-of-(\d{5})\.gguf$`)

// ShardPaths is every file of the model at path: path itself, or, for a
// split model named <base>-0000k-of-0000n.gguf, all n shards in order.
func ShardPaths(path string) []string {
	dir, name := filepath.Split(path)
	m := shardName.FindStringSubmatch(name)
	if m == nil {
		return []string{path}
	}
	n, err := strconv.Atoi(m[3])
	if err != nil || n < 1 || n > 999 {
		return []string{path}
	}
	out := make([]string, n)
	for i := range n {
		out[i] = filepath.Join(dir, fmt.Sprintf("%s-%05d-of-%s.gguf", m[1], i+1, m[3]))
	}
	return out
}
