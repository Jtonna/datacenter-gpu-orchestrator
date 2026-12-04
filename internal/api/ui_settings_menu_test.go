package api

import (
	"strings"
	"testing"
)

// The Settings groups in the real side menu (the owner's walkthrough W7: the
// page's own list of groups moves into the gear's section menu). While the
// Settings page is open, its groups are entries under "Settings" in the
// menu: a.ni.sub[data-group], each with the marks the page's list had (the
// "differs from the default" dot span.changed, the unsaved edits span.nb,
// the count span.sub-n: settings, or search hits), the current group
// marked, a group without a search hit dimmed. The page publishes them
// (state.settingsGroups, the "menu" topic) as the benchmark pages publish
// state.benchCounts; the shell reads no REST for them.

const settingsSub = ".menu nav[aria-label^=Settings] a.ni.sub"

// The sub-entries: under Settings, in the page's group order, the current
// one marked; the section's own entries unchanged (TestUINextSettingsGear
// pins their a.nd labels); none on another page of the section.
func TestSettingsMenuEntries(t *testing.T) {
	fetch := fixtureAnswers(t, []string{"--config", "normal"}, settingsPaths...)
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": fetch, "cases": []any{
		map[string]any{"name": "settings menu: the groups under Settings", "route": "#/settings/safety", "width": 1536,
			"pageHas": []string{settingsSub + "[data-group=timing][href='#/settings/timing']", settingsSub + ".on[data-group=safety][aria-current=page]",
				settingsSub + "[data-group=capacity] span.sub-n", settingsSub + "[data-group=timing] span.changed"},
			"pageNone": []string{settingsSub + "[data-group=timing][aria-current]", settingsSub + ".dim"},
			// the groups come right after the Settings entry, before Profiles
			"pageSeq": map[string]any{"nav[aria-label^=Settings] a.nd b, nav[aria-label^=Settings] a.ni.sub span.grow": []string{
				"Settings", "Timing", "Capacity", "Safety", "Agents", "Workers", "Runtime", "API", "Health", "Retention", "Central logging", "Benchmarks", "Recovery", "Fleet",
				"Profiles", "Test profiles", "Tiers and zones", "Placement preview", "Audit", "About"}},
			"expect": []string{"Safety", "Forced fit check"}},
		map[string]any{"name": "settings menu: the first group when none is named", "route": "#/settings", "width": 1536,
			"pageHas": []string{settingsSub + ".on[data-group=timing][aria-current=page]"}},
		// another page of the gear's section: no sub-entries
		map[string]any{"name": "settings menu: none on Profiles", "route": "#/profiles", "width": 1536,
			"pageNone": []string{".menu a.ni.sub"}},
		map[string]any{"name": "settings menu: none on Audit", "route": "#/audit", "width": 1536,
			"pageNone": []string{".menu a.ni.sub"}},
	}})
}

// The marks follow the page: an unsaved edit counts on its group; a search
// counts its hits per group, dims a group without one and marks none as
// current; picking a group from the menu clears the search.
func TestSettingsMenuMarks(t *testing.T) {
	fetch := fixtureAnswers(t, []string{"--config", "normal"}, settingsPaths...)
	row := func(key string) string { return "div.setp-row[data-key=" + key + "]" }
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": fetch, "cases": []any{
		map[string]any{"name": "settings menu: an unsaved edit", "route": "#/settings/capacity", "width": 1536,
			"click":    []any{map[string]any{"type": row("max_pool") + " input", "value": "8"}},
			"pageHas":  []string{settingsSub + "[data-group=capacity] span.nb"},
			"pageNone": []string{settingsSub + "[data-group=timing] span.nb"}},
		map[string]any{"name": "settings menu: a search", "route": "#/settings?q=timeout", "width": 1536,
			"pageHas":  []string{settingsSub + "[data-group=timing] span.sub-n", settingsSub + ".dim[data-group=fleet]"},
			"pageNone": []string{settingsSub + "[aria-current]", settingsSub + ".on", settingsSub + ".dim[data-group=timing]"}},
		map[string]any{"name": "settings menu: picking a group clears the search", "route": "#/settings?q=timeout", "width": 1536,
			"click":  []string{settingsSub + "[data-group=safety]"},
			"hash":   "#/settings/safety",
			"expect": []string{"Forced fit check"}, "none": []string{"h3.setp-sub", row("queue_timeout")},
			"pageHas": []string{settingsSub + ".on[data-group=safety]"}, "pageNone": []string{settingsSub + ".dim"}},
		// leaving the page takes the groups away
		map[string]any{"name": "settings menu: gone after leaving", "route": "#/settings/safety", "width": 1536,
			"click":    []string{"button.rb[data-section=monitor]"},
			"hash":     "#/overview",
			"pageNone": []string{".menu a.ni.sub"}},
	}})
}

