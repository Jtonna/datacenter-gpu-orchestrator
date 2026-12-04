package api

import (
	"strings"
	"testing"
)

// The Settings group "Benchmarks" (#/settings/bench, views/settings.js with
// views/settings-bench.js): below its rows, what the retention setting
// would trim now (GET /api/bench/removals/preview?days=N for the days staged
// or saved) and what it has trimmed (GET /api/bench/removals); the setting
// "Not startable" (bench_not_startable) chosen from the names of the groups
// and benchmarks (GET /api/bench/groups, /api/bench/benchmarks) instead of
// typed ids, saved through the page's own save flow.

// benchSettingsFetch is the Settings fixture (--config normal: retention
// 183 days saved) with the bench routes' answers and the setting
// bench_not_startable (the fixture's schema predates it) holding one
// benchmark and one id that no longer exists.
func benchSettingsFetch(t *testing.T, removals []any) map[string]any {
	t.Helper()
	f := fixtureAnswers(t, []string{"--config", "normal"}, settingsPaths...)
	sch := f["/api/config/schema"].(map[string]any)
	sch["fields"] = append(sch["fields"].([]any), map[string]any{"key": "bench_not_startable", "scope": "settings", "section": "bench", "type": "list",
		"default": []any{}, "restart_required": false,
		"description": "Benchmark and group ids that may not be started (from the page, the API or a schedule). Empty by default."})
	set := f["/api/config/settings"].(map[string]any)["settings"].(map[string]any)
	set["bench_not_startable"] = []any{"cold-load", "gone-one"}
	trim := []any{
		map[string]any{"id": "run-3", "kind": "suite", "name": "All models: load", "state": "completed", "finished_at": 1700000000000},
		map[string]any{"id": "run-5", "kind": "benchmark", "name": "Cold load", "state": "failed", "finished_at": 1700100000000},
	}
	f["/api/bench/removals/preview"] = map[string]any{"$match": []any{
		[]any{`days=183\b`, map[string]any{"days": 183, "would_trim": trim, "count": 2, "note": "nothing was changed"}},
		[]any{`days=30\b`, map[string]any{"days": 30, "would_trim": []any{}, "count": 0, "note": "nothing was changed"}},
	}}
	f["/api/bench/removals"] = map[string]any{"removals": removals}
	f["/api/bench/groups"] = map[string]any{"groups": []any{map[string]any{"id": "all-load", "name": "All models: load"}}}
	f["/api/bench/benchmarks"] = map[string]any{"benchmarks": []any{map[string]any{"id": "cold-load", "name": "Cold load"}, map[string]any{"id": "fill-context", "name": "Fill the context"}}}
	return f
}

var benchSettingsRemoval = []any{map[string]any{"id": 7, "run_id": "run-2", "kind": "suite", "name": "All models: coding", "state": "completed",
	"queued_at": 1690000000000, "finished_at": 1690000500000, "removed_at": 1710000000000, "reason": "retention: older than 183 days", "actor": "potluck",
	"steps": 2, "requests": 300, "measurements": 40, "file_bytes": 1610612736}}

// The preview follows the retention days: the saved 183 on entry, a staged
// value when one is typed, nothing read for 0; only on the Benchmarks group.
func TestSettingsBenchTrimPreview(t *testing.T) {
	f := benchSettingsFetch(t, benchSettingsRemoval)
	days := "div.setp-row[data-key=bench_retention_days] input"
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "bench settings: the preview for the saved days", "route": "#/settings/bench", "width": 1536,
			"fetchedQuery": []string{`^GET /api/bench/removals/preview\?days=183$`},
			"expect": []string{"What retention would trim now",
				"2 runs would be trimmed now (finished more than 183 days ago, not pinned): their requests and transcripts go; the runs, their steps and their measurements stay.",
				"All models: load", "Cold load", "Group", "Benchmark"},
			"has":   []string{"section.setp-extra[data-extra=trim] table.tbl", "section.setp-extra[data-extra=trim] p[data-trim-count='2']"},
			"count": map[string]any{"section.setp-extra[data-extra=trim] tbody tr": 2},
			"order": []string{"What retention would trim now", "All models: load", "Trimmed so far", "All models: coding"}},
		map[string]any{"name": "bench settings: the preview follows a typed value", "route": "#/settings/bench", "width": 1536,
			"click":        []any{map[string]any{"type": days, "value": "30"}},
			"fetchedQuery": []string{`^GET /api/bench/removals/preview\?days=30$`},
			"expect":       []string{"Nothing would be trimmed", "No finished, unpinned run is older than 30 days."},
			"none":         []string{"section.setp-extra[data-extra=trim] table.tbl"}},
		map[string]any{"name": "bench settings: retention off", "route": "#/settings/bench", "width": 1536,
			"click":      []any{map[string]any{"type": days, "value": "0"}},
			"expect":     []string{"Retention is off (0 days): nothing is trimmed."},
			"has":        []string{"section.setp-extra[data-extra=trim] p[data-trim-off]"},
			"notFetched": []string{`days=0\b`}},
		// a value that does not parse: the page says so; no preview is read for it
		map[string]any{"name": "bench settings: a value that does not parse", "route": "#/settings/bench", "width": 1536,
			"click":      []any{map[string]any{"type": days, "value": "lots"}},
			"expect":     []string{"Type a number."},
			"notFetched": []string{`days=lots`, `days=NaN`}},
		// another group: no bench reads, no bench parts
		map[string]any{"name": "bench settings: not on another group", "route": "#/settings/timing", "width": 1536,
			"notFetched": []string{`/api/bench/removals`}, "absent": []string{"What retention would trim now", "Trimmed so far"},
			"none": []string{"section.setp-extra"}},
	}})
}

