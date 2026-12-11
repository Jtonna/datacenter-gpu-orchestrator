package fitparams

import (
	"strings"
	"testing"
)

// qwen4 is the JSON form of a real run (Qwen4 35B-A3B on one CUDA device,
// the host reading its per-layer token table lazily), the description and
// build filled in. The model file is 22725 + 11260 = 33985 MiB.
const qwen4 = `{"schema":"potluck-fit/1","build":{"commit":"602c4ba02","number":7001},"unit":"MiB",` +
	`"n_ctx":131072,"n_ctx_train":262144,"n_batch":2048,"n_ubatch":512,"n_seq_max":1,"type_k":"q8_0","type_v":"q8_0","flash_attn":"enabled",` +
	`"devices":[{"index":0,"name":"CUDA0","description":"NVIDIA GeForce RTX 5060 Ti","kind":"gpu","backend":"CUDA","model":22725,"context":1769,"compute":572,"output":0,"self":25064}],` +
	`"host":{"name":"Host","model":11260,"model_resident":273,"model_mapped_lazy":10987,"context":0,"compute":55,"output":1,"self":328}}`

const qwen4Bytes = 33985 * mib

func TestParseJSONSample(t *testing.T) {
	p, err := Parse(qwen4+"\n", []string{"CUDA0"}, qwen4Bytes)
	if err != nil {
		t.Fatal(err)
	}
	want := Device{Name: "CUDA0", Kind: "gpu", Backend: "CUDA", Figures: Figures{ModelMiB: 22725, ContextMiB: 1769, ComputeMiB: 572, SelfMiB: 25064}}
	if len(p.Devices) != 1 || p.Devices[0] != want {
		t.Fatalf("devices %+v", p.Devices)
	}
	wantHost := Host{Figures: Figures{ModelMiB: 11260, ComputeMiB: 55, OutputMiB: 1, SelfMiB: 328}, ResidentMiB: 273, LazyMiB: 10987}
	if p.Host != wantHost || !p.LazySplit || p.Build != "602c4ba02" || p.ModelMiB() != 33985 {
		t.Fatalf("host %+v split %v build %q model %d", p.Host, p.LazySplit, p.Build, p.ModelMiB())
	}
	if !strings.HasPrefix(string(p.Raw), `{"schema":"potluck-fit/1"`) || strings.Contains(string(p.Raw), "\n") {
		t.Fatalf("raw %q", p.Raw)
	}
}

// White space around the object is fine; an RPC device's endpoint suffix
// is compared without it, as in the text form.
func TestParseJSONSpaceAndEndpointSuffix(t *testing.T) {
	out := "\n  " + strings.Replace(qwen4, `"name":"CUDA0"`, `"name":"RPC0[192.0.2.2:50052]"`, 1) + "  \n"
	if _, err := Parse(out, []string{"RPC0"}, qwen4Bytes); err != nil {
		t.Fatal(err)
	}
}

