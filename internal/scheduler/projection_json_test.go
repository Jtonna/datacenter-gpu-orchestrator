package scheduler

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// jsonFig is one entry of fitJSON: model, context, compute, output and
// self MiB.
type jsonFig [5]int

// fitJSON is llama-fit-params' JSON form for a pass: one device per device
// of the pass, in its order, and the host with model_resident and
// model_mapped_lazy.
func fitJSON(build string, devices []string, figs []jsonFig, resident, lazy int, host jsonFig) string {
	var devs []string
	for i, d := range devices {
		f := figs[i]
		devs = append(devs, fmt.Sprintf(`{"index":%d,"name":%q,"description":"x","kind":"gpu","backend":"RPC","model":%d,"context":%d,"compute":%d,"output":%d,"self":%d}`,
			i, d, f[0], f[1], f[2], f[3], f[4]))
	}
	return fmt.Sprintf(`{"schema":"potluck-fit/1","build":{"commit":%q,"number":1},"unit":"MiB","n_ctx":4096,"devices":[%s],`+
		`"host":{"name":"Host","model":%d,"model_resident":%d,"model_mapped_lazy":%d,"context":%d,"compute":%d,"output":%d,"self":%d},"future_field":true}`+"\n",
		build, strings.Join(devs, ","), host[0], resident, lazy, host[1], host[2], host[3], host[4])
}

// loopJSON is the reported case in the JSON form: the device figures of
// loopPrint with an output buffer, self rounded one MiB under the parts.
func (h *harness) loopJSON(ef effProject) string {
	return fitJSON(projBuild, h.passDevices(ef), []jsonFig{{2684, 150, 111, 2, 2946}, {10000, 1051, 203, 2, 11255}}, 316, 0, jsonFig{316, 0, 12, 1, 329})
}

// A pass whose tool prints the JSON form: the row keeps the new figures
// and the object, and the load's shares charge each device's self.
func TestProjectionJSON_PassStoresTheFormAndChargesSelf(t *testing.T) {
	h := loopTight(t)
	h.request("loop")
	ef := h.lastProject()
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopJSON(ef), Took: time.Second}})
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d; failed %+v", len(h.c.proj.rows), h.c.proj.failed)
	}
	var row *projRow
	for _, r := range h.c.proj.rows {
		row = r
	}
	d := row.Doc
	if !d.LazySplit || d.FitBuild != projBuild || !strings.Contains(string(d.Fit), `"future_field":true`) ||
		d.Devices[1].SelfMiB != 11255 || d.Devices[1].OutputMiB != 2 || d.Devices[1].ToolKind != "gpu" || d.Devices[1].Backend != "RPC" ||
		d.Host.ResidentMiB != 316 || d.Host.OutputMiB != 1 || !slices.Contains(d.Argv, "json") {
		t.Fatalf("doc %+v", d)
	}
	h.passStopSeen()
	ts := targets(h.lastLaunch())
	if ts["a"].ExpectMiB != 2946+600 || ts["b"].ExpectMiB != 11255+600 {
		t.Fatalf("expect_mib a %d b %d", ts["a"].ExpectMiB, ts["b"].ExpectMiB)
	}
}

// The tool naming another build than the one checked at start fails the
// run; a short commit of the same build does not.
func TestProjectionJSON_BuildMustBeTheCheckedOne(t *testing.T) {
	h := loopTight(t)
	h.request("loop")
	ef := h.lastProject()
	out := strings.Replace(h.loopJSON(ef), `"commit":"`+projBuild+`"`, `"commit":"bbbbbbb2"`, 1)
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: out}})
	if len(h.c.proj.rows) != 0 || len(h.c.proj.failed) != 1 {
		t.Fatalf("rows %d failed %+v", len(h.c.proj.rows), h.c.proj.failed)
	}
	for _, f := range h.c.proj.failed {
		if !strings.Contains(f.reason, "printed llama build bbbbbbb2") {
			t.Fatalf("reason %q", f.reason)
		}
	}
	h2 := loopTight(t)
	h2.c.proj.build = projBuild + "deadbeef" // a longer commit of the same build
	h2.c.llamaBuild, h2.c.servedBuild = h2.c.proj.build, h2.c.proj.build
	h2.request("loop")
	ef = h2.lastProject()
	h2.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h2.loopJSON(ef)}})
	if len(h2.c.proj.rows) != 1 {
		t.Fatalf("a short commit of the same build failed: %+v", h2.c.proj.failed)
	}
}

