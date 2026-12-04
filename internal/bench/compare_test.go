package bench

import (
	"encoding/json"
	"strings"
	"testing"
)

// The comparison of two runs (CompareRuns, compare.go): a pure function of
// the two runs and their measurement rows. It aligns the rows on the
// benchmark use, the profile, the node count, the phase, the metric and the
// node, and gives plain numbers: no judgement of better or worse.

func cmpPhase(i int) *int { return &i }

// cmpM is one measurement row of a test run.
func cmpM(run, bench, variant, profile string, nodes int, phase *int, ptype, label, metric, node string, v float64) Measurement {
	unit := ""
	for _, d := range Metrics {
		if d.Name == metric {
			unit = d.Unit
		}
	}
	return Measurement{RunID: run, BenchmarkID: bench, Variant: variant, Profile: profile, NodeCount: nodes,
		Phase: phase, PhaseType: ptype, PhaseLabel: label, Metric: metric, Node: node, Value: v, Unit: unit}
}

func cmpRun(id string, number int, name string, started int64, env *Environment) *Run {
	return &Run{ID: id, Number: number, SuiteName: name, StartedAt: started, Env: env}
}

// cmpRuns calls CompareRuns and stops the test when it gives nothing.
func cmpRuns(t *testing.T, a, b *Run, ma, mb []Measurement) *RunComparison {
	t.Helper()
	c := CompareRuns(a, b, ma, mb)
	if c == nil {
		t.Fatal("CompareRuns gave nil")
	}
	return c
}

func cmpRowOf(t *testing.T, c *RunComparison, use, phase, metric, node string) CompareRow {
	t.Helper()
	for _, r := range c.Rows {
		if r.Use == use && r.Phase == phase && r.Metric == metric && r.Node == node {
			return r
		}
	}
	t.Fatalf("no row %s/%s/%s/%s in %+v", use, phase, metric, node, c.Rows)
	return CompareRow{}
}

func cmpVal(p *float64) string {
	if p == nil {
		return "nil"
	}
	b, _ := json.Marshal(*p)
	return string(b)
}