// Each figure is rounded up on its own: self and the host's model may be
// off their parts' sums by one MiB per part, no more.
func TestParseJSONCeilTolerance(t *testing.T) {
	for _, c := range []struct {
		name, from, to string
		ok             bool
	}{
		{"device self 4 under", `"self":25064`, `"self":25062`, true}, // parts 25066
		{"device self 4 over", `"self":25064`, `"self":25070`, true},
		{"device self 5 under", `"self":25064`, `"self":25061`, false},
		{"device self 5 over", `"self":25064`, `"self":25071`, false},
		{"host self 4 over", `"self":328`, `"self":333`, true}, // parts 329
		{"host self 5 over", `"self":328`, `"self":334`, false},
		{"host self 5 under", `"self":328`, `"self":324`, false},
		{"host model 2 over", `"model":11260`, `"model":11262`, true},
		{"host model 3 over", `"model":11260`, `"model":11263`, false},
		{"host model 2 under", `"model":11260`, `"model":11258`, true},
		{"host model 3 under", `"model":11260`, `"model":11257`, false},
	} {
		_, err := Parse(strings.Replace(qwen4, c.from, c.to, 1), []string{"CUDA0"}, qwen4Bytes)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// Fields this build does not know, a draft model's figures among them, are
// read past and kept; a draft's figures are stored and its self must be in
// the entry's.
func TestParseJSONUnknownFieldsAndDraft(t *testing.T) {
	out := strings.Replace(qwen4, `"unit":"MiB"`, `"unit":"MiB","future":{"x":[1,2]},"note":"hi"`, 1)
	out = strings.Replace(out, `"output":0,"self":25064}`, `"output":0,"self":25564,"draft":{"model":400,"context":60,"compute":40,"output":0,"self":500},"extra":7}`, 1)
	out = strings.Replace(out, `"output":1,"self":328}`, `"output":1,"self":348,"draft":{"model":10,"context":5,"compute":5,"output":0,"self":20}}`, 1)
	p, err := Parse(out, []string{"CUDA0"}, qwen4Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if d := p.Devices[0].Draft; d == nil || *d != (Draft{ModelMiB: 400, ContextMiB: 60, ComputeMiB: 40, SelfMiB: 500}) || p.Devices[0].SelfMiB != 25564 {
		t.Fatalf("device draft %+v", p.Devices[0])
	}
	if d := p.Host.Draft; d == nil || d.SelfMiB != 20 || p.Host.SelfMiB != 348 {
		t.Fatalf("host draft %+v", p.Host)
	}
	if !strings.Contains(string(p.Raw), `"future":{"x":[1,2]}`) || !strings.Contains(string(p.Raw), `"extra":7`) {
		t.Fatalf("unknown fields not kept: %s", p.Raw)
	}
	// a draft left out of the entry's self
	bad := strings.Replace(out, `"self":25564`, `"self":25064`, 1)
	if _, err := Parse(bad, []string{"CUDA0"}, qwen4Bytes); err == nil || !strings.Contains(err.Error(), "not the sum of its parts") {
		t.Fatalf("err %v", err)
	}
	// a draft whose self is not its parts'
	bad = strings.Replace(out, `"compute":40,"output":0,"self":500`, `"compute":40,"output":0,"self":600`, 1)
	if _, err := Parse(bad, []string{"CUDA0"}, qwen4Bytes); err == nil || !strings.Contains(err.Error(), "draft") {
		t.Fatalf("err %v", err)
	}
}

func TestParseJSONRejects(t *testing.T) {
	two := strings.Replace(qwen4, `"self":25064}]`, `"self":25064},{"index":1,"name":"CUDA1","kind":"gpu","backend":"CUDA","model":0,"context":0,"compute":0,"output":0,"self":0}]`, 1)
	for _, c := range []struct {
		name, out string
		devs      []string
		want      string
	}{
		{"not JSON", `{"schema":`, nil, "cannot be read"},
		{"two objects", qwen4 + "\n" + qwen4, nil, "more than one object"},
		{"trailing text", qwen4 + "\nHost 1 2 3", nil, "more than one object"},
		{"no schema", strings.Replace(qwen4, `"schema":"potluck-fit/1",`, "", 1), nil, "no schema"},
		{"other schema", strings.Replace(qwen4, `potluck-fit/1`, `potluck-fit/2`, 1), nil, `schema "potluck-fit/2"`},
		{"unit", strings.Replace(qwen4, `"unit":"MiB"`, `"unit":"MB"`, 1), nil, "unit is not MiB"},
		{"no unit", strings.Replace(qwen4, `"unit":"MiB",`, ``, 1), nil, "unit is not MiB"},
		{"no build", strings.Replace(qwen4, `"build":{"commit":"602c4ba02","number":7001},`, ``, 1), nil, "no build commit"},
		{"bad commit", strings.Replace(qwen4, `602c4ba02`, `unknown`, 1), nil, "no build commit"},
		{"no devices", strings.Replace(qwen4, `"devices"`, `"devs"`, 1), nil, "no devices"},
		{"no host", strings.Replace(qwen4, `"host"`, `"hosts"`, 1), nil, "no Host"},
		{"host misnamed", strings.Replace(qwen4, `"name":"Host"`, `"name":"CPU"`, 1), nil, "not Host"},
		{"too few devices", qwen4, []string{"CUDA0", "CUDA1"}, "expected 2 device lines"},
		{"too many devices", two, []string{"CUDA0"}, "expected 1 device lines"},
		{"wrong name", qwen4, []string{"RPC0"}, "device line 1 is CUDA0, expected RPC0"},
		{"wrong order", strings.Replace(strings.Replace(two, `"name":"CUDA0"`, `"name":"X"`, 1), `"name":"CUDA1"`, `"name":"CUDA0"`, 1), []string{"CUDA0", "CUDA1"}, "device line 1 is X"},
		{"bad index", strings.Replace(qwen4, `"index":0`, `"index":1`, 1), nil, "index is not 0"},
		{"no name", strings.Replace(qwen4, `"name":"CUDA0",`, ``, 1), nil, "no name"},
		{"missing figure", strings.Replace(qwen4, `"compute":572,`, ``, 1), nil, "no compute figure"},
		{"missing output", strings.Replace(qwen4, `"output":0,`, ``, 1), nil, "no output figure"},
		{"missing resident", strings.Replace(qwen4, `"model_resident":273,`, ``, 1), nil, "no model_resident figure"},
		{"missing lazy", strings.Replace(qwen4, `"model_mapped_lazy":10987,`, ``, 1), nil, "no model_mapped_lazy figure"},
		{"negative", strings.Replace(qwen4, `"context":0,`, `"context":-1,`, 1), nil, "context -1 is not a whole number"},
		{"too large", strings.Replace(qwen4, `"output":0,"self":25064`, `"output":1048577,"self":1073641`, 1), nil, "output 1048577 is not a whole number"},
		{"fraction", strings.Replace(qwen4, `"compute":572`, `"compute":572.5`, 1), nil, "cannot be read"},
		{"string figure", strings.Replace(qwen4, `"compute":572`, `"compute":"572"`, 1), nil, "cannot be read"},
		{"host model not resident + lazy", strings.Replace(qwen4, `"model_mapped_lazy":10987`, `"model_mapped_lazy":9987`, 1), nil, "is not model_resident"},
		{"model sum too low", strings.Replace(strings.Replace(qwen4, `"model":22725`, `"model":12725`, 1), `"self":25064`, `"self":15064`, 1), nil, "sum to 23985 MiB but the model file is 33985 MiB"},
	} {
		devs := c.devs
		if devs == nil {
			devs = []string{"CUDA0"}
		}
		_, err := Parse(c.out, devs, qwen4Bytes)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := Parse(qwen4, []string{"CUDA0"}, 0); err == nil {
		t.Error("accepted a run without the file size")
	}
}

func TestSameBuild(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"602c4ba02", "602c4ba", true},
		{"602c4ba", "602c4ba02", true},
		{"602C4BA02", "602c4ba02", true},
		{"602c4ba02", "602c4ba03", false},
		{"", "602c4ba", false},
		{"602c4ba", "", false},
	} {
		if got := SameBuild(c.a, c.b); got != c.want {
			t.Errorf("SameBuild(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestTextArgv(t *testing.T) {
	got, ok := TextArgv([]string{"fit", "--model", "m", "--fit-print", "json"})
	if !ok || strings.Join(got, " ") != "fit --model m --fit-print on" {
		t.Fatalf("%q %v", got, ok)
	}
	got, ok = TextArgv([]string{"fit", "-fitp=json"})
	if !ok || got[1] != "-fitp=on" {
		t.Fatalf("%q %v", got, ok)
	}
	if _, ok := TextArgv([]string{"fit", "--fit-print", "on"}); ok {
		t.Fatal("text argv asks for json")
	}
}

// A build with fork change 13 prints scratch per row and draft: read apart
// from self; n_ctx and flash attention are kept.
func TestParseJSONScratch(t *testing.T) {
	out := strings.Replace(qwen4, `"output":0,"self":25064}`, `"output":0,"scratch":97,"draft":{"model":0,"context":0,"compute":0,"output":0,"scratch":12,"self":0},"self":25064}`, 1)
	p, err := Parse(out, []string{"CUDA0"}, qwen4Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !p.ScratchKnown || p.NCtx != 131072 || !p.FlashAttn || p.Devices[0].ScratchMiB != 97 || p.Devices[0].Draft.ScratchMiB != 12 {
		t.Fatalf("%+v %+v", p, p.Devices[0])
	}
	q, err := Parse(qwen4, []string{"CUDA0"}, qwen4Bytes)
	if err != nil || q.ScratchKnown {
		t.Fatalf("no scratch: known %v err %v", q.ScratchKnown, err)
	}
}

func TestParseJSONKVQuant(t *testing.T) {
	p, err := Parse(qwen4, []string{"CUDA0"}, qwen4Bytes)
	if err != nil || !p.KVQuant {
		t.Fatalf("q8_0: %v %v", p.KVQuant, err)
	}
	q, err := Parse(strings.ReplaceAll(qwen4, `"q8_0"`, `"f16"`), []string{"CUDA0"}, qwen4Bytes)
	if err != nil || q.KVQuant {
		t.Fatalf("f16: %v %v", q.KVQuant, err)
	}
}
