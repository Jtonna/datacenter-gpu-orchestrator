package api

import (
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/access"
)

// GET /api/bench/compare?a=<run>&b=<run>: two runs side by side
// (bench.CompareRuns). A run is named by its id or its number, as in
// GET /api/bench/runs/{id}.

// benchCompareRuns runs the one-benchmark "lo" twice and gives the two run ids.
func benchCompareRuns(t *testing.T, e *env) (string, string) {
	t.Helper()
	if st, b, _ := e.do("POST", "/api/bench/benchmarks", `{"id":"lo","name":"Load only","profile":"alpha","phases":[{"type":"load"},{"type":"unload"}]}`); st != 201 {
		t.Fatalf("%d %s", st, b)
	}
	var ids []string
	for i := 0; i < 2; i++ {
		st, b, _ := e.do("POST", "/api/bench/benchmarks/lo/run", `{"only_when_idle":false}`)
		if st != 202 {
			t.Fatalf("run: %d %s", st, b)
		}
		id := jsonOf(t, b)["id"].(string)
		eventually(t, "run completed", func() bool {
			_, b, _ := e.do("GET", "/api/bench/runs/"+id, "")
			return jsonOf(t, b)["state"] == "completed"
		})
		ids = append(ids, id)
	}
	return ids[0], ids[1]
}

// Refused before any run is read: a side missing, or the same reference twice.
func TestBenchCompareAPIRefused(t *testing.T) {
	e := benchEnv(t)
	for _, c := range []struct {
		path string
		want int
	}{
		{"/api/bench/compare", 400},
		{"/api/bench/compare?a=1", 400},
		{"/api/bench/compare?b=1", 400},
		{"/api/bench/compare?a=&b=1", 400},
		{"/api/bench/compare?a=3&b=3", 400},
		{"/api/bench/compare?a=nope&b=other", 404},
		{"/api/bench/compare?a=7&b=8", 404},
	} {
		if st, b, _ := e.do("GET", c.path, ""); st != c.want {
			t.Errorf("%s: %d %s, want %d", c.path, st, b, c.want)
		}
	}
	// Off when the benchmark feature is off, like the other bench routes.
	off := newEnv(t, chatOK)
	if st, b, _ := off.do("GET", "/api/bench/compare?a=1&b=2", ""); st != 503 {
		t.Errorf("feature off: %d %s, want 503", st, b)
	}
}

// Two real runs: by number and by id the same answer; one run named twice
// (its id and its number) is refused; one unknown side is 404.
func TestBenchCompareAPIShape(t *testing.T) {
	e := benchEnv(t)
	ida, idb := benchCompareRuns(t, e)

	st, b, _ := e.do("GET", "/api/bench/compare?a=1&b=2", "")
	if st != 200 {
		t.Fatalf("by number: %d %s", st, b)
	}
	m := jsonOf(t, b)
	a, bb := m["a"].(map[string]any), m["b"].(map[string]any)
	if a["id"] != ida || a["number"] != 1.0 || a["name"] != "Load only" || bb["id"] != idb || bb["number"] != 2.0 {
		t.Fatalf("sides: %s", b)
	}
	if _, ok := a["env"]; !ok {
		t.Fatalf("side without env: %s", b)
	}
	if env, _ := m["env"].([]any); len(env) < 4 || env[0].(map[string]any)["key"] != "scheduler_version" {
		t.Fatalf("env rows: %s", b)
	}
	rows, _ := m["rows"].([]any)
	var load map[string]any
	for _, r := range rows {
		r := r.(map[string]any)
		if r["metric"] == "load_s" {
			load = r
		}
	}
	if load == nil || load["use"] != "lo" || load["benchmark_id"] != "lo" || load["profile"] != "alpha" || load["phase"] != "load" ||
		load["unit"] != "s" || load["a"] == nil || load["b"] == nil || load["diff"] == nil {
		t.Fatalf("load_s row: %v in %s", load, b)
	}
	if oa, _ := m["only_a"].([]any); oa == nil || len(oa) != 0 {
		t.Fatalf("only_a must be an empty list: %s", b)
	}
	if ob, _ := m["only_b"].([]any); ob == nil || len(ob) != 0 {
		t.Fatalf("only_b must be an empty list: %s", b)
	}

	// by id: the same rows
	st, b2, _ := e.do("GET", "/api/bench/compare?a="+ida+"&b="+idb, "")
	if st != 200 || len(jsonOf(t, b2)["rows"].([]any)) != len(rows) {
		t.Fatalf("by id: %d %s", st, b2)
	}
	// the other way round: the sides swap
	st, b3, _ := e.do("GET", "/api/bench/compare?a=2&b=1", "")
	if st != 200 || jsonOf(t, b3)["a"].(map[string]any)["id"] != idb {
		t.Fatalf("swapped: %d %s", st, b3)
	}

	for _, c := range []struct {
		path string
		want int
	}{
		{"/api/bench/compare?a=" + ida + "&b=1", 400}, // the same run, once by id and once by number
		{"/api/bench/compare?a=1&b=9", 404},
		{"/api/bench/compare?a=nope&b=2", 404},
	} {
		if st, b, _ := e.do("GET", c.path, ""); st != c.want {
			t.Errorf("%s: %d %s, want %d", c.path, st, b, c.want)
		}
	}
}

// A read like the other bench reads: the permission observe, in the one
// table (routeScopes) that the runbook's access table is written from.
func TestBenchCompareAPIScope(t *testing.T) {
	if sc, ok := routeScopes["GET /api/bench/compare"]; !ok || sc != access.Observe {
		t.Fatalf("routeScopes[GET /api/bench/compare] = %v, %v; want observe", sc, ok)
	}
}
