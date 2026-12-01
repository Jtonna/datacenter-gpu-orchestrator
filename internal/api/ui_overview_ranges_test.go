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

// The Overview's ranges (docs/design/overview-ranges.md): the day, week and
// month steppers (Last 24 hours, the default; Last 7 days; Last 30 days; and
// the calendar days, weeks and months behind them), All time, Custom. The clock is fixed at 15:20 UTC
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

// the period control: three steppers (their labels at the rolling ranges), All time, Custom
var rangesControl = []string{"Last 24 hours", "Last 7 days", "Last 30 days", "All time", "Custom"}

// the narrow screen's menu: a span, then its stepper
var rangesMenu = []string{"Day", "Week", "Month", "All time", "Custom"}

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
	liveQ := func(a time.Time) string { return fmt.Sprintf(`/api/requests\?from=%d&limit=8`, rangesMs(a)) }
	pastQ := func(a, b time.Time) string {
		return fmt.Sprintf(`/api/requests\?from=%d&to=%d&limit=8`, rangesMs(a), rangesMs(b))
	}
	on := func(span string) string {
		return ".pst.on[data-span=" + span + "] button[data-seg=" + span + "][aria-pressed=true]"
	}
	stepperLabel := func(span string) string { return ".pst[data-span=" + span + "] .lbl" }
	prev := func(span string) string { return ".pst[data-span=" + span + "] button[data-step=prev]" }
	next := func(span string) string { return ".pst[data-span=" + span + "] button[data-step=next]" }

	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(), "cases": []any{
		// no address, nothing stored: the last 24 hours, hour by hour, with the live requests
		map[string]any{"name": "ranges: the default is the last 24 hours", "route": "#/overview", "status": st,
			"pageSeq":      map[string]any{".ov-per button[data-seg]": rangesControl, "select.ov-per-menu option": rangesMenu, ".hbars-x span": axis24},
			"has":          []string{on("day"), "span.ov-when", next("day") + "[disabled]", next("week") + "[disabled]", next("month") + "[disabled]", "select.ov-per-menu option[value=day][selected]"},
			"none":         []string{".pst.on[data-span=week]", ".pst.on[data-span=month]", "button.on[data-seg=all]", "form.ov-custom", "div.stepper", "button[data-seg=today]", "button[data-seg=yesterday]", ".ov-per.nostep"},
			"count":        map[string]any{".ov-per .pst": 3, ".ov-per button": 11, "select.ov-per-menu option": 5},
			"expect":       []string{"Showing Sun 29 Nov 16:00 to now", "per hour", "All 8", "24 h ago"},
			"titles":       []string{"Sun 16:00–17:00", "Mon 15:00–16:00", "The last 24 hours, hour by hour, up to now", "Previous day", "Next day", "Previous week", "Next week", "Previous month", "Next month"},
			"fetchedQuery": []string{sumQ(from24, to24), liveQ(from24)},
			"notFetched":   []string{`/api/requests\?\S*&to=`}},
		// days: today holds now; a past day does not (no live requests, the strip of that day)
		map[string]any{"name": "ranges: today", "route": "#/overview?period=day&date=2026-11-30", "status": st,
			"pageSeq": map[string]any{".hbars-x span": hourLabels(), ".ov-per .lbl": []string{"Today", "Last 7 days", "Last 30 days"}},
			"has":     []string{on("day"), "button[data-step=next][title^=Forward]"}, "none": []string{next("day") + "[disabled]"},
			"expect":       []string{"Showing Mon 30 Nov 2026, 00:00 to 24:00", "per hour", "All 8", "24 h ago"},
			"titles":       []string{"00:00–01:00", "23:00–00:00"},
			"fetchedQuery": []string{sumQ(rangesDay(0), rangesDay(-1)), liveQ(rangesDay(0))}},
		map[string]any{"name": "ranges: yesterday", "route": "#/overview?period=day&date=2026-11-29", "status": st,
			"pageSeq": map[string]any{".hbars-x span": hourLabels(), stepperLabel("day"): []string{"Yesterday"}},
			"has":     []string{on("day")},
			"expect":  []string{"Showing Sun 29 Nov 2026, 00:00 to 24:00", "per hour", "All 6", "Sun 29 Nov 00:00", "24:00"}, "absent": []string{"24 h ago", "All 8"},
			"fetchedQuery": []string{sumQ(rangesDay(1), rangesDay(0)), pastQ(rangesDay(1), rangesDay(0)),
				fmt.Sprintf(`availability\?from=%d&to=%d&step=hour`, rangesMs(rangesDay(1)), rangesMs(rangesDay(0)))}},
		map[string]any{"name": "ranges: an older day", "route": "#/overview?period=day&date=2026-11-28", "status": st,
			"pageSeq": map[string]any{stepperLabel("day"): []string{"Sat 28 Nov"}}, "has": []string{on("day")}, "none": []string{"form.ov-custom"},
			"expect": []string{"Showing Sat 28 Nov 2026, 00:00 to 24:00", "All 6"}, "fetchedQuery": []string{sumQ(rangesDay(2), rangesDay(1))}},
		// weeks: Monday to Sunday; this week holds now (its later days are empty)
		map[string]any{"name": "ranges: last 7 days", "route": "#/overview?period=7d", "status": st,
			"pageSeq": map[string]any{".hbars-x span": []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun", "Today"}, ".ov-per .lbl": rangesControl[:3]},
			"has":     []string{on("week")}, "none": []string{".pst.on[data-span=day]"},
			"expect":       []string{"Showing Mon 23 Nov 16:00 to now", "per day", "All 8", "24 h ago"},
			"titles":       []string{"Mon 23 Nov, from 16:00", "Tue 24 Nov · ", "Mon 30 Nov, so far"},
			"fetchedQuery": []string{sumQ(to24.Add(-7*24*time.Hour), to24)}},
		map[string]any{"name": "ranges: this week", "route": "#/overview?period=week&date=2026-11-30", "status": st,
			"pageSeq": map[string]any{".hbars-x span": []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}, stepperLabel("week"): []string{"This week"}},
			"has":     []string{on("week"), "button[data-step=next][title^=Forward]"}, "titles": []string{"Forward to the last 7 days", "Mon 30 Nov, so far"},
			"expect":       []string{"Showing Mon 30 Nov to Sun 6 Dec 2026", "per day", "All 8", "24 h ago"},
			"fetchedQuery": []string{sumQ(rangesDay(0), rangesDay(-7)), liveQ(rangesDay(0))}},
		map[string]any{"name": "ranges: a past week", "route": "#/overview?period=week&date=2026-11-16", "status": st,
			"pageSeq": map[string]any{stepperLabel("week"): []string{"16–22 Nov"}}, "has": []string{on("week")},
			"expect": []string{"Showing Mon 16 Nov to Sun 22 Nov 2026", "All 6", "Sun 22 Nov 00:00"}, "absent": []string{"24 h ago"},
			"fetchedQuery": []string{sumQ(rangesDay(14), rangesDay(7)), pastQ(rangesDay(14), rangesDay(7))}},
		// months: by name; this month holds now
		map[string]any{"name": "ranges: last 30 days", "route": "#/overview?period=30d", "status": st,
			"pageSeq":      map[string]any{".hbars-x span": axis30},
			"has":          []string{on("month")},
			"expect":       []string{"Showing Sat 31 Oct 16:00 to now", "per day", "All 8"},
			"titles":       []string{"Sat 31 Oct, from 16:00", "Mon 30 Nov, so far"},
			"fetchedQuery": []string{sumQ(to24.Add(-30*24*time.Hour), to24)}},
		map[string]any{"name": "ranges: this month", "route": "#/overview?period=month&date=2026-11", "status": st,
			"pageSeq": map[string]any{stepperLabel("month"): []string{"November"}}, "has": []string{on("month"), "button[data-step=next][title^=Forward]"}, "titles": []string{"Forward to the last 30 days"},
			"expect":       []string{"Showing 1 Nov to 30 Nov 2026", "per day", "All 8", "24 h ago"},
			"fetchedQuery": []string{sumQ(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), rangesDay(-1))}},
		map[string]any{"name": "ranges: a past month", "route": "#/overview?period=month&date=2026-10", "status": st,
			"pageSeq": map[string]any{stepperLabel("month"): []string{"October"}}, "has": []string{on("month")},
			"expect": []string{"Showing 1 Oct to 31 Oct 2026", "All 6", "Sat 31 Oct 00:00"}, "absent": []string{"24 h ago"}},
		map[string]any{"name": "ranges: all time", "route": "#/overview?period=all", "status": st,
			"has": []string{"button.on[data-seg=all][aria-pressed=true]", ".ov-per.nostep", "select.ov-per-menu option[value=all][selected]"}, "none": []string{".pst.on"},
			"expect": []string{"Showing", "per day", "All 8"}},
		// an address that cannot be drawn says why and shows the last 24 hours
		map[string]any{"name": "ranges: a day in the future", "route": "#/overview?period=day&date=2026-12-05", "status": st,
			"has":    []string{on("day")},
			"expect": []string{"That address cannot be drawn: The day 2026-12-05 is in the future. Showing the last 24 hours.", "Showing Sun 29 Nov 16:00 to now", "All 8"}},
		map[string]any{"name": "ranges: a month that is no month", "route": "#/overview?period=month&date=2026-13", "status": st,
			"expect": []string{`"2026-13" is not a month: write it YYYY-MM.`}},
		// custom: a past range of days, drawn day by day, its days in the form
		map[string]any{"name": "ranges: a custom range", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"pageSeq": map[string]any{".hbars-x span": []string{"Tue", "Wed", "Thu", "Fri", "Sat"}, ".ov-per .lbl": rangesControl[:3]},
			"has":     []string{"button.on[data-seg=custom]", ".ov-per.nostep", "form.ov-custom", "input[name=from][value='2026-11-10']", "input[name=to][value='2026-11-14']", "select.ov-per-menu option[value=custom][selected]"},
			"none":    []string{".pst.on"},
			"expect":  []string{"Showing 10–14 Nov 2026", "per day", "All 6", "Sat 14 Nov 00:00"}, "absent": []string{"24 h ago", "cannot be drawn"},
			"fetchedQuery": []string{sumQ(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC))}},
		// a custom range that ends today holds now: the live requests count
		map[string]any{"name": "ranges: a custom range to today", "route": "#/overview?period=custom&from=2026-11-28&to=2026-11-30", "status": st,
			"expect": []string{"28–30 Nov 2026 · to today", "All 8", "24 h ago"}},
		// a custom single day is drawn hour by hour (the day stepper is the way to step days)
		map[string]any{"name": "ranges: a custom day", "route": "#/overview?period=custom&from=2026-11-01&to=2026-11-01", "status": st,
			"pageSeq": map[string]any{".hbars-x span": hourLabels()},
			"has":     []string{"button.on[data-seg=custom]", "form.ov-custom"}, "none": []string{".pst.on"},
			"expect": []string{"Sun 1 Nov 2026", "per hour", "All 6"}},
		// a custom range that cannot be drawn says why (in its form) and shows the last 24 hours
		map[string]any{"name": "ranges: custom, from after to", "route": "#/overview?period=custom&from=2026-11-20&to=2026-11-10", "status": st,
			"has":    []string{"button.on[data-seg=custom]", "form.ov-custom"},
			"expect": []string{"That range cannot be drawn: The from-day is after the to-day. Showing the last 24 hours.", "Showing Sun 29 Nov 16:00 to now"}, "absent": []string{"That address cannot be drawn"}},
		map[string]any{"name": "ranges: custom, in the future", "route": "#/overview?period=custom&from=2026-11-20&to=2026-12-05", "status": st,
			"expect": []string{"The to-day is in the future.", "Showing Sun 29 Nov 16:00 to now"}},
		map[string]any{"name": "ranges: custom, no days", "route": "#/overview?period=custom", "status": st,
			"expect": []string{"Pick a from-day and a to-day.", "Showing Sun 29 Nov 16:00 to now"}},
		map[string]any{"name": "ranges: custom, too long", "route": "#/overview?period=custom&from=2025-01-01&to=2026-11-30", "status": st,
			"expect": []string{"A custom range is at most 366 days."}},
		// Custom's form: Apply draws the days typed; days that cannot be drawn stay with the reason
		map[string]any{"name": "ranges: custom, apply", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"click": []any{map[string]any{"type": "input[name=from]", "value": "2026-11-02"}, map[string]any{"type": "input[name=to]", "value": "2026-11-03"}, "button[data-act=apply]"},
			"hash":  "#/overview?period=custom&from=2026-11-02&to=2026-11-03", "expect": []string{"2–3 Nov 2026"}},
		map[string]any{"name": "ranges: custom, apply refused", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st,
			"click": []any{map[string]any{"type": "input[name=from]", "value": "2026-11-20"}, "button[data-act=apply]"},
			"hash":  "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "expect": []string{"The from-day is after the to-day.", "10–14 Nov 2026"}},
		// the day stepper: back from the last 24 hours is today, then yesterday, then the older days; forward back again
		map[string]any{"name": "ranges: day back from the last 24 hours", "route": "#/overview", "status": st, "click": []string{prev("day")},
			"hash": "#/overview?period=day&date=2026-11-30", "pageSeq": map[string]any{stepperLabel("day"): []string{"Today"}}, "has": []string{on("day")}, "expect": []string{"All 8"}},
		map[string]any{"name": "ranges: day back from today", "route": "#/overview?period=day&date=2026-11-30", "status": st, "click": []string{prev("day")},
			"hash": "#/overview?period=day&date=2026-11-29", "pageSeq": map[string]any{stepperLabel("day"): []string{"Yesterday"}}, "expect": []string{"All 6"}},
		map[string]any{"name": "ranges: day back from yesterday", "route": "#/overview?period=day&date=2026-11-29", "status": st, "click": []string{prev("day")},
			"hash": "#/overview?period=day&date=2026-11-28", "pageSeq": map[string]any{stepperLabel("day"): []string{"Sat 28 Nov"}}},
		map[string]any{"name": "ranges: day forward from an older day", "route": "#/overview?period=day&date=2026-11-28", "status": st, "click": []string{next("day")},
			"hash": "#/overview?period=day&date=2026-11-29", "pageSeq": map[string]any{stepperLabel("day"): []string{"Yesterday"}}},
		map[string]any{"name": "ranges: day forward from today is the last 24 hours", "route": "#/overview?period=day&date=2026-11-30", "status": st, "click": []string{next("day")},
			"hash": "#/overview", "has": []string{on("day")}, "expect": []string{"Showing Sun 29 Nov 16:00 to now", "All 8"}},
		// the week stepper, from an unpressed stepper: one click presses it and steps
		map[string]any{"name": "ranges: week back from the last 24 hours", "route": "#/overview", "status": st, "click": []string{prev("week")},
			"hash": "#/overview?period=week&date=2026-11-30", "pageSeq": map[string]any{stepperLabel("week"): []string{"This week"}, stepperLabel("day"): []string{"Last 24 hours"}},
			"has": []string{on("week")}, "none": []string{".pst.on[data-span=day]"}},
		map[string]any{"name": "ranges: week back from this week", "route": "#/overview?period=week&date=2026-11-30", "status": st, "click": []string{prev("week")},
			"hash": "#/overview?period=week&date=2026-11-23", "pageSeq": map[string]any{stepperLabel("week"): []string{"Last week"}}},
		map[string]any{"name": "ranges: week back from last week", "route": "#/overview?period=week&date=2026-11-23", "status": st, "click": []string{prev("week")},
			"hash": "#/overview?period=week&date=2026-11-16", "pageSeq": map[string]any{stepperLabel("week"): []string{"16–22 Nov"}}},
		map[string]any{"name": "ranges: week forward from this week is the last 7 days", "route": "#/overview?period=week&date=2026-11-30", "status": st, "click": []string{next("week")},
			"hash": "#/overview?period=7d", "has": []string{on("week")}, "expect": []string{"Showing Mon 23 Nov 16:00 to now"}},
		// the month stepper
		map[string]any{"name": "ranges: month back from the last 30 days", "route": "#/overview?period=30d", "status": st, "click": []string{prev("month")},
			"hash": "#/overview?period=month&date=2026-11", "pageSeq": map[string]any{stepperLabel("month"): []string{"November"}}},
		map[string]any{"name": "ranges: month back from this month", "route": "#/overview?period=month&date=2026-11", "status": st, "click": []string{prev("month")},
			"hash": "#/overview?period=month&date=2026-10", "pageSeq": map[string]any{stepperLabel("month"): []string{"October"}}},
		map[string]any{"name": "ranges: month forward from a past month", "route": "#/overview?period=month&date=2026-10", "status": st, "click": []string{next("month")},
			"hash": "#/overview?period=month&date=2026-11", "expect": []string{"All 8"}},
		map[string]any{"name": "ranges: month forward from this month is the last 30 days", "route": "#/overview?period=month&date=2026-11", "status": st, "click": []string{next("month")},
			"hash": "#/overview?period=30d", "expect": []string{"Showing Sat 31 Oct 16:00 to now"}},
		// a stepper's label picks its rolling range
		map[string]any{"name": "ranges: click the week label", "route": "#/overview?period=day&date=2026-11-28", "status": st, "click": []string{"button[data-seg=week]"},
			"hash": "#/overview?period=7d", "has": []string{on("week")}, "pageSeq": map[string]any{stepperLabel("day"): []string{"Last 24 hours"}}},
		// a range that holds now, picked after a past one, shows the running requests: the date is dropped
		map[string]any{"name": "ranges: the last 24 hours after a past month shows the live requests", "route": "#/overview?period=month&date=2026-10", "status": st,
			"click": []string{"button[data-seg=day]"}, "hash": "#/overview", "expect": []string{"Showing Sun 29 Nov 16:00 to now", "All 8", "24 h ago"}, "absent": []string{"October"}},
		map[string]any{"name": "ranges: today after a past month shows the live requests", "route": "#/overview?period=month&date=2026-10", "status": st,
			"click": []string{prev("day")}, "hash": "#/overview?period=day&date=2026-11-30", "expect": []string{"All 8", "24 h ago"}},
		// clicks: All time, Custom from the last 24 hours (days that end today), Custom from a past day, the menu
		map[string]any{"name": "ranges: click All time", "route": "#/overview?period=day&date=2026-11-28", "status": st, "click": []string{"button[data-seg=all]"},
			"hash": "#/overview?period=all", "has": []string{"button.on[data-seg=all]"}, "expect": []string{"All 8"}},
		map[string]any{"name": "ranges: Custom from the last 24 hours", "route": "#/overview", "status": st, "click": []string{"button[data-seg=custom]"},
			"hash": "#/overview?period=custom&from=2026-11-29&to=2026-11-30", "expect": []string{"29–30 Nov 2026 · to today", "All 8"}},
		map[string]any{"name": "ranges: Custom from yesterday", "route": "#/overview?period=day&date=2026-11-29", "status": st, "click": []string{"button[data-seg=custom]"},
			"hash": "#/overview?period=custom&from=2026-11-29&to=2026-11-29", "expect": []string{"Sun 29 Nov 2026 · yesterday"}, "absent": []string{"to today"}},
		map[string]any{"name": "ranges: Custom from a past week", "route": "#/overview?period=week&date=2026-11-16", "status": st, "click": []string{"button[data-seg=custom]"},
			"hash": "#/overview?period=custom&from=2026-11-16&to=2026-11-22"},
		map[string]any{"name": "ranges: the menu", "route": "#/overview", "status": st, "width": 390,
			"click": []any{map[string]any{"type": "select.ov-per-menu", "value": "month"}},
			"hash":  "#/overview?period=30d", "has": []string{on("month")}, "expect": []string{"Showing Sat 31 Oct 16:00 to now"}},
		map[string]any{"name": "ranges: the menu, Custom", "route": "#/overview?period=day&date=2026-11-29", "status": st, "width": 390,
			"click": []any{map[string]any{"type": "select.ov-per-menu", "value": "custom"}},
			"hash":  "#/overview?period=custom&from=2026-11-29&to=2026-11-29"},
		// old links: today, yesterday and build 97's d2 .. d6 as of the day the link is opened; the old
		// day, week and month forms with or without a date
		map[string]any{"name": "ranges: an old today link", "route": "#/overview?period=today", "status": st,
			"has": []string{on("day")}, "pageSeq": map[string]any{stepperLabel("day"): []string{"Today"}}, "expect": []string{"Showing Mon 30 Nov 2026, 00:00 to 24:00", "All 8"}},
		map[string]any{"name": "ranges: an old yesterday link", "route": "#/overview?period=yesterday", "status": st,
			"pageSeq": map[string]any{stepperLabel("day"): []string{"Yesterday"}}, "expect": []string{"All 6"}},
		map[string]any{"name": "ranges: an old d3 link", "route": "#/overview?period=d3", "status": st,
			"pageSeq": map[string]any{stepperLabel("day"): []string{"Fri 27 Nov"}}, "none": []string{"form.ov-custom"},
			"expect": []string{"Showing Fri 27 Nov 2026, 00:00 to 24:00", "per hour", "All 6"}, "fetchedQuery": []string{sumQ(rangesDay(3), rangesDay(2))}},
		map[string]any{"name": "ranges: an old d6 link", "route": "#/overview?period=d6", "status": st,
			"pageSeq": map[string]any{stepperLabel("day"): []string{"Tue 24 Nov"}}},
		map[string]any{"name": "ranges: old day link", "route": "#/overview?period=day", "status": st,
			"pageSeq": map[string]any{stepperLabel("day"): []string{"Today"}}},
		map[string]any{"name": "ranges: old date link", "route": "#/overview?date=2026-11-20", "status": st,
			"has": []string{on("day")}, "pageSeq": map[string]any{stepperLabel("day"): []string{"Fri 20 Nov"}}},
		map[string]any{"name": "ranges: old week link", "route": "#/overview?period=week", "status": st,
			"has": []string{on("week")}, "expect": []string{"Showing Mon 23 Nov 16:00 to now"}},
		map[string]any{"name": "ranges: old dated week link (a Wednesday)", "route": "#/overview?period=week&date=2026-11-18", "status": st,
			"pageSeq": map[string]any{stepperLabel("week"): []string{"16–22 Nov"}}},
		map[string]any{"name": "ranges: old month link", "route": "#/overview?period=month", "status": st,
			"has": []string{on("month")}, "expect": []string{"Showing Sat 31 Oct 16:00 to now"}},
		map[string]any{"name": "ranges: old dated month link", "route": "#/overview?period=month&date=2026-10-05", "status": st,
			"pageSeq": map[string]any{stepperLabel("month"): []string{"October"}}, "expect": []string{"Showing 1 Oct to 31 Oct 2026"}},
	}})

	// the empty states name the range
	empty := ovFetch(rangesNow, []any{}, true)
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": empty, "cases": []any{
		map[string]any{"name": "ranges: none yesterday", "route": "#/overview?period=day&date=2026-11-29", "status": st, "expect": []string{"No requests yesterday", "No requests yesterday."}},
		map[string]any{"name": "ranges: none today", "route": "#/overview?period=day&date=2026-11-30", "status": st, "expect": []string{"No requests today"}},
		map[string]any{"name": "ranges: none on an older day", "route": "#/overview?period=day&date=2026-11-25", "status": st, "expect": []string{"No requests on this day"}},
		map[string]any{"name": "ranges: none in a week", "route": "#/overview?period=7d", "status": st, "expect": []string{"No requests in the last 7 days"}},
		map[string]any{"name": "ranges: none this week", "route": "#/overview?period=week&date=2026-11-30", "status": st, "expect": []string{"No requests this week"}},
		map[string]any{"name": "ranges: none in that week", "route": "#/overview?period=week&date=2026-11-16", "status": st, "expect": []string{"No requests in that week"}},
		map[string]any{"name": "ranges: none in a month", "route": "#/overview?period=30d", "status": st, "expect": []string{"No requests in the last 30 days"}},
		map[string]any{"name": "ranges: none in that month", "route": "#/overview?period=month&date=2026-10", "status": st, "expect": []string{"No requests in that month"}},
		map[string]any{"name": "ranges: none in a custom range", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "status": st, "expect": []string{"No requests in this range"}},
		map[string]any{"name": "ranges: none yet", "route": "#/overview?period=all", "status": st, "expect": []string{"No requests yet"}},
	}})

	// the stored default round-trips through Customize, and Reset forgets it
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(), "cases": []any{
		map[string]any{"name": "ranges: Customize opens on the last 7 days", "route": "#/overview", "status": st,
			"click": []any{".ov-head .acts button", map[string]any{"type": "select[aria-label^=Default]", "value": "7d"}, ".dlg-foot button.pri"},
			"has":   []string{on("week")}, "expect": []string{"Showing Mon 23 Nov 16:00 to now"}, "hash": "#/overview"},
		map[string]any{"name": "ranges: the default is kept", "route": "#/overview", "status": st,
			"has": []string{on("week")}, "expect": []string{"Showing Mon 23 Nov 16:00 to now"}},
		// the stored default is written as no period; another range is written
		map[string]any{"name": "ranges: the last 24 hours, against a stored default", "route": "#/overview", "status": st, "click": []string{"button[data-seg=day]"},
			"hash": "#/overview?period=24h", "expect": []string{"Showing Sun 29 Nov 16:00 to now"}},
		map[string]any{"name": "ranges: Customize shows the stored default", "route": "#/overview", "status": st, "click": []string{".ov-head .acts button"},
			"pageHas": []string{"select[aria-label^=Default] option[value='7d'][selected]"}, "pageNone": []string{"select[aria-label^=Default] option[value=custom]", "select[aria-label^=Default] option[value=d2]"},
			"pageCount": map[string]any{"select[aria-label^=Default] option": 6}},
		map[string]any{"name": "ranges: Reset", "route": "#/overview", "status": st, "click": []string{".ov-head .acts button", ".dlg-foot button"},
			"has": []string{on("day")}, "expect": []string{"Showing Sun 29 Nov 16:00 to now"}},
	}})

	// a stored default of an older page ("week") opens on the last 7 days
	uiExec(t, map[string]any{"shell": "next", "app": true, "now": rangesNow.Format(time.RFC3339), "tz": "UTC", "fetch": rangesFetch(),
		"modules": []string{"_fixture/fx-overview-old-default.js"}, "cases": []any{
			map[string]any{"name": "ranges: an old stored week", "route": "#/overview", "status": st,
				"has": []string{on("week")}, "expect": []string{"Showing Mon 23 Nov 16:00 to now"}},
		}})

	// the days follow the viewer's zone: 06:30 UTC on Tue 24 Nov is Monday 23 Nov in Los Angeles
	if _, err := time.LoadLocation("America/Los_Angeles"); err == nil {
		at := time.Date(2026, 11, 24, 6, 30, 0, 0, time.UTC)
		uiExec(t, map[string]any{"shell": "next", "app": true, "now": at.Format(time.RFC3339), "tz": "America/Los_Angeles", "fetch": ovFetch(at, ovRequests(at), true), "cases": []any{
			map[string]any{"name": "ranges: LA today", "route": "#/overview", "status": ovStatus(at), "click": []string{prev("day")},
				"hash": "#/overview?period=day&date=2026-11-23", "expect": []string{"Showing Mon 23 Nov 2026, 00:00 to 24:00"}},
		}})
	}
}

