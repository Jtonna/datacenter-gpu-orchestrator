// Package fitparams reads what llama.cpp's llama-fit-params tool projects
// for a load. Two outputs are read:
//
// The JSON form (`--fit-print json`, the llama fork's change 12, schema
// potluck-fit/1): one object on one line of stdout, with per device its
// model, context, compute and output buffers and what stays resident
// (self), and for the host process the same with its model split into the
// resident part and the lazily read (mapped) tensors. See parseJSON.
//
// The text form (`--fit-print on`, every build): one line per device and
// one for the host process:
//
//	<name> <model MiB> <context MiB> <compute MiB>
//	...
//	Host <model MiB> <context MiB> <compute MiB>
//
// Parse takes either: stdout that starts with "{" is the JSON form. The
// scheduler uses the figures as a placement's per-node shares in place of
// "need x split fraction" (docs/design/projected-node-memory.md). A run is
// used only when every rule of Parse holds; any doubt rejects the whole run
// and the caller keeps its estimate. Nothing here is partial.
package fitparams

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// MaxMiB bounds every figure of a line; a larger one is garbage.
const MaxMiB = 1 << 20

// HostName is the name of the host process's line.
const HostName = "Host"

// Figures is one line of the projection, in MiB. OutputMiB (the graph's
// output buffer) is in the JSON form only. SelfMiB is what stays resident:
// model + context + compute + output as the tool sums it (each figure is
// rounded up on its own, so the sum of the parts may differ by a few MiB),
// any draft model's buffers included; in the text form model + context +
// compute. On the host, the JSON form's self holds the resident part of the
// model only (Host.ResidentMiB), not the lazily read tensors.
type Figures struct {
	ModelMiB   int `json:"model_mib"`
	ContextMiB int `json:"context_mib"`
	ComputeMiB int `json:"compute_mib"`
	OutputMiB  int `json:"output_mib,omitempty"`
	SelfMiB    int `json:"self_mib,omitempty"`
	// ScratchMiB is the backend's run-time memory (CUDA pool and cuBLAS
	// workspace, the Vulkan flash-attention buffer), JSON form of builds
	// that print it (fork change 13); not in SelfMiB. Local backends only.
	ScratchMiB int `json:"scratch_mib,omitempty"`
}

// TotalMiB is model + context + compute.
func (f Figures) TotalMiB() int { return f.ModelMiB + f.ContextMiB + f.ComputeMiB }

// Draft is a draft model's part of a line (MTP speculative decoding), in
// MiB; already in the line's SelfMiB.
type Draft struct {
	ModelMiB   int `json:"model_mib"`
	ContextMiB int `json:"context_mib"`
	ComputeMiB int `json:"compute_mib"`
	OutputMiB  int `json:"output_mib"`
	SelfMiB    int `json:"self_mib"`
	ScratchMiB int `json:"scratch_mib,omitempty"` // not in SelfMiB
}

// Device is one device line: the name as printed and its figures. Kind
// (cpu, gpu, igpu, accel, meta) and Backend (RPC, CUDA, ...) are in the
// JSON form only.
type Device struct {
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Backend string `json:"backend,omitempty"`
	Figures
	Draft *Draft `json:"draft,omitempty"`
}

// Host is the host process's line. In the JSON form ModelMiB is
// ResidentMiB + LazyMiB: LazyMiB is the tensors the host reads on demand
// from the mapped file (the fork's lazy mode), ResidentMiB the rest.
type Host struct {
	Figures
	ResidentMiB int    `json:"resident_mib,omitempty"`
	LazyMiB     int    `json:"lazy_mib,omitempty"`
	Draft       *Draft `json:"draft,omitempty"`
}

// Projection is a validated run: one Device per --device entry, in that
// order, and the host process's line. LazySplit: the host's model is
// reported as resident and lazily read apart (the JSON form); without it
// the host's model is one figure. Build is the commit the JSON form names
// (empty for text); Raw the JSON object as printed, unknown fields kept.
type Projection struct {
	Devices   []Device `json:"devices"`
	Host      Host     `json:"host"`
	LazySplit bool     `json:"lazy_split,omitempty"`
	Build     string   `json:"build,omitempty"`
	// ScratchKnown: the rows carry the scratch figure (a build with fork
	// change 13). NCtx is the context over every slot and FlashAttn whether
	// flash attention is on, as the JSON form prints them (0/false in the
	// text form).
	ScratchKnown bool   `json:"scratch_known,omitempty"`
	NCtx         int    `json:"n_ctx,omitempty"`
	FlashAttn    bool   `json:"flash_attn,omitempty"`
	// KVQuant: the KV cache's type_k or type_v is a quantized type (not
	// f32, f16 or bf16), as the JSON form prints them.
	KVQuant bool   `json:"kv_quant,omitempty"`
	Raw     []byte `json:"-"`
}

// ModelMiB is the model buffers over every device and the host: the whole
// model as llama.cpp would hold it, which the plausibility rule compares
// with the file.
func (p Projection) ModelMiB() int {
	sum := p.Host.ModelMiB
	for _, d := range p.Devices {
		sum += d.ModelMiB
	}
	return sum
}