// A device's share is its self when the row has one, else model + context
// + compute (a row written before the JSON form); the plan shows the output
// buffer and the self, and the refusal words name them.
func TestProjectionJSON_DeviceShareIsSelf(t *testing.T) {
	h := loopTight(t)
	figs := loopFits
	figs[1].OutputMiB, figs[1].SelfMiB = 3, 11260
	jr := h.keyedRow("loop", figs)
	jr.Doc.LazySplit = true // the JSON form
	h.c.putProjection(jr)
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	shares, row := h.c.projectedShares(p, pl, NeedInfo{FileBytes: projFileBytes})
	if row == nil || shares[0].share != 2684+150+111+600 || shares[1].share != 11260+600 || shares[1].output != 3 {
		t.Fatalf("shares %+v", shares)
	}
	if got := h.c.projectedText(row, shares[1]); !strings.Contains(got, "model 10000 + context 1051 + compute 203 + output 3 (11260 as llama.cpp sums them) + runtime 600") {
		t.Fatalf("text %q", got)
	}
	b := h.c.dryPlan("loop").Memory.Nodes[1]
	if b.ProjectedOutputMiB != 3 || b.ProjectedSelfMiB != 11260 || b.ProjectedModelMiB != 10000 {
		t.Fatalf("row b %+v", b)
	}
	b.WeightsMiB, b.ContextMiB, b.FillReserveMiB = 10000, 1860, 256
	if got, want := takeWords(b), "projected model 10000 + context 1051 + compute 203 + output 3 (11260 as llama.cpp sums them) + runtime 600 (device_overhead_mib) + fill reserve 256"; got != want {
		t.Fatalf("words %q want %q", got, want)
	}
	if a := h.c.dryPlan("loop").Memory.Nodes[0]; a.ProjectedOutputMiB != 0 || a.ProjectedSelfMiB != 0 {
		t.Fatalf("row a %+v", a)
	}
	// a text row's self is the parts' sum: charged the same, not shown
	h2 := loopTight(t)
	figs = loopFits
	figs[1].SelfMiB = 11254
	h2.c.putProjection(h2.keyedRow("loop", figs))
	shares, _ = h2.c.projectedShares(h2.cfg.Profiles["loop"], h2.forcedPlacement("loop"), NeedInfo{FileBytes: projFileBytes})
	if shares[1].share != 11254+600 || shares[1].self != 0 {
		t.Fatalf("text shares %+v", shares)
	}
}

// lazySizer is a need provider that knows a model's lazily read MiB and
// counts how often it was asked (the GGUF read).
type lazySizer struct {
	NeedProvider
	mib   int
	calls int
}

func (l *lazySizer) LazyInputMiB(*core.Profile) (int, error) {
	l.calls++
	return l.mib, nil
}

