package config

import (
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
)

// Phase 6: profile host (server | node) and the host settings.
func TestProfileHost(t *testing.T) {
	agents := "defaults: {membership: agents}\n"
	llama := "  p:\n    model: m.gguf\n    ctx: 4096\n"
	c := mustParse(t, prof(llama+"    force_nodes: [console-a, console-b]\n    host: node\n")+agents)
	if p := c.Profiles["p"]; p.Host != core.HostNode {
		t.Fatalf("%+v", p)
	}
	for _, h := range []string{"", "    host: server\n"} {
		c := mustParse(t, prof(llama+h)+agents)
		if p := c.Profiles["p"]; p.Host != "" {
			t.Fatalf("%q: %q", h, p.Host)
		}
	}
	for _, tt := range []struct{ name, yaml, want string }{
		{"fleet membership", prof(llama+"    force_nodes: [node-a]\n    host: node\n") + "defaults: {membership: fleet}\n", "requires membership: agents"},
		{"unknown", prof(llama+"    host: laptop\n") + agents, "unknown value"},
		{"command", prof("  c:\n    kind: command\n    cmd: run ${PORT}\n    needs_mib: 100\n    host: node\n") + agents, "only valid with kind: llama"},
	} {
		err := parseErr(tt.yaml, nil)
		if err == nil || !strings.Contains(err.Error(), "host") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

// host: node without force_nodes is valid: the scheduler picks the
// host among the placed nodes (Host stays empty, HostWord says node);
// host: server is kept apart from a profile that says nothing, so the
// auto_host setting applies to the latter only.
func TestProfileHostWord(t *testing.T) {
	agents := "defaults: {membership: agents}\n"
	llama := "  p:\n    model: m.gguf\n    ctx: 4096\n"
	for _, tt := range []struct{ yaml, host, word string }{
		{"", "", ""},
		{"    host: server\n", "", core.HostServer},
		{"    host: node\n", "", core.HostNode},
		{"    force_nodes: [a, b]\n    host: node\n", core.HostNode, core.HostNode},
		{"    force_nodes: [a, b]\n    host: server\n", "", core.HostServer},
		// forced and silent: the scheduler may choose among a, b (auto_host)
		{"    force_nodes: [a, b]\n", "", ""},
	} {
		c := mustParse(t, prof(llama+tt.yaml)+agents)
		if p := c.Profiles["p"]; p.Host != tt.host || p.HostWord != tt.word {
			t.Errorf("%q: host %q word %q, want %q %q", tt.yaml, p.Host, p.HostWord, tt.host, tt.word)
		}
	}
	// still agents only, also without force_nodes
	if err := parseErr(prof(llama+"    host: node\n")+"defaults: {membership: fleet}\n", nil); err == nil || !strings.Contains(err.Error(), "requires membership: agents") {
		t.Errorf("fleet: %v", err)
	}
}

func TestAutoHostSetting(t *testing.T) {
	c := mustParse(t, "profiles: {}\n")
	if c.Defaults.AutoHost {
		t.Fatal("auto_host must default to off")
	}
	c = mustParse(t, "defaults: {membership: agents, auto_host: true}\nprofiles: {}\n")
	if !c.Defaults.AutoHost {
		t.Fatal("auto_host: true not read")
	}
	if f, ok := SettingFieldByKey(ScopeSettings, "auto_host"); !ok {
		t.Error("auto_host is not in the schema")
	} else if !strings.Contains(f.Description, "forced to two nodes or more") {
		t.Errorf("auto_host describes forced profiles too: %q", f.Description)
	}
	// a forced profile that says nothing is valid with auto_host on
	c = mustParse(t, "defaults: {membership: agents, auto_host: true}\nprofiles:\n  p:\n    model: m.gguf\n    ctx: 4096\n    force_nodes: [a, b]\n    tensor_split: [3, 1]\n")
	if p := c.Profiles["p"]; p.Host != "" || p.HostWord != "" || len(p.ForceNodes) != 2 {
		t.Errorf("forced profile %+v", p)
	}
}

func TestHostSettings(t *testing.T) {
	c := mustParse(t, "profiles: {}\n")
	if c.Defaults.HostOverheadMiB != 1024 || c.Defaults.HostNoMmap {
		t.Fatalf("%+v", c.Defaults)
	}
	c = mustParse(t, "defaults: {host_overhead_mib: 1500, host_no_mmap: true}\nprofiles: {}\n")
	if c.Defaults.HostOverheadMiB != 1500 || !c.Defaults.HostNoMmap {
		t.Fatalf("%+v", c.Defaults)
	}
	for _, v := range []string{"-1", "16385"} {
		if err := parseErr("defaults: {host_overhead_mib: "+v+"}\nprofiles: {}\n", nil); err == nil || !strings.Contains(err.Error(), "host_overhead_mib") {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, k := range []string{"host_overhead_mib", "host_no_mmap"} {
		if _, ok := SettingFieldByKey(ScopeSettings, k); !ok {
			t.Errorf("%s is not in the schema", k)
		}
	}
}
