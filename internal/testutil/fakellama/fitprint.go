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
		var out []string
		for i, n := range names {
			out = append(out, fmt.Sprintf("%s %d 200 100", n, model[i]))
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
