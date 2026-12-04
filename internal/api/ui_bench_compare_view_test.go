package api

import "testing"

// Two benchmark runs side by side (#/benchmarks/runs/compare/<a>/<b>,
// views/bench/compare.js): GET /api/bench/compare?a=&b= drawn as the
// environment (table.cmp-tbl, same or differs, as the profiles' "Compare
// with…"), one card per benchmark use (each figure in run A, run B and the
// difference, the percentage in grey: plain numbers, no judgement) and the
// uses that are only in one run. A load time is never shown without its
// zone count: each use's card says it.

// benchCompareAnswer is GET /api/bench/compare?a=46&b=45 in the server's shape.
func benchCompareAnswer() map[string]any {
	row := func(use, bench, profile string, nodes int, phase string, pidx int, metric, node, unit string, a, b, diff, pct any) map[string]any {
		r := map[string]any{"use": use, "benchmark_id": bench, "profile": profile, "node_count": nodes, "phase": phase, "phase_idx": pidx,
			"metric": metric, "unit": unit, "a": a, "b": b, "diff": diff, "pct": pct, "n_a": 1, "n_b": 1}
		if node != "" {
			r["node"] = node
		}
		return r
	}
	return map[string]any{
		"a": map[string]any{"id": "run-46", "number": 46, "started_at": 1764000000000, "name": "All models: load and response", "env": map[string]any{"scheduler_version": "0.1.9"}},
		"b": map[string]any{"id": "run-45", "number": 45, "started_at": 1763900000000, "name": "All models: coding", "env": map[string]any{"scheduler_version": "0.1.8"}},
		"env": []any{
			map[string]any{"key": "scheduler_version", "a": "0.1.9", "b": "0.1.8"},
			map[string]any{"key": "config_revision", "a": "990", "b": "990"},
			map[string]any{"key": "llama_binary", "a": "b100", "b": "b100"},
			map[string]any{"key": "workers", "a": "zone-1, zone-2", "b": "zone-1, zone-2"},
			map[string]any{"key": "rpc_server_version zone-2", "a": "r1", "b": ""},
		},
		"rows": []any{
			row("cold-load-gemma", "cold-load", "gemma-4-12b", 1, "load", 0, "load_s", "", "s", 40.0, 44.0, 4.0, 10.0),
			row("cold-response-repeat-qwen", "cold-response-repeat", "qwen3.5-4b", 2, "step", -1, "lowest_available_mib", "zone-1", "MiB", 2048.0, nil, nil, nil),
			row("cold-response-repeat-qwen", "cold-response-repeat", "qwen3.5-4b", 2, "load", 0, "load_s", "", "s", 26.8, 24.1, -2.7, -10.07),
			row("cold-response-repeat-qwen", "cold-response-repeat", "qwen3.5-4b", 2, "requests", 1, "decode_tps", "", "tok/s", 96.2, 98.0, 1.8, 1.87),
			row("cold-response-repeat-qwen", "cold-response-repeat", "qwen3.5-4b", 2, "context_fill", 2, "ttft_ms", "", "ms", nil, 950.0, nil, nil),
		},
		"only_a": []any{map[string]any{"use": "fill-context", "benchmark_id": "fill-context", "profile": "gemma-4-12b", "node_count": 2}},
		"only_b": []any{map[string]any{"use": "cold-load-qwen", "benchmark_id": "cold-load", "profile": "qwen3.5-4b", "node_count": 1}},
	}
}

func benchCompareFetch(t *testing.T) map[string]any {
	t.Helper()
	f := benchBoards(t)
	f["/api/bench/compare"] = map[string]any{"$match": []any{
		[]any{`a=46&b=45`, benchCompareAnswer()},
		[]any{`a=run-46&b=run-20261203T054011-42db88`, benchCompareAnswer()},
		[]any{`a=46&b=99`, map[string]any{"$status": 404, "$body": map[string]any{"error": map[string]any{"message": "not found"}}}},
		[]any{`a=46&b=46`, map[string]any{"$status": 400, "$body": map[string]any{"error": map[string]any{"message": "a and b must name two different runs"}}}},
		[]any{`a=46&b=44`, map[string]any{"a": map[string]any{"id": "run-46", "number": 46}, "b": map[string]any{"id": "run-44", "number": 44},
			"env": []any{map[string]any{"key": "scheduler_version", "a": "0.1.9", "b": "0.1.9"}}, "rows": []any{}, "only_a": []any{}, "only_b": []any{}}},
	}}
	return f
}

