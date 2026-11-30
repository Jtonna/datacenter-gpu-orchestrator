package api

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The Overview's header in a real headless Chrome (scripts/ui-layout.mjs, on
// the fixture server). Build 97 put twelve period buttons in it and the
// owner rejected the row; with seven, the header must read as it did before:
// the period control, the range's heading (or the date stepper) and the
// Customize / "View 24-hour report" buttons on one row where there is room,
// wrapping (the buttons to the right of the next row) where there is not. The
// segmented control shows down to the phone breakpoint (700 px), where the
// menu with the same choices takes its place; nothing scrolls sideways.
// Skipped without Chrome and with -short.
func TestUIOverviewHeaderLayout(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: no browser")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	_, base := fixtureStart(t)
	// one row: the visible children of the header share their top; seg: the
	// segmented control is shown and inside the header; menu: the menu is
	// shown instead; never wider than the window
	js := func(want string) string {
		return `
const sleep = ms => new Promise(r => setTimeout(r, ms));
for (let i = 0; i < 80 && !document.querySelector('.ov-head .seg'); i++) await sleep(100);
await sleep(300);
const errs = [];
const head = document.querySelector('.ov-head');
const shown = e => getComputedStyle(e).display !== 'none';
const kids = [...head.children].filter(shown);
const hb = head.getBoundingClientRect();
const seg = head.querySelector('.seg'), menu = head.querySelector('.ov-per-menu');
const want = ` + "'" + want + "'" + `;
if (want.includes('row')) { const tops = kids.map(e => Math.round(e.getBoundingClientRect().top)); if (new Set(tops).size !== 1) errs.push('not one row at ' + innerWidth + ': ' + kids.map((e, i) => (e.className || e.tagName).split(' ')[0] + '@' + tops[i]).join(' ')); }
if (want.includes('seg')) { if (!shown(seg) || shown(menu)) errs.push('the segmented control is not the one shown at ' + innerWidth); else if (seg.getBoundingClientRect().right > hb.right + 1) errs.push('the segmented control runs past the header at ' + innerWidth); }
if (want.includes('menu') && (shown(seg) || !shown(menu))) errs.push('the menu is not the one shown at ' + innerWidth);
const acts = head.querySelector('.acts').getBoundingClientRect();
if (acts.right > innerWidth + 1) errs.push('the actions reach past the window at ' + innerWidth);
if (document.documentElement.scrollWidth > innerWidth + 1) errs.push('the page scrolls sideways at ' + innerWidth);
if (errs.length) throw new Error(errs.join(' | '));
`
	}
	cases := []map[string]any{
		{"name": "ov-head-24h-row", "route": "#/overview", "widths": []int{1920, 1536, 1366, 1280}, "js": js("row seg")},
		{"name": "ov-head-today-row", "route": "#/overview?period=today", "widths": []int{1920, 1536, 1366}, "js": js("row seg")},
		{"name": "ov-head-custom-row", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "widths": []int{1920, 1536}, "js": js("row seg")},
		{"name": "ov-head-seg", "route": "#/overview?period=today", "widths": []int{1280, 1100, 1024, 900, 861, 860, 768, 701}, "js": js("seg")},
		{"name": "ov-head-menu", "route": "#/overview?period=custom&from=2026-11-10&to=2026-11-14", "widths": []int{700, 600, 390}, "js": js("menu")},
	}
	for _, c := range cases {
		c["base"] = base
	}
	b, _ := json.Marshal(cases)
	list := filepath.Join(t.TempDir(), "cases.json")
	if err := os.WriteFile(list, b, 0o644); err != nil {
		t.Fatal(err)
	}
	_, here, _, _ := runtime.Caller(0)
	cmd := exec.Command(node, filepath.Join(filepath.Dir(here), "..", "..", "scripts", "ui-layout.mjs"), list)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 3 {
		t.Skip("no Chrome: " + strings.TrimSpace(string(out)))
	}
	if err != nil {
		t.Fatalf("layout: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
