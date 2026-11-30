// Package fitparams reads what llama.cpp's llama-fit-params tool projects
// for a load: with `--fit off --fit-print on` and the host's own arguments
// it prints, on stdout, one line per device and one for the host process:
//
//	<name> <model MiB> <context MiB> <compute MiB>
//	...
//	Host <model MiB> <context MiB> <compute MiB>
//
// The scheduler uses those figures as a placement's per-node shares in
// place of "need x split fraction" (docs/design/projected-node-memory.md).
// A run is used only when every rule of Parse holds; any doubt rejects the
// whole run and the caller keeps its estimate. Nothing here is partial.
//
// Not verified against the tool at the served build: the exact output
// format, that the Host line comes last (it is accepted anywhere, once),
// and that the figures do not depend on free memory under --fit off.
package fitparams

import (
	"fmt"
	"strconv"
	"strings"
)

// MaxMiB bounds every figure of a line; a larger one is garbage.
const MaxMiB = 1 << 20

// HostName is the name of the host process's line.
const HostName = "Host"

// Figures is one line of the projection, in MiB.
type Figures struct {
	ModelMiB   int `json:"model_mib"`
	ContextMiB int `json:"context_mib"`
	ComputeMiB int `json:"compute_mib"`
}

// TotalMiB is the sum of the three figures.
func (f Figures) TotalMiB() int { return f.ModelMiB + f.ContextMiB + f.ComputeMiB }

// Device is one device line: the name as printed and its figures.
type Device struct {
	Name string `json:"name"`
	Figures
}

// Projection is a validated run: one Device per --device entry, in that
// order, and the host process's line.
type Projection struct {
	Devices []Device `json:"devices"`
	Host    Figures  `json:"host"`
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

// Tolerance is how far the model buffers may sum from the model file before
// a run is implausible: 2% of the file, at least 128 MiB.
func Tolerance(fileMiB int) int {
	t := fileMiB * 2 / 100
	if t < 128 {
		t = 128
	}
	return t
}

// Parse validates stdout of one run against the --device list the run was
// given and the model file's size in bytes. Every non-empty line must be
// "<name> <int> <int> <int>" with each figure in 0..MaxMiB; exactly one line
// is named Host; the other lines name the devices in the order of devices
// (a printed "RPC0[addr]" is compared on its part before "["); and the
// model buffers must sum to the file within Tolerance. Any fault rejects
// the run with a plain sentence.
func Parse(stdout string, devices []string, modelBytes int64) (Projection, error) {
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
		if name == HostName {
			hosts++
			p.Host = f
			continue
		}
		p.Devices = append(p.Devices, Device{Name: name, Figures: f})
	}
	if hosts != 1 {
		return Projection{}, fmt.Errorf("expected exactly one %s line, found %d", HostName, hosts)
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
	if diff := abs(p.ModelMiB() - fileMiB); diff > Tolerance(fileMiB) {
		return Projection{}, fmt.Errorf("the model buffers sum to %d MiB but the model file is %d MiB (more than %d MiB apart)", p.ModelMiB(), fileMiB, Tolerance(fileMiB))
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
