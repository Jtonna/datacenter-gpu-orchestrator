package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/needstore"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/scheduler"
)

// GET /api/status carries the needs learned from loads this run under
// learned_needs, keyed by profile; the existing fields keep their names.
func TestStatusLearnedNeedsShape(t *testing.T) {
	st := scheduler.Status{LearnedNeeds: map[string]scheduler.LearnedNeed{
		"m": {MeasuredMiB: 11800, NeedMiB: 11800, Source: "measured this run", EstimatedMiB: 9000,
			Nodes: []scheduler.LearnedNodeNeed{{Node: "a", Fraction: 0.5, MiB: 5900}}},
	}}
	b, err := json.Marshal(jsonView(st))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(b, &doc)
	ln, ok := doc["learned_needs"].(map[string]any)
	if !ok {
		t.Fatalf("no learned_needs in %s", b)
	}
	m := ln["m"].(map[string]any)
	if m["measured_mib"].(float64) != 11800 || m["need_mib"].(float64) != 11800 || m["source"] != "measured this run" || m["estimated_mib"].(float64) != 9000 {
		t.Fatalf("learned_needs.m = %v", m)
	}
	if nodes := m["nodes"].([]any); len(nodes) != 1 || nodes[0].(map[string]any)["mib"].(float64) != 5900 {
		t.Fatalf("nodes %v", m["nodes"])
	}
	for _, k := range []string{"instances", "queue", "recent_loads", "view", "backoffs", "quarantines"} {
		if _, ok := doc[k]; !ok {
			t.Errorf("existing field %q missing", k)
		}
	}
}

