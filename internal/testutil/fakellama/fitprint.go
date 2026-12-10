package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// fitPrintRequested reports whether the command line asks for llama-fit-params'
// projection (--fit-print, with or without a value).
func fitPrintRequested(cfg config) bool {
	_, ok := cfg.other["--fit-print"]
	return ok
}

// runFitPrint stands in for `llama-fit-params --fit off --fit-print on ...`:
// one "<name> <modelMiB> <contextMiB> <computeMiB>" line per device on stdout,
// then a "Host" line, and exit 0. It is scripted by FAKELLAMA_FIT_PRINT:
// empty or "auto" = one line per --device name (default: every --rpc endpoint,
// then CUDA0) with 1000/200/100 MiB (model: the --model file's size split
// evenly over the devices when the file exists) and "Host 0 0 0"; otherwise
// "NAME:model:ctx:compute,...;Host:model:ctx:compute", printed in that order
// (a spec without a Host part prints no Host line). FAKELLAMA_FIT_HANG blocks
// forever, FAKELLAMA_FIT_EXIT exits with that code after a stderr line, and
// FAKELLAMA_FIT_GARBAGE prints its value as an extra stdout line first.
//
// In auto mode a sidecar file "<model path>.fit" next to the model, when
// present, sets per-model figures: whitespace-separated "context=N" (the
// total context MiB, split over the devices by --tensor-split when it gives
// one weight per device, else evenly) and
// "compute=N" (MiB on every device). A test makes a model too big for one
// node this way while the model figures still match the file's size.
func runFitPrint(cfg config) {
	if os.Getenv("FAKELLAMA_FIT_HANG") != "" {
		select {}
	}
	if code := envInt("FAKELLAMA_FIT_EXIT", 0); code != 0 {
		fmt.Fprintln(os.Stderr, "fakellama: simulated llama-fit-params failure")
		os.Exit(code)
	}
	if g := os.Getenv("FAKELLAMA_FIT_GARBAGE"); g != "" {
		fmt.Println(g)
	}
	for _, line := range fitPrintLines(cfg, os.Getenv("FAKELLAMA_FIT_PRINT")) {
		fmt.Println(line)
	}
}

// fitPrintLines builds the stdout lines of runFitPrint for one spec.
func fitPrintLines(cfg config, spec string) []string {
	if spec == "" || spec == "auto" {
		names := strings.Split(cfg.device, ",")
		if cfg.device == "" {
			names = nil
			for i := range cfg.rpc {
				names = append(names, "RPC"+strconv.Itoa(i))
			}
			names = append(names, "CUDA0")
		}
		model := make([]int, len(names))
		for i := range model {
			model[i] = 1000
		}
		if st, err := os.Stat(cfg.model); err == nil && cfg.model != "" {
			// a model file on disk: the devices hold it, split evenly, so the
			// lines pass the scheduler's file-size plausibility rule
			mib := int((st.Size() + (1 << 19)) >> 20)
			for i := range model {
				model[i] = mib / len(model)
			}
			model[len(model)-1] += mib % len(model)
		}
		context := make([]int, len(names))
		for i := range context {
			context[i] = 200
		}
		compute := 100
		if total, comp, ok := fitSidecar(cfg.model); ok {
			if total >= 0 {
				context = splitByWeights(total, len(context), cfg.tensorSplit)
			}
			if comp >= 0 {
				compute = comp
			}
		}
		var out []string
		for i, n := range names {
			out = append(out, fmt.Sprintf("%s %d %d %d", n, model[i], context[i], compute))
		}
		return append(out, "Host 0 0 0")
	}
	devs, host, hasHost := strings.Cut(spec, ";")
	var out []string
	for _, item := range strings.Split(devs, ",") {
		out = append(out, fitPrintItem(item))
	}
	if hasHost {
		out = append(out, fitPrintItem(host))
	}
	return out
}

func fitPrintItem(item string) string {
	f := strings.Split(item, ":")
	if len(f) != 4 {
		fmt.Fprintf(os.Stderr, "fakellama: bad FAKELLAMA_FIT_PRINT item %q\n", item)
		os.Exit(2)
	}
	return strings.Join(f, " ")
}

// fitSidecar reads "<model>.fit" (see runFitPrint): the total context MiB
// and the per-device compute MiB, -1 for a figure it does not set. ok is
// false when there is no such file.
func fitSidecar(model string) (context, compute int, ok bool) {
	if model == "" {
		return -1, -1, false
	}
	b, err := os.ReadFile(model + ".fit")
	if err != nil {
		return -1, -1, false
	}
	context, compute = -1, -1
	for _, f := range strings.Fields(string(b)) {
		k, v, _ := strings.Cut(f, "=")
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fmt.Fprintf(os.Stderr, "fakellama: bad %s.fit field %q\n", model, f)
			os.Exit(2)
		}
		switch k {
		case "context":
			context = n
		case "compute":
			compute = n
		default:
			fmt.Fprintf(os.Stderr, "fakellama: bad %s.fit field %q\n", model, f)
			os.Exit(2)
		}
	}
	return context, compute, true
}

// splitByWeights splits total MiB over n devices by the comma-separated
// weights ts (one per device), else evenly; the last device takes the
// rounding remainder.
func splitByWeights(total, n int, ts string) []int {
	w := make([]float64, n)
	sum := 0.0
	if f := strings.Split(ts, ","); ts != "" && len(f) == n {
		for i, v := range f {
			x, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || x < 0 {
				sum = 0
				break
			}
			w[i] = x
			sum += x
		}
	}
	if sum == 0 {
		for i := range w {
			w[i] = 1
		}
		sum = float64(n)
	}
	out := make([]int, n)
	left := total
	for i := range out[:n-1] {
		out[i] = int(float64(total) * w[i] / sum)
		left -= out[i]
	}
	out[n-1] = left
	return out
}
