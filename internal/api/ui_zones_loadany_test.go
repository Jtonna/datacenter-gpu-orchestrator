package api

import "testing"

// Load a model with automatic placement. The Load dialog of the Zones page
// (views/zones.js askLoad) loaded only on zones the user ticked. It gains a
// "Where" choice, the segmented control of the Placement preview: "Any zone"
// (the scheduler picks the zones, as it does for a request: POST /api/plan
// and POST /api/load with "nodes": []) or "Only these zones" (the ticked
// zones, as before). Opened from a zone's panel it starts on "Only these
// zones" with that zone ticked; opened from the page's own "Load a model"
// button it starts on "Any zone" and asks for the profile first. Every load
// still goes through core/modelactions.js behind this dialog and its
// required comment (ui/README.md rule 2).

// loadAnyFetch: the zones fixture of TestUINextZonesLoad with the three
// profiles and the given answers to POST /api/plan and POST /api/load.
func loadAnyFetch(extra map[string]any) map[string]any {
	f := znFetch(znFleet(), true)
	f["/api/profiles"] = map[string]any{"profiles": []any{
		map[string]any{"id": "alpha", "model": "alpha-27b", "ctx": 32768},
		map[string]any{"id": "gamma", "model": "gamma-4b", "ctx": 8192},
		map[string]any{"id": "bench-gamma-2048", "model": "gamma-4b", "ctx": 2048, "generated": true},
	}}
	for k, v := range extra {
		f[k] = v
	}
	return f
}

// the plan of an automatic load: the scheduler picked node-d (by its id)
var loadAnyStart = map[string]any{"model": "gamma", "action": "start", "placement": []any{map[string]any{"id": znMac(4), "budget_mib": 13100}},
	"need_mib": 3900, "fit_need_mib": 4095, "tight_fit": false, "warning": "", "reason": ""}

func loadAnyTyped(sel, v string) map[string]any { return map[string]any{"type": sel, "value": v} }

// from a zone's panel: pick gamma, press Load; the dialog opens on "Only
// these zones" (as before), then "Any zone" asks the plan with no zones
func loadAnyFromPanel(more ...any) []any {
	return append([]any{loadAnyTyped("select[data-zp=profile]", "gamma"), "button[data-zp=load]"}, more...)
}

// Ticket 1. The dialog from a zone's panel: both choices are there, "Only
// these zones" is on and plans the ticked zone as before; "Any zone" hides
// the zone picker, plans {"model","nodes":[]} and says it in its own words:
// the verdict, "usable on the zones it picks", and the zones the scheduler
// picked by name ("It goes on node-d").
func TestLoadAnyDialogSwitch(t *testing.T) {
	st := znStatus(znFleet())
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": loadAnyStart}),
		map[string]any{"name": "any: the dialog starts on the ticked zone", "route": "#/zones/node-d", "status": st, "width": 1600,
			"click":        loadAnyFromPanel(),
			"page":         []string{"Load gamma on chosen zones", "Any zone", "Only these zones", "The load goes on these zones only"},
			"pageHas":      []string{"button[data-seg=these][aria-pressed=true]", "button[data-seg=any][aria-pressed=false]", "input[data-pick=node-d][checked]"},
			"fetchedQuery": []string{`^POST /api/plan \{"model":"gamma","nodes":\["node-d"\]\}$`}},
		map[string]any{"name": "any: the scheduler picks", "route": "#/zones/node-d", "status": st, "width": 1600,
			"click": loadAnyFromPanel("button[data-seg=any]"),
			"page": []string{"Starts now", "It fits: the load starts at once.", "The scheduler picks the zones, as it does for a request",
				"usable on the zones it picks 12.8 GB", "It goes on node-d."},
			"pageHas":      []string{"button[data-seg=any][aria-pressed=true]", "[data-verdict=start]", "[data-places]"},
			"pageNone":     []string{"input[data-pick]"},
			"notOnPage":    []string{"usable on the chosen zones"},
			"fetchedQuery": []string{`^POST /api/plan \{"model":"gamma","nodes":\[\]\}$`},
			"notFetched":   []string{`^POST /api/load`}},
		map[string]any{"name": "any: back to the ticked zones", "route": "#/zones/node-d", "status": st, "width": 1600,
			"click":   loadAnyFromPanel("button[data-seg=any]", "button[data-seg=these]"),
			"pageHas": []string{"button[data-seg=these][aria-pressed=true]", "input[data-pick=node-d][checked]"},
			"page":    []string{"usable on the chosen zones 12.8 GB"}},
	))
}

