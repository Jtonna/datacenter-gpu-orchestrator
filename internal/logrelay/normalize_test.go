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

// The machine's system log is not Potluck's: an older agent still sends it
// (source=journal), and the relay takes the batch, keeps nothing and counts
// it, so the agent does not retry.
func TestJournalOfAnOldAgentIsDropped(t *testing.T) {
	g := newRig(t)
	body := jl("_msg", "Accepted publickey for admin from 192.0.2.1 port 57116 ssh2", "level", "info", "unit", "ssh.service") +
		jl("_msg", "something bad", "level", "crit", "unit", "foo.service")
	for i := 0; i < 2; i++ {
		if a := g.push(node1, "s1", "source=journal", body); a.status != http.StatusNoContent {
			t.Fatalf("%d %s", a.status, a.body)
		}
	}
	if n := len(g.stored()); n != 0 {
		t.Fatalf("the store got %d batches", n)
	}
	if c, _ := g.relay.NodeCounters(node1); c.JournalDropped != 2 {
		t.Fatalf("counters %+v", c)
	}
}

// Every record Potluck writes carries app=potluck, and the stream is
// app, host, service.
func TestRecordsCarryApp(t *testing.T) {
	g := newRig(t)
	if a := g.push(node1, "s1", "source=agent", jl("_msg", "registered", "level", "info")); a.status != http.StatusNoContent {
		t.Fatalf("%d %s", a.status, a.body)
	}
	s := g.stored()[0]
	if s.app != "potluck" || s.extra["host"] != "console-1" || s.stream != "app,host,service" {
		t.Fatalf("fields %v stream %q", s.extra, s.stream)
	}
	if u := g.relay.RecordURL(); !strings.Contains(u, "extra_fields=app%3Dpotluck") || !strings.Contains(u, "_stream_fields=app%2Chost%2Cservice") {
		t.Fatalf("RecordURL %s", u)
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
	body := jl("_msg", "31.04.693.102 I srv  update_slots: all slots are idle")
	if a := g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body); a.status != http.StatusNoContent || len(g.stored()) != 0 {
		t.Fatalf("%d, store got %d", a.status, len(g.stored()))
	}
	if c, _ := g.relay.NodeCounters(node1); c.AcceptedRequests != 1 {
		t.Fatalf("counters %+v", c)
	}
}

// logs_rules_off: a rule turned off keeps its lines; the agents get no deny
// list.
func TestRulesOffSetting(t *testing.T) {
	g := newRig(t)
	if o := g.relay.Object(node1); len(o.DenyUnits) != 0 {
		t.Fatalf("deny_units %v", o.DenyUnits)
	}
	idle := jl("_msg", "31.04.693.102 I srv  update_slots: all slots are idle")
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", idle)
	if n := len(g.stored()); n != 0 {
		t.Fatalf("stored %d", n)
	}
	g.set(func() { g.cfg.RulesOff = []string{"llama-idle"} })
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", idle)
	if n := len(g.stored()); n != 1 {
		t.Fatalf("a rule turned off still drops: %d stored", n)
	}
}

// Count records of windows no later line closed are written by RunRules,
// with the trusted fields of the request that opened the window.
func TestFlushWritesCountRecords(t *testing.T) {
	g := newRig(t)
	var body string
	for i := 0; i < 5; i++ {
		body += jl("_msg", "Accepted client connection")
	}
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body)
	if got := storedLines(t, g.stored()[0].body); len(got) != 1 || got[0]["rule"] != "rpc-conn" {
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
	if s.extra["host"] != "console-1" || s.extra["source"] != agentproto.LogSourceLaunch || s.app != "potluck" || len(got) != 1 || got[0]["repeat"] != "4" ||
		got[0]["rule"] != "rpc-conn" || got[0]["service"] != "llama-server" || got[0]["level"] != "info" {
		t.Fatalf("%v %v", s.extra, got)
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
		body += jl("_msg", "Accepted client connection")
	}
	g.set(func() { g.status = http.StatusServiceUnavailable })
	if a := g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body); a.status != http.StatusServiceUnavailable {
		t.Fatalf("%d", a.status)
	}
	g.set(func() { g.status = http.StatusOK })
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body)
	all := g.stored()
	if got := storedLines(t, all[len(all)-1].body); len(got) != 1 || got[0]["rule"] != "rpc-conn" {
		t.Fatalf("the resent batch: %v", got)
	}
	if c := g.relay.RuleCounts(node1)["rpc-conn"]; c.Folded != 4 {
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
		body += jl("_time", base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339Nano), "_msg", "Accepted client connection")
	}
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body)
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
		body += jl("_msg", "Accepted client connection")
	}
	g.push(node1, "s1", "source=launch&launch_id=ln-1-7-12", body)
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
