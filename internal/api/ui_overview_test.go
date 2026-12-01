package api

import (
	"strings"
	"testing"
	"time"
)

// The Overview (UI slice 1c), drawn on fixture answers: the request log,
// its summary, the availability series and a status of six machines.
// Generic names only; none of the design's sample strings is used.

const (
	ovA, ovB, ovC, ovD, ovE, ovF = "02:00:00:00:00:21", "02:00:00:00:00:22", "02:00:00:00:00:23", "02:00:00:00:00:24", "02:00:00:00:00:25", "02:00:00:00:00:26"
)

func ovStatus(now time.Time) map[string]any {
	iso := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339Nano) }
	node := func(id, name string, extra map[string]any) map[string]any {
		n := map[string]any{"id": id, "hostname": name, "online": true, "total_mib": 8192, "free_mib": 2048, "holder": "", "claimed_by": "",
			"excluded": false, "excluded_by": "", "quarantined": nil, "missing_since": nil, "free_at": nil, "settling": "", "settle_until": nil}
		for k, v := range extra {
			n[k] = v
		}
		return n
	}
	agent := func(id, name string, extra map[string]any) map[string]any {
		a := map[string]any{"id": id, "name": name, "state": "active", "paused": false, "placeable": true, "last_seen_ago_s": 1, "stats": map[string]any{"headline_temp_c": 58.0}}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	return map[string]any{
		"time": iso(0), "membership": "agents",
		"instances": []any{
			map[string]any{"profile": "alpha", "state": "ready", "in_flight": 1, "parallel": 2,
				"nodes": []any{map[string]any{"id": ovA, "role": "host", "share": 0.6}, map[string]any{"id": ovB, "role": "helper", "share": 0.4}}},
			map[string]any{"profile": "beta", "state": "starting", "load_progress": 0.3, "nodes": []any{map[string]any{"id": ovC, "role": "host", "share": 1.0}}},
		},
		"queue":       []any{map[string]any{"profile": "beta", "waiters": 1, "claim": []any{ovC}}},
		"quarantines": []any{map[string]any{"node": ovE, "until": iso(5 * time.Minute), "reason": "preflight_failed", "message": "the pre-load check failed"}},
		"view": map[string]any{"age": 0, "connected": true, "nodes": []any{
			node(ovA, "node-a", map[string]any{"holder": "alpha"}),
			node(ovB, "node-b", map[string]any{"holder": "alpha"}),
			node(ovC, "node-c", map[string]any{"holder": "beta"}),
			node(ovD, "node-d", map[string]any{"claimed_by": "gamma", "free_at": iso(12 * time.Second), "free_basis": "settle"}),
			node(ovE, "node-e", map[string]any{"quarantined": iso(-time.Minute)}),
			node(ovF, "node-f", map[string]any{"excluded": true, "excluded_by": ovF}),
		}},
		"agents": []any{
			agent(ovA, "node-a", nil), agent(ovB, "node-b", map[string]any{"chip": "Chip X"}), agent(ovC, "node-c", map[string]any{"devices": []any{map[string]any{"name": "Device Y"}}}), agent(ovD, "node-d", nil),
			agent(ovE, "node-e", map[string]any{"stats": map[string]any{"headline_temp_c": 80.0}}),
			agent(ovF, "node-f", map[string]any{"excluded": true, "excluded_by": ovF, "excluded_actor": "anonymous", "excluded_at": iso(-time.Hour)}),
		},
	}
}