// The page: its head and way back, the environment, a card per use in
// the answer's order, the figures with their units, the one-sided figures,
// and the uses in one run only.
func TestBenchCompareViewPage(t *testing.T) {
	f := benchCompareFetch(t)
	st := f["/api/status"]
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "compare: run 46 and run 45", "route": "#/benchmarks/runs/compare/46/45", "status": st, "width": 1536,
			"fetchedQuery": []string{`^GET /api/bench/compare\?a=46&b=45$`},
			"expect": []string{"Run 46 and run 45", "Environment", "2 facts differ", "Release", "0.1.9", "0.1.8", "Config revision", "Workers", "rpc-server on zone-2",
				"cold-response-repeat-qwen", "qwen3.5-4b · 2 zones", "cold-load-gemma", "gemma-4-12b · 1 zone",
				"Load · Load time", "26.8 s", "24.1 s", "−2.7 s", "−10%",
				"Requests · Generation", "96.2 tok/s", "98.0 tok/s", "+1.8 tok/s", "+1.9%",
				"Whole step · Lowest free memory", "on zone-1", "2.0 GB", "not measured",
				"Context fill · First token", "950 ms",
				"40.0 s", "44.0 s", "+4.0 s", "+10%",
				"Only in one run", "fill-context · gemma-4-12b · 2 zones · only in run 46", "cold-load-qwen · qwen3.5-4b · 1 zone · only in run 45",
				"not recorded"},
			"order": []string{"Environment", "cold-load-gemma", "cold-response-repeat-qwen", "Whole step · Lowest free memory", "Load · Load time", "Requests · Generation", "Context fill · First token", "Only in one run"},
			"has": []string{"a.back[href='#/benchmarks/runs']", "div.page-head h1",
				"table.cmp-tbl[data-compare=env] tr[data-key=scheduler_version][data-diff=diff]", "table.cmp-tbl[data-compare=env] tr[data-key=config_revision][data-diff=same]",
				"section.card[data-use=cold-response-repeat-qwen] table.cmp-tbl tr[data-metric=load_s][data-phase=load]",
				"section.card[data-use=cold-response-repeat-qwen] tr[data-metric=lowest_available_mib][data-node=zone-1]",
				"section.card[data-use=cold-load-gemma] tr[data-metric=load_s]",
				"table[data-compare=use] td[data-side=a][data-who]", "table[data-compare=use] td[data-side=b][data-who]", "table[data-compare=use] td[data-side=diff][data-who=Difference]",
				"div.bl[data-only=a][data-use=fill-context]", "div.bl[data-only=b][data-use=cold-load-qwen]",
				// the count of differing facts sits in the card's head, in line with the rows
				"section.card[aria-label=Environment] div.ch span[data-diff-count='2']",
				"table.cmp-tbl[data-compare=env] td span.mut"},
			"count": map[string]any{"section.card[data-use]": 2, "section.card[data-use=cold-response-repeat-qwen] tbody tr": 4, "div.bl[data-only]": 2},
			// plain numbers: no better or worse colour, no metric key in the text, no run panel beside it
			"none":        []string{".ok-t", ".warn-t", ".err-t", ".b-aside"},
			"notOnPageRe": []string{`[a-z]{3,}_[a-z]{3,}`, `\bnull\b`, `\d (zone|zones)only`, `\bzones?only`},
			"notOnPage":   []string{"[object"},
			"pageNone":    []string{"aside.side"}},
		// runs named by id: the heading keeps each id as written
		map[string]any{"name": "compare: runs by id keep their case", "route": "#/benchmarks/runs/compare/run-46/run-20261203T054011-42db88", "status": st, "width": 1536,
			"expect": []string{"Run run-46 and run run-20261203T054011-42db88"},
			"absent": []string{"run-20261203t054011"}},
		// the phone: the same page; cmp-tbl folds each row into its cells, each
		// with its label (data-who: "Run 46", "Run 45", "Difference"; app.css's
		// .cmp-tbl td[data-who]::before), so no CSS of its own is needed
		map[string]any{"name": "compare at 390 px", "route": "#/benchmarks/runs/compare/46/45", "status": st, "width": 390,
			"expect": []string{"Run 46 and run 45", "26.8 s", "24.1 s", "Only in one run"},
			"has":    []string{"table.cmp-tbl[data-compare=use] td[data-side=a][data-who]"}},
	}})
}

// The "Only in one run" card: the heading sits in the card's div.ch (like the
// Environment card's), and each row's whole line is one span that stays
// together on the left, with the " · only in run N" inside it.
func TestBenchCompareOnlyInOneRunLayout(t *testing.T) {
	f := benchCompareFetch(t)
	st := f["/api/status"]
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "compare: the Only in one run card's layout",
			"route": "#/benchmarks/runs/compare/46/45", "status": st, "width": 1536,
			"expect": []string{"Only in one run", "fill-context · gemma-4-12b · 2 zones · only in run 46",
				"cold-load-qwen · qwen3.5-4b · 1 zone · only in run 45"},
			// the heading is in the card's div.ch
			"has": []string{
				"div.ch h2",
				"div.bl[data-only] span.mut",
			},
			"count": map[string]any{
				"div.ch h2":         2, // the Environment card and the Only in one run card
				"div.bl[data-only]": 2,
			},
		},
	}})
}

// What the page says when the comparison cannot be drawn: an unknown run,
// a refused pair, two runs with nothing measured.
func TestBenchCompareViewErrors(t *testing.T) {
	f := benchCompareFetch(t)
	st := f["/api/status"]
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "compare: an unknown run", "route": "#/benchmarks/runs/compare/46/99", "status": st, "width": 1536,
			"expect": []string{"Run 46 and run 99", "There is no such run"}, "has": []string{"a.back[href='#/benchmarks/runs']"},
			"none": []string{"table.cmp-tbl"}, "pageNone": []string{"aside.side"}},
		map[string]any{"name": "compare: the same run twice", "route": "#/benchmarks/runs/compare/46/46", "status": st, "width": 1536,
			"expect": []string{"The runs could not be compared", "a and b must name two different runs"}, "has": []string{"div.banner.err"}},
		map[string]any{"name": "compare: nothing measured", "route": "#/benchmarks/runs/compare/46/44", "status": st, "width": 1536,
			"expect": []string{"Environment", "The environment is the same", "Nothing to compare"}, "none": []string{"section.card[data-use]"},
			"absent": []string{"Only in one run"}},
		// the runs page and a run's panel still answer their addresses
		map[string]any{"name": "runs/46 is still the run's panel", "route": "#/benchmarks/runs/46", "status": st, "width": 1536,
			"page": []string{"Group run", "All models: load and response"}, "notFetched": []string{`/api/bench/compare`}},
	}})
}