// The pure functions of core/period.js, called directly under node: the
// address of each range (new forms, old links, bad and future dates), the
// stored defaults, the custom checks, the bounds and words of calendar
// weeks and months (month ends, a leap February, a week across the year and
// across the end of summer time), and the three steppers' labels and steps.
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
const iso = t => new Date(t).toISOString();
const out = {};
for (const [k, q] of Object.entries(JSON.parse(process.argv[3]))) out['q:' + k] = m.rangeOfQuery(q, q.stored, now);
for (const v of ['day', 'week', 'month', 'all', 'custom', 'today', 'yesterday', 'd3', 'nonsense', undefined]) out['def:' + v] = m.defaultRange(v);
for (const [f, t] of [['', ''], ['2026-11-31', '2026-12-01'], ['2026-11-02', '2026-11-01'], ['2026-11-01', '2026-11-02'], ['2026-12-01', '2026-12-01'], ['2025-11-30', '2026-11-30'], ['2025-11-29', '2026-11-30']]) out['err:' + f + '..' + t] = m.customError(f, t, now);
const p7 = m.periodOf({ id: '7d' }, now, 0);
out['7d'] = { n: p7.buckets.length, first: iso(p7.buckets[0]), labels: p7.labels };
const w = m.periodOf({ id: 'custom', from: '2026-10-26', to: '2026-11-01' }, now, 0);
out['dst'] = { n: w.buckets.length, label: w.label, last: iso(w.buckets[w.buckets.length - 1]) };
const d = m.periodOf({ id: 'custom', from: '2026-11-01', to: '2026-11-01' }, now, 0);
out['dstday'] = { n: d.buckets.length, step: d.step, label: d.label };
// the calendar ranges: bounds, buckets, words, whether they hold now
for (const [k, sel] of Object.entries({ 'day 1 Nov': { id: 'day', date: '2026-11-01' }, 'day today': { id: 'day', date: '2026-11-30' },
  'week dst': { id: 'week', date: '2026-10-26' }, 'week year': { id: 'week', date: '2025-12-29' }, 'week this': { id: 'week', date: '2026-11-30' },
  'month leap': { id: 'month', date: '2024-02' }, 'month dec': { id: 'month', date: '2025-12' }, 'month this': { id: 'month', date: '2026-11' } })) {
  const p = m.periodOf(sel, now, 0);
  out['p:' + k] = { from: iso(p.from), to: iso(p.to), n: p.buckets.length, step: p.step, label: p.label, words: p.words, current: p.current };
}
// the steppers of a range: the stepper of a span, [pressed, label, back, forward, back's name, forward's name]
const st = (sel, span) => { const p = m.periodOf(sel, now, 0); const s = m.stepperOf(span, p, now); return [s.on, s.label, s.prev, s.next, s.prevLabel, s.nextLabel]; };
const cases = { '24h day': [{ id: '24h' }, 'day'], '24h week': [{ id: '24h' }, 'week'], '24h month': [{ id: '24h' }, 'month'],
  'today': [{ id: 'day', date: '2026-11-30' }, 'day'], 'yesterday': [{ id: 'day', date: '2026-11-29' }, 'day'], 'older day': [{ id: 'day', date: '2026-11-28' }, 'day'],
  'last year day': [{ id: 'day', date: '2025-12-31' }, 'day'], 'new year day': [{ id: 'day', date: '2026-01-01' }, 'day'],
  '7d': [{ id: '7d' }, 'week'], 'this week': [{ id: 'week', date: '2026-11-30' }, 'week'], 'last week': [{ id: 'week', date: '2026-11-23' }, 'week'],
  'older week': [{ id: 'week', date: '2026-11-16' }, 'week'], 'week of two months': [{ id: 'week', date: '2026-10-26' }, 'week'], 'week of two years': [{ id: 'week', date: '2025-12-29' }, 'week'],
  '30d': [{ id: '30d' }, 'month'], 'this month': [{ id: 'month', date: '2026-11' }, 'month'], 'older month': [{ id: 'month', date: '2026-10' }, 'month'],
  'month last year': [{ id: 'month', date: '2025-12' }, 'month'], 'january': [{ id: 'month', date: '2026-01' }, 'month'],
  'week, day stepper': [{ id: 'week', date: '2026-11-16' }, 'day'], 'all, month stepper': [{ id: 'all' }, 'month'] };