func ovRequests(now time.Time) []any {
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	served := []any{map[string]any{"id": ovA, "name": "node-a", "role": "host"}, map[string]any{"id": ovB, "name": "node-b", "role": "helper"}}
	row := func(id int, extra map[string]any) map[string]any {
		r := map[string]any{"id": id, "kind": "v1", "profile": "alpha", "nodes": []any{}, "tokens_in": nil, "tokens_out": nil, "prefill_tps": nil, "decode_tps": nil}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	return []any{
		row(16, map[string]any{"status": "queued", "profile": "beta", "queued_at": ms(-30 * time.Second), "live": true}),
		row(15, map[string]any{"status": "running", "queued_at": ms(-10 * time.Second), "started_at": ms(-9 * time.Second), "tokens_in": 2460, "prefill_tps": 412.0, "tokens_out": 318, "decode_tps": 14.1, "live": true, "nodes": served}),
		row(14, map[string]any{"status": "done", "queued_at": ms(-time.Minute), "started_at": ms(-time.Minute), "duration_ms": 42500, "tokens_in": 1840, "prefill_tps": 418.0, "tokens_out": 612, "decode_tps": 14.4, "nodes": served}),
		row(13, map[string]any{"status": "failed", "reason": "cut", "message": "the zone dropped the connection", "queued_at": ms(-2 * time.Minute), "started_at": ms(-2 * time.Minute), "duration_ms": 8200, "tokens_in": 1120, "tokens_out": 37, "nodes": served}),
		row(12, map[string]any{"status": "refused", "reason": "queue_timeout", "message": "it waited longer than the queue time limit", "queued_at": ms(-20 * time.Minute), "wait_ms": 600000}),
		row(11, map[string]any{"status": "cancelled", "reason": "client_left", "message": "cancelled by the app that sent it", "queued_at": ms(-3 * time.Minute), "started_at": ms(-3 * time.Minute), "duration_ms": 4000, "tokens_in": 640, "tokens_out": 21, "nodes": served}),
	}
}

func ovFetch(now time.Time, rows []any, on bool) map[string]any {
	hour := now.Truncate(time.Hour)
	cells := func(state string, busy int) []any {
		out := []any{}
		for i := 23; i >= 0; i-- {
			out = append(out, map[string]any{"start": hour.Add(-time.Duration(i) * time.Hour).UTC().Format(time.RFC3339), "state": state, "busy_level": busy})
		}
		return out
	}
	series := []any{}
	for _, n := range []struct{ id, name, state string }{{ovA, "node-a", "in_use"}, {ovB, "node-b", "in_use"}, {ovC, "node-c", "loading"}, {ovD, "node-d", "free"}, {ovE, "node-e", "down"}, {ovF, "node-f", "off"}} {
		series = append(series, map[string]any{"id": n.id, "name": n.name, "cells": cells(n.state, 3)})
	}
	begins := now.Add(-48 * time.Hour).UnixMilli()
	if !on {
		begins = 0
	}
	total := 0
	if on {
		total = len(rows)
	}
	return map[string]any{
		"/api/requests": map[string]any{"requests": rows, "on": on, "history_begins_at": begins},
		"/api/requests/summary": map[string]any{"totals": map[string]any{"requests": total, "tokens_in": 291300 * total / 6, "tokens_out": 84900 * total / 6},
			"series": []any{}, "live": map[string]any{"queued": 0, "running": 0}, "on": on, "history_begins_at": begins, "oldest_ts": begins},
		"/api/nodes/availability": map[string]any{"recording": on, "nodes": series},
		"/api/models":             map[string]any{"models": []any{}},
		"/api/config/settings":    map[string]any{"settings": map[string]any{"requests_live_timings": false}},
	}
}

// Every row state, the zones in the design's words, the strip, the pin on
// the first running request and its highlight, the pills and dropdowns.
func TestUINextOverview(t *testing.T) {
	now := time.Now()
	st := ovStatus(now)
	fetch := ovFetch(now, ovRequests(now), true)
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": fetch, "cases": []any{
		map[string]any{"name": "overview: every row state", "route": "#/overview", "status": st,
			"expect": []string{"Last 24 hours", "Last 7 days", "Last 30 days", "All time", "Custom", "Customize", "View 24-hour report",
				"Tokens", "tokens in", "tokens out", "per hour", "Requests", "Queued", "Running", "Done", "Failed", "Cancelled", "All 6",
				"Status and length", "Started at", "In tok/s", "Out tok/s", "Not started", "queued ", "42.5 s", "8.2 s", "4.0 s", "10 min", "2,460", "412", "14.1"},
			"has": []string{"tr.fail", "tr.canc", "[data-run-start]", "span[title^='Failed:']", "span[title^='Refused:']", "span[title^='Cancelled']", "button.zb.on[data-zones='15']"}},
		map[string]any{"name": "overview: zones in the design's words", "route": "#/overview", "status": st,
			"expect": []string{"ALL ZONES", "3 in use", "1 free", "1 down", "1 off", "Sort: needs attention first", "Chip: any", "Memory: any", "Temperature: any",
				"Status", "Zone", "Doing", "Memory", "Temp", "24 h ago", "Availability, hour by hour", "now",
				"In use", "Host 60%", "Helper 40%", "Loading", "30% loaded", "Free in 1", "Next: ", "gamma", "Set aside", "Load failed, back at",
				"Off", "Switched off by you", " | Chip X", " | Device Y", "6.0 / 8.0 GB", "58 °C", "Colour key", "Showing 6 of 6"},
			// the pinned running request outlines node-a and node-b as one box; the rest are dimmed
			"has": []string{".zsc.dim", "div.zr.hi.g-top[data-zone='" + ovA + "']", "div.zr.hi.g-bot[data-zone='" + ovB + "']", ".avail i.use3", ".avail i.load", ".avail i.down", ".avail i.off"}},
		// clicking the pinned toggle drops the pin; another one pins its own zones
		map[string]any{"name": "overview: unpin", "route": "#/overview", "status": st, "click": []string{"button[data-zones='15']"},
			"none": []string{".zr.hi", ".zsc.dim", "button.zb.on"}},
		map[string]any{"name": "overview: a queued request shows the zone it waits for", "route": "#/overview", "status": st, "click": []string{"button[data-zones='16']"},
			"has": []string{"div.zr.hi.g-solo[data-zone='" + ovC + "']", "button.zb.on[data-zones='16']"}, "none": []string{"div.zr.hi[data-zone='" + ovA + "']"}},
		map[string]any{"name": "overview: a refused request has no zone", "route": "#/overview", "status": st, "click": []string{"button[data-zones='12']"},
			"none": []string{".zr.hi", ".zsc.dim"}},
		// the pills and dropdowns filter and sort
		map[string]any{"name": "overview: the down pill", "route": "#/overview?show=down", "status": st, "expect": []string{"Showing 1 of 1", "node-e"}, "absent": []string{"node-a"}},
		map[string]any{"name": "overview: the off pill", "route": "#/overview?show=off", "status": st, "expect": []string{"Switched off by you"}, "absent": []string{"node-e"}},
		map[string]any{"name": "overview: chip filter", "route": "#/overview?chip=Chip+X", "status": st, "expect": []string{"Chip: Chip X", "node-b", "Showing 1 of 1"}, "absent": []string{"node-c"}},
		map[string]any{"name": "overview: hot zones", "route": "#/overview?temp=hot", "status": st, "expect": []string{"Temperature: over 75 °C", "node-e"}, "absent": []string{"node-a"}},
		map[string]any{"name": "overview: sort by name", "route": "#/overview?sort=name", "status": st, "expect": []string{"Sort: name"}},
		map[string]any{"name": "overview: a pick in the sort menu", "route": "#/overview", "status": st, "click": []string{"button[data-dd='ov-sort']", "button[data-dd-opt='temp']"},
			"expect": []string{"Sort: hottest first"}, "none": []string{".dd-menu"}},
		// periods (more in ui_overview_ranges_test.go)
		map[string]any{"name": "overview: a past day (old link)", "route": "#/overview?date=2026-01-05", "status": st,
			"expect": []string{"Mon 5 Jan", "00:00", "24:00"}, "absent": []string{"· today", "24 h ago"}, "has": []string{".pst.on[data-span=day]"}},
		map[string]any{"name": "overview: a week (old link)", "route": "#/overview?period=week", "status": st, "expect": []string{"Last 7 days", "per day", "Today"}, "has": []string{".pst.on[data-span=week]"}},
		map[string]any{"name": "overview: a month (old link)", "route": "#/overview?period=month", "status": st, "expect": []string{"Last 30 days", "per day"}, "has": []string{".pst.on[data-span=month]"}},
		// a switch from a range that holds now lands on a range that holds now: 1 month, then Custom, is a
		// custom range that ends today (it shows the live requests and the last 24 hours in the strip)
		map[string]any{"name": "overview: Custom after a current 1 month ends today", "route": "#/overview?period=30d", "status": st,
			"click": []string{"button[data-seg=custom]"}, "expect": []string{"per day", "24 h ago"}, "has": []string{"button.on[data-seg=custom]"}},
		// a range that holds now asks for the live (queued and running) requests whatever was looked at
		// before (no to= in the request list): a past month, then a step back on the day stepper (today),
		// or its label (the last 24 hours)
		map[string]any{"name": "overview: today after a past month shows the running request", "route": "#/overview?period=month&date=2026-01", "status": st,
			"click": []string{".pst[data-span=day] button[data-step=older]"}, "expect": []string{"Today", "per hour", "24 h ago"}, "has": []string{".pst.on[data-span=day]"}, "fetchedQuery": []string{`/api/requests\?from=\d+&limit=8`}},
		map[string]any{"name": "overview: the last 24 hours after a past month shows the running request", "route": "#/overview?period=month&date=2026-01", "status": st,
			"click": []string{"button[data-seg=day]"}, "hash": "#/overview", "expect": []string{"24 h ago"}, "absent": []string{"January"}, "fetchedQuery": []string{`/api/requests\?from=\d+&limit=8`}},
		// looking at the past, the date is kept: a past month (old link), then Custom, is that month
		map[string]any{"name": "overview: Custom after a past Month keeps its days", "route": "#/overview?period=month&date=2026-01-05", "status": st,
			"click": []string{"button[data-seg=custom]"}, "has": []string{"input[name=from][value='2026-01-01']", "input[name=to][value='2026-01-31']"}, "absent": []string{"24 h ago"},
			"hash": "#/overview?period=custom&from=2026-01-01&to=2026-01-31"},
		map[string]any{"name": "overview: all time", "route": "#/overview?period=all", "status": st, "expect": []string{"per day"}, "none": []string{"div.stepper"}},
		// a day before the first record: no "history begins" line (the owner does not want it shown)
		map[string]any{"name": "overview: no history-begins line", "route": "#/overview?date=2020-01-06", "status": st, "expect": []string{"per hour"}, "absent": []string{"History begins", "nothing was recorded"}},
		// the requests list and the report it links to
		map[string]any{"name": "requests list", "route": "#/requests", "status": st, "expect": []string{"Requests", "Refused", "Sent by", "node-a Host, node-b Helper", "Older", "Newer"}},
		map[string]any{"name": "24-hour report", "route": "#/report", "status": st, "expect": []string{"24-hour report", "Failed and refused requests", "Zones, hour by hour", "Print"}},
	}})

	// no request in the period, and the request log off
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, []any{}, true), "cases": []any{
		map[string]any{"name": "overview: no requests", "route": "#/overview", "status": st, "expect": []string{"No requests in the last 24 hours", "No requests in the last 24 hours.", "All 0"}},
	}})
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, ovRequests(now)[:2], false), "cases": []any{
		map[string]any{"name": "overview: the request log is off", "route": "#/overview", "status": st,
			"expect": []string{"The request log is off on this scheduler", "The request log is off.", "Not started"}},
	}})
	// nothing answers yet: the panels say they are reading
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": map[string]any{}, "cases": []any{
		map[string]any{"name": "overview: no answers", "route": "#/overview", "expect": []string{"The totals could not be read", "The requests could not be read"}},
	}})
}