// The host's charge: a row that reports the lazy tensors apart is charged
// self + min(lazy, host_lazy_resident_mib) without reading the GGUF, or the
// whole host when the host does not read lazily; a row without the split
// keeps the GGUF path.
func TestLazySplitHostCharge(t *testing.T) {
	h := newHarness(t)
	ls := &lazySizer{NeedProvider: h.c.needs, mib: 10987}
	h.c.needs = ls
	h.cfg.Defaults.HostLazyResidentMiB = 1024
	p := &core.Profile{Name: "q", Kind: core.KindLlama, Model: "q.gguf"}
	// the qwen4 sample
	split := needstore.ProjectionDoc{LazySplit: true, Host: needstore.ProjectionFigures{ModelMiB: 11260, ResidentMiB: 273, LazyMiB: 10987,
		ComputeMiB: 55, OutputMiB: 1, SelfMiB: 328}}
	if got := h.c.projectedHostMiB(p, split); got != 328+1024 || ls.calls != 0 {
		t.Fatalf("split: %d (GGUF read %d times)", got, ls.calls)
	}
	// a shared-memory host is charged the lazy tensors whole (11 Dec canary)
	if got := h.c.projectedHostMiBOn(p, split, true); got != 328+10987 {
		t.Fatalf("shared-memory host: %d", got)
	}
	text0 := needstore.ProjectionDoc{Host: needstore.ProjectionFigures{ModelMiB: 11260, ComputeMiB: 55}}
	if got := h.c.projectedHostMiBOn(p, text0, true); got != 11260+55 || ls.calls != 0 {
		t.Fatalf("shared-memory host, text form: %d (GGUF read %d times)", got, ls.calls)
	}
	h.cfg.Defaults.HostLazyResidentMiB = 20000 // at most the lazy tensors
	if got := h.c.projectedHostMiB(p, split); got != 328+10987 {
		t.Fatalf("allowance over the tensors: %d", got)
	}
	h.cfg.Defaults.HostLazyResidentMiB = 1024
	// a self of 0 (all its parts rounded to 0 would be; here a row without
	// one): resident + context + compute + output
	noSelf := split
	noSelf.Host.SelfMiB = 0
	if got := h.c.projectedHostMiB(p, noSelf); got != 273+55+1+1024 {
		t.Fatalf("no self: %d", got)
	}
	// a draft is in self, and so charged
	draft := split
	draft.Host.SelfMiB, draft.Host.Draft = 348, &needstore.ProjectionDraft{ModelMiB: 10, ContextMiB: 5, ComputeMiB: 5, SelfMiB: 20}
	if got := h.c.projectedHostMiB(p, draft); got != 348+1024 {
		t.Fatalf("draft: %d", got)
	}
	// no lazy reads: the whole host
	h.cfg.Defaults.HostNoMmap = true
	if got := h.c.projectedHostMiB(p, split); got != 328+10987 {
		t.Fatalf("host_no_mmap: %d", got)
	}
	h.cfg.Defaults.HostNoMmap = false
	off := *p
	off.ExtraArgs = []string{"-lzm", "off"}
	if got := h.c.projectedHostMiB(&off, split); got != 328+10987 {
		t.Fatalf("-lzm off: %d", got)
	}
	if ls.calls != 0 {
		t.Fatalf("the GGUF was read %d times for split rows", ls.calls)
	}
	// a row without the split (text form, or written before it): the GGUF
	// tensor list says what is lazy
	text := needstore.ProjectionDoc{Host: needstore.ProjectionFigures{ModelMiB: 11260, ComputeMiB: 55, SelfMiB: 11315}}
	if got := h.c.projectedHostMiB(p, text); got != 11260-10987+1024+55 || ls.calls != 1 {
		t.Fatalf("text: %d (GGUF read %d times)", got, ls.calls)
	}
}

// A tool of a build before the JSON form refuses --fit-print json: the
// pass runs it once more with --fit-print on and says so; any other failure
// is not retried, and a failed retry is the run's outcome.
func TestProjectionTextFallback(t *testing.T) {
	ef := effProject{job: 3, argv: []string{"llama-fit-params", "-m", "x", "--fit-print", "json"}, env: []string{"A=1"}}
	refuse := &fitparams.RunError{Reason: "the tool failed (exit status 1)", Stderr: "unknown value for --fit-print: 'json'", Exited: true}
	pr := &fallbackProjector{answer: func(argv []string) (fitparams.Result, error) {
		if slices.Contains(argv, "json") {
			return fitparams.Result{Stderr: refuse.Stderr}, refuse
		}
		return fitparams.Result{Stdout: "CUDA0 1 2 3\nHost 0 0 0\n"}, nil
	}}
	res, _, err := passScheduler(pr).runProjection(context.Background(), nil, ef)
	if err != nil || !res.TextFallback || res.Stdout == "" || len(pr.calls) != 2 ||
		strings.Join(pr.calls[1], " ") != "llama-fit-params -m x --fit-print on" || !slices.Equal(pr.calls[0], ef.argv) {
		t.Fatalf("res %+v err %v calls %q", res, err, pr.calls)
	}
	// the text run fails too: its failure is the outcome
	textErr := &fitparams.RunError{Reason: "the tool failed (exit status 2)", Exited: true}
	pr = &fallbackProjector{answer: func(argv []string) (fitparams.Result, error) {
		if slices.Contains(argv, "json") {
			return fitparams.Result{}, refuse
		}
		return fitparams.Result{}, textErr
	}}
	if _, _, err := passScheduler(pr).runProjection(context.Background(), nil, ef); err != textErr || len(pr.calls) != 2 {
		t.Fatalf("err %v calls %d", err, len(pr.calls))
	}
	// not a refusal: a timeout, or a failure that printed on stdout
	for _, c := range []struct {
		res fitparams.Result
		err error
	}{
		{fitparams.Result{}, &fitparams.RunError{Reason: "no answer within 1m0s"}},
		{fitparams.Result{Stdout: "{"}, refuse},
	} {
		pr = &fallbackProjector{answer: func([]string) (fitparams.Result, error) { return c.res, c.err }}
		if res, _, err := passScheduler(pr).runProjection(context.Background(), nil, ef); err != c.err || res.TextFallback || len(pr.calls) != 1 {
			t.Fatalf("%v: retried (calls %d)", c.err, len(pr.calls))
		}
	}
	// a pass of the text form after the fallback stores the argv as run
	h := loopTight(t)
	h.request("loop")
	pef := h.lastProject()
	h.step(evProjected{job: pef.job, res: fitparams.Result{Stdout: h.loopPrint(pef), TextFallback: true}})
	for _, r := range h.c.proj.rows {
		if r.Doc.LazySplit || !slices.Contains(r.Doc.Argv, "on") || slices.Contains(r.Doc.Argv, "json") {
			t.Fatalf("doc %+v", r.Doc)
		}
	}
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d", len(h.c.proj.rows))
	}
}

