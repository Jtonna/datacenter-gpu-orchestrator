package instance

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/llamaflags"
)

// FitPrintArgs is what a projection adds to the load's arguments: llama.cpp
// prints the memory it would allocate per device and exits, as one JSON
// object (the llama fork's change 12; fitparams.Parse). A tool of a build
// before it refuses json; the projection pass then runs it once more with
// --fit-print on (fitparams.TextArgv) and reads the text lines. --fit off is
// already on every llama command line; --fit on is never used (it chooses a
// split of its own and ignores the other loads).
var FitPrintArgs = []string{"--fit-print", "json"}

// ProjectArgs is the argv of a llama-fit-params run that projects the
// memory of p placed on pl: bin, then the arguments BuildArgs would give the
// model server (llamaArgs), less the server-only flags
// (llamaflags.StripServerOnly), then FitPrintArgs. devices is the --device
// list as passed: line i of the tool's output is device i, and device i is
// placement node DeviceOrder(p, pl, o)[i] (placement order unless the local
// device is named last).
//
// A profile gets no projection (an error) when it is not kind: llama, when
// its extra_args load a second model file (the plausibility rule compares
// the model buffers with the model file alone) or set one of llama.cpp's
// fitting flags (the projection sets them itself).
func ProjectArgs(p core.Profile, pl core.Placement, o BuildOptions, bin string) (argv, devices []string, err error) {
	if p.Kind != core.KindLlama {
		return nil, nil, errors.New("instance: only a kind: llama profile has a projection")
	}
	if bin == "" {
		return nil, nil, errors.New("instance: no llama-fit-params program is configured")
	}
	if f := llamaflags.OtherModelFile(p.ExtraArgs); f != "" {
		return nil, nil, fmt.Errorf("instance: extra_args load a second model file (%s); the projection covers the model file alone", f)
	}
	if f := llamaflags.FitFlag(p.ExtraArgs); f != "" {
		return nil, nil, fmt.Errorf("instance: extra_args set %s, which the projection sets itself", f)
	}
	args, devices, err := llamaArgs(p, pl, o)
	if err != nil {
		return nil, nil, err
	}
	argv = append([]string{bin}, llamaflags.StripServerOnly(args)...)
	return append(argv, FitPrintArgs...), devices, nil
}

// ProjectArgsHosted is ProjectArgs for p hosted on a node: placement node
// host runs the model server with its own device, the others are its RPC
// workers. The tool runs on the scheduler's machine, which cannot open the
// host's device, so every node, the host too, is an RPC device here (the
// pass starts a worker on the host node as on the others), in the order
// the hosted load names them: the workers in placement order, then the
// host's device when hostLast (the agent's host_device_last), else the
// host's device first. noMmap adds --no-mmap, as the host launch does
// (HostLaunchArgs), which changes what the host process holds.
//
// order maps line i of the tool's output to placement node order[i].
func ProjectArgsHosted(p core.Profile, pl core.Placement, host int, hostLast, noMmap bool, o BuildOptions, bin string) (argv, devices []string, order []int, err error) {
	if host < 0 || host >= len(pl.Nodes) {
		return nil, nil, nil, errors.New("instance: the host is not a node of the placement")
	}
	if !hostLast {
		order = append(order, host)
	}
	for i := range pl.Nodes {
		if i != host {
			order = append(order, i)
		}
	}
	if hostLast {
		order = append(order, host)
	}
	// the split as the hosted load weighs it (the host first in pl, its
	// weight less HostReserveMiB), then moved with its nodes
	w, err := splitWeights(p, pl)
	if err != nil {
		return nil, nil, nil, err
	}
	q := pl
	q.Host, q.HostDeviceFirst, q.HostReserveMiB = "", true, 0
	q.Nodes = Permute(slices.Clone(pl.Nodes), order)
	for i := range q.Nodes {
		q.Nodes[i].Local = false
	}
	q.TensorSplit = nil
	if len(pl.Nodes) > 1 {
		q.TensorSplit = Permute(w, order)
	}
	pp := p
	pp.TensorSplit = nil
	argv, devices, err = ProjectArgs(pp, q, o, bin)
	if err != nil {
		return nil, nil, nil, err
	}
	if noMmap {
		argv = append(argv, "--no-mmap")
	}
	return argv, devices, order, nil
}
