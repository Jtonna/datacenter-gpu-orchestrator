package instance

import (
	"errors"
	"fmt"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/llamaflags"
)

// FitPrintArgs is what a projection adds to the load's arguments: llama.cpp
// prints the memory it would allocate per device and exits. --fit off is
// already on every llama command line; --fit on is never used (it chooses a
// split of its own and ignores the other loads).
var FitPrintArgs = []string{"--fit-print", "on"}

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