type fallbackProjector struct {
	answer func(argv []string) (fitparams.Result, error)
	calls  [][]string
}

func (p *fallbackProjector) Project(_ context.Context, argv, _ []string) (fitparams.Result, error) {
	p.calls = append(p.calls, slices.Clone(argv))
	return p.answer(argv)
}

// The key names the text form, so a row made before the JSON form keeps
// its key; the argv run asks for json.
func TestProjectionKeyNamesTheTextForm(t *testing.T) {
	h := projHarness(t)
	p, pl := h.cfg.Profiles["loop"], h.forcedPlacement("loop")
	in, err := h.c.projectionInput(p, pl, projFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(in.argv, "json") || !slices.Contains(in.stored, "json") || !strings.Contains(string(in.keyDoc), `"--fit-print","on"`) ||
		strings.Contains(string(in.keyDoc), "json") {
		t.Fatalf("argv %q key %s", in.argv, in.keyDoc)
	}
}

// A build that prints the backends' scratch: each RPC worker is charged its
// self plus the flash-attention dequant buffer (4 KiB per cell when the
// model header cannot be read, + 1 MiB for split-k; the tool
// cannot see a remote backend's scratch) and the runtime as before.
func TestProjectionJSON_ScratchAndWorkerDequant(t *testing.T) {
	h := loopTight(t)
	h.request("loop")
	ef := h.lastProject()
	out := strings.Replace(h.loopJSON(ef), `"n_ctx":4096,`, `"n_ctx":16384,"type_k":"q8_0","type_v":"q8_0","flash_attn":"enabled",`, 1)
	out = strings.Replace(out, `"self":329}`, `"self":329,"scratch":40}`, 1)
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: out, Took: time.Second}})
	var row *projRow
	for _, r := range h.c.proj.rows {
		row = r
	}
	if row == nil || !row.Doc.ScratchKnown || row.Doc.NCtx != 16384 || !row.Doc.FlashAttn || row.Doc.Host.ScratchMiB != 40 {
		t.Fatalf("row %+v", row)
	}
	h.passStopSeen()
	ts := targets(h.lastLaunch())
	if ts["a"].ExpectMiB != 2946+65+600 || ts["b"].ExpectMiB != 11255+65+600 {
		t.Fatalf("expect_mib a %d b %d", ts["a"].ExpectMiB, ts["b"].ExpectMiB)
	}
}

// Without a quantized KV cache a worker has no dequant buffer.
func TestProjectionJSON_NoDequantForAFloatCache(t *testing.T) {
	h := loopTight(t)
	d := needstore.ProjectionDoc{NCtx: 65536, FlashAttn: true}
	if got := h.c.workerDequantMiB(h.c.profile("loop"), d); got != 0 {
		t.Fatalf("f16 cache: %d", got)
	}
	d.KVQuant = true
	if got := h.c.workerDequantMiB(h.c.profile("loop"), d); got != 257 {
		t.Fatalf("q8_0 cache: %d", got)
	}
}
