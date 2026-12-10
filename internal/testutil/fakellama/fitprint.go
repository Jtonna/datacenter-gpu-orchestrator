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

// runFitPrint stands in for `llama-fit-params --fit off --fit-print on|json ...`.
// With `on` (or any value but json): one "<name> <modelMiB> <contextMiB>
// <computeMiB>" line per device on stdout, then a "Host" line, and exit 0.
// With `json`: the same figures as one potluck-fit/1 JSON object on one
// line (output 0, self the sum, the host's model resident; FAKELLAMA_FIT_LAZY
// moves that many MiB of the host's model to model_mapped_lazy, at most all
// of it), the build commit FAKELLAMA_BUILD's (default a01665d30). It is
// scripted by FAKELLAMA_FIT_PRINT: empty or "auto" = one line per --device
// name (default: every --rpc endpoint, then CUDA0) with 1000/200/100 MiB and
// "Host 0 0 0"; otherwise "NAME:model:ctx:compute,...;Host:model:ctx:compute",
// printed in that order (a spec without a Host part prints no Host line, or
// no host entry). FAKELLAMA_FIT_HANG blocks forever, FAKELLAMA_FIT_EXIT exits
// with that code after a stderr line, FAKELLAMA_FIT_TEXT_ONLY refuses json as
// a build before the JSON form does (stderr, exit 1), and
// FAKELLAMA_FIT_GARBAGE prints its value as an extra stdout line first.
func runFitPrint(cfg config) {
	if os.Getenv("FAKELLAMA_FIT_HANG") != "" {
		select {}
	}
	if code := envInt("FAKELLAMA_FIT_EXIT", 0); code != 0 {
		fmt.Fprintln(os.Stderr, "fakellama: simulated llama-fit-params failure")
		os.Exit(code)
	}
	asJSON := cfg.other["--fit-print"] == "json"
	if asJSON && os.Getenv("FAKELLAMA_FIT_TEXT_ONLY") != "" {
		fmt.Fprintln(os.Stderr, `error while handling argument "--fit-print": error: unknown value for --fit-print: 'json'`)
		os.Exit(1)
	}
	if g := os.Getenv("FAKELLAMA_FIT_GARBAGE"); g != "" {
		fmt.Println(g)
	}
	items := fitPrintItems(cfg, os.Getenv("FAKELLAMA_FIT_PRINT"))
	if asJSON {
		fmt.Println(fitPrintJSON(items, envInt("FAKELLAMA_FIT_LAZY", 0)))
		return
	}
	for _, it := range items {
		fmt.Println(strings.Join(it, " "))
	}
}

// fitPrintItems is the spec's entries, each [name, model, ctx, compute].
func fitPrintItems(cfg config, spec string) [][]string {
	if spec == "" || spec == "auto" {
		names := strings.Split(cfg.device, ",")
		if cfg.device == "" {
			names = nil
			for i := range cfg.rpc {
				names = append(names, "RPC"+strconv.Itoa(i))
			}
			names = append(names, "CUDA0")
		}
		var out [][]string
		for _, n := range names {
			out = append(out, []string{n, "1000", "200", "100"})
		}
		return append(out, []string{"Host", "0", "0", "0"})
	}
	devs, host, hasHost := strings.Cut(spec, ";")
	var out [][]string
	for _, item := range strings.Split(devs, ",") {
		out = append(out, fitPrintItem(item))
	}
	if hasHost {
		out = append(out, fitPrintItem(host))
	}
	return out
}

func fitPrintItem(item string) []string {
	f := strings.Split(item, ":")
	if len(f) != 4 {
		fmt.Fprintf(os.Stderr, "fakellama: bad FAKELLAMA_FIT_PRINT item %q\n", item)
		os.Exit(2)
	}
	return f
}

// fitPrintJSON is the JSON form of items. Figures are written as given (a
// figure that is not a number makes the object unreadable, as a test may
// want); self is their sum when all are whole numbers.
func fitPrintJSON(items [][]string, lazy int) string {
	commit := os.Getenv("FAKELLAMA_BUILD")
	if commit == "" {
		commit = "a01665d30"
	}
	var devs []string
	host := ""
	for _, it := range items {
		name, m, c, k := it[0], it[1], it[2], it[3]
		if name == "Host" {
			model, _ := strconv.Atoi(m)
			lz := min(max(lazy, 0), model)
			res := strconv.Itoa(model - lz)
			if _, err := strconv.Atoi(m); err != nil {
				res = m
			}
			host = fmt.Sprintf(`{"name":"Host","model":%s,"model_resident":%s,"model_mapped_lazy":%d,"context":%s,"compute":%s,"output":0,"self":%s}`,
				m, res, lz, c, k, sumOf(res, c, k))
			continue
		}
		kind, backend := "gpu", strings.TrimRight(name, "0123456789")
		if b, _, ok := strings.Cut(backend, "["); ok {
			backend = strings.TrimRight(b, "0123456789")
		}
		if backend == "CPU" {
			kind = "cpu"
		}
		devs = append(devs, fmt.Sprintf(`{"index":%d,"name":%q,"description":"fakellama %s","kind":%q,"backend":%q,"model":%s,"context":%s,"compute":%s,"output":0,"self":%s}`,
			len(devs), name, name, kind, backend, m, c, k, sumOf(m, c, k)))
	}
	out := fmt.Sprintf(`{"schema":"potluck-fit/1","build":{"commit":%q,"number":6123},"unit":"MiB","n_ctx":4096,"n_ctx_train":4096,"n_batch":2048,"n_ubatch":512,"n_seq_max":1,"type_k":"f16","type_v":"f16","flash_attn":"auto","devices":[%s]`,
		commit, strings.Join(devs, ","))
	if host != "" {
		out += `,"host":` + host
	}
	return out + "}"
}

// sumOf is the sum of whole-number figures, else "0".
func sumOf(figs ...string) string {
	sum := 0
	for _, f := range figs {
		n, err := strconv.Atoi(f)
		if err != nil {
			return "0"
		}
		sum += n
	}
	return strconv.Itoa(sum)
}