// DuplicateSharePct is how far above the file (in percent of it, besides
// Tolerance) the model buffers may sum: tensors held twice.
const DuplicateSharePct = 25

// Tolerance is how far the model buffers may sum from the model file before
// a run is implausible: 2% of the file, at least 128 MiB.
func Tolerance(fileMiB int) int {
	t := fileMiB * 2 / 100
	if t < 128 {
		t = 128
	}
	return t
}

// SameBuild: commits a and b name the same build. Either may be cut short
// (a 7 or 9 character commit against a longer one): one must be a prefix of
// the other, without case. An empty commit matches nothing.
func SameBuild(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if a == "" || b == "" {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// Parse validates stdout of one run against the --device list the run was
// given and the model file's size in bytes. Stdout that starts with "{"
// (after white space) is the JSON form (parseJSON); anything else the text
// form: every non-empty line must be "<name> <int> <int> <int>" with each
// figure in 0..MaxMiB, exactly one line is named Host. Either way the
// devices must be named in the order of devices (a printed "RPC0[addr]" is
// compared on its part before "["), and the model buffers must sum to the
// file within Tolerance. Any fault rejects the run with a plain sentence.
func Parse(stdout string, devices []string, modelBytes int64) (Projection, error) {
	var p Projection
	var err error
	if strings.HasPrefix(strings.TrimSpace(stdout), "{") {
		p, err = parseJSON(stdout)
	} else {
		p, err = parseText(stdout)
	}
	if err != nil {
		return Projection{}, err
	}
	if len(p.Devices) != len(devices) {
		return Projection{}, fmt.Errorf("expected %d device lines (%s), found %d", len(devices), strings.Join(devices, ","), len(p.Devices))
	}
	for i, d := range p.Devices {
		if baseName(d.Name) != devices[i] {
			return Projection{}, fmt.Errorf("device line %d is %s, expected %s", i+1, d.Name, devices[i])
		}
	}
	if modelBytes <= 0 {
		return Projection{}, fmt.Errorf("the model file's size is not known")
	}
	fileMiB := int((modelBytes + (1 << 19)) >> 20) // nearest MiB
	// Below the file by more than Tolerance, or above it by more than
	// Tolerance + DuplicateShare: a tensor llama.cpp keeps in two buffers
	// (tied token embeddings, read on the host and used as the output layer
	// on a device) is counted twice, so the sum may exceed the file.
	if sum := p.ModelMiB(); sum < fileMiB-Tolerance(fileMiB) || sum > fileMiB+Tolerance(fileMiB)+fileMiB*DuplicateSharePct/100 {
		return Projection{}, fmt.Errorf("the model buffers sum to %d MiB but the model file is %d MiB (outside -%d/+%d MiB)", sum, fileMiB, Tolerance(fileMiB), Tolerance(fileMiB)+fileMiB*DuplicateSharePct/100)
	}
	return p, nil
}

// parseText reads the text form's lines.
func parseText(stdout string) (Projection, error) {
	var p Projection
	hosts := 0
	for n, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		name, f, err := parseLine(line)
		if err != nil {
			return Projection{}, fmt.Errorf("line %d %q: %v", n+1, clip(line), err)
		}
		f.SelfMiB = f.TotalMiB()
		if name == HostName {
			hosts++
			p.Host = Host{Figures: f}
			continue
		}
		p.Devices = append(p.Devices, Device{Name: name, Figures: f})
	}
	if hosts != 1 {
		return Projection{}, fmt.Errorf("expected exactly one %s line, found %d", HostName, hosts)
	}
	return p, nil
}

// parseLine reads one "<name> <int> <int> <int>" line.
func parseLine(line string) (string, Figures, error) {
	fields := strings.Fields(line)
	if len(fields) != 4 {
		return "", Figures{}, fmt.Errorf("expected a name and three whole numbers, found %d fields", len(fields))
	}
	var v [3]int
	for i, s := range fields[1:] {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > MaxMiB {
			return "", Figures{}, fmt.Errorf("%q is not a whole number of MiB in 0..%d", s, MaxMiB)
		}
		v[i] = n
	}
	return fields[0], Figures{ModelMiB: v[0], ContextMiB: v[1], ComputeMiB: v[2]}, nil
}

// TextArgv is argv with "--fit-print json" (or -fitp json, or =json) asking
// for the text form instead ("on"); ok is false when argv does not ask for
// the JSON form. A tool of a build before the JSON form refuses the value
// (a non-zero exit, nothing on stdout); the caller then runs this argv.
func TextArgv(argv []string) ([]string, bool) {
	out := slices.Clone(argv)
	found := false
	for i := 0; i < len(out); i++ {
		name, val, eq := strings.Cut(out[i], "=")
		if name != "--fit-print" && name != "-fitp" {
			continue
		}
		switch {
		case eq && val == "json":
			out[i], found = name+"=on", true
		case !eq && i+1 < len(out) && out[i+1] == "json":
			out[i+1], found = "on", true
		}
	}
	return out, found
}

// baseName is a printed device name without an "[endpoint]" suffix.
func baseName(name string) string {
	b, _, _ := strings.Cut(name, "[")
	return b
}

func clip(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