// A running row with requests_live_timings off, as /api/requests and the
// requests topic carry it: tokens_in, tokens_reused and prefill_tps are null
// until it ends, tokens_out and decode_tps are live. The null cells show the
// dash (as a queued row does), never 0 and never "null".
func TestUINextOverviewRunningRowBlanks(t *testing.T) {
	now := time.Now()
	st := ovStatus(now)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	served := []any{map[string]any{"id": ovA, "name": "node-a", "role": "host", "share": 0.6}, map[string]any{"id": ovB, "name": "node-b", "role": "helper", "share": 0.4}}
	running := func(id int, out int, tps float64) map[string]any {
		return map[string]any{"id": id, "kind": "v1", "status": "running", "profile": "alpha", "live": true, "queued_at": ms(-10 * time.Second), "started_at": ms(-9 * time.Second),
			"tokens_in": nil, "tokens_reused": nil, "prefill_tps": nil, "tokens_out": out, "decode_tps": tps, "nodes": served}
	}
	// a dash cell is muted and says on hover when its prompt figures come
	// (one word only: the test's selectors split on spaces)
	dashes := func(id string) []string {
		return []string{"tr[data-req='" + id + "'] td.num.mut[title*=figures]"}
	}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, []any{running(15, 318, 14.1)}, true), "cases": []any{
		map[string]any{"name": "blanks: polled running row", "route": "#/overview", "status": st,
			"expect": []string{"318", "14.1"}, "absent": []string{"null", "NaN", "undefined"}, "has": dashes("15")},
		map[string]any{"name": "blanks: the requests list", "route": "#/requests", "status": st,
			"expect": []string{"318", "14.1"}, "absent": []string{"null", "NaN", "undefined"}, "has": dashes("15")},
	}})
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, []any{}, true), "cases": []any{
		map[string]any{"name": "blanks: started then ticked on the topic", "route": "#/overview", "status": st,
			"ws": []any{
				map[string]any{"type": "hello", "data": map[string]any{"topics": []any{"status", "requests"}}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "snapshot", "on": true, "requests": []any{}}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "started", "request": running(50, 0, 0)}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "tick", "requests": []any{running(50, 777, 12.5)}}},
			},
			"expect": []string{"777", "12.5"}, "absent": []string{"null", "NaN", "undefined"}, "has": dashes("50")},
	}})
}

