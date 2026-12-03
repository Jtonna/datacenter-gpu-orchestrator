package api

import (
	"strings"
	"testing"
	"time"
)

// The Requests page (next/views/requests.js) has a "Client" column after
// "Sent by": the row's client (docs/design/request-client-label.md) as a link
// (a.rq-cl, the whole name in its title) that narrows the page to that client
// (#/requests?client=<name>); "–" when the row has none. A long name is cut at
// its end with "…" (CSS), so the column stays narrow; the table scrolls in its
// own box (.rq-scroll), never the page.
//
// The route's query part client=<prefix> narrows the page: the feed asks GET
// /api/requests with client=<prefix>, the page head reads "Client starts with
// <prefix>" and offers "Show every request". Without it, no client parameter
// is sent.
func TestUIClient_ColumnAndFilter(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	for _, want := range []string{
		".runs td.rq-client a{display:block;max-width:16ch;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}",
		".rq-scroll{overflow-x:auto}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %s", want)
		}
	}
	const long = "a-client-name-that-is-much-longer-than-the-column"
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
	rows := []any{row(41, map[string]any{"client": "software-factory"}), row(42, nil), row(43, map[string]any{"client": long})}
	cases := []any{}
	for _, w := range []int{1536, 390} {
		cases = append(cases, map[string]any{"name": "requests: the Client column", "route": "#/requests", "status": ovStatus(now), "width": w,
			"expect": []string{"Sent by", "Client", "software-factory", long},
			"has": []string{
				"th.rq-client",
				"tr[data-req='41'] td.rq-sent span[title^=anonymous]",
				"tr[data-req='41'] td.rq-client a.rq-cl[title='software-factory'][href*='client=software-factory']",
				"tr[data-req='43'] td.rq-client a.rq-cl[title='" + long + "']",
				"tr[data-req='42'] td.rq-client span.mut",
			},
			"none":       []string{"tr[data-req='42'] td.rq-client a", "span.rq-label"},
			"absent":     []string{"Client starts with"},
			"notFetched": []string{`/api/requests\?.*client=`},
		})
	}
	cases = append(cases, map[string]any{"name": "requests: narrowed to a client", "route": "#/requests?client=software", "status": ovStatus(now), "width": 1536,
		"expect":       []string{"Client starts with software", "Show every request"},
		"fetchedQuery": []string{`GET /api/requests\?.*client=software`},
	})
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, rows, true), "cases": cases})
}