// Rows of the same use, phase, metric and node line up; repeats (several
// requests) are averaged; the difference is B minus A and the percentage is
// of A; a figure measured in one run only has the other side empty.
func TestCompareRunsAligns(t *testing.T) {
	a := cmpRun("ra", 12, "Nightly", 1000, nil)
	b := cmpRun("rb", 15, "Nightly", 2000, nil)
	ma := []Measurement{
		cmpM("ra", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 10),
		cmpM("ra", "lo", "", "alpha", 2, cmpPhase(1), "requests", "short", "decode_tps", "", 20),
		cmpM("ra", "lo", "", "alpha", 2, cmpPhase(1), "requests", "short", "decode_tps", "", 30),
		cmpM("ra", "lo", "", "alpha", 2, nil, "", "", "lowest_available_mib", "n1", 500),
		cmpM("ra", "lo", "", "alpha", 2, nil, "", "", "lowest_available_mib", "n2", 800),
		cmpM("ra", "lo", "", "alpha", 2, cmpPhase(2), "unload", "", "unload_s", "", 0),
	}
	mb := []Measurement{
		cmpM("rb", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 12),
		cmpM("rb", "lo", "", "alpha", 2, cmpPhase(1), "requests", "short", "decode_tps", "", 15),
		cmpM("rb", "lo", "", "alpha", 2, nil, "", "", "lowest_available_mib", "n1", 400),
		cmpM("rb", "lo", "", "alpha", 2, cmpPhase(2), "unload", "", "unload_s", "", 1),
		cmpM("rb", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_mb_s", "", 300),
	}
	c := cmpRuns(t, a, b, ma, mb)
	if c.A.ID != "ra" || c.A.Number != 12 || c.A.Name != "Nightly" || c.A.StartedAt != 1000 || c.B.ID != "rb" || c.B.Number != 15 {
		t.Fatalf("sides: %+v %+v", c.A, c.B)
	}

	r := cmpRowOf(t, c, "lo", "load", "load_s", "")
	if cmpVal(r.A) != "10" || cmpVal(r.B) != "12" || cmpVal(r.Diff) != "2" || cmpVal(r.Pct) != "20" ||
		r.Unit != "s" || r.BenchmarkID != "lo" || r.Profile != "alpha" || r.NodeCount != 2 || r.NA != 1 || r.NB != 1 {
		t.Fatalf("load_s: %+v a=%s b=%s diff=%s pct=%s", r, cmpVal(r.A), cmpVal(r.B), cmpVal(r.Diff), cmpVal(r.Pct))
	}
	r = cmpRowOf(t, c, "lo", "short", "decode_tps", "")
	if cmpVal(r.A) != "25" || cmpVal(r.B) != "15" || cmpVal(r.Diff) != "-10" || cmpVal(r.Pct) != "-40" || r.NA != 2 || r.NB != 1 || r.Unit != "tok/s" {
		t.Fatalf("decode_tps (a phase label names the phase; repeats are averaged): %+v a=%s b=%s diff=%s pct=%s", r, cmpVal(r.A), cmpVal(r.B), cmpVal(r.Diff), cmpVal(r.Pct))
	}
	r = cmpRowOf(t, c, "lo", "step", "lowest_available_mib", "n1")
	if cmpVal(r.A) != "500" || cmpVal(r.B) != "400" || cmpVal(r.Diff) != "-100" || cmpVal(r.Pct) != "-20" {
		t.Fatalf("per node (a step-level figure has the phase \"step\"): %+v", r)
	}
	r = cmpRowOf(t, c, "lo", "step", "lowest_available_mib", "n2")
	if cmpVal(r.A) != "800" || r.B != nil || r.Diff != nil || r.Pct != nil || r.NA != 1 || r.NB != 0 {
		t.Fatalf("measured in A only: %+v", r)
	}
	r = cmpRowOf(t, c, "lo", "load", "load_mb_s", "")
	if r.A != nil || cmpVal(r.B) != "300" || r.Diff != nil || r.Pct != nil || r.Unit != "MB/s" {
		t.Fatalf("measured in B only: %+v", r)
	}
	r = cmpRowOf(t, c, "lo", "unload", "unload_s", "")
	if cmpVal(r.A) != "0" || cmpVal(r.B) != "1" || cmpVal(r.Diff) != "1" || r.Pct != nil {
		t.Fatalf("A is zero: a difference but no percentage: %+v", r)
	}
	if len(c.Rows) != 6 {
		t.Fatalf("want 6 rows, got %d: %+v", len(c.Rows), c.Rows)
	}

	// Order: use, profile, node count, then the phase in run order (the
	// step-level figures, phase index -1, first), then the metric in the
	// order of Metrics, then the node.
	var got []string
	for _, r := range c.Rows {
		got = append(got, r.Phase+"/"+r.Metric+"/"+r.Node)
	}
	want := "step/lowest_available_mib/n1,step/lowest_available_mib/n2,load/load_s/,load/load_mb_s/,short/decode_tps/,unload/unload_s/"
	if strings.Join(got, ",") != want {
		t.Fatalf("order:\n got %s\nwant %s", strings.Join(got, ","), want)
	}
}

// A use is a benchmark, or the use of a recipe (its variant, the expanded
// id). Uses in one run only are listed apart and have no rows; the same
// benchmark on another node count or profile is another use.
func TestCompareRunsOnlyInOne(t *testing.T) {
	a := cmpRun("ra", 1, "G", 1, nil)
	b := cmpRun("rb", 2, "G", 2, nil)
	ma := []Measurement{
		cmpM("ra", "rec", "rec-ctx8k", "alpha", 1, cmpPhase(0), "load", "", "load_s", "", 5),
		cmpM("ra", "rec", "rec-ctx16k", "alpha", 1, cmpPhase(0), "load", "", "load_s", "", 6),
		cmpM("ra", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 9),
	}
	mb := []Measurement{
		cmpM("rb", "rec", "rec-ctx8k", "alpha", 1, cmpPhase(0), "load", "", "load_s", "", 4),
		cmpM("rb", "lo", "", "alpha", 3, cmpPhase(0), "load", "", "load_s", "", 7),
		cmpM("rb", "solo", "", "beta", 1, cmpPhase(0), "load", "", "load_s", "", 3),
	}
	c := cmpRuns(t, a, b, ma, mb)
	if len(c.Rows) != 1 {
		t.Fatalf("want only the shared use's row, got %+v", c.Rows)
	}
	r := c.Rows[0]
	if r.Use != "rec-ctx8k" || r.BenchmarkID != "rec" || cmpVal(r.A) != "5" || cmpVal(r.B) != "4" {
		t.Fatalf("recipe use: %+v", r)
	}
	uses := func(us []CompareUse) string {
		var s []string
		for _, u := range us {
			s = append(s, u.Use+"|"+u.BenchmarkID+"|"+u.Profile+"|"+string(rune('0'+u.NodeCount)))
		}
		return strings.Join(s, ",")
	}
	if got := uses(c.OnlyA); got != "lo|lo|alpha|2,rec-ctx16k|rec|alpha|1" {
		t.Fatalf("only_a (sorted by use, profile, node count): %s", got)
	}
	if got := uses(c.OnlyB); got != "lo|lo|alpha|3,solo|solo|beta|1" {
		t.Fatalf("only_b: %s", got)
	}

	// No rows at all: empty lists, never null in JSON.
	e := cmpRuns(t, a, b, nil, nil)
	j, _ := json.Marshal(e)
	for _, k := range []string{`"rows":[]`, `"only_a":[]`, `"only_b":[]`, `"env":[`} {
		if !strings.Contains(string(j), k) {
			t.Fatalf("empty comparison wants %s: %s", k, j)
		}
	}
}

// The environment: one row per fact, the same order every time; a worker
// in one run only has an empty value on the other side.
func TestCompareRunsEnvironment(t *testing.T) {
	ea := &Environment{SchedulerVersion: "v1", ConfigRevision: "7", LlamaBinary: "b100",
		Workers: []WorkerEnv{{Node: "n2", RPCServerVersion: "r1"}, {Node: "n1", RPCServerVersion: "r1"}}}
	eb := &Environment{SchedulerVersion: "v2", ConfigRevision: "7", LlamaBinary: "b100",
		Workers: []WorkerEnv{{Node: "n1", RPCServerVersion: "r2"}, {Node: "n3", RPCServerVersion: "r2"}}}
	c := cmpRuns(t, cmpRun("ra", 1, "G", 1, ea), cmpRun("rb", 2, "G", 2, eb), nil, nil)
	var got []string
	for _, e := range c.Env {
		got = append(got, e.Key+"="+e.A+"|"+e.B)
	}
	want := []string{
		"scheduler_version=v1|v2",
		"config_revision=7|7",
		"llama_binary=b100|b100",
		"workers=n1, n2|n1, n3",
		"rpc_server_version n1=r1|r2",
		"rpc_server_version n2=r1|",
		"rpc_server_version n3=|r2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("env:\n got %s\nwant %s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c.A.Env != ea || c.B.Env != eb {
		t.Fatal("the sides carry the runs' environments")
	}

	// A run without an environment (stored before it was recorded): the
	// three fixed rows with an empty side, no worker rows of its own.
	c = cmpRuns(t, cmpRun("ra", 1, "G", 1, nil), cmpRun("rb", 2, "G", 2, &Environment{SchedulerVersion: "v2"}), nil, nil)
	got = nil
	for _, e := range c.Env {
		got = append(got, e.Key+"="+e.A+"|"+e.B)
	}
	if strings.Join(got, ",") != "scheduler_version=|v2,config_revision=|,llama_binary=|,workers=|" {
		t.Fatalf("no env: %v", got)
	}
}

// The JSON shape the API and the page read.
func TestCompareRunsJSON(t *testing.T) {
	a := cmpRun("ra", 12, "Nightly", 1000, &Environment{SchedulerVersion: "v1"})
	b := cmpRun("rb", 15, "Nightly", 2000, &Environment{SchedulerVersion: "v1"})
	c := cmpRuns(t, a, b,
		[]Measurement{cmpM("ra", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 10), cmpM("ra", "x", "", "alpha", 1, nil, "", "", "lowest_available_mib", "n1", 1)},
		[]Measurement{cmpM("rb", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 12)})
	j, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(j, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"a", "b", "env", "rows", "only_a", "only_b"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing %q: %s", k, j)
		}
	}
	side := m["a"].(map[string]any)
	for _, k := range []string{"id", "number", "started_at", "name", "env"} {
		if _, ok := side[k]; !ok {
			t.Fatalf("side missing %q: %s", k, j)
		}
	}
	env := m["env"].([]any)[0].(map[string]any)
	if env["key"] != "scheduler_version" || env["a"] != "v1" || env["b"] != "v1" {
		t.Fatalf("env row: %v", env)
	}
	row := m["rows"].([]any)[0].(map[string]any)
	for k, v := range map[string]any{"use": "lo", "benchmark_id": "lo", "profile": "alpha", "node_count": 2.0, "phase": "load",
		"phase_idx": 0.0, "metric": "load_s", "unit": "s", "a": 10.0, "b": 12.0, "diff": 2.0, "pct": 20.0, "n_a": 1.0, "n_b": 1.0} {
		if row[k] != v {
			t.Fatalf("row %q = %v, want %v: %s", k, row[k], v, j)
		}
	}
	if _, ok := row["node"]; ok {
		t.Fatalf("node is left out when the figure is not per node: %s", j)
	}
	only := m["only_a"].([]any)[0].(map[string]any)
	if only["use"] != "x" || only["benchmark_id"] != "x" || only["profile"] != "alpha" || only["node_count"] != 1.0 {
		t.Fatalf("only_a: %v", only)
	}
	// A missing side is null, not 0.
	c = cmpRuns(t, a, b, []Measurement{cmpM("ra", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "load_s", "", 10)},
		[]Measurement{cmpM("rb", "lo", "", "alpha", 2, cmpPhase(0), "load", "", "unload_s", "", 1)})
	j, _ = json.Marshal(c)
	if !strings.Contains(string(j), `"b":null`) || !strings.Contains(string(j), `"a":null`) || !strings.Contains(string(j), `"diff":null`) || !strings.Contains(string(j), `"pct":null`) {
		t.Fatalf("missing sides must be null: %s", j)
	}
}
