package api

import (
	"testing"
	"time"
)

// The Requests page (next/views/requests.js) shows a request's client label
// (the row's client_label, docs/design/request-client-label.md) in the "Sent
// by" cell, under the caller: a second span.rq-label whose text and title
// are the label (the cell's existing CSS shortens it, the title gives it
// whole). A row without a label draws no span.rq-label.
//
// The route's query part client=<prefix> narrows the page to the rows whose
// label starts with it: the feed asks GET /api/requests with client=<prefix>,
// the page head reads "Client label starts with <prefix>" and offers "Show
// every request". Without it, no client parameter is sent.
func TestUIClientLabel_SentByCellAndFilter(t *testing.T) {
	const label = "runner/job-12/step-3/worker-b"
	now := time.Now()
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	row := func(id int, extra map[string]any) map[string]any {
		r := map[string]any{"id": id, "kind": "v1", "profile": "alpha", "status": "done", "caller": "anonymous", "source_addr": "192.0.2.40",
			"queued_at": ms(-time.Duration(id) * time.Minute), "started_at": ms(-time.Duration(id) * time.Minute), "duration_ms": 3900,
			"tokens_in": 32, "prefill_tps": 53.3, "tokens_out": 160, "decode_tps": 48.0,
			"nodes": []any{map[string]any{"id": "02:00:00:00:02:01", "name": "console-01", "role": "host"}}}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	rows := []any{row(41, map[string]any{"client_label": label}), row(42, nil)}
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, rows, true), "cases": []any{
		map[string]any{"name": "requests: the client label under the caller", "route": "#/requests", "status": ovStatus(now), "width": 1536,
			"expect": []string{"Sent by", "anonymous", label},
			"has": []string{
				"tr[data-req='41'] td.rq-sent span[title^=anonymous]",
				"tr[data-req='41'] td.rq-sent span.rq-label[title='" + label + "']",
			},
			"none":       []string{"tr[data-req='42'] td.rq-sent span.rq-label"},
			"absent":     []string{"Client label starts with"},
			"notFetched": []string{`/api/requests\?.*client=`},
		},
		map[string]any{"name": "requests: narrowed to a client label", "route": "#/requests?client=runner/job-12", "status": ovStatus(now), "width": 1536,
			"expect":       []string{"Client label starts with runner/job-12", "Show every request"},
			"fetchedQuery": []string{`GET /api/requests\?.*client=runner(%2F|/)job-12`},
		},
	}})
}
