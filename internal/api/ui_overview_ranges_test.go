package api

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Overview's ranges (docs/design/overview-ranges.md): Last 24 hours (the
// default), Today and Yesterday with their weekday, the five days before by
// weekday, 1 week, 1 month, All time, Custom. The clock is fixed at 15:20 UTC
// on Mon 30 Nov 2026 and the page runs in UTC, so every bound is known.

var rangesNow = time.Date(2026, 11, 30, 15, 20, 0, 0, time.UTC)

// rangesFetch: the Overview's answers with one queued and one running
// request live, so a range that holds now counts 8 requests and a past one 6.
func rangesFetch() map[string]any {
	fetch := ovFetch(rangesNow, ovRequests(rangesNow), true)
	sum := fetch["/api/requests/summary"].(map[string]any)
	sum["live"] = map[string]any{"queued": 1, "running": 1}
	return fetch
}

func rangesMs(t time.Time) int64 { return t.UnixMilli() }

// day(d): local midnight (UTC here) of 30 Nov 2026 minus d days
func rangesDay(d int) time.Time {
	return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -d)
}

// the seven choices of the period control (the owner removed build 97's row of weekdays, 1 Dec)
var rangesControl = []string{"Last 24 hours", "Today (Monday)", "Yesterday (Sunday)", "1 week", "1 month", "All time", "Custom"}

// hourLabels: the axis of a one-day range: 00, 06, 12, 18
func hourLabels() []string {
	out := make([]string, 24)
	for i := range out {
		if i%6 == 0 {
			out[i] = fmt.Sprintf("%02d", i)
		}
	}
	return out
}

