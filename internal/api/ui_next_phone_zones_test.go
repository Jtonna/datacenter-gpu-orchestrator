package api

import (
	"strings"
	"testing"
)

// At phone width (390 px) the Zones page never scrolls sideways: the count
// pills, the card's toolbar and its footer wrap.
func TestUINextPhoneZones(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	want := "@media(max-width:860px){.zpills{flex-wrap:wrap;height:auto;min-height:34px;row-gap:8px}.ztools{flex-wrap:wrap;height:auto;padding:8px 14px}.ztools .zx{flex:1 1 100%;width:auto}.ztools-r{flex-wrap:wrap;margin-left:0}.bulk{flex-wrap:wrap;height:auto;min-height:44px;padding:8px 12px 8px 16px}.key2{flex-wrap:wrap;gap:6px 18px}}"
	i := strings.Index(css, want)
	if i < 0 {
		t.Fatalf("app.css lacks %s", want)
	}
	if j := strings.Index(css, ".zfleet.narrow .zx{width:250px}"); j < 0 || j > i {
		t.Error("the phone rule must come after .zfleet.narrow .zx{width:250px}, so it wins over it")
	}
	if !strings.Contains(css, ".zpills{display:flex;align-items:center;gap:12px;height:34px;flex:none}") {
		t.Error("app.css: the wide-screen .zpills rule changed")
	}
}