for (const [k, [sel, span]] of Object.entries(cases)) out['s:' + k] = st(sel, span);
console.log(JSON.stringify(out));
`
	if err := os.WriteFile(filepath.Join(dir, "check.mjs"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	queries := map[string]map[string]string{
		"none": {}, "stored week": {"stored": "week"}, "stored custom": {"stored": "custom"}, "stored today": {"stored": "today"}, "unknown": {"period": "fortnight"},
		// the rolling ranges and All time
		"24h": {"period": "24h"}, "7d": {"period": "7d"}, "30d": {"period": "30d"}, "all": {"period": "all"},
		// days: the new form, the old named links, the old undated and dated links
		"today": {"period": "today"}, "yesterday": {"period": "yesterday"}, "d2": {"period": "d2"}, "d6": {"period": "d6"}, "d6 stored": {"stored": "d6"},
		"day": {"period": "day"}, "day today": {"period": "day", "date": "2026-11-30"}, "day past": {"period": "day", "date": "2026-11-20"}, "date alone": {"date": "2026-01-05"},
		"day future": {"period": "day", "date": "2026-12-01"}, "day no such day": {"period": "day", "date": "2026-02-30"}, "day garbage": {"period": "day", "date": "yesterday"},
		"day year 50": {"period": "day", "date": "0050-01-01"}, "day month form": {"period": "day", "date": "2026-11"},
		// weeks: any day reads as its Monday; across the year; not begun
		"week": {"period": "week"}, "week this": {"period": "week", "date": "2026-11-30"}, "week this, Sunday": {"period": "week", "date": "2026-12-06"},
		"week past": {"period": "week", "date": "2026-11-18"}, "week year": {"period": "week", "date": "2026-01-01"},
		"week future": {"period": "week", "date": "2026-12-07"}, "week garbage": {"period": "week", "date": "2026-W48"},
		// months: YYYY-MM or a day of it; month ends; not begun
		"month": {"period": "month"}, "month this": {"period": "month", "date": "2026-11"}, "month old form": {"period": "month", "date": "2026-02-10"},
		"month end": {"period": "month", "date": "2026-01-31"}, "month future": {"period": "month", "date": "2026-12"}, "month garbage": {"period": "month", "date": "2026-13"},
		"custom": {"period": "custom", "from": "2026-11-01", "to": "2026-11-05"}, "custom bad": {"period": "custom", "from": "2026-11-05", "to": "2026-11-01"},
	}
	qj, _ := json.Marshal(queries)
	// 22:00 in Los Angeles on Mon 30 Nov 2026 (06:00 UTC on Tuesday 1 Dec): 1 Dec is still the future there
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
		"q:none": `{"id":"24h"}`, "q:stored week": `{"id":"7d"}`, "q:stored custom": `{"id":"24h"}`, "q:stored today": `{"date":"2026-11-30","id":"day"}`, "q:unknown": `{"id":"24h"}`,
		"q:24h": `{"id":"24h"}`, "q:7d": `{"id":"7d"}`, "q:30d": `{"id":"30d"}`, "q:all": `{"id":"all"}`,
		// today, yesterday and build 97's d2 .. d6: the day as of opening (Mon 30 Nov in Los Angeles); a stored d6 is the default
		"q:today": `{"date":"2026-11-30","id":"day"}`, "q:yesterday": `{"date":"2026-11-29","id":"day"}`,
		"q:d2": `{"date":"2026-11-28","id":"day"}`, "q:d6": `{"date":"2026-11-24","id":"day"}`, "q:d6 stored": `{"id":"24h"}`,
		"q:day": `{"date":"2026-11-30","id":"day"}`, "q:day today": `{"date":"2026-11-30","id":"day"}`, "q:day past": `{"date":"2026-11-20","id":"day"}`,
		"q:date alone":      `{"date":"2026-01-05","id":"day"}`,
		"q:day future":      `{"error":"The day 2026-12-01 is in the future.","id":"24h"}`,
		"q:day no such day": `{"error":"\"2026-02-30\" is not a day: write it YYYY-MM-DD.","id":"24h"}`,
		"q:day garbage":     `{"error":"\"yesterday\" is not a day: write it YYYY-MM-DD.","id":"24h"}`,
		"q:day year 50":     `{"error":"\"0050-01-01\" is not a day: write it YYYY-MM-DD.","id":"24h"}`,
		"q:day month form":  `{"error":"\"2026-11\" is not a day: write it YYYY-MM-DD.","id":"24h"}`,
		"q:week":            `{"id":"7d"}`, "q:week this": `{"date":"2026-11-30","id":"week"}`, "q:week this, Sunday": `{"date":"2026-11-30","id":"week"}`,
		"q:week past": `{"date":"2026-11-16","id":"week"}`, "q:week year": `{"date":"2025-12-29","id":"week"}`,
		"q:week future":  `{"error":"The week 2026-12-07 is in the future.","id":"24h"}`,
		"q:week garbage": `{"error":"\"2026-W48\" is not a week: write it YYYY-MM-DD.","id":"24h"}`,
		"q:month":        `{"id":"30d"}`, "q:month this": `{"date":"2026-11","id":"month"}`, "q:month old form": `{"date":"2026-02","id":"month"}`,
		"q:month end":     `{"date":"2026-01","id":"month"}`,
		"q:month future":  `{"error":"The month 2026-12 is in the future.","id":"24h"}`,
		"q:month garbage": `{"error":"\"2026-13\" is not a month: write it YYYY-MM.","id":"24h"}`,
		"q:custom":        `{"from":"2026-11-01","id":"custom","to":"2026-11-05"}`,
		"q:custom bad":    `{"error":"The from-day is after the to-day.","from":"2026-11-05","id":"24h","to":"2026-11-01","want":"custom"}`,
		"def:day":         `"today"`, "def:week": `"7d"`, "def:month": `"30d"`, "def:all": `"all"`, "def:custom": `"24h"`, "def:today": `"today"`, "def:yesterday": `"yesterday"`, "def:d3": `"24h"`, "def:nonsense": `"24h"`, "def:undefined": `"24h"`,
		"err:..":                     `"Pick a from-day and a to-day."`,
		"err:2026-11-31..2026-12-01": `"A day is written YYYY-MM-DD."`,
		"err:2026-11-02..2026-11-01": `"The from-day is after the to-day."`,
		"err:2026-11-01..2026-11-02": `""`,
		"err:2026-12-01..2026-12-01": `"The from-day is in the future."`,
		"err:2025-11-30..2026-11-30": `""`,
		"err:2025-11-29..2026-11-30": `"A custom range is at most 366 days."`,
		// 7 x 24 hours back from 23:00 local is 23:00 on Mon 23 Nov: a partial Monday, six whole days, today so far
		"7d": `{"first":"2026-11-24T07:00:00.000Z","labels":["Mon","Tue","Wed","Thu","Fri","Sat","Sun","Today"],"n":8}`,
		// a custom week across the end of summer time: seven local days, the last starting at 07:00 UTC (winter)
		"dst": `{"label":"26 Oct – 1 Nov 2026","last":"2026-11-01T07:00:00.000Z","n":7}`,
		// the 25-hour day is 25 hourly buckets
		"dstday":      `{"label":"Sun 1 Nov 2026","n":25,"step":"hour"}`,
		"p:day 1 Nov": `{"current":false,"from":"2026-11-01T07:00:00.000Z","label":"Sun 1 Nov 2026, 00:00 to 24:00","n":25,"step":"hour","to":"2026-11-02T08:00:00.000Z","words":"on this day"}`,
		"p:day today": `{"current":true,"from":"2026-11-30T08:00:00.000Z","label":"Mon 30 Nov 2026, 00:00 to 24:00","n":24,"step":"hour","to":"2026-12-01T08:00:00.000Z","words":"today"}`,
		// a calendar week across the end of summer time: Monday to Monday, local midnights
		"p:week dst":  `{"current":false,"from":"2026-10-26T07:00:00.000Z","label":"Mon 26 Oct to Sun 1 Nov 2026","n":7,"step":"day","to":"2026-11-02T08:00:00.000Z","words":"in that week"}`,
		"p:week year": `{"current":false,"from":"2025-12-29T08:00:00.000Z","label":"Mon 29 Dec 2025 to Sun 4 Jan 2026","n":7,"step":"day","to":"2026-01-05T08:00:00.000Z","words":"in that week"}`,
		"p:week this": `{"current":true,"from":"2026-11-30T08:00:00.000Z","label":"Mon 30 Nov to Sun 6 Dec 2026","n":7,"step":"day","to":"2026-12-07T08:00:00.000Z","words":"this week"}`,
		// month ends: a leap February, December into the next year
		"p:month leap": `{"current":false,"from":"2024-02-01T08:00:00.000Z","label":"1 Feb to 29 Feb 2024","n":29,"step":"day","to":"2024-03-01T08:00:00.000Z","words":"in that month"}`,
		"p:month dec":  `{"current":false,"from":"2025-12-01T08:00:00.000Z","label":"1 Dec to 31 Dec 2025","n":31,"step":"day","to":"2026-01-01T08:00:00.000Z","words":"in that month"}`,
		"p:month this": `{"current":true,"from":"2026-11-01T07:00:00.000Z","label":"1 Nov to 30 Nov 2026","n":30,"step":"day","to":"2026-12-01T08:00:00.000Z","words":"this month"}`,
		// the steppers: [pressed, label, back, forward, back's name, forward's name]
		"s:24h day":            `[true,"Last 24 hours",{"date":"2026-11-30","period":"day"},null,"Previous day","Next day"]`,
		"s:24h week":           `[false,"Last 7 days",{"date":"2026-11-30","period":"week"},null,"Previous week","Next week"]`,
		"s:24h month":          `[false,"Last 30 days",{"date":"2026-11","period":"month"},null,"Previous month","Next month"]`,
		"s:today":              `[true,"Today",{"date":"2026-11-29","period":"day"},{"period":"24h"},"Previous day","Forward to the last 24 hours"]`,
		"s:yesterday":          `[true,"Yesterday",{"date":"2026-11-28","period":"day"},{"date":"2026-11-30","period":"day"},"Previous day","Next day"]`,
		"s:older day":          `[true,"Sat 28 Nov",{"date":"2026-11-27","period":"day"},{"date":"2026-11-29","period":"day"},"Previous day","Next day"]`,
		"s:last year day":      `[true,"Wed 31 Dec 2025",{"date":"2025-12-30","period":"day"},{"date":"2026-01-01","period":"day"},"Previous day","Next day"]`,
		"s:new year day":       `[true,"Thu 1 Jan",{"date":"2025-12-31","period":"day"},{"date":"2026-01-02","period":"day"},"Previous day","Next day"]`,
		"s:7d":                 `[true,"Last 7 days",{"date":"2026-11-30","period":"week"},null,"Previous week","Next week"]`,
		"s:this week":          `[true,"This week",{"date":"2026-11-23","period":"week"},{"period":"7d"},"Previous week","Forward to the last 7 days"]`,
		"s:last week":          `[true,"Last week",{"date":"2026-11-16","period":"week"},{"date":"2026-11-30","period":"week"},"Previous week","Next week"]`,
		"s:older week":         `[true,"16–22 Nov",{"date":"2026-11-09","period":"week"},{"date":"2026-11-23","period":"week"},"Previous week","Next week"]`,
		"s:week of two months": `[true,"26 Oct – 1 Nov",{"date":"2026-10-19","period":"week"},{"date":"2026-11-02","period":"week"},"Previous week","Next week"]`,
		"s:week of two years":  `[true,"29 Dec 2025 – 4 Jan 2026",{"date":"2025-12-22","period":"week"},{"date":"2026-01-05","period":"week"},"Previous week","Next week"]`,
		"s:30d":                `[true,"Last 30 days",{"date":"2026-11","period":"month"},null,"Previous month","Next month"]`,
		"s:this month":         `[true,"November",{"date":"2026-10","period":"month"},{"period":"30d"},"Previous month","Forward to the last 30 days"]`,
		"s:older month":        `[true,"October",{"date":"2026-09","period":"month"},{"date":"2026-11","period":"month"},"Previous month","Next month"]`,
		"s:month last year":    `[true,"December 2025",{"date":"2025-11","period":"month"},{"date":"2026-01","period":"month"},"Previous month","Next month"]`,
		"s:january":            `[true,"January",{"date":"2025-12","period":"month"},{"date":"2026-02","period":"month"},"Previous month","Next month"]`,
		// an unpressed stepper shows its rolling range; its back arrow goes to the current unit
		"s:week, day stepper":  `[false,"Last 24 hours",{"date":"2026-11-30","period":"day"},null,"Previous day","Next day"]`,
		"s:all, month stepper": `[false,"Last 30 days",{"date":"2026-11","period":"month"},null,"Previous month","Next month"]`,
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