// The log of what retention trimmed, and its empty state.
func TestSettingsBenchTrimLog(t *testing.T) {
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": benchSettingsFetch(t, benchSettingsRemoval), "cases": []any{
		map[string]any{"name": "bench settings: trimmed so far", "route": "#/settings/bench", "width": 1536,
			"fetchedQuery": []string{`^GET /api/bench/removals\?limit=50$`},
			"expect":       []string{"Trimmed so far", "All models: coding", "retention: older than 183 days", "potluck", "2 steps, 40 measurements", "1.5 GB"},
			"count":        map[string]any{"section.setp-extra[data-extra=removals] tbody tr": 1}},
	}})
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": benchSettingsFetch(t, []any{}), "cases": []any{
		map[string]any{"name": "bench settings: nothing trimmed yet", "route": "#/settings/bench", "width": 1536,
			"expect": []string{"Trimmed so far", "Nothing was trimmed yet"},
			"none":   []string{"section.setp-extra[data-extra=removals] table.tbl"}},
	}})
}

// "Not startable" is a list of the groups' and benchmarks' names with a
// checkbox each, not a box of typed ids; an id that no longer exists stays
// in the list, marked.
func TestSettingsBenchNotStartablePicker(t *testing.T) {
	f := benchSettingsFetch(t, benchSettingsRemoval)
	row := "div.setp-row[data-key=bench_not_startable]"
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{
		map[string]any{"name": "bench settings: not startable by name", "route": "#/settings/bench", "width": 1536,
			"expect": []string{"All models: load", "group", "Cold load", "benchmark", "Fill the context", "gone-one", "not found"},
			"has": []string{row + ".wide div.setp-checks.pick-grid[data-pick-list] input.cb[data-id=all-load]", row + " input.cb[data-id=cold-load]",
				row + " label.pick-item span.pick-name", row + " label.pick-item span.pick-id.mut span.mono",
				row + " input.cb[data-id=fill-context]", row + " input.cb[data-id=gone-one]"},
			"count": map[string]any{row + " input.cb": 4},
			"none":  []string{row + " div.tags"},
			"order": []string{"All models: load", "Cold load", "Fill the context", "gone-one"}},
	}})
}

// A click stages the list of ids (in the picker's order) and the page's
// save flow sends it: the dry run first, as for every setting.
func TestSettingsBenchNotStartableSaves(t *testing.T) {
	f := benchSettingsFetch(t, benchSettingsRemoval)
	row := "div.setp-row[data-key=bench_not_startable]"
	// each on a page of its own: unsaved edits survive a visit to another screen
	for _, c := range []map[string]any{
		{"name": "bench settings: one more is not startable", "route": "#/settings/bench", "width": 1536,
			"click":        []any{row + " input.cb[data-id=all-load]", "button[data-save]"},
			"fetchedQuery": []string{`^PATCH /api/config/settings\?dry_run=1 \{"bench_not_startable":\["all-load","cold-load","gone-one"\]\}$`}},
		{"name": "bench settings: one taken off", "route": "#/settings/bench", "width": 1536,
			"click":        []any{row + " input.cb[data-id=cold-load]", "button[data-save]"},
			"fetchedQuery": []string{`^PATCH /api/config/settings\?dry_run=1 \{"bench_not_startable":\["gone-one"\]\}$`}},
		{"name": "bench settings: a click is one unsaved change", "route": "#/settings/bench", "width": 1536,
			"click":  []any{row + " input.cb[data-id=fill-context]"},
			"expect": []string{"1 change"}, "has": []string{row + ".edited", "div.setp-save"}},
		{"name": "bench settings: a click and its undo", "route": "#/settings/bench", "width": 1536,
			"click": []any{row + " input.cb[data-id=fill-context]", row + " input.cb[data-id=fill-context]"},
			"none":  []string{"div.setp-save", row + ".edited"}},
	} {
		uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": f, "cases": []any{c}})
	}
}

// The list takes the full row width below its label (not the narrow value
// column) and lays its checkboxes out as a grid that is one column on a
// phone; below 1100 px the row is one column. Checked on the rules, since the
// page itself needs the stored setting the fixture server does not have.
func TestSettingsBenchNotStartableWide(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	narrow := `@media(max-width:860px){.setp-row{grid-template-columns:1fr;grid-template-areas:"name" "ctl" "help" "def"}}`
	i := strings.Index(css, narrow)
	if i < 0 {
		t.Fatalf("app.css: the setting row's phone rule changed: %s", narrow)
	}
	for _, rule := range []string{
		`.setp-row.wide{grid-template-columns:minmax(0,1fr) minmax(130px,170px);grid-template-areas:"name def" "help def" "ctl ctl"}`,
		`.pick-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(260px,100%),1fr));gap:8px 18px}`,
		`@media(max-width:1100px){.setp-row.wide{grid-template-columns:minmax(0,1fr);grid-template-areas:"name" "help" "def" "ctl"}}`,
	} {
		j := strings.Index(css, rule)
		if j < 0 {
			t.Errorf("app.css lacks %s", rule)
		} else if j < i {
			t.Errorf("app.css: %s must come after the setting row's own rules, so it wins over them", rule)
		}
	}
	if !strings.Contains(uiText(t, uiNextDir+"views/settings.js"), "new Set(['bench_not_startable'])") {
		t.Error("views/settings.js: bench_not_startable is no longer a full-width row")
	}
}
