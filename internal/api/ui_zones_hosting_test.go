package api

import (
	"testing"
)

// znHostingStatus is the Zones test fleet with the scheduler's own machine
// (sched-host: local, excluded, so not a worker) hosting two models whose
// workers are consoles, as live did on 5 Dec: qwen4-35b ready with its
// 11.2 GB input table in host memory, qwen3.6-35b ready with 0.9 GB; and
// alpha hosted on its console node-a (host: node), which also holds 60% of
// it. Hosting is not switched off (the owner, 5 Dec).
func znHostingStatus() map[string]any {
	st := znStatus(znFleet())
	view := st["view"].(map[string]any)
	view["nodes"] = append(view["nodes"].([]any), map[string]any{"id": "sched-host", "hostname": "sched-host", "local": true, "online": true,
		"total_mib": 64 * 1024, "free_mib": 40 * 1024, "holder": "", "claimed_by": "", "excluded": true, "excluded_by": "sched-host",
		"quarantined": nil, "missing_since": nil, "free_at": nil, "settling": "", "settle_until": nil})
	is := st["instances"].([]any)
	for _, x := range is {
		if in := x.(map[string]any); in["profile"] == "alpha" {
			in["host"], in["host_node"] = "node", znMac(1)
		}
	}
	st["instances"] = append(is,
		map[string]any{"profile": "qwen4-35b", "state": "ready", "host": "server", "in_flight": 1, "parallel": 1, "ready_since": znIso(-10 * 60e9),
			"nodes":       []any{map[string]any{"id": znMac(4), "role": "helper", "share": 1}},
			"host_memory": []any{map[string]any{"name": "CPU_Mapped", "total_mib": 11259.38}, map[string]any{"name": "CPU", "total_mib": 180.01}}},
		map[string]any{"profile": "qwen3.6-35b", "state": "ready", "host": "server", "in_flight": 0, "parallel": 1, "ready_since": znIso(-10 * 60e9),
			"nodes":       []any{},
			"host_memory": []any{map[string]any{"name": "CPU_Mapped", "total_mib": 515.31}, map[string]any{"name": "CPU", "total_mib": 424.09}}})
	st["server_host_memory"] = map[string]any{"scope": "on the scheduler's machine only", "machine": "sched-host", "checkpoints_mib": 4031, "prompt_cache_mib": 4096,
		"instances": []any{"qwen3.6-35b", "qwen4-35b"}, "size_unknown": []any{}, "note": "up to 8127 MiB"}
	st["node_host_memory"] = []any{}
	return st
}

// The scheduler's machine and a console that host a model read "Hosting",
// with the models and the host memory they take, on the Zones page, its
// zone panel, the Overview's zones list and the Placement preview's zone
// picker; a zone that neither works nor hosts (node-h, excluded) still
// reads "Switched off".
func TestUINextZonesHosting(t *testing.T) {
	st := znHostingStatus()
	f := znFetch(znFleet(), true)
	uiExec(t, znSpec(f,
		map[string]any{"name": "zones: the scheduler's machine hosts, a console hosts and works", "route": "#/zones", "status": st, "width": 1536,
			"text": map[string]any{
				"[data-zone='sched-host'] span.stx":       "Hosting · qwen3.6-35b, qwen4-35b · 12.1 GB in RAM · not a worker (exclude_nodes)",
				"[data-zone='" + znMac(1) + "'] span.stx": "Hosting · alpha · also a worker: 60%",
			},
			"expect": []string{"node-h", "Switched off"},
			"titles": []string{"Hosts qwen3.6-35b (939 MB of host memory, from its load log), qwen4-35b (11.2 GB of host memory, from its load log): llama-server runs on this machine. Context checkpoints and prompt cache may add up to 8127 MiB."}},
		map[string]any{"name": "zones: the hosting machine's panel", "route": "#/zones?zone=sched-host", "status": st, "width": 1536,
			"page":      []string{"Hosting", "qwen4-35b", "Hosting · 939 MB of host memory", "Hosting · 11.2 GB of host memory · checkpoints and prompt cache up to 8127 MiB"},
			"notOnPage": []string{"Nothing is loaded."},
			"pageHas":   []string{"aside.side [data-hosting='qwen4-35b']", "aside.side [data-hosting='qwen3.6-35b']"}},
		map[string]any{"name": "overview: the hosting machine", "route": "#/overview", "status": st, "width": 1536,
			"text": map[string]any{
				"div.zr[data-zone='sched-host'] [data-hosting]": "qwen3.6-35b, qwen4-35b · 12.1 GB in RAM · not a worker (exclude_nodes)",
			},
			"expect": []string{"Hosting"}},
		map[string]any{"name": "placement: the zone picker says it hosts", "route": "#/placement?only=1", "status": st, "width": 1536,
			"expect": []string{"Only these"}, "pageHas": []string{"label.plc-zone span.b-line[title^=Hosts]"}},
	))
}