// A request row's machines with their role and share: share is a fraction
// of the model (0.5 is 50 %), the host first. A host with no share (the
// scheduler's own machine hosting while consoles hold the whole model) is
// "Host" with no percent, never "Host 0%".
func TestUINextRunShares(t *testing.T) {
	now := time.Now()
	st := ovStatus(now)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	done := func(id int, nodes []any) map[string]any {
		return map[string]any{"id": id, "kind": "v1", "status": "done", "profile": "alpha", "queued_at": ms(-time.Minute), "started_at": ms(-time.Minute),
			"duration_ms": 5000, "tokens_in": 100, "prefill_tps": 400.0, "tokens_out": 50, "decode_tps": 14.0, "nodes": nodes}
	}
	rows := []any{
		done(61, []any{map[string]any{"id": "sched", "name": "sched-host", "role": "host"}, map[string]any{"id": ovC, "name": "node-c", "role": "helper", "share": 1}}),
		done(62, []any{map[string]any{"name": "node-a", "role": "host", "share": 0.5}, map[string]any{"name": "node-b", "role": "helper", "share": 0.5}}),
		done(63, []any{map[string]any{"id": "sched", "name": "sched-host", "role": "host"}, map[string]any{"id": ovA, "name": "node-a", "role": "helper", "share": 0.5}, map[string]any{"id": ovB, "name": "node-b", "role": "helper", "share": 0.5}}),
	}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, rows, true), "cases": []any{
		map[string]any{"name": "shares: the requests list", "route": "#/requests", "status": st,
			"expect": []string{"sched-host Host, node-c Helper 100%", "node-a Host 50%, node-b Helper 50%", "sched-host Host, node-a Helper 50%, node-b Helper 50%"},
			"absent": []string{"Host 0%", "Helper 0%", "NaN"}},
		map[string]any{"name": "shares: the zones toggle says them", "route": "#/overview", "status": st,
			"has": []string{"button[data-zones='61'][title*=100%]", "button[data-zones='62'][title*=50%]"}},
	}})
}