func TestUINextOverviewRanges(t *testing.T) {
	st := ovStatus(rangesNow)
	to24 := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC) // the end of the current hour
	from24 := to24.Add(-24 * time.Hour)
	axis24 := make([]string, 24)
	for i := range axis24 {
		if i%6 == 0 {
			axis24[i] = fmt.Sprintf("%02d", from24.Add(time.Duration(i)*time.Hour).Hour())
		}
	}
	axis24[23] = "now"
	axis30 := make([]string, 31)
	axis30[0], axis30[7], axis30[14], axis30[21], axis30[30] = "31 Oct", "7 Nov", "14 Nov", "21 Nov", "Today"
	sumQ := func(a, b time.Time) string {
		return fmt.Sprintf(`summary\?from=%d&to=%d&step=hour`, rangesMs(a), rangesMs(b))
	}

	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(), "cases": []any{
		// no address, nothing stored: the last 24 hours, hour by hour, with the live requests
		map[string]any{"name": "ranges: the default is the last 24 hours", "route": "#/overview", "status": st,
			"pageSeq": map[string]any{".ov-head .seg button": rangesControl, "select.ov-per-menu option": rangesControl, ".hbars-x span": axis24},
			"has":     []string{"button.on[data-seg='24h'][aria-pressed=true]", "span.ov-when"}, "none": []string{"div.stepper", "form.ov-custom", "button[data-seg=d2]", "button[data-seg=d6]"},
			"count":        map[string]any{".ov-head .seg button": 7, "select.ov-per-menu option": 7},
			"expect":       []string{"Last 24 hours · since Sun 29 Nov 16:00", "per hour", "All 8", "24 h ago"},
			"titles":       []string{"Sun 16:00–17:00", "Mon 15:00–16:00", "Mon 30 Nov 2026", "Sun 29 Nov 2026"},
			"fetchedQuery": []string{sumQ(from24, to24), fmt.Sprintf(`/api/requests\?from=%d&limit=8`, rangesMs(from24))},
			"notFetched":   []string{`/api/requests\?\S*&to=`}},
		map[string]any{"name": "ranges: today", "route": "#/overview?period=today", "status": st,
			"pageSeq":      map[string]any{".hbars-x span": hourLabels()},
			"has":          []string{"button.on[data-seg=today]", "div.stepper", "button[title^=Next][disabled]"},
			"expect":       []string{"Mon 30 Nov 2026 · today", "per hour", "All 8", "24 h ago"},
			"titles":       []string{"00:00–01:00", "23:00–00:00"},
			"fetchedQuery": []string{sumQ(rangesDay(0), rangesDay(-1))}},
		// a past day: no live requests, the strip of that day
		map[string]any{"name": "ranges: yesterday", "route": "#/overview?period=yesterday", "status": st,
			"pageSeq": map[string]any{".hbars-x span": hourLabels()},
			"has":     []string{"button.on[data-seg=yesterday]", "div.stepper"},
			"expect":  []string{"Sun 29 Nov 2026 · yesterday", "per hour", "All 6", "Sun 29 Nov 00:00", "24:00"}, "absent": []string{"· today", "24 h ago", "All 8"},
			"fetchedQuery": []string{sumQ(rangesDay(1), rangesDay(0)), fmt.Sprintf(`/api/requests\?from=%d&to=%d&limit=8`, rangesMs(rangesDay(1)), rangesMs(rangesDay(0))),
				fmt.Sprintf(`availability\?from=%d&to=%d&step=hour`, rangesMs(rangesDay(1)), rangesMs(rangesDay(0)))}},
		// build 97's named days (d2 .. d6) open as a custom single day, as of the day the link is opened
		map[string]any{"name": "ranges: an old d3 link", "route": "#/overview?period=d3", "status": st,
			"has":    []string{"button.on[data-seg=custom]", "div.stepper", "form.ov-custom", "input[name=from][value='2026-11-27']", "input[name=to][value='2026-11-27']"},
			"expect": []string{"Fri 27 Nov 2026", "per hour", "All 6"}, "absent": []string{"· today", "· yesterday", "cannot be drawn"},
			"fetchedQuery": []string{sumQ(rangesDay(3), rangesDay(2))}},
		map[string]any{"name": "ranges: an old d2 link", "route": "#/overview?period=d2", "status": st,
			"has": []string{"button.on[data-seg=custom]"}, "expect": []string{"Sat 28 Nov 2026"}, "absent": []string{"· yesterday"}},
		map[string]any{"name": "ranges: an old d6 link", "route": "#/overview?period=d6", "status": st,
			"has": []string{"button.on[data-seg=custom]"}, "expect": []string{"Tue 24 Nov 2026"}},
		map[string]any{"name": "ranges: 1 week", "route": "#/overview?period=7d", "status": st,
			"pageSeq": map[string]any{".hbars-x span": []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun", "Today"}},
			"has":     []string{"button.on[data-seg='7d']"}, "none": []string{"div.stepper"},
			"expect":       []string{"Last 7 days · since Mon 23 Nov 16:00", "per day", "All 8", "24 h ago"},
			"titles":       []string{"Mon 23 Nov, from 16:00", "Tue 24 Nov · ", "Mon 30 Nov, so far"},
			"fetchedQuery": []string{sumQ(to24.Add(-7*24*time.Hour), to24)}},
		map[string]any{"name": "ranges: 1 month", "route": "#/overview?period=30d", "status": st,
			"pageSeq":      map[string]any{".hbars-x span": axis30},
			"has":          []string{"button.on[data-seg='30d']"},
			"expect":       []string{"Last 30 days · since Sat 31 Oct 16:00", "per day", "All 8"},
			"titles":       []string{"Sat 31 Oct, from 16:00", "Mon 30 Nov, so far"},
			"fetchedQuery": []string{sumQ(to24.Add(-30*24*time.Hour), to24)}},
		map[string]any{"name": "ranges: all time", "route": "#/overview?period=all", "status": st,
			"has": []string{"button.on[data-seg=all]"}, "none": []string{"div.stepper", "span.ov-when"}, "expect": []string{"per day", "All 8"}},
		// custom: a past range of days, drawn day by day, its days in the form
		map[string]any{"name": "ranges: a custom range", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"pageSeq": map[string]any{".hbars-x span": []string{"Tue", "Wed", "Thu", "Fri", "Sat"}},
			"has":     []string{"button.on[data-seg=custom]", "form.ov-custom", "input[name=from][value='2026-11-10']", "input[name=to][value='2026-11-14']"},
			"none":    []string{"div.stepper"},
			"expect":  []string{"10–14 Nov 2026", "per day", "All 6", "Sat 14 Nov 00:00"}, "absent": []string{"24 h ago", "cannot be drawn"},
			"fetchedQuery": []string{sumQ(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC))}},
		// a custom range that ends today holds now: the live requests count
		map[string]any{"name": "ranges: a custom range to today", "route": "#/overview?period=custom&from=2026-11-28&to=2026-11-30", "status": st,
			"expect": []string{"28–30 Nov 2026 · to today", "All 8", "24 h ago"}},
		// a custom single day is drawn hour by hour, with the stepper
		map[string]any{"name": "ranges: a custom day", "route": "#/overview?period=custom&from=2026-11-01&to=2026-11-01", "status": st,
			"pageSeq": map[string]any{".hbars-x span": hourLabels()},
			"has":     []string{"button.on[data-seg=custom]", "div.stepper", "form.ov-custom"},
			"expect":  []string{"Sun 1 Nov 2026", "per hour", "All 6"}},
		// a custom range that cannot be drawn says why and shows the last 24 hours
		map[string]any{"name": "ranges: custom, from after to", "route": "#/overview?period=custom&from=2026-11-20&to=2026-11-10", "status": st,
			"has":    []string{"button.on[data-seg=custom]", "form.ov-custom"},
			"expect": []string{"That range cannot be drawn: The from-day is after the to-day. Showing the last 24 hours.", "Last 24 hours · since"}},
		map[string]any{"name": "ranges: custom, in the future", "route": "#/overview?period=custom&from=2026-11-20&to=2026-12-05", "status": st,
			"expect": []string{"The to-day is in the future.", "Last 24 hours · since"}},
		map[string]any{"name": "ranges: custom, no days", "route": "#/overview?period=custom", "status": st,
			"expect": []string{"Pick a from-day and a to-day.", "Last 24 hours · since"}},
		map[string]any{"name": "ranges: custom, too long", "route": "#/overview?period=custom&from=2025-01-01&to=2026-11-30", "status": st,
			"expect": []string{"A custom range is at most 366 days."}},
		// Custom's form: Apply draws the days typed; days that cannot be drawn stay with the reason
		map[string]any{"name": "ranges: custom, apply", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"click": []any{map[string]any{"type": "input[name=from]", "value": "2026-11-02"}, map[string]any{"type": "input[name=to]", "value": "2026-11-03"}, "button[data-act=apply]"},
			"hash":  "#/overview?period=custom&from=2026-11-02&to=2026-11-03", "expect": []string{"2–3 Nov 2026"}},
		map[string]any{"name": "ranges: custom, apply refused", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"click": []any{map[string]any{"type": "input[name=from]", "value": "2026-11-20"}, "button[data-act=apply]"},
			"hash":  "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "expect": []string{"The from-day is after the to-day.", "10–14 Nov 2026"}},
		// clicks: Yesterday, Custom from the last 24 hours (days that end today), the menu
		map[string]any{"name": "ranges: click Yesterday", "route": "#/overview", "status": st, "click": []string{"button[data-seg=yesterday]"},
			"hash": "#/overview?period=yesterday", "expect": []string{"Sun 29 Nov 2026 · yesterday"}, "has": []string{"button.on[data-seg=yesterday]"}},
		map[string]any{"name": "ranges: Custom from the last 24 hours", "route": "#/overview", "status": st, "click": []string{"button[data-seg=custom]"},
			"hash": "#/overview?period=custom&from=2026-11-29&to=2026-11-30", "expect": []string{"29–30 Nov 2026 · to today", "All 8"}},
		map[string]any{"name": "ranges: Custom from Yesterday", "route": "#/overview?period=yesterday", "status": st, "click": []string{"button[data-seg=custom]"},
			"hash": "#/overview?period=custom&from=2026-11-29&to=2026-11-29", "expect": []string{"Sun 29 Nov 2026"}, "absent": []string{"· today", "to today"}},
		map[string]any{"name": "ranges: the menu", "route": "#/overview", "status": st, "width": 390,
			"click": []any{map[string]any{"type": "select.ov-per-menu", "value": "30d"}},
			"hash":  "#/overview?period=30d", "expect": []string{"Last 30 days · since"}},
		// the stepper: a day back or forward; Today and Yesterday by their name, an older day as a custom single day
		map[string]any{"name": "ranges: stepper back from today", "route": "#/overview?period=today", "status": st, "click": []string{"button[title^=Previous]"},
			"hash": "#/overview?period=yesterday", "expect": []string{"Sun 29 Nov 2026 · yesterday"}, "has": []string{"button.on[data-seg=yesterday]"}, "none": []string{"form.ov-custom"}},
		map[string]any{"name": "ranges: stepper back from yesterday", "route": "#/overview?period=yesterday", "status": st, "click": []string{"button[title^=Previous]"},
			"hash": "#/overview?period=custom&from=2026-11-28&to=2026-11-28", "expect": []string{"Sat 28 Nov 2026"}, "absent": []string{"· yesterday", "· today"},
			"has": []string{"button.on[data-seg=custom]", "div.stepper", "form.ov-custom"}, "none": []string{"button.on[data-seg=yesterday]"}},
		map[string]any{"name": "ranges: stepper back from an older day", "route": "#/overview?period=custom&from=2026-11-28&to=2026-11-28", "status": st, "click": []string{"button[title^=Previous]"},
			"hash": "#/overview?period=custom&from=2026-11-27&to=2026-11-27", "expect": []string{"Fri 27 Nov 2026"}, "has": []string{"button.on[data-seg=custom]"}},
		map[string]any{"name": "ranges: stepper forward into yesterday", "route": "#/overview?period=custom&from=2026-11-28&to=2026-11-28", "status": st, "click": []string{"button[title^=Next]"},
			"hash": "#/overview?period=yesterday", "expect": []string{"Sun 29 Nov 2026 · yesterday"}, "has": []string{"button.on[data-seg=yesterday]"}, "none": []string{"form.ov-custom"}},
		map[string]any{"name": "ranges: stepper forward into today", "route": "#/overview?period=yesterday", "status": st, "click": []string{"button[title^=Next]"},
			"hash": "#/overview?period=today", "expect": []string{"Mon 30 Nov 2026 · today"}, "has": []string{"button.on[data-seg=today]"}},
		map[string]any{"name": "ranges: stepper's date picker, an older day", "route": "#/overview?period=today", "status": st,
			"click": []any{map[string]any{"type": "input.stepper-pick", "value": "2026-11-25"}},
			"hash":  "#/overview?period=custom&from=2026-11-25&to=2026-11-25", "expect": []string{"Wed 25 Nov 2026"}, "has": []string{"button.on[data-seg=custom]"}},
		map[string]any{"name": "ranges: stepper's date picker", "route": "#/overview?period=today", "status": st,
			"click": []any{map[string]any{"type": "input.stepper-pick", "value": "2026-11-29"}},
			"hash":  "#/overview?period=yesterday", "expect": []string{"Sun 29 Nov 2026 · yesterday"}},
		// old links
		map[string]any{"name": "ranges: old day link", "route": "#/overview?period=day", "status": st,
			"has": []string{"button.on[data-seg=today]"}, "expect": []string{"Mon 30 Nov 2026 · today"}},
		map[string]any{"name": "ranges: old dated day link", "route": "#/overview?period=day&date=2026-11-20", "status": st,
			"has": []string{"button.on[data-seg=custom]", "div.stepper"}, "expect": []string{"Fri 20 Nov 2026"}, "absent": []string{"· today"}},
		map[string]any{"name": "ranges: old week link", "route": "#/overview?period=week", "status": st,
			"has": []string{"button.on[data-seg='7d']"}, "expect": []string{"Last 7 days · since"}},
		map[string]any{"name": "ranges: old dated week link", "route": "#/overview?period=week&date=2026-11-18", "status": st,
			"has": []string{"button.on[data-seg=custom]"}, "expect": []string{"16–22 Nov 2026"}},
		map[string]any{"name": "ranges: old dated week link, this week", "route": "#/overview?period=week&date=2026-11-30", "status": st,
			"has": []string{"button.on[data-seg='7d']"}},
		map[string]any{"name": "ranges: old month link", "route": "#/overview?period=month", "status": st,
			"has": []string{"button.on[data-seg='30d']"}, "expect": []string{"Last 30 days · since"}},
		map[string]any{"name": "ranges: old dated month link", "route": "#/overview?period=month&date=2026-10-05", "status": st,
			"has": []string{"button.on[data-seg=custom]"}, "expect": []string{"1–31 Oct 2026"}},
		map[string]any{"name": "ranges: old all link", "route": "#/overview?period=all", "status": st, "has": []string{"button.on[data-seg=all]"}},
	}})

	// the empty states name the range
	empty := ovFetch(rangesNow, []any{}, true)
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": empty, "cases": []any{
		map[string]any{"name": "ranges: none yesterday", "route": "#/overview?period=yesterday", "status": st, "expect": []string{"No requests yesterday", "No requests yesterday."}},
		map[string]any{"name": "ranges: none today", "route": "#/overview?period=today", "status": st, "expect": []string{"No requests today"}},
		map[string]any{"name": "ranges: none on an older day", "route": "#/overview?period=custom&from=2026-11-25&to=2026-11-25", "status": st, "expect": []string{"No requests on this day"}},
		map[string]any{"name": "ranges: none in a week", "route": "#/overview?period=7d", "status": st, "expect": []string{"No requests in the last 7 days"}},
		map[string]any{"name": "ranges: none in a month", "route": "#/overview?period=30d", "status": st, "expect": []string{"No requests in the last 30 days"}},
		map[string]any{"name": "ranges: none in a custom range", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st, "expect": []string{"No requests in this range"}},
		map[string]any{"name": "ranges: none yet", "route": "#/overview?period=all", "status": st, "expect": []string{"No requests yet"}},
	}})

	// the stored default round-trips through Customize, and Reset forgets it
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(), "cases": []any{
		map[string]any{"name": "ranges: Customize opens on 1 week", "route": "#/overview", "status": st,
			"click": []any{".ov-head .acts button", map[string]any{"type": "select[aria-label^=Default]", "value": "7d"}, ".dlg-foot button.pri"},
			"has":   []string{"button.on[data-seg='7d']"}, "expect": []string{"Last 7 days · since"}, "hash": "#/overview"},
		map[string]any{"name": "ranges: the default is kept", "route": "#/overview", "status": st,
			"has": []string{"button.on[data-seg='7d']"}, "expect": []string{"Last 7 days · since"}},
		// the stored default is written as no period; another range is written
		map[string]any{"name": "ranges: the last 24 hours, against a stored default", "route": "#/overview", "status": st, "click": []string{"button[data-seg='24h']"},
			"hash": "#/overview?period=24h", "expect": []string{"Last 24 hours · since"}},
		map[string]any{"name": "ranges: Customize shows the stored default", "route": "#/overview", "status": st, "click": []string{".ov-head .acts button"},
			"pageHas": []string{"select[aria-label^=Default] option[value='7d'][selected]"}, "pageNone": []string{"select[aria-label^=Default] option[value=custom]", "select[aria-label^=Default] option[value=d2]"},
			"pageCount": map[string]any{"select[aria-label^=Default] option": 6}},
		map[string]any{"name": "ranges: Reset", "route": "#/overview", "status": st, "click": []string{".ov-head .acts button", ".dlg-foot button"},
			"has": []string{"button.on[data-seg='24h']"}, "expect": []string{"Last 24 hours · since"}},
	}})

	// a stored default of an older page ("week") opens on 1 week
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(),
		"modules": []string{"_fixture/fx-overview-old-default.js"}, "cases": []any{
			map[string]any{"name": "ranges: an old stored week", "route": "#/overview", "status": st,
				"has": []string{"button.on[data-seg='7d']"}, "expect": []string{"Last 7 days · since"}},
		}})

	// the weekday names follow the viewer's zone: 06:30 UTC on Tue 24 Nov is Monday in Los Angeles
	if _, err := time.LoadLocation("America/Los_Angeles"); err == nil {
		at := time.Date(2026, 11, 24, 6, 30, 0, 0, time.UTC)
		uiExec(t, map[string]any{"shell": "next", "app": true, "now": at.Format(time.RFC3339), "tz": "America/Los_Angeles", "fetch": ovFetch(at, ovRequests(at), true), "cases": []any{
			map[string]any{"name": "ranges: LA weekdays", "route": "#/overview", "status": ovStatus(at),
				"pageSeq": map[string]any{".ov-head .seg button": []string{"Last 24 hours", "Today (Monday)", "Yesterday (Sunday)", "1 week", "1 month", "All time", "Custom"}}},
		}})
	}
}

