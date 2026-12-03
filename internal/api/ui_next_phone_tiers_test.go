package api

import (
	"strings"
	"testing"
)

// At phone width (390 px) the Tiers page never scrolls sideways: the tables'
// scroll box is positioned, so a screen-reader label (span.sr, absolute) in
// the last column stays inside it.
func TestUINextPhoneTiers(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	if !strings.Contains(css, ".trs-scroll{overflow-x:auto;position:relative}") {
		t.Error("app.css: .trs-scroll is not position:relative, so the screen-reader label of the last column escapes the scroll box and the page scrolls sideways")
	}
	if strings.Count(css, ".trs-scroll{") != 1 {
		t.Error("app.css: .trs-scroll must have exactly one rule")
	}
}