// A request whose client left ends cancelled (reason client_left) with the
// tokens out counted so far, or null ones for a non-streamed request; one
// that left while queued is cancelled with client_left_queued. Each row is
// drawn as cancelled (greyed, the slashed circle, its words on hover), never
// as failed, and a null figure is the dash.
func TestUINextCancelledRows(t *testing.T) {
	now := time.Now()
	st := ovStatus(now)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	served := []any{map[string]any{"id": ovA, "name": "node-a", "role": "host", "share": 1}}
	cancelled := func(id int, extra map[string]any) map[string]any {
		r := map[string]any{"id": id, "kind": "v1", "status": "cancelled", "reason": "client_left", "message": "cancelled by the app that sent it", "profile": "alpha",
			"queued_at": ms(-3 * time.Minute), "started_at": ms(-3 * time.Minute), "ended_at": ms(-3*time.Minute + 4*time.Second), "duration_ms": 4000,
			"tokens_in": nil, "tokens_reused": nil, "prefill_tps": nil, "tokens_out": nil, "decode_tps": nil, "nodes": served}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	rows := []any{
		cancelled(71, map[string]any{"stream": true, "tokens_in": 640, "prefill_tps": 415.0, "tokens_out": 21, "decode_tps": 14.0}),
		cancelled(72, map[string]any{"stream": false}),
		cancelled(73, map[string]any{"reason": "client_left_queued", "message": "the app that sent it left while it was queued", "started_at": nil, "duration_ms": 0, "wait_ms": 7000, "nodes": []any{}}),
	}
	for _, route := range []string{"#/overview", "#/requests"} {
		uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, rows, true), "cases": []any{
			map[string]any{"name": "cancelled rows " + route, "route": route, "status": st,
				"expect": []string{"21", "4.0 s", "7.0 s", "Cancelled"},
				"absent": []string{"null", "NaN", "undefined", "Failed:"},
				"has": []string{"tr.canc[data-req='71']", "tr.canc[data-req='72']", "tr.canc[data-req='73']",
					"tr[data-req='72'] td.num.mut", "tr[data-req='71'] span[title^=Cancelled]", "tr[data-req='73'] span[title^=The]"},
				"none": []string{"tr.fail"}},
		}})
	}
}