// Ticket 1. "Any zone", a comment, Load: POST /api/load with "nodes": []
// and the comment, as the plan was asked; without a comment nothing is sent.
func TestLoadAnyDialogLoads(t *testing.T) {
	st := znStatus(znFleet())
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": loadAnyStart, "POST /api/load": map[string]any{"msg": "loading", "model": "gamma"}}),
		map[string]any{"name": "any: the load", "route": "#/zones/node-d", "status": st, "width": 1600,
			"click":        loadAnyFromPanel("button[data-seg=any]", loadAnyTyped("textarea[data-field=comment]", "let it place"), "button[data-go]"),
			"fetchedQuery": []string{`^POST /api/plan \{"model":"gamma","nodes":\[\]\}$`, `^POST /api/load \{"model":"gamma","nodes":\[\]\}$`},
			"notFetched":   []string{`^POST /api/load \{"model":"gamma","nodes":\["node-d"\]\}$`},
			"sentHeader":   []string{`^X-Comment: let it place$`}},
		map[string]any{"name": "any: a comment is required", "route": "#/zones/node-d", "status": st, "width": 1600,
			"click": loadAnyFromPanel("button[data-seg=any]", "button[data-go]"),
			"page":  []string{"A comment is required."}, "notFetched": []string{`^POST /api/load`}},
	))
}

// Ticket 1. "Any zone" sends no load when it would do nothing or is
// refused: a model that is loaded already (action serve) or loading (wait)
// keeps Load off and says so; a refusal shows the server's sentence.
func TestLoadAnyDialogHeld(t *testing.T) {
	st := znStatus(znFleet())
	serve := map[string]any{"model": "gamma", "action": "serve", "placement": []any{map[string]any{"id": znMac(4), "budget_mib": 13100}}, "need_mib": 3900}
	reject := map[string]any{"model": "gamma", "action": "reject", "placement": []any{}, "need_mib": 3900, "required_mib": 4300,
		"reason": "gamma needs 4.2 GB and no zone has it free"}
	held := loadAnyFromPanel("button[data-seg=any]", loadAnyTyped("textarea[data-field=comment]", "x"), "button[data-go]")
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": serve}),
		map[string]any{"name": "any: loaded already", "route": "#/zones/node-d", "status": st, "width": 1600, "click": held,
			"page": []string{"Already loaded", "It is loaded already."}, "pageHas": []string{"[data-verdict=serve]", "button[data-go][disabled]"},
			"notFetched": []string{`^POST /api/load`}},
	))
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": reject}),
		map[string]any{"name": "any: refused", "route": "#/zones/node-d", "status": st, "width": 1600, "click": held,
			"page": []string{"Refused", "gamma needs 4.2 GB and no zone has it free"}, "pageHas": []string{"[data-verdict=reject]", "button[data-go][disabled]"},
			"pageNone": []string{"[data-places]"}, "notFetched": []string{`^POST /api/load`}},
	))
}

// Ticket 2. The Zones page's own "Load a model" button (data-act=load,
// beside Create new zone; not drawn while a panel is open, as Create new
// zone is not): the dialog "Load a model" asks for the profile first (the
// zone panel's list: test profiles in their own group), starts on "Any
// zone" and asks no plan before a profile is chosen.
func TestLoadAnyButtonOpens(t *testing.T) {
	st := znStatus(znFleet())
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": loadAnyStart}),
		map[string]any{"name": "button: on the page", "route": "#/zones", "status": st, "width": 1600,
			"has": []string{"button[data-act=load]"}, "expect": []string{"Load a model"}},
		map[string]any{"name": "button: not beside a panel", "route": "#/zones/node-d", "status": st, "width": 1600,
			"pageNone": []string{"button[data-act=load]"}},
		map[string]any{"name": "button: the dialog asks for the profile", "route": "#/zones", "status": st, "width": 1600,
			"click": []any{"button[data-act=load]"},
			"page":  []string{"Load a model", "Profile", "Choose a profile first", "Any zone", "Only these zones"},
			"pageHas": []string{"div.dlg select[data-field=profile] option[value=gamma]", "div.dlg select[data-field=profile] optgroup option[value=bench-gamma-2048]",
				"button[data-seg=any][aria-pressed=true]", "button[data-go][disabled]"},
			"notFetched": []string{`^POST /api/plan`}},
	))
}

// Ticket 2. From the page's button: choose gamma, the plan of an automatic
// load is asked; a comment and Load send POST /api/load with "nodes": [].
func TestLoadAnyButtonLoads(t *testing.T) {
	st := znStatus(znFleet())
	uiExec(t, znSpec(loadAnyFetch(map[string]any{"POST /api/plan": loadAnyStart, "POST /api/load": map[string]any{"msg": "loading", "model": "gamma"}}),
		map[string]any{"name": "button: plan then load", "route": "#/zones", "status": st, "width": 1600,
			"click": []any{"button[data-act=load]", loadAnyTyped("select[data-field=profile]", "gamma"),
				loadAnyTyped("textarea[data-field=comment]", "let it place"), "button[data-go]"},
			"fetchedQuery": []string{`^POST /api/plan \{"model":"gamma","nodes":\[\]\}$`, `^POST /api/load \{"model":"gamma","nodes":\[\]\}$`}},
	))
}
