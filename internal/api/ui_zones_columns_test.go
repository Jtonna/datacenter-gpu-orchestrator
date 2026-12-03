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

// The Zones list (views/zones.js) is one row of headings (div.fr.fhd) above
// a scroll box of rows (div.zlist). Its seven columns need about 1005 px.
// When the list was narrower (a phone, or a laptop with the section menu
// open) the rows scrolled sideways inside div.zlist while the headings stayed
// where they were, so a heading stood over another column's figures.
//
// The list now never scrolls sideways. It shows the columns that fit, the
// way it already narrows beside an open zone panel (.fr.v2n: Zone, Model
// status, Memory): below 1005 px the 24-hour strip goes, below 586 px Temp
// and Uptime go too. The figures that go are in the zone's panel (Temperature,
// "Up, last 7 days", the "Last 7 days" grid).

// The rules in app.css: .zfleet is a size container; two container rules
// drop the columns; the wide grid and the panel grid are unchanged.
func TestZonesColumnsCSS(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	want := ".zfleet{container-type:inline-size}\n" +
		"@container (max-width:1004px){.fr.v2{grid-template-columns:16px 230px minmax(0,1fr) 110px 64px 64px}.fr.v2>:nth-child(7){display:none}}\n" +
		"@container (max-width:585px){.fr.v2,.fr.v2n{grid-template-columns:16px minmax(0,1fr) minmax(0,1fr) 110px}.fr.v2>:nth-child(n+5){display:none}.fr .gc{min-width:0;overflow:hidden}}"
	i := strings.Index(css, want)
	if i < 0 {
		t.Fatalf("app.css lacks the Zones list's column rules:\n%s", want)
	}
	for _, rule := range []string{
		".fr.v2{grid-template-columns:16px 230px minmax(0,1fr) 110px 64px 64px 405px}",
		".fr.v2n{grid-template-columns:16px 210px minmax(0,1fr) 110px}",
		".zlist{flex:1;min-height:0;overflow:auto}",
	} {
		j := strings.Index(css, rule)
		if j < 0 {
			t.Errorf("app.css: the rule %s changed; the wide list must stay as it is", rule)
		} else if j > i {
			t.Errorf("app.css: the column rules must come after %s, so they win over it", rule)
		}
	}
}

// In a real headless Chrome on the fixture's zones (two groups and a zone
// with no group): at 390, 900 and 1536 px, and with a zone's panel open at
// 1536 px, the list does not scroll sideways, it shows the columns that fit
// its width, and every column of every row starts where its heading starts,
// also after the list was asked to scroll sideways. Skipped without node or
// Chrome and with -short, as TestUILayoutNoOverlap is.
func TestZonesColumnsLineUp(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: no browser")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	get, base := fixtureStart(t, "--zones", "groups")
	var groups any
	get("/api/groups", &groups) // the server is up
	rows := []string{".zfleet .fr"}
	cases := []map[string]any{
		{"base": base, "name": "zones-columns", "route": "#/zones", "widths": []int{390, 900, 1536}, "rows": rows, "js": zonesColumnsJS},
		{"base": base, "name": "zones-columns-panel", "route": "#/zones", "widths": []int{1536}, "rows": rows, "js": zonesColumnsPanelJS},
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

// the shared check: the columns shown for the list's width, no sideways
// scroll, every cell under its heading after a sideways scroll was asked for
const zonesColumnsCheck = `
const fleet = document.querySelector('.zfleet');
const list = fleet && fleet.querySelector('.zlist');
const head = fleet && fleet.querySelector('.fr.fhd');
if (!list || !head) throw new Error('no zones list');
const LW = fleet.clientWidth;
const narrow = fleet.classList.contains('narrow');
const want = narrow || LW < 586 ? 4 : LW < 1005 ? 6 : 7;
if (innerWidth === 900 && !narrow && (LW < 586 || LW >= 1005)) errs.push('the 900 px case no longer has a list between 586 and 1004 px (' + LW + ' px): change the width');
const shown = row => [...row.children].filter(c => getComputedStyle(c).display !== 'none');
const hs = shown(head);
const labels = hs.map(c => c.textContent.trim());
if (hs.length !== want) errs.push('a list ' + LW + ' px wide shows ' + hs.length + ' columns (' + labels.join(', ') + '), want ' + want);
for (const w of ['Zone', 'Model status', 'Memory']) if (!labels.includes(w)) errs.push('no heading ' + w + ' at ' + LW + ' px');
if (want >= 6) { if (!labels.includes('Temp')) errs.push('no heading Temp at ' + LW + ' px'); if (!labels.some(l => l.startsWith('Uptime'))) errs.push('no heading Uptime at ' + LW + ' px'); }
if (want === 7 && !labels.some(l => l.includes('Availability'))) errs.push('no 24-hour strip at ' + LW + ' px');
if (want < 7 && labels.some(l => l.includes('Availability'))) errs.push('the 24-hour strip is shown at ' + LW + ' px');
if (list.scrollWidth > list.clientWidth + 1) errs.push('the list scrolls sideways at ' + LW + ' px: ' + list.scrollWidth + ' > ' + list.clientWidth);
list.scrollLeft = 10000;
await sleep(150);
const rs = [...list.querySelectorAll('.fr[data-zone], .fr.gh')].slice(0, 14);
if (rs.length < 4) errs.push('only ' + rs.length + ' rows');
const lefts = r => shown(r).map(c => Math.round(c.getBoundingClientRect().left));
const hl = lefts(head);
const box = list.getBoundingClientRect();
rs.forEach(r => {
  const name = r.getAttribute('data-zone') || 'group ' + r.getAttribute('data-group');
  const rl = lefts(r);
  if (rl.length !== hl.length) { errs.push(name + ': ' + rl.length + ' columns under ' + hl.length + ' headings'); return; }
  rl.forEach((x, i) => { if (Math.abs(x - hl[i]) > 1) errs.push(name + ': column ' + (i + 1) + ' starts at ' + x + ', its heading at ' + hl[i]); });
  shown(r).forEach(c => { const b = c.getBoundingClientRect(); if (b.width && (b.right > box.right + 1 || b.left < box.left - 1)) errs.push(name + ': a cell reaches past the list (' + Math.round(b.left) + ' to ' + Math.round(b.right) + ', the list ' + Math.round(box.left) + ' to ' + Math.round(box.right) + ')'); });
});
if (errs.length) throw new Error([...new Set(errs)].slice(0, 10).join(' | '));
`

const zonesColumnsJS = layoutJSHead + `
await until('.zfleet .zlist .fr[data-zone]');
` + zonesColumnsCheck

// a zone's panel open: the list narrows to Zone, Model status, Memory and
// keeps a usable width
const zonesColumnsPanelJS = layoutJSHead + `
(await until('.zfleet .zlist .fr[data-zone]')).click();
await until('.zfleet.narrow');
await sleep(400);
if (document.querySelector('.zfleet').clientWidth < 400) errs.push('beside the panel the list is ' + document.querySelector('.zfleet').clientWidth + ' px wide');
` + zonesColumnsCheck
