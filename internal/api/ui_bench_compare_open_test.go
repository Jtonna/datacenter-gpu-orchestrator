package api

import (
	"strings"
	"testing"
)

// The ways into two runs side by side: a run panel's "Compare" and a group
// panel's "Compare two" were greyed (notYet, WHY.b10: no server route) and
// now open a picker of the other runs (views/bench/compare.js
// compareRunDialog, the profiles' compareDialog pattern: a search box, a
// list, runs of the same group or benchmark first). Picking a run opens
// #/benchmarks/runs/compare/<a>/<b>.

// The run panel: Compare opens the picker; run 46 itself is not offered;
// the same group's runs are marked and come first; the search narrows;
// a pick goes to the comparison.
func TestBenchCompareOpenFromRun(t *testing.T) {
	f := benchCompareFetch(t)
	st := f["/api/status"]
	open := []any{"aside.side .bp-acts button[data-act=compare]"}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "run panel: Compare is a button now", "route": "#/benchmarks/runs/46", "status": st, "width": 1536,
			"pageHas":  []string{"aside.side .bp-acts button[data-act=compare]"},
			"pageNone": []string{"aside.side [data-notyet=b10]", "div.dlg"}},
		map[string]any{"name": "run panel: Compare opens the picker", "route": "#/benchmarks/runs/46", "status": st, "width": 1536, "click": open,
			"page":         []string{"Compare run 46 with…", "Run 45", "Run 41", "same group"},
			"pageHas":      []string{"div.dlg input[data-cmp-search]", "div.dlg button.cmp-pick[data-pick='41'][data-same]", "div.dlg button.cmp-pick[data-pick='45']"},
			"pageNone":     []string{"div.dlg button.cmp-pick[data-pick='46']", "div.dlg button.cmp-pick[data-pick='45'][data-same]", "div.dlg button.cmp-pick[data-pick='49']"},
			"fetchedQuery": []string{`^GET /api/bench/runs\?limit=50$`},
			"hash":         "#/benchmarks/runs/46"},
		// each pick names its date as a date (a time element), and the list holds no "null"
		map[string]any{"name": "run panel: the picker's dates and its list", "route": "#/benchmarks/runs/46", "status": st, "width": 1536, "click": open,
			"pageHas":     []string{"div.dlg button.cmp-pick[data-pick='45'] time[datetime]"},
			"notOnPage":   []string{"[object"},
			"notOnPageRe": []string{`\bnull\b`}},
		map[string]any{"name": "run panel: the search narrows the picker", "route": "#/benchmarks/runs/46", "status": st, "width": 1536,
			"click":    append(append([]any{}, open...), map[string]any{"type": "div.dlg input[data-cmp-search]", "value": "coding"}),
			"pageHas":  []string{"div.dlg button.cmp-pick[data-pick='45']"},
			"pageNone": []string{"div.dlg button.cmp-pick[data-pick='41']"}},
		map[string]any{"name": "run panel: a pick opens the comparison", "route": "#/benchmarks/runs/46", "status": st, "width": 1536,
			"click":        append(append([]any{}, open...), "div.dlg button.cmp-pick[data-pick='45']"),
			"hash":         "#/benchmarks/runs/compare/46/45",
			"fetchedQuery": []string{`^GET /api/bench/compare\?a=46&b=45$`},
			"expect":       []string{"Run 46 and run 45", "Environment"},
			"pageNone":     []string{"div.dlg"}},
		// a run still going has nothing to compare yet
		map[string]any{"name": "run panel: no Compare on a running run", "route": "#/benchmarks/runs/49", "status": st, "width": 1536,
			"pageNone": []string{"aside.side button[data-act=compare]", "aside.side [data-notyet=b10]"}},
	}})
}

// The group panel: Compare two opens the same picker with the group's
// latest finished run as run A.
func TestBenchCompareOpenFromGroup(t *testing.T) {
	f := benchCompareFetch(t)
	st := f["/api/status"]
	open := []any{"aside.side button[data-act=compare-two]"}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "group panel: Compare two is a button now", "route": "#/benchmarks/all/all-load", "status": st, "width": 1536,
			"pageHas":  []string{"aside.side button[data-act=compare-two]"},
			"pageNone": []string{"aside.side [data-notyet=b10]", "aside.side button[data-act=compare-two][disabled]"}},
		map[string]any{"name": "group panel: Compare two opens the picker for the latest run", "route": "#/benchmarks/all/all-load", "status": st, "width": 1536, "click": open,
			"page":     []string{"Compare run 46 with…", "same group"},
			"pageHas":  []string{"div.dlg button.cmp-pick[data-pick='41'][data-same]"},
			"pageNone": []string{"div.dlg button.cmp-pick[data-pick='46']"}},
		map[string]any{"name": "group panel: a pick opens the comparison", "route": "#/benchmarks/all/all-load", "status": st, "width": 1536,
			"click": append(append([]any{}, open...), "div.dlg button.cmp-pick[data-pick='45']"),
			"hash":  "#/benchmarks/runs/compare/46/45"},
	}})
}

// WHY.b10 (no server route) is gone with the greyed buttons.
func TestBenchCompareOpenNoGreyedReason(t *testing.T) {
	js := uiText(t, uiNextDir+"views/bench/common.js")
	for _, s := range []string{"b10:", "comparing two runs is not built yet"} {
		if strings.Contains(js, s) {
			t.Errorf("views/bench/common.js still has %q", s)
		}
	}
	for _, p := range []string{"views/bench/runs.js", "views/bench/list.js"} {
		if strings.Contains(uiText(t, uiNextDir+p), "WHY.b10") {
			t.Errorf("%s still draws the greyed Compare (WHY.b10)", p)
		}
	}
}
