package logrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
)

// storedLines decodes the JSON lines of one stored body.
func storedLines(t *testing.T, b []byte) []map[string]string {
	t.Helper()
	var out []map[string]string
	for _, ln := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		if len(ln) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(ln, &m); err != nil {
			t.Fatalf("line %q: %v", ln, err)
		}
		s := map[string]string{}
		for k, v := range m {
			switch x := v.(type) {
			case string:
				s[k] = x
			default:
				enc, _ := json.Marshal(x)
				s[k] = string(enc)
			}
		}
		out = append(out, s)
	}
	return out
}

func jl(fields ...string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(fields); i += 2 {
		m[fields[i]] = fields[i+1]
	}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

// A 0.1.12 agent's journal batch, as the audit of 2026-12-10 found them:
// named, levelled and filtered at the relay.
func TestJournalOfAnOldAgentIsNormalized(t *testing.T) {
	g := newRig(t, func(o *Options) {
		o.Role = func(string) string { return "worker" }
	})
	body := jl("_msg", `  "insightsVersion": "0.9.3ubuntu0.1",`, "level", "info", "unit", "user@1000.service") +
		jl("_msg", "2026/12/10 10:31:58 WARN Consent file not found, will not write insights report to disk or upload.", "level", "info", "unit", "user@1000.service") +
		jl("_msg", "Starting node-bootstrap.service - node bootstrap: ask the manager for the payload and apply it...", "level", "info", "unit", "init.scope") +
		jl("_msg", "node-bootstrap: up to date (version '1-2')", "level", "info", "unit", "node-bootstrap.service") +
		jl("_msg", "node-bootstrap: up to date (version '1-3')", "level", "info", "unit", "node-bootstrap.service") +
		jl("_msg", "node-bootstrap: up to date (version '1-4')", "level", "info", "unit", "node-bootstrap.service") +
		jl("_msg", "admin :  PWD=/home/admin ; USER=root ; COMMAND=/usr/bin/ss -ltnp", "level", "notice", "unit", "session-841.scope") +
		jl("_msg", "pam_unix(sudo:session): session opened for user root(uid=0) by admin(uid=1000)", "level", "info", "unit", "session-841.scope") +
		jl("_msg", "Accepted publickey for admin from 192.0.2.1 port 57116 ssh2: ED25519 SHA256:x", "level", "info", "unit", "ssh.service") +
		jl("_msg", "Invalid user test from 192.0.2.9 port 4", "level", "info", "unit", "ssh.service") +
		jl("_msg", "something bad", "level", "crit", "unit", "foo.service") +
		"not json\n"
	if a := g.push(node1, "s1", "source=journal", body); a.status != http.StatusNoContent {
		t.Fatalf("%d %s", a.status, a.body)
	}
	s := g.stored()[0]
	if s.extra["host"] != "console-1" || s.extra["role"] != "worker" || s.stream != "host,service,source" {
		t.Fatalf("trusted fields %v stream %q", s.extra, s.stream)
	}
	got := storedLines(t, bytes.ReplaceAll(s.body, []byte("not json\n"), nil))
	if !bytes.Contains(s.body, []byte("not json\n")) {
		t.Errorf("a line that is not JSON must pass as it is: %q", s.body)
	}
	want := []struct{ service, level, from, msg string }{
		{"node-bootstrap.service", "info", "default", "Starting node-bootstrap.service"},
		{"node-bootstrap.service", "info", "default", "node-bootstrap: up to date"}, // twice an hour, then folded
		{"node-bootstrap.service", "info", "default", "node-bootstrap: up to date"},
		{"sudo", "notice", "priority", "admin :  PWD"},
		{"ssh.service", "notice", "priority", "Accepted publickey"}, // ssh-login: kept, at notice
		{"ssh.service", "warn", "priority", "Invalid user"},
		{"foo.service", "critical", "priority", "something bad"},
	}
	if len(got) != len(want) {
		t.Fatalf("stored %d lines, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		l := got[i]
		if l["service"] != w.service || l["level"] != w.level || !strings.HasPrefix(l["_msg"], w.msg) {
			t.Errorf("line %d = %v, want %+v", i, l, w)
		}
	}
	c := g.relay.RuleCounts(node1)
	if c["insights"].Dropped != 2 || c["steady-repeat"].Folded != 1 || c["ssh-login"].Kept != 1 || c["session-churn"].Dropped != 1 || c["keep:auth-failure"].Kept != 1 {
		t.Fatalf("rule counts %+v", c)
	}
}

// Launch lines: the level from llama's prefix, the program from the launch's role.
func TestLaunchLevelsAndService(t *testing.T) {
	g := newRig(t, func(o *Options) {
		o.LaunchRole = func(lid, node string) string { return "worker" }
	})
	body := jl("_msg", "0.00.485.600 W model has unused tensor blk.40.hc_attn_norm.weight") +
		jl("_msg", "31.04.693.102 I srv  update_slots: all slots are idle") +
		jl("_msg", "Starting RPC server v3.0.0")
	if a := g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body); a.status != http.StatusNoContent {
		t.Fatalf("%d %s", a.status, a.body)
	}
	s := g.stored()[0]
	got := storedLines(t, s.body)
	if s.extra["role"] != "worker" || len(got) != 2 || got[0]["service"] != "rpc-server" || got[0]["level"] != "warn" || got[0]["level_from"] != "text" ||
		got[1]["level"] != "info" || got[1]["level_from"] != "default" {
		t.Fatalf("%v %v", s.extra, got)
	}
}

// A batch the noise policy empties entirely is accepted and not forwarded.
func TestAllDroppedIsAccepted(t *testing.T) {
	g := newRig(t)
	body := jl("_msg", "Started pipewire.service - PipeWire Multimedia Service.", "level", "info", "unit", "user@1000.service")
	if a := g.push(node1, "s1", "source=journal", body); a.status != http.StatusNoContent || len(g.stored()) != 0 {
		t.Fatalf("%d, store got %d", a.status, len(g.stored()))
	}
	if c, _ := g.relay.NodeCounters(node1); c.AcceptedRequests != 1 {
		t.Fatalf("counters %+v", c)
	}
}

// logs_deny_services: dropped at the relay, and sent to agents as deny_units.
func TestDenyServices(t *testing.T) {
	g := newRig(t)
	rev := g.relay.Revision()
	g.set(func() { g.cfg.DenyServices = []string{"node-bootstrap.service"} })
	if g.relay.Revision() == rev {
		t.Fatal("the deny list does not change the revision")
	}
	if o := g.relay.Object(node1); strings.Join(o.DenyUnits, ",") != "node-bootstrap.service" {
		t.Fatalf("deny_units %v", o.DenyUnits)
	}
	body := jl("_msg", "node-bootstrap: giving up for now", "level", "error", "unit", "node-bootstrap.service") +
		jl("_msg", "kept", "level", "info", "unit", "other.service")
	g.push(node1, "s1", "source=journal", body)
	got := storedLines(t, g.stored()[0].body)
	if len(got) != 1 || got[0]["_msg"] != "kept" {
		t.Fatalf("%v", got)
	}
	g.set(func() { g.cfg.RulesOff = []string{"session-churn"} })
	g.push(node1, "s1", "source=journal", jl("_msg", "Started pipewire.service - PipeWire Multimedia Service.", "level", "info", "unit", "user@1000.service"))
	if n := len(g.stored()); n != 2 {
		t.Fatalf("a rule turned off still drops: %d stored", n)
	}
}

// Count records of windows no later line closed are written by RunRules,
// with the trusted fields of the request that opened the window.
func TestFlushWritesCountRecords(t *testing.T) {
	g := newRig(t)
	var body string
	for i := 0; i < 5; i++ {
		body += jl("_msg", "soc-thermal soc-thermal: SoC at 86 C, limiting the clock", "level", "warn", "unit", "kernel")
	}
	g.push(node1, "s1", "source=journal", body)
	if got := storedLines(t, g.stored()[0].body); len(got) != 1 || got[0]["rule"] != "kernel-thermal" {
		t.Fatalf("%v", got)
	}
	g.set(func() { g.offset = 2 * time.Minute })
	g.relay.flushRules(context.Background())
	all := g.stored()
	if len(all) != 2 {
		t.Fatalf("store got %d requests", len(all))
	}
	s := all[1]
	got := storedLines(t, s.body)
	if s.extra["host"] != "console-1" || s.extra["source"] != agentproto.LogSourceJournal || len(got) != 1 || got[0]["repeat"] != "4" ||
		got[0]["rule"] != "kernel-thermal" || got[0]["service"] != "kernel" || got[0]["level"] != "warn" {
		t.Fatalf("%v %v", s.extra, got)
	}
}

// Review F4: agents never get a deny entry for a service that carries the
// keep list's lines, and the relay's deny never drops a keep-list line.
func TestDenyNeverDropsSecurityLines(t *testing.T) {
	g := newRig(t)
	g.set(func() { g.cfg.DenyServices = []string{"ssh.service", " kernel", "motd-news.service"} })
	if o := g.relay.Object(node1); strings.Join(o.DenyUnits, ",") != "motd-news.service" {
		t.Fatalf("deny_units %v", o.DenyUnits)
	}
	body := jl("_msg", "Invalid user ps from 192.0.2.9 port 4", "level", "info", "unit", "ssh.service") +
		jl("_msg", "Accepted publickey for admin from 192.0.2.9 port 4 ssh2: ED25519 SHA256:x", "level", "info", "unit", "ssh.service") +
		jl("_msg", "Out of memory: Killed process 1 (x)", "level", "error", "unit", "kernel")
	g.push(node1, "s1", "source=journal", body)
	got := storedLines(t, g.stored()[0].body)
	if len(got) != 2 || !strings.HasPrefix(got[0]["_msg"], "Invalid user") || !strings.HasPrefix(got[1]["_msg"], "Out of memory") {
		t.Fatalf("%v", got)
	}
}

// Review F5: a count record carries the fields of its own launch, even when
// a line of the next launch is what closed its window.
func TestCountRecordsKeepTheirLaunch(t *testing.T) {
	g := newRig(t)
	g.set(func() { g.launch["ln-1-8-13"] = [2]string{node1, "qwen"} })
	var a string
	for i := 0; i < 5; i++ {
		a += jl("_msg", "Accepted client connection")
	}
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", a)
	g.set(func() { g.offset = 2 * time.Minute })
	g.push(node1, "s1", "source=launch&launch_id=ln-1-8-13", jl("_msg", "Accepted client connection"))
	for _, s := range g.stored() {
		if strings.Contains(string(s.body), `"repeat"`) {
			t.Fatalf("a count record went out with a batch: %v %s", s.extra, s.body)
		}
	}
	g.relay.flushRules(context.Background())
	all := g.stored()
	s := all[len(all)-1]
	got := storedLines(t, s.body)
	if len(got) != 1 || got[0]["repeat"] != "4" || s.extra["launch_id"] != "ln-1-7-12" || s.extra["profile"] != "gemma-4-12b" {
		t.Fatalf("%v %v", s.extra, got)
	}
}

// Review F6: a batch the store did not take is decided the same way when
// the agent sends it again: the first line of a window is not lost, and a
// count record the store refused is written later.
func TestResendIsDecidedTheSame(t *testing.T) {
	g := newRig(t)
	var body string
	for i := 0; i < 5; i++ {
		body += jl("_msg", "soc-thermal soc-thermal: SoC at 86 C, limiting the clock", "level", "warn", "unit", "kernel")
	}
	g.set(func() { g.status = http.StatusServiceUnavailable })
	if a := g.push(node1, "s1", "source=journal", body); a.status != http.StatusServiceUnavailable {
		t.Fatalf("%d", a.status)
	}
	g.set(func() { g.status = http.StatusOK })
	g.push(node1, "s1", "source=journal", body)
	all := g.stored()
	if got := storedLines(t, all[len(all)-1].body); len(got) != 1 || got[0]["rule"] != "kernel-thermal" {
		t.Fatalf("the resent batch: %v", got)
	}
	if c := g.relay.RuleCounts(node1)["kernel-thermal"]; c.Folded != 4 {
		t.Fatalf("counted twice: %+v", c)
	}
	g.set(func() { g.offset = 2 * time.Minute; g.status = http.StatusServiceUnavailable })
	g.relay.flushRules(context.Background())
	g.set(func() { g.status = http.StatusOK })
	n := len(g.stored())
	g.relay.flushRules(context.Background())
	all = g.stored()
	if len(all) != n+1 || !strings.Contains(string(all[n].body), `"repeat":"4"`) {
		t.Fatalf("the refused count record was not written again: %d -> %d", n, len(all))
	}
	g.relay.flushRules(context.Background())
	if len(g.stored()) != n+1 {
		t.Fatal("written twice")
	}
}

// Review F10: windows count lines by their own _time, so a backlog sent late
// is counted in the minutes it was written.
func TestWindowsUseLineTime(t *testing.T) {
	g := newRig(t)
	base := time.Now().Add(-10 * time.Minute).UTC()
	var body string
	for i := 0; i < 10; i++ {
		body += jl("_time", base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339Nano), "_msg", "soc-thermal soc-thermal: SoC at 86 C, limiting the clock", "level", "warn", "unit", "kernel")
	}
	g.push(node1, "s1", "source=journal", body)
	if got := storedLines(t, g.stored()[0].body); len(got) != 10 {
		t.Fatalf("one line a minute for 10 minutes: %d stored, want all 10", len(got))
	}
}

// Re-check R4: count records the store refuses for good (400) are dropped
// and counted, not sent again every 15 s.
func TestRefusedCountRecordsAreDropped(t *testing.T) {
	g := newRig(t)
	var body string
	for i := 0; i < 5; i++ {
		body += jl("_msg", "soc-thermal soc-thermal: SoC at 86 C, limiting the clock", "level", "warn", "unit", "kernel")
	}
	g.push(node1, "s1", "source=journal", body)
	g.set(func() { g.offset = 2 * time.Minute; g.status = http.StatusBadRequest })
	g.relay.flushRules(context.Background())
	n := len(g.stored())
	g.set(func() { g.status = http.StatusOK })
	g.relay.flushRules(context.Background())
	if len(g.stored()) != n {
		t.Fatal("a refused count record was sent again")
	}
	if l := g.relay.currentEngine().Lost(); l != 1 {
		t.Fatalf("lost %d", l)
	}
}