// POST /api/forget-need drops a profile's learned need and is audited; an
// unknown profile is a 404.
func TestForgetNeedIsAudited(t *testing.T) {
	e, _, _ := cfgEnv(t)
	resp := e.post("/api/forget-need", `{"model":"alpha"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body(t, resp))
	}
	var got map[string]any
	json.Unmarshal([]byte(body(t, resp)), &got)
	if sh, _ := got["profiles_of_shape"].([]any); len(sh) == 0 || sh[0] != "alpha" {
		t.Fatalf("profiles_of_shape %v", got["profiles_of_shape"])
	}
	if got["model"] != "alpha" || got["msg"] != "nothing learned" || got["forgotten"] != false {
		t.Fatalf("answer %v", got)
	}
	eventually(t, "forget audited", func() bool {
		_, m := e.cdo("GET", "/api/audit?section=runtime&action=forget_need", "", nil)
		return m["total_matching"] == float64(1)
	})
	if resp := e.post("/api/forget-need", `{"model":"nope"}`); resp.StatusCode != 404 {
		t.Fatalf("unknown profile: %d", resp.StatusCode)
	}
	if resp := e.post("/api/forget-need", `{}`); resp.StatusCode != 400 {
		t.Fatalf("no model: %d", resp.StatusCode)
	}
}

// GET /api/needs lists every learned need by shape and device count (none
// here); POST /api/needs/forget drops a shape's and is audited; a request
// without a shape is a 400 (review SS2).
func TestNeedsListAndForgetByShape(t *testing.T) {
	e, _, _ := cfgEnv(t)
	code, got := e.cdo("GET", "/api/needs", "", nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, got)
	}
	if rows, ok := got["needs"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("needs %v", got["needs"])
	}
	for _, k := range []string{"host_build", "release", "served_build"} { // the builds trust depends on (FS2)
		if _, ok := got[k]; !ok {
			t.Fatalf("no %q in %v", k, got)
		}
	}
	// the check of derived needs: the tolerance and every pair (none here)
	if dc, ok := got["derivation_check"].(map[string]any); !ok || dc["tolerance_mib"] != float64(512) || dc["pairs"] == nil {
		t.Fatalf("derivation_check %v", got["derivation_check"])
	}
	code, got = e.cdo("POST", "/api/needs/forget", `{"shape":"[\"llama\",\"m.gguf\",8192,1,\"f16\",false,[]]"}`, nil)
	if code != 200 || got["forgotten"] != false || got["msg"] != "nothing learned" {
		t.Fatalf("forget: %d %v", code, got)
	}
	eventually(t, "forget by shape audited", func() bool {
		_, m := e.cdo("GET", "/api/audit?section=runtime&action=forget_need", "", nil)
		return m["total_matching"] == float64(1)
	})
	if code, _ := e.cdo("POST", "/api/needs/forget", `{}`, nil); code != 400 {
		t.Fatalf("no shape: %d", code)
	}
}

// The listing's field names.
func TestNeedRowJSON(t *testing.T) {
	b, _ := json.Marshal(needRowJSON(scheduler.LearnedRow{Shape: "s", Model: "m.gguf", Devices: 3, TotalMiB: 13000, MeasuredBy: "three",
		LlamaBuild: "a01665d3", Trusted: true, Profiles: []string{"three"}}))
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"shape", "kind", "model", "ctx", "parallel", "kv_quant", "flash_attn", "extra_args", "devices", "total_mib",
		"placement", "measured_by", "measured_at", "release", "llama_build", "restored", "trusted", "untrusted_reason", "profiles"} {
		if _, ok := m[k]; !ok {
			t.Errorf("no %q in %s", k, b)
		}
	}
}

// GET /api/needs lists the measured host overheads (none here) under
// host_overheads; a row's field names.
func TestNeedsListsHostOverheads(t *testing.T) {
	e, _, _ := cfgEnv(t)
	code, got := e.cdo("GET", "/api/needs", "", nil)
	if rows, ok := got["host_overheads"].([]any); code != 200 || !ok || len(rows) != 0 {
		t.Fatalf("%d host_overheads %v", code, got["host_overheads"])
	}
	if got["host_overhead_setting_mib"] != float64(1024) || got["host_overhead_setting_only"] != false {
		t.Fatalf("settings %v %v", got["host_overhead_setting_mib"], got["host_overhead_setting_only"])
	}
	b, _ := json.Marshal(hostOverheadJSON(scheduler.HostOverheadRow{Shape: "s", Node: "a", NodeName: "ps5-a", Devices: 1, MiB: 600, LogHostMiB: 150,
		MeasuredBy: "q", Cause: "load", Profiles: []string{"q"}, Used: true,
		Readings: []needstore.HostReading{{MiB: 500, At: time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC), Cause: "load"}}}))
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"shape", "node", "node_name", "devices", "mib", "log_host_mib", "measured_by", "measured_at", "release", "llama_build",
		"cause", "restored", "used", "profiles", "readings"} {
		if _, ok := m[k]; !ok {
			t.Errorf("no %q in %s", k, b)
		}
	}
	if rs, _ := m["readings"].([]any); len(rs) != 1 || rs[0].(map[string]any)["mib"] != float64(500) || rs[0].(map[string]any)["at"] != "2026-11-24T06:00:00Z" {
		t.Fatalf("readings %v", m["readings"])
	}
}

// A plan of a profile hosted on a node names which host overhead it used.
func TestHostEntryNamesTheOverheadSource(t *testing.T) {
	e := map[string]any{}
	hostEntry(e, scheduler.PlanReport{Host: "node", HostNode: "a", HostOverheadMiB: 600, HostOverheadSource: scheduler.HostOverheadMeasured,
		HostOverheadMeasuredAt: time.Date(2026, 11, 23, 6, 0, 0, 0, time.UTC)}, map[string]string{"a": "ps5-a"})
	if e["host_overhead_mib"] != 600 || e["host_overhead_source"] != "measured" || e["host_overhead_measured_at"] != "2026-11-23T06:00:00.000Z" {
		t.Fatalf("%v", e)
	}
	e = map[string]any{}
	hostEntry(e, scheduler.PlanReport{Host: "node", HostNode: "a", HostOverheadMiB: 1024, HostOverheadSource: scheduler.HostOverheadFromSetting}, nil)
	if e["host_overhead_source"] != "setting" {
		t.Fatalf("%v", e)
	}
	if _, ok := e["host_overhead_measured_at"]; ok {
		t.Fatalf("no time for the setting: %v", e)
	}
}

// GET /api/needs lists the measured per-device overheads with the setting
// they replace; a row names the log's part as log_part_mib.
func TestNeedsListsDeviceOverheads(t *testing.T) {
	e, _, _ := cfgEnv(t)
	code, got := e.cdo("GET", "/api/needs", "", nil)
	if rows, ok := got["device_overheads"].([]any); code != 200 || !ok || len(rows) != 0 {
		t.Fatalf("%d device_overheads %v", code, got["device_overheads"])
	}
	if got["device_overhead_setting_mib"] != float64(600) || got["device_overhead_setting_only"] != false {
		t.Fatalf("settings %v %v", got["device_overhead_setting_mib"], got["device_overhead_setting_only"])
	}
	b, _ := json.Marshal(deviceOverheadJSON(scheduler.HostOverheadRow{Shape: "s", Node: "b", NodeName: "ps5-b", Devices: 2, MiB: 420, LogHostMiB: 310,
		MeasuredBy: "q", Cause: "load", Profiles: []string{"q"},
		Readings: []needstore.HostReading{{MiB: 420, At: time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC), Cause: "load"}}}))
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"shape", "node", "node_name", "devices", "mib", "log_part_mib", "measured_by", "measured_at", "release", "llama_build",
		"cause", "restored", "used", "profiles", "readings"} {
		if _, ok := m[k]; !ok {
			t.Errorf("no %q in %s", k, b)
		}
	}
	if _, ok := m["log_host_mib"]; ok || m["log_part_mib"] != float64(310) || m["devices"] != float64(2) {
		t.Fatalf("%s", b)
	}
}

// GET /api/needs has no projection part with node_memory_projection off
// (the default), and the part's rows have their documented fields.
// TestNeedsHostOverheadWhyShown checks that a host overhead row with Used false
// and a non-empty Why field includes "why" in the JSON.
func TestNeedsHostOverheadWhyShown(t *testing.T) {
	why := "below host_overhead_mib on a discrete-GPU node: used only while fill_reserve_kib_per_token is on"
	b, _ := json.Marshal(hostOverheadJSON(scheduler.HostOverheadRow{Shape: "s", Node: "a", NodeName: "ps5-a", Devices: 1, MiB: 600, LogHostMiB: 150,
		MeasuredBy: "q", Cause: "load", Profiles: []string{"q"}, Used: false, Why: why}))
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["used"] != false {
		t.Fatalf("expected used=false, got %v", m["used"])
	}
	if m["why"] != why {
		t.Fatalf("expected why=%q, got %v", why, m["why"])
	}
}

// TestNeedsHostOverheadWhyOmitted checks that a host overhead row with an
// empty Why field omits the "why" key from the JSON.
func TestNeedsHostOverheadWhyOmitted(t *testing.T) {
	b, _ := json.Marshal(hostOverheadJSON(scheduler.HostOverheadRow{Shape: "s", Node: "a", NodeName: "ps5-a", Devices: 1, MiB: 600, LogHostMiB: 150,
		MeasuredBy: "q", Cause: "load", Profiles: []string{"q"}, Used: true, Why: ""}))
	var m map[string]any
	json.Unmarshal(b, &m)
	if _, ok := m["why"]; ok {
		t.Fatalf("expected no why key, got %v", m)
	}
}

// TestNeedsDeviceOverheadNoWhy checks that deviceOverheadJSON (which embeds
// hostOverheadRow) omits "why" when Why is empty.
func TestNeedsDeviceOverheadNoWhy(t *testing.T) {
	b, _ := json.Marshal(deviceOverheadJSON(scheduler.HostOverheadRow{Shape: "s", Node: "b", NodeName: "ps5-b", Devices: 2, MiB: 420, LogHostMiB: 310,
		MeasuredBy: "q", Cause: "load", Profiles: []string{"q"},
		Readings: []needstore.HostReading{{MiB: 420, At: time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC), Cause: "load"}},
		Used:       true, Why: ""}))
	var m map[string]any
	json.Unmarshal(b, &m)
	if _, ok := m["why"]; ok {
		t.Fatalf("expected no why key in device overhead, got %v", m)
	}
}

// GET /api/needs has no projection part with node_memory_projection off
// (the default), and the part's rows have their documented fields.
func TestNeedsProjectionOnlyWhenOn(t *testing.T) {
	e, _, _ := cfgEnv(t)
	code, got := e.cdo("GET", "/api/needs", "", nil)
	if _, ok := got["projection"]; code != 200 || ok {
		t.Fatalf("%d projection %v with the setting off", code, got["projection"])
	}
	b, _ := json.Marshal(jsonView(scheduler.NeedsProjection{Setting: "forced", ToolBin: "llama-fit-params", ToolBuild: "aaaaaaa1",
		Projections: []scheduler.ProjectionRow{{Key: "k", Profile: "m", Nodes: []string{"a", "b"},
			Devices: []scheduler.ProjectionRowDevice{{Name: "RPC0", Node: "a", ModelMiB: 1}}}},
		Residuals: []scheduler.ResidualRow{{Node: "a", LlamaBuild: "aaaaaaa1", MiB: 188}}}))
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"setting", "tool_bin", "tool_build", "tool_problem", "projections", "residuals"} {
		if _, ok := m[k]; !ok {
			t.Errorf("no %q in %s", k, b)
		}
	}
	p := m["projections"].([]any)[0].(map[string]any)
	for _, k := range []string{"key", "profile", "devices", "nodes", "llama_build", "model_bytes", "measured_at", "tool_ms", "argv", "trusted", "host_model_mib"} {
		if _, ok := p[k]; !ok {
			t.Errorf("no %q in projection row %v", k, p)
		}
	}
	r := m["residuals"].([]any)[0].(map[string]any)
	if r["mib"] != float64(188) || r["llama_build"] != "aaaaaaa1" {
		t.Fatalf("residual row %v", r)
	}
}
