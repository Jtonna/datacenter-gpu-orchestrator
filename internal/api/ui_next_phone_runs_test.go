package api

import (
	"strings"
	"testing"
)

// At phone width (390 px) the Runs table shows every column and scrolls in
// its own box: the table's Result and Took cells are never hidden by the
// grid lists' 900 px rule, the table keeps 560 px, and its scroll box is
// positioned so the last heading's screen-reader label stays inside it.
func TestUINextPhoneRuns(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	for _, want := range []string{
		".bp-tablewrap{min-width:0;max-width:100%;overflow-x:auto;position:relative;background:var(--surface);border:1px solid var(--line-panel);border-radius:var(--r-panel)}",
		"table.bp-runs td.bp-res,table.bp-runs td.bp-took{width:1%;white-space:nowrap;display:table-cell}",
		"@media(max-width:640px){table.bp-runs{min-width:560px}}",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %s", want)
		}
	}
}
