package api

import (
	"strings"
	"testing"
	"time"
)

// At phone width (390 px) the 24-hour report never scrolls sideways: the
// failed-requests table scrolls inside div.rq-scroll, and each zone's row
// puts its 24-hour strip on a line of its own.
func TestUINextPhoneReport(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	want := "@media(max-width:860px){.rp-strip{grid-template-columns:minmax(0,1fr) auto;gap:6px 12px}.rp-strip>.avail{grid-column:1/-1;grid-row:2;min-width:0;grid-template-columns:repeat(24,minmax(0,14px))}}"
	if !strings.Contains(css, want) {
		t.Errorf("app.css lacks %s", want)
	}
	if !strings.Contains(css, ".rp-strip{display:grid;grid-template-columns:210px 405px auto;gap:16px;align-items:center;padding:8px var(--pad-panel);border-top:1px solid var(--line)}") {
		t.Error("app.css: the wide-screen .rp-strip rule changed")
	}
	now := time.Now()
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": ovFetch(now, ovRequests(now), true), "cases": []any{
		map[string]any{"name": "report: the failed table scrolls in its own box", "route": "#/report", "status": ovStatus(now),
			"expect": []string{"Failed and refused requests", "Status and length"},
			"has":    []string{"div.rq-scroll table.runs"}},
	}})
}