// The home page is the Overview: an empty hash opens it, the mark links to
// it, Monitor's first page is it, and it opens with the section menu closed.
func TestUINextOverviewIsHome(t *testing.T) {
	app := uiText(t, uiNextDir+"app.js")
	if !strings.Contains(app, "'#/overview'") {
		t.Fatalf("next/app.js does not open #/overview on an empty hash")
	}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": map[string]any{}, "cases": []any{
		map[string]any{"name": "home", "route": "#/overview",
			"links": []map[string]string{{"text": "Overview", "path": "/ui/"}, {"text": "Models", "path": "/ui/"}, {"text": "Queue", "path": "/ui/"}, {"text": "Activity", "path": "/ui/"}}},
	}})
}

// The request feed takes the live channel's "requests" topic when the
// server offers it: the snapshot replaces the poll's rows, queued / started
// / ended frames and ticks change them, and without the topic in hello the
// frames are ignored and the poll stays.
func TestUINextOverviewRequestsTopic(t *testing.T) {
	now := time.Now()
	st := ovStatus(now)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	pushed := func(id int, status string, extra map[string]any) map[string]any {
		r := map[string]any{"id": id, "status": status, "profile": "pushed-model", "queued_at": ms(-5 * time.Second), "nodes": []any{},
			"tokens_in": nil, "tokens_out": nil, "prefill_tps": nil, "decode_tps": nil}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	snapshot := map[string]any{"type": "requests", "data": map[string]any{"kind": "snapshot", "on": true, "next": 0, "history_begins_at": nil,
		"requests": []any{pushed(40, "queued", map[string]any{"live": true})}}}
	polled := ovFetch(now, ovRequests(now)[2:3], true) // one done row, profile alpha

	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": polled, "cases": []any{
		map[string]any{"name": "topic: not offered, the poll stays", "route": "#/overview", "status": st,
			"ws":     []any{map[string]any{"type": "hello", "data": map[string]any{"topics": []any{"status", "event"}}}, snapshot},
			"expect": []string{"42.5 s", "All 1"}, "absent": []string{"pushed-model"}},
	}})
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": polled, "cases": []any{
		map[string]any{"name": "topic: the snapshot replaces the poll", "route": "#/overview", "status": st,
			"ws":     []any{map[string]any{"type": "hello", "data": map[string]any{"topics": []any{"status", "requests"}}}, snapshot},
			"expect": []string{"pushed-model", "Not started"}, "absent": []string{"42.5 s"}},
		map[string]any{"name": "topic: started, then a tick", "route": "#/overview", "status": st,
			"ws": []any{
				map[string]any{"type": "requests", "data": map[string]any{"kind": "started", "request": pushed(40, "running", map[string]any{"live": true, "started_at": ms(-4 * time.Second)})}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "tick", "requests": []any{pushed(40, "running", map[string]any{"live": true, "started_at": ms(-4 * time.Second), "tokens_out": 777, "decode_tps": 12.5})}}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "queued", "request": pushed(41, "queued", map[string]any{"live": true})}},
			},
			"expect": []string{"777", "12.5", "Not started"}, "has": []string{"[data-run-start]", "button[data-zones='41']", "td[title^=Live]"}},
		map[string]any{"name": "topic: ended replaces the live row", "route": "#/overview", "status": st,
			"ws": []any{map[string]any{"type": "requests", "data": map[string]any{"kind": "ended", "request": pushed(40, "failed", map[string]any{
				"reason": "cut", "message": "pushed failure", "started_at": ms(-4 * time.Second), "ended_at": ms(-time.Second), "duration_ms": 3000, "tokens_out": 800})}}},
			"expect": []string{"3.0 s", "800"}, "has": []string{"tr.fail", "span[title^='Failed:']"}, "none": []string{"[data-run-start]"}},
	}})

	// a filtered page is read once and the topic is laid over it: under
	// ?status=running a row that ends leaves, one that starts arrives
	running := ovRequests(now)[1] // id 15, running
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, []any{running}, true), "cases": []any{
		map[string]any{"name": "topic: a filtered page follows the frames", "route": "#/requests?status=running", "status": st,
			"ws": []any{
				map[string]any{"type": "hello", "data": map[string]any{"topics": []any{"status", "requests"}}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "snapshot", "on": true, "requests": []any{running}}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "ended", "request": pushed(15, "done", map[string]any{"profile": "alpha", "started_at": ms(-9 * time.Second), "ended_at": ms(-time.Second), "duration_ms": 8000})}},
				map[string]any{"type": "requests", "data": map[string]any{"kind": "started", "request": pushed(42, "running", map[string]any{"live": true, "started_at": ms(-time.Second)})}},
			},
			"expect": []string{"pushed-model"}, "none": []string{"tr[data-req='15']"}, "has": []string{"tr[data-req='42']"}},
	}})
}