// The phone: the groups are in the menu drawer the rail's menu button
// opens; picking one opens it and closes the drawer.
func TestSettingsMenuPhone(t *testing.T) {
	fetch := fixtureAnswers(t, []string{"--config", "normal"}, settingsPaths...)
	open := "button.menu-open-btn"
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": fetch, "cases": []any{
		map[string]any{"name": "settings menu at 390: in the drawer", "route": "#/settings/timing", "width": 390,
			"click":   []string{open},
			"pageHas": []string{"div.app.menu-open " + settingsSub + "[data-group=safety]"}},
		map[string]any{"name": "settings menu at 390: a pick closes the drawer", "route": "#/settings/timing", "width": 390,
			"click":    []string{open, settingsSub + "[data-group=safety]"},
			"hash":     "#/settings/safety",
			"expect":   []string{"Forced fit check"},
			"pageNone": []string{"div.app.menu-open"}},
	}})
}

// The style: a sub-entry is the menu's own entry (.ni), indented, with the
// count and the dim of the page's former list (.setp-gi), and nothing else.
func TestSettingsMenuCSS(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	want := []string{
		".ni.sub{min-height:32px;padding-left:26px;gap:8px;font-weight:var(--w-body)}",
		".ni.sub .sub-n{margin-left:auto;font-family:var(--mono);font-size:12px;font-weight:var(--w-num);color:var(--mut);min-width:18px;text-align:right}",
		".ni.sub .nb{margin-left:0}",
		".ni.sub.dim{color:var(--quiet)}",
	}
	at := strings.Index(css, ".ni.on{background:var(--accent-tint);color:var(--accent-ink)}\n")
	if at < 0 {
		t.Fatal("app.css: the .ni.on rule is not where the sub-entry rules go after")
	}
	for _, w := range want {
		i := strings.Index(css, w)
		if i < 0 {
			t.Errorf("app.css lacks %q", w)
			continue
		}
		if i < at {
			t.Errorf("app.css: %q comes before .ni.on; it belongs right after the menu entry rules", w)
		}
	}
	if n := strings.Count(css, ".ni.sub"); n != 4 {
		t.Errorf("app.css has %d mentions of .ni.sub, want exactly the 4 rules above", n)
	}
}

// The page without its own list of groups: one group full width, the
// search box above it; the list (nav.setp-menu, a.setp-gi), its 212 px
// column and its phone strip are gone from settings.js and app.css.
func TestSettingsPageAloneView(t *testing.T) {
	fetch := fixtureAnswers(t, []string{"--config", "normal"}, settingsPaths...)
	uiExec(t, map[string]any{"shell": "next", "app": true, "fetch": fetch, "cases": []any{
		map[string]any{"name": "settings page: no list of its own", "route": "#/settings/safety", "width": 1536,
			"expect":   []string{"Safety", "Forced fit check"},
			"has":      []string{"div.setp-bar", "div.setp-pane"},
			"none":     []string{"nav.setp-menu", "a.setp-gi"},
			"pageHas":  []string{settingsSub + ".on[data-group=safety]"},
			"pageNone": []string{".setp-menu", ".setp-gi"}},
		map[string]any{"name": "settings page at 390: no strip of groups", "route": "#/settings/safety", "width": 390,
			"expect": []string{"Forced fit check"}, "none": []string{"nav.setp-menu", "a.setp-gi"}},
		map[string]any{"name": "settings page: a search still finds across groups", "route": "#/settings?q=timeout", "width": 1536,
			"expect": []string{"match", "queue_timeout", "Timing", "Agents"}, "has": []string{"h3.setp-sub"}, "none": []string{"nav.setp-menu"}},
	}})
}

func TestSettingsPageAloneCode(t *testing.T) {
	css := uiText(t, uiNextDir+"app.css")
	js := uiText(t, uiNextDir+"views/settings.js")
	for _, s := range []string{".setp-menu", ".setp-gi", "212px minmax(0,1fr)"} {
		if strings.Contains(css, s) {
			t.Errorf("app.css still has %q", s)
		}
	}
	for _, s := range []string{"setp-menu", "setp-gi", "Setting groups", "function menu("} {
		if strings.Contains(js, s) {
			t.Errorf("views/settings.js still has %q", s)
		}
	}
	// the phone rule keeps only the rows' part
	if want := `@media(max-width:860px){.setp-row{grid-template-columns:1fr;grid-template-areas:"name" "ctl" "help" "def"}}`; !strings.Contains(css, want) {
		t.Errorf("app.css: the 860 px Settings rule should read %s", want)
	}
	// .setp-body, if it stays, is no grid of two columns
	if i := strings.Index(css, ".setp-body{"); i >= 0 {
		rule := css[i : i+strings.Index(css[i:], "}")]
		if strings.Contains(rule, "grid-template-columns") {
			t.Errorf("app.css: .setp-body still has columns: %s}", rule)
		}
	}
}
