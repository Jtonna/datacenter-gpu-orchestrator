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
// name (default: every --rpc endpoint, then CUDA0) with 1000/200/100 MiB (model: the --model
// file's size split evenly over the devices when the file exists) and
// "Host 0 0 0"; otherwise "NAME:model:ctx:compute,...;Host:model:ctx:compute",
// printed in that order (a spec without a Host part prints no Host line, or
// no host entry). FAKELLAMA_FIT_HANG blocks forever, FAKELLAMA_FIT_EXIT exits
// with that code after a stderr line, FAKELLAMA_FIT_TEXT_ONLY refuses json as
// a build before the JSON form does (stderr, exit 1), and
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
		var out [][]string
		for i, n := range names {
			out = append(out, []string{n, strconv.Itoa(model[i]), strconv.Itoa(context[i]), strconv.Itoa(compute)})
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