// The pure functions of core/period.js, called directly under node: the
// address of each range, the old links and stored defaults, the custom
// checks, and the buckets across the end of summer time.
func TestOverviewPeriodFunctions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "period.js"), []byte(uiText(t, uiNextDir+"core/period.js")), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o644)
	script := `
import * as m from './period.js';
const now = Date.parse(process.argv[2]);
const out = {};
for (const [k, q] of Object.entries(JSON.parse(process.argv[3]))) out['q:' + k] = m.rangeOfQuery(q, q.stored, now);
for (const v of ['day', 'week', 'month', 'all', 'custom', 'yesterday', 'd3', 'nonsense', undefined]) out['def:' + v] = m.defaultRange(v);
for (const [f, t] of [['', ''], ['2026-11-31', '2026-12-01'], ['2026-11-02', '2026-11-01'], ['2026-11-01', '2026-11-02'], ['2026-12-01', '2026-12-01'], ['2025-11-30', '2026-11-30'], ['2025-11-29', '2026-11-30']]) out['err:' + f + '..' + t] = m.customError(f, t, now);
for (const d of ['2026-11-30', '2026-11-29', '2026-11-28', '2026-12-25']) out['day:' + d] = m.daySel(d, now);
const p = m.periodOf({ id: '7d' }, now, 0);
out['7d'] = { n: p.buckets.length, first: new Date(p.buckets[0]).toISOString(), labels: p.labels };
const w = m.periodOf({ id: 'custom', from: '2026-10-26', to: '2026-11-01' }, now, 0);
out['dst'] = { n: w.buckets.length, label: w.label, last: new Date(w.buckets[w.buckets.length - 1]).toISOString() };
const d = m.periodOf({ id: 'custom', from: '2026-11-01', to: '2026-11-01' }, now, 0);
out['dstday'] = { n: d.buckets.length, step: d.step, label: d.label };
console.log(JSON.stringify(out));
`
	if err := os.WriteFile(filepath.Join(dir, "check.mjs"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	queries := map[string]map[string]string{
		"none": {}, "stored week": {"stored": "week"}, "stored custom": {"stored": "custom"}, "unknown": {"period": "fortnight"},
		"day": {"period": "day"}, "day today": {"period": "day", "date": "2026-11-30"}, "day past": {"period": "day", "date": "2026-11-20"}, "date alone": {"date": "2026-01-05"},
		"week this": {"period": "week", "date": "2026-11-30"}, "week past": {"period": "week", "date": "2026-11-18"},
		"month this": {"period": "month", "date": "2026-11-01"}, "month past": {"period": "month", "date": "2026-02-10"},
		"custom": {"period": "custom", "from": "2026-11-01", "to": "2026-11-05"}, "custom bad": {"period": "custom", "from": "2026-11-05", "to": "2026-11-01"},
		"d2": {"period": "d2"}, "d6": {"period": "d6"}, "d6 stored": {"stored": "d6"},
	}
	qj, _ := json.Marshal(queries)
	// 22:00 in Los Angeles on Mon 30 Nov 2026 (06:00 UTC on Tuesday)
	cmd := exec.Command(node, filepath.Join(dir, "check.mjs"), "2026-12-01T06:00:00Z", string(qj))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TZ=America/Los_Angeles")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	j := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	want := map[string]string{
		"q:none": `{"id":"24h"}`, "q:stored week": `{"id":"7d"}`, "q:stored custom": `{"id":"24h"}`, "q:unknown": `{"id":"24h"}`,
		"q:day": `{"id":"today"}`, "q:day today": `{"id":"today"}`, "q:day past": `{"from":"2026-11-20","id":"custom","to":"2026-11-20"}`,
		"q:date alone": `{"from":"2026-01-05","id":"custom","to":"2026-01-05"}`,
		"q:week this":  `{"id":"7d"}`, "q:week past": `{"from":"2026-11-16","id":"custom","to":"2026-11-22"}`,
		"q:month this": `{"id":"30d"}`, "q:month past": `{"from":"2026-02-01","id":"custom","to":"2026-02-28"}`,
		"q:custom":     `{"from":"2026-11-01","id":"custom","to":"2026-11-05"}`,
		"q:custom bad": `{"error":"The from-day is after the to-day.","from":"2026-11-05","id":"24h","to":"2026-11-01","want":"custom"}`,
		// build 97's d2 .. d6: a custom single day as of opening (Mon 30 Nov in Los Angeles); a stored one is the default
		"q:d2": `{"from":"2026-11-28","id":"custom","to":"2026-11-28"}`, "q:d6": `{"from":"2026-11-24","id":"custom","to":"2026-11-24"}`, "q:d6 stored": `{"id":"24h"}`,
		"def:day": `"today"`, "def:week": `"7d"`, "def:month": `"30d"`, "def:all": `"all"`, "def:custom": `"24h"`, "def:yesterday": `"yesterday"`, "def:d3": `"24h"`, "def:nonsense": `"24h"`, "def:undefined": `"24h"`,
		"err:..":                     `"Pick a from-day and a to-day."`,
		"err:2026-11-31..2026-12-01": `"A day is written YYYY-MM-DD."`,
		"err:2026-11-02..2026-11-01": `"The from-day is after the to-day."`,
		"err:2026-11-01..2026-11-02": `""`,
		"err:2026-12-01..2026-12-01": `"The from-day is in the future."`,
		"err:2025-11-30..2026-11-30": `""`,
		"err:2025-11-29..2026-11-30": `"A custom range is at most 366 days."`,
		"day:2026-11-30":             `{"from":"","period":"today","to":""}`,
		"day:2026-11-29":             `{"from":"","period":"yesterday","to":""}`,
		"day:2026-11-28":             `{"from":"2026-11-28","period":"custom","to":"2026-11-28"}`,
		"day:2026-12-25":             `{"from":"","period":"today","to":""}`,
		// 7 x 24 hours back from 23:00 local is 23:00 on Mon 23 Nov: a partial Monday, six whole days, today so far
		"7d": `{"first":"2026-11-24T07:00:00.000Z","labels":["Mon","Tue","Wed","Thu","Fri","Sat","Sun","Today"],"n":8}`,
		// a week across the end of summer time: seven local days, the last starting at 07:00 UTC (winter)
		"dst": `{"label":"26 Oct – 1 Nov 2026","last":"2026-11-01T07:00:00.000Z","n":7}`,
		// the 25-hour day is 25 hourly buckets
		"dstday": `{"label":"Sun 1 Nov 2026","n":25,"step":"hour"}`,
	}
	for k, w := range want {
		if g := j(got[k]); g != w {
			t.Errorf("%s: got %s, want %s", k, g, w)
		}
	}
	if t.Failed() {
		t.Logf("all: %s", strings.TrimSpace(string(out)))
	}
}
