package logschema

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLevel(t *testing.T) {
	cases := []struct {
		given, msg  string
		override    bool
		level, from string
	}{
		{"info", "31.04.693.102 I srv  update_slots: all slots are idle", true, LevelInfo, LevelFromText},
		{"", "0.00.485.600 W model has unused tensor blk.40.hc_attn_norm.weight", true, LevelWarn, LevelFromText},
		{"", "0.00.028.627 E ggml_cuda_init: failed to initialize CUDA", true, LevelError, LevelFromText},
		{"info", "2026/12/10 10:31:58 WARN Consent file not found, will not write insights report to disk or upload.", true, LevelWarn, LevelFromText},
		{"info", "time=2026-12-10T10:00:00Z level=ERROR msg=boom", true, LevelError, LevelFromText},
		{"info", `{"level":"warn","msg":"x"}`, true, LevelWarn, LevelFromText},
		{"info", "WARNING: Host ('192.0.2.1') is != '0.0.0.0'", true, LevelWarn, LevelFromText},
		{"info", "E1210 10:31:58.123456 1 main.go:1] bad", true, LevelError, LevelFromText},
		{"info", "Started session-837.scope - Session 837 of User admin.", true, LevelInfo, LevelFromPriority},
		{"info", "the error was handled", true, LevelInfo, LevelFromPriority}, // never guessed from words further in
		{"warn", "2026/12/10 10:31:58 INFO x", false, LevelWarn, LevelFromPriority},
		{"emerg", "x", false, LevelEmergency, LevelFromPriority},
		{"crit", "x", false, LevelCritical, LevelFromPriority},
		{"", "plain text", true, LevelInfo, LevelFromDefault},
	}
	for _, c := range cases {
		l, f := DecideLevel(c.given, c.msg, c.override)
		if l != c.level || f != c.from {
			t.Errorf("Level(%q, %q, %v) = %s/%s, want %s/%s", c.given, c.msg, c.override, l, f, c.level, c.from)
		}
	}
}

func TestService(t *testing.T) {
	cases := []struct {
		j    Journal
		msg  string
		want string
	}{
		{Journal{Unit: "init.scope"}, "Starting node-bootstrap.service - node bootstrap: ask the manager for the payload and apply it...", "node-bootstrap.service"},
		{Journal{Unit: "init.scope"}, "node-bootstrap.service: Deactivated successfully.", "node-bootstrap.service"},
		{Journal{Unit: "init.scope", Subject: "fwupd-refresh.service"}, "whatever", "fwupd-refresh.service"},
		{Journal{Unit: "user@1000.service"}, `  "insightsVersion": "0.9.3ubuntu0.1",`, "user@1000.service"},
		{Journal{Unit: "user@1000.service", UserUnit: "ubuntu-insights-collect.service"}, `  "insightsVersion": "x",`, "ubuntu-insights-collect.service"},
		{Journal{Unit: "user@1000.service"}, `Starting ubuntu-insights-collect.service - "Collect platform report"...`, "ubuntu-insights-collect.service"},
		{Journal{Unit: "user@1000.service"}, "ubuntu-insights-collect.service: unit configures an IP firewall, but not running as root.", "ubuntu-insights-collect.service"},
		{Journal{Unit: "session-841.scope"}, "admin :  PWD=/home/admin ; USER=root ; COMMAND=/usr/bin/ss -ltnp", "sudo"},
		{Journal{Unit: "session-841.scope"}, "pam_unix(sudo:session): session opened for user root(uid=0) by admin(uid=1000)", "sudo"},
		{Journal{Unit: "session-841.scope"}, "something else", "session.scope"},
		{Journal{Unit: "session-841.scope", Ident: "sudo"}, "x", "sudo"},
		{Journal{Unit: "kernel"}, "wlan: wlp64s0f7 START SCAN", "kernel"},
		{Journal{Ident: "kernel"}, "x", "kernel"},
		{Journal{Unit: "ssh.service"}, "Accepted publickey for admin from 192.0.2.1 port 1 ssh2", "ssh.service"},
		{Journal{Ident: "CRON"}, "x", "CRON"},
	}
	for _, c := range cases {
		if got := Service(c.j, c.msg); got != c.want {
			t.Errorf("Service(%+v, %q) = %q, want %q", c.j, c.msg, got, c.want)
		}
	}
}

func engine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine(Options{Rules: PolicyRules(nil, nil), SudoUsers: DefaultSudoUsers, RepeatAllow: DefaultRepeatAllow, RepeatPeriod: DefaultRepeatPeriod})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestDefaultRules(t *testing.T) {
	e := engine(t)
	now := time.Unix(1796927515, 0)
	type c struct {
		src, svc, lvl, msg string
		store              bool
		level              string
	}
	cases := []c{
		{SourceJournal, "user@1000.service", "info", `  "insightsVersion": "0.9.3ubuntu0.1",`, false, ""},
		{SourceJournal, "user@1000.service", "warn", "2026/12/10 10:31:58 WARN Consent file not found, will not write insights report to disk or upload.", false, ""},
		{SourceJournal, "ubuntu-insights-collect.service", "error", "Failed to start ubuntu-insights-collect.service", false, ""},
		{SourceJournal, "ssh.service", "info", "Accepted publickey for admin from 192.0.2.1 port 57116 ssh2: ED25519 SHA256:x", true, "notice"}, // ssh-login: every login kept, at notice
		{SourceJournal, "ssh.service", "info", "pam_unix(sshd:session): session opened for user admin(uid=1000) by admin(uid=0)", false, ""},
		{SourceJournal, "ssh.service", "info", "Invalid user test from 192.0.2.9 port 4", true, "warn"},
		{SourceJournal, "ssh.service", "info", "Connection closed by authenticating user root 192.0.2.9 port 4 [preauth]", true, "warn"},
		{SourceJournal, "sudo", "notice", "admin :  PWD=/home/admin ; USER=root ; COMMAND=/usr/bin/ss -ltnp", true, "notice"},
		{SourceJournal, "sudo", "notice", "mallory : PWD=/tmp ; USER=root ; COMMAND=/bin/sh", true, "warn"},
		{SourceJournal, "sudo", "info", "pam_unix(sudo:session): session closed for user root", false, ""},
		{SourceJournal, "pipewire.service", "info", "Started pipewire.service - PipeWire Multimedia Service.", false, ""},
		{SourceJournal, "kernel", "info", "wlan: wlp64s0f7 START SCAN", true, "info"}, // the first of its hour
		{SourceJournal, "kernel", "info", "wlan: SCAN COMPLETED: scanned AP count=3", false, ""},
		{SourceJournal, "kernel", "error", "Out of memory: Killed process 1 (x)", true, "error"},
		{SourceJournal, "fwupd-refresh.service", "info", "Finished fwupd-refresh.service - Refresh fwupd metadata and update motd.", false, ""},
		{SourceJournal, "fwupd-refresh.service", "error", "Failed to start fwupd-refresh.service", true, "error"},
		{SourceJournal, "node-bootstrap.service", "info", "node-bootstrap: up to date (version '1-2')", true, "info"},
		{SourceJournal, "node-bootstrap.service", "info", "node-bootstrap.service: Deactivated successfully.", true, "info"}, // steady-repeat: the first two of an hour
		{SourceJournal, "node-bootstrap.service", "info", "node-bootstrap: manager unreachable or non-2xx (http://192.0.2.1:3122)", true, "info"},
		{SourceLaunch, "llama-server", "info", "31.04.693.102 I srv  update_slots: all slots are idle", false, ""},
		{SourceLaunch, "rpc-server", "info", "[file_load] progress bytes=1 total=2 tensors=1 tensors_total=2 elapsed_ms=3", true, "info"},
		{SourceLaunch, "rpc-server", "info", "[file_load] progress bytes=2 total=2 tensors=2 tensors_total=2 elapsed_ms=4", false, ""},
		{SourceLaunch, "llama-server", "warn", "0.00.485.600 W model has unused tensor", true, "warn"},
		{SourceLaunch, "rpc-server", "info", "Accepted client connection", true, "info"},
		{SourceLaunch, "rpc-server", "info", "Client connection closed", false, ""},
		{SourceJournal, "x.service", "info", "   ", false, ""},
	}
	for i, x := range cases {
		d := e.Decide(Key{NodeID: "n1", Source: x.src, Service: x.svc}, Line{Source: x.src, Service: x.svc, Level: x.lvl, Msg: x.msg}, now.Add(time.Duration(i)*time.Millisecond), nil)
		if d.Store != x.store || (x.store && d.Level != x.level) {
			t.Errorf("%d %q: store=%v level=%q, want store=%v level=%q", i, x.msg, d.Store, d.Level, x.store, x.level)
		}
	}
	cnt := e.Counts("n1")
	if cnt["insights"].Dropped != 3 || cnt["session-churn"].Dropped != 3 || cnt["keep:auth-failure"].Kept != 2 {
		t.Errorf("counts %+v", cnt)
	}
}

func TestCountSummary(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	stored := 0
	for i := 0; i < 50; i++ {
		d := e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "soc-thermal soc-thermal: SoC at 86 C, limiting the clock"}, t0.Add(time.Duration(i)*time.Second), "tag")
		if d.Store {
			stored++
		}
	}
	if stored != 1 {
		t.Fatalf("stored %d, want 1", stored)
	}
	if got := e.Flush(t0.Add(50 * time.Second)); len(got) != 0 {
		t.Fatalf("summary before the window ended: %+v", got)
	}
	// The next line after the window closes the first window; its count
	// record waits for the writer, with the first window's tag.
	d := e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(61*time.Second), "tag2")
	got := e.Flush(t0.Add(61 * time.Second))
	if !d.Store || len(got) != 1 || got[0].Repeat != 49 || got[0].Tag != "tag" || got[0].Rule != "kernel-thermal" || got[0].Level != "warn" {
		t.Fatalf("decision %+v summaries %+v", d, got)
	}
	// Not written yet: it is offered again until Done.
	if again := e.Flush(t0.Add(62 * time.Second)); len(again) != 1 || again[0].ID != got[0].ID {
		t.Fatalf("again %+v", again)
	}
	e.Done(got)
	for i := 0; i < 5; i++ {
		e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(62*time.Second), "tag2")
	}
	if got := e.Flush(t0.Add(90 * time.Second)); len(got) != 0 {
		t.Fatalf("flush before the end: %+v", got)
	}
	got = e.Flush(t0.Add(125 * time.Second))
	if len(got) != 1 || got[0].Repeat != 5 || got[0].Tag != "tag2" {
		t.Fatalf("flush %+v", got)
	}
}

// Review F6: decisions take effect at Commit. A batch the store did not take
// is decided again the same way when it is sent again.
func TestTxNotCommittedChangesNothing(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	batch := func() (stored int, tx *Tx) {
		tx = e.Begin()
		for i := 0; i < 10; i++ {
			if tx.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(time.Duration(i)*time.Second), nil).Store {
				stored++
			}
		}
		return stored, tx
	}
	first, _ := batch() // the store answered 503: not committed
	again, tx := batch()
	if first != 1 || again != 1 {
		t.Fatalf("stored %d then %d, want the first line both times", first, again)
	}
	if c := e.Counts("n1")["kernel-thermal"]; c.Folded != 0 {
		t.Fatalf("counted before commit: %+v", c)
	}
	tx.Commit()
	if c := e.Counts("n1")["kernel-thermal"]; c.Folded != 9 {
		t.Fatalf("after commit: %+v", c)
	}
	third, _ := batch()
	if third != 0 {
		t.Fatalf("after commit the window is open: stored %d", third)
	}
}

// Review F8: a count record carries the highest level it stands for.
func TestCountLevelIsTheHighest(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "info", Msg: "wlan: wlp1 START SCAN"}, t0, nil)
	e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "error", Msg: "Block woal_cfg80211_scan in abnormal driver state"}, t0.Add(time.Second), nil)
	e.Decide(k, Line{Source: SourceJournal, Service: "kernel", Level: "info", Msg: "wlan: wlp1 START SCAN"}, t0.Add(2*time.Second), nil)
	got := e.Flush(t0.Add(2 * time.Hour))
	if len(got) != 1 || got[0].Level != LevelError || got[0].Repeat != 2 {
		t.Fatalf("%+v", got)
	}
}

// Review F5: windows are per launch; a count record has its own launch's tag.
func TestWindowsArePerLaunch(t *testing.T) {
	e := engine(t)
	t0 := time.Unix(1000, 0)
	line := Line{Source: SourceLaunch, Service: "rpc-server", Level: "info", Msg: "Accepted client connection"}
	for i := 0; i < 5; i++ {
		e.Decide(Key{NodeID: "n1", Source: SourceLaunch, Service: "rpc-server", Launch: "ln-a"}, line, t0.Add(time.Duration(i)*time.Second), "fields-a")
	}
	if d := e.Decide(Key{NodeID: "n1", Source: SourceLaunch, Service: "rpc-server", Launch: "ln-b"}, line, t0.Add(10*time.Second), "fields-b"); !d.Store {
		t.Fatal("the first line of launch b was folded into launch a's window")
	}
	got := e.Flush(t0.Add(2 * time.Minute))
	if len(got) != 1 || got[0].Tag != "fields-a" || got[0].Key.Launch != "ln-a" || got[0].Repeat != 4 {
		t.Fatalf("%+v", got)
	}
}

// Review F11: one machine's windows are bounded; the oldest is closed early
// (its record written), and other machines are not affected.
func TestWindowsPerNodeCap(t *testing.T) {
	e, err := NewEngine(Options{Rules: DefaultRules(), RepeatAllow: 1, RepeatPeriod: time.Hour, MaxPerNode: 3})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1000, 0)
	k := Key{NodeID: "n1", Source: SourceAgent, Service: "potluck-agent"}
	for i, msg := range []string{"alpha", "bravo", "charlie", "delta"} {
		e.Decide(k, Line{Source: SourceAgent, Service: "potluck-agent", Level: "info", Msg: msg}, t0.Add(time.Duration(i)*time.Second), nil)
		e.Decide(k, Line{Source: SourceAgent, Service: "potluck-agent", Level: "info", Msg: msg}, t0.Add(time.Duration(i)*time.Second), nil)
	}
	got := e.Flush(t0.Add(time.Minute))
	if len(got) != 1 || !strings.HasSuffix(got[0].Msg, ": alpha") {
		t.Fatalf("%+v", got)
	}
	e.mu.Lock()
	n := e.perNode["n1"]
	e.mu.Unlock()
	if n != 3 {
		t.Fatalf("%d windows open", n)
	}
	if d := e.Decide(Key{NodeID: "n2", Source: SourceAgent, Service: "x"}, Line{Source: SourceAgent, Service: "x", Level: "info", Msg: "alpha"}, t0, nil); !d.Store {
		t.Fatal("another machine was affected")
	}
}

// Review F3: steady-repeat never folds a failure, a state change, a line at
// notice or above, or lines about launches.
func TestSteadyRepeat(t *testing.T) {
	e := engine(t)
	t0 := time.Unix(1000, 0)
	decide := func(svc, lvl, msg string, i int) bool {
		return e.Decide(Key{NodeID: "n1", Source: SourceJournal, Service: svc}, Line{Source: SourceJournal, Service: svc, Level: lvl, Msg: msg}, t0.Add(time.Duration(i)*time.Second), nil).Store
	}
	count := func(svc, lvl, msg string) int {
		n := 0
		for i := 0; i < 10; i++ {
			if decide(svc, lvl, fmt.Sprintf(msg, i), i) {
				n++
			}
		}
		return n
	}
	if n := count("node-bootstrap.service", "info", "node-bootstrap: up to date (version '1-%d')"); n != 2 {
		t.Errorf("a timer's no-op runs: %d stored, want 2", n)
	}
	for _, c := range []struct{ svc, lvl, msg string }{
		{"node-bootstrap.service", "info", "node-bootstrap: manager unreachable (try %d)"},
		{"node-bootstrap.service", "info", "node-bootstrap: giving up after %d tries"},
		{"gpu-dynamic-clock", "info", "governor=performance launches=1 freq=223000000%d"},
		{"foo.service", "notice", "foo.service: Main process exited, code=exited, status=%d/FAILURE"},
		{"foo.service", "info", "panic: runtime error: index out of range [%d]"},
		{"potluck-launch.service", "info", "potluck-launch-ln-1-2-%d.service: Consumed 3.1s CPU time, 3.9G memory peak."},
	} {
		if n := count(c.svc, c.lvl, c.msg); n != 10 {
			t.Errorf("%q: %d of 10 stored", c.msg, n)
		}
	}
}

// Review F7: the repeat guard keeps llama's per-device load and timing lines.
func TestRepeatGuardExempt(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceLaunch, Service: "llama-server", Launch: "ln-1"}
	for i := 0; i < 40; i++ {
		msg := fmt.Sprintf("0.01.100.%03d I load_tensors: RPC%d[192.0.2.%d:50052] model buffer size = %d.00 MiB", i, i, 100+i, 500+i)
		if !e.Decide(k, Line{Source: SourceLaunch, Service: "llama-server", Level: "info", Msg: msg}, time.Unix(1000, 0), nil).Store {
			t.Fatalf("line %d folded", i)
		}
	}
}

// Review F4: agents never get a deny entry for a service that carries
// security lines; entries are trimmed.
func TestSafeDeny(t *testing.T) {
	got := SafeDeny([]string{" motd-news.service ", "ssh.service", "ssh", "sshd", "kernel", "sudo", "systemd-logind.service", "session-3.scope", "", "user@1000.service"})
	if strings.Join(got, ",") != "motd-news.service" {
		t.Fatalf("%q", got)
	}
	if r := DenyRules([]string{" motd-news.service "}); len(r) != 1 || r[0].Services[0] != "motd-news.service" {
		t.Fatalf("%+v", r)
	}
}

// Review F9: a joined record takes the highest level its lines state.
func TestJoinedLevel(t *testing.T) {
	msg := "0.01.100.000 I srv load_model: loading\n0.01.100.001 E srv load_model: failed to load\n\tdetail"
	if l, from := DecideLevel("info", msg, true); l != LevelError || from != LevelFromText {
		t.Fatalf("%s %s", l, from)
	}
	if l, _ := DecideLevel("error", "{\n  \"level\": \"info\"\n}", false); l != LevelError {
		t.Fatalf("a given error lowered: %s", l)
	}
	if l, _ := DecideLevel("", "panic: boom", true); l != LevelCritical {
		t.Fatalf("panic: %s", l)
	}
}

func TestRepeatGuard(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceAgent, Service: "foo.service"}
	stored := 0
	for i := 0; i < 100; i++ {
		d := e.Decide(k, Line{Source: SourceAgent, Service: "foo.service", Level: "info", Msg: "tick 12345 at 6789"}, time.Unix(0, int64(i)*1e8), nil)
		if d.Store {
			stored++
		}
	}
	if stored != DefaultRepeatAllow {
		t.Fatalf("stored %d, want %d", stored, DefaultRepeatAllow)
	}
	// A warning is never folded by the guard.
	d := e.Decide(k, Line{Source: SourceAgent, Service: "foo.service", Level: "warn", Msg: "tick 12345 at 6789"}, time.Unix(5, 0), nil)
	if !d.Store {
		t.Fatal("warning folded")
	}
}

func TestDenyAndOff(t *testing.T) {
	e, err := NewEngine(Options{Rules: PolicyRules([]string{"node-bootstrap.service"}, []string{"llama-idle"})})
	if err != nil {
		t.Fatal(err)
	}
	d := e.Decide(Key{NodeID: "n"}, Line{Source: SourceJournal, Service: "node-bootstrap.service", Level: "error", Msg: "giving up"}, time.Now(), nil)
	if d.Store {
		t.Error("denied service stored")
	}
	d = e.Decide(Key{NodeID: "n"}, Line{Source: SourceLaunch, Service: "llama-server", Level: "info", Msg: "I srv  update_slots: all slots are idle"}, time.Now(), nil)
	if !d.Store {
		t.Error("rule turned off still drops")
	}
	if _, err := NewEngine(Options{Rules: []Rule{{Name: "x", Action: "bogus"}}}); err == nil {
		t.Error("bad action accepted")
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{"WARN": LevelWarn, "warning": LevelWarn, "err": LevelError, "Info": LevelInfo,
		"crit": LevelCritical, "fatal": LevelCritical, "emerg": LevelEmergency, "notice": LevelNotice, "debug": LevelDebug, "alert": LevelAlert} {
		if got, ok := ParseLevel(in); !ok || got != want {
			t.Fatalf("ParseLevel(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := ParseLevel("loud"); ok {
		t.Fatal("unknown level accepted")
	}
}

func TestJoiner(t *testing.T) {
	report := []string{"{", `  "insightsVersion": "0.9.3ubuntu0.1",`, `  "systemInfo": {`, `    "hardware": {}`, "  }", "}"}
	var j Joiner
	j.Start(report[0])
	for _, l := range report[1:] {
		if !j.Join(l) {
			t.Fatalf("%q not joined", l)
		}
	}
	if j.Join("2026/12/10 10:31:58 WARN Consent file not found") || j.Len() != len(report) {
		t.Fatalf("joined past the end: %d lines", j.Len())
	}
	// llama's sampler block: tab lines join the line before.
	j.Start("31.04.693.102 I slot launch_slot_: id  0 | task 1 | sampling params:")
	if !j.Join("\ttop_k = 40, top_p = 0.950") || j.Join("31.04.693.200 I srv  update_slots: all slots are idle") {
		t.Fatal("sampler block")
	}
	// A llama line with an unclosed bracket does not swallow the next lines.
	j.Start("31.04.693.102 I slot operator(): id  0 | task 1 | cached n_tokens = 5, memory_seq_rm [5, end)")
	if j.Join("Accepted client connection") {
		t.Fatal("joined after an unclosed bracket of a text line")
	}
	// The chat-template example.
	j.Start("0.00.100.000 I srv          init: init: chat template, example_format: '<|im_start|>system")
	for _, l := range []string{"You are a helpful assistant<|im_end|>", "<|im_start|>user", "Hello<|im_end|>", "'"} {
		if !j.Join(l) {
			t.Fatalf("example line %q not joined", l)
		}
	}
	if j.Join("Accepted client connection") {
		t.Fatal("joined after the example ended")
	}
	// A Go trace.
	j.Start("goroutine 1 [running]:")
	if !j.Join("main.main()") || !j.Join("\t/src/main.go:10 +0x1") {
		t.Fatal("go trace")
	}
}

func TestUnitsAndGlobs(t *testing.T) {
	for in, want := range map[string]string{"docker-3f2a9c0b1d4e5f60.scope": "docker-N.scope", "app-gnome-firefox-4242.scope": "app-gnome-firefox-N.scope", "session-841.scope": "session.scope", "potluck-launch-ln-1796887442564-203-40.service": "potluck-launch.service",
		`tmp-syscheck\x2dmountpoint\x2d936391894.mount`: `tmp-syscheck\x2dmountpoint\x2dN.mount`, "ssh.service": "ssh.service", "user@1000.service": "user@1000.service"} {
		if got := NormalizeUnit(in); got != want {
			t.Errorf("NormalizeUnit(%q) = %q, want %q", in, got, want)
		}
	}
	for _, c := range []struct {
		p, s string
		ok   bool
	}{{"user-*.slice", "user-1000.slice", true}, {"user-*.slice", "user-1000.service", false}, {"user@*", "user@1000.service", true},
		{"tmp-*.mount", `tmp-syscheck\x2dN.mount`, true}, {"a*b*c", "abc", true}, {"a*b*c", "ac", false}, {"x", "x", true}, {"x", "xy", false}} {
		if globMatch(c.p, c.s) != c.ok {
			t.Errorf("globMatch(%q, %q) != %v", c.p, c.s, c.ok)
		}
	}
	e, _ := NewEngine(Options{Rules: DefaultRules()})
	for _, c := range []struct{ service, level, msg string }{
		{"user-1000.slice", "info", "Created slice user-1000.slice - User Slice of UID 1000."},
		{"dbus.service", "info", "Started dbus.service - D-Bus User Message Bus."},
		{"user@1000.service", "warn", "/usr/lib/systemd/user/spice-vdagent.service:13: Unknown key 'StandardError' in section [Install], ignoring."},
		{"systemd-exit.service", "info", "Finished systemd-exit.service - Exit the Session."},
		{"run-user-1000.mount", "info", "run-user-1000.mount: Deactivated successfully."},
	} {
		if d := e.Decide(Key{NodeID: "n", Source: SourceJournal, Service: c.service}, Line{Source: SourceJournal, Service: c.service, Level: c.level, Msg: c.msg}, time.Now(), nil); d.Store {
			t.Errorf("kept %q", c.msg)
		}
	}
}

func TestReplayLeftovers(t *testing.T) {
	e, _ := NewEngine(Options{Rules: DefaultRules()})
	for _, c := range []struct{ service, msg string }{
		{"init.scope", "user-1000.slice: Consumed 1.234s CPU time over 5.678s wall clock time, 12.7M memory peak."},
		{"fwupd-refresh.service", "Updating lvfs"},
	} {
		if d := e.Decide(Key{NodeID: "n", Source: SourceJournal, Service: c.service}, Line{Source: SourceJournal, Service: c.service, Level: "info", Msg: c.msg}, time.Now(), nil); d.Store {
			t.Errorf("kept %q", c.msg)
		}
	}
}

// Re-check R1: a window the flusher closes while a transaction holds a copy
// of it is not counted twice; the transaction's own lines get their record.
func TestCommitAfterFlushCountsOnce(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	l := Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
	t0 := time.Unix(1000, 0)
	for i := 0; i < 5; i++ { // 1 stored, 4 folded
		e.Decide(k, l, t0.Add(time.Duration(i)*time.Second), nil)
	}
	tx := e.Begin()
	tx.Decide(k, l, t0.Add(50*time.Second), nil)
	tx.Decide(k, l, t0.Add(51*time.Second), nil)
	first := e.Flush(t0.Add(70 * time.Second)) // closes the window: 4 folded
	e.Done(first)
	tx.Commit()
	rest := e.Flush(t0.Add(3 * time.Minute))
	total := 0
	for _, s := range append(first, rest...) {
		total += s.Repeat
	}
	if total != 6 || len(first) != 1 || first[0].Repeat != 4 {
		t.Fatalf("first %+v rest %+v: %d folded lines recorded, want 6", first, rest, total)
	}
	if !rest[0].At.Equal(t0.Add(51 * time.Second)) { // min(window end, the last line)
		t.Fatalf("stamp %v", rest[0].At)
	}
}

// Re-check R1: a transaction that closes the window the flusher already
// closed records only its own lines.
func TestTxCloseAfterFlushCountsOnce(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	l := Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
	t0 := time.Unix(1000, 0)
	for i := 0; i < 5; i++ {
		e.Decide(k, l, t0.Add(time.Duration(i)*time.Second), nil)
	}
	tx := e.Begin()
	tx.Decide(k, l, t0.Add(10*time.Second), nil) // folded into the copy: 5
	tx.Decide(k, l, t0.Add(65*time.Second), nil) // closes the copy, opens a new one
	first := e.Flush(t0.Add(62 * time.Second))
	e.Done(first)
	tx.Commit()
	rest := e.Flush(t0.Add(3 * time.Minute))
	total := 0
	for _, s := range append(first, rest...) {
		total += s.Repeat
	}
	if total != 5 {
		t.Fatalf("first %+v rest %+v: %d, want 5", first, rest, total)
	}
}

// Re-check R2: a transaction begun before a settings change commits into
// the new engine.
func TestCommitAfterAdopt(t *testing.T) {
	old := engine(t)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "kernel"}
	l := Line{Source: SourceJournal, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
	t0 := time.Unix(1000, 0)
	tx := old.Begin()
	for i := 0; i < 5; i++ {
		tx.Decide(k, l, t0.Add(time.Duration(i)*time.Second), nil)
	}
	e := engine(t)
	e.Adopt(old)
	tx.Commit()
	if c := e.Counts("n1")["kernel-thermal"]; c.Folded != 4 {
		t.Fatalf("counts %+v", c)
	}
	if got := e.Flush(t0.Add(2 * time.Minute)); len(got) != 1 || got[0].Repeat != 4 {
		t.Fatalf("%+v", got)
	}
}

// Re-check R3: a window closed early is stamped when it was closed.
func TestEvictedWindowStamp(t *testing.T) {
	e, err := NewEngine(Options{Rules: DefaultRules(), RepeatAllow: 1, RepeatPeriod: time.Hour, MaxPerNode: 1})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1000, 0)
	k := Key{NodeID: "n1", Source: SourceAgent, Service: "potluck-agent"}
	for _, msg := range []string{"alpha", "alpha"} {
		e.Decide(k, Line{Source: SourceAgent, Service: "potluck-agent", Level: "info", Msg: msg}, t0, nil)
	}
	e.Decide(k, Line{Source: SourceAgent, Service: "potluck-agent", Level: "info", Msg: "bravo"}, t0.Add(time.Minute), nil)
	got := e.Flush(t0.Add(time.Minute))
	if len(got) != 1 || !got[0].At.Equal(t0.Add(time.Minute)) {
		t.Fatalf("%+v", got)
	}
}

func sshEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine(Options{Rules: PolicyRules(nil, nil), SudoUsers: DefaultSudoUsers})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func sshLine(e *Engine, node, msg string, at time.Time) Decision {
	return e.Decide(Key{NodeID: node, Source: SourceJournal, Service: "ssh.service"}, Line{Source: SourceJournal, Service: "ssh.service", Level: "info", Msg: msg}, at, nil)
}

func login(user, addr, fp string, port int) string {
	return fmt.Sprintf("Accepted publickey for %s from %s port %d ssh2: ED25519 %s", user, addr, port, fp)
}

// A key login is kept the first time its (user, address, fingerprint) is
// seen on a machine; the same login again folds into one record an hour.
func TestSSHLoginFirstThenCounted(t *testing.T) {
	e := sshEngine(t)
	t0 := time.Unix(1000, 0)
	stored := 0
	for i := 0; i < 120; i++ { // one a minute for two hours
		d := sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 40000+i), t0.Add(time.Duration(i)*time.Minute))
		if d.Store {
			stored++
			if d.Level != LevelNotice || d.Rule != "ssh-login" {
				t.Fatalf("first sighting %+v", d)
			}
		}
	}
	if stored != 1 {
		t.Fatalf("stored %d, want the first only", stored)
	}
	got := e.Flush(t0.Add(3 * time.Hour))
	total := 0
	for _, s := range got {
		if s.Rule != "ssh-login" || !strings.Contains(s.Msg, "for ops from 192.0.2.1") {
			t.Fatalf("%+v", s)
		}
		total += s.Repeat
	}
	if total != 119 || len(got) < 2 || len(got) > 3 {
		t.Fatalf("%d records for %d folded logins, want one an hour: %+v", len(got), total, got)
	}
}

// Each part of the tuple, and each machine, is its own identity.
func TestSSHLoginTuples(t *testing.T) {
	e := sshEngine(t)
	t0 := time.Unix(1000, 0)
	sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 1), t0)
	for i, c := range []struct{ node, user, addr, fp string }{
		{"n1", "deploy", "192.0.2.1", "SHA256:aaa"}, // another user
		{"n1", "ops", "192.0.2.9", "SHA256:aaa"},    // another address
		{"n1", "ops", "192.0.2.10", "SHA256:aaa"},   // an address that starts the same
		{"n1", "ops", "192.0.2.1", "SHA256:bbb"},    // another key
		{"n2", "ops", "192.0.2.1", "SHA256:aaa"},    // another machine
	} {
		if d := sshLine(e, c.node, login(c.user, c.addr, c.fp, 2), t0.Add(time.Duration(i+1)*time.Second)); !d.Store || d.Level != LevelNotice {
			t.Errorf("%+v: %+v", c, d)
		}
	}
	if d := sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 3), t0.Add(time.Minute)); d.Store {
		t.Errorf("a repeat was kept: %+v", d)
	}
}

// Seen is rolling: an identity quiet for 7 days is kept again; one that
// keeps logging in stays counted.
func TestSSHLoginRememberIsRolling(t *testing.T) {
	e := sshEngine(t)
	t0 := time.Unix(1000, 0)
	day := 24 * time.Hour
	sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 1), t0)
	for i := 1; i <= 10; i++ { // once a day for 10 days: never 7 days quiet
		if d := sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 1), t0.Add(time.Duration(i)*day)); d.Store {
			t.Fatalf("day %d kept", i)
		}
	}
	if d := sshLine(e, "n1", login("ops", "192.0.2.1", "SHA256:aaa", 1), t0.Add(17*day+time.Minute)); !d.Store {
		t.Fatal("not kept after 7 quiet days")
	}
	// Flush forgets identities past their 7 days.
	sshLine(e, "n1", login("old", "192.0.2.1", "SHA256:aaa", 1), t0)
	e.Flush(t0.Add(30 * day))
	if d := sshLine(e, "n1", login("old", "192.0.2.1", "SHA256:aaa", 1), t0.Add(30*day)); !d.Store {
		t.Fatal("forgotten identity not kept")
	}
}

// root's logins, password logins and failed logins are always kept, each.
func TestSSHLoginAlwaysKept(t *testing.T) {
	e := sshEngine(t)
	t0 := time.Unix(1000, 0)
	for _, c := range []struct{ msg, rule, level string }{
		{login("root", "192.0.2.1", "SHA256:aaa", 1), "ssh-root-login", LevelNotice},
		{"Accepted password for ops from 192.0.2.1 port 1 ssh2", "ssh-login-other", LevelNotice},
		{"Accepted keyboard-interactive/pam for ops from 192.0.2.1 port 1 ssh2", "ssh-login-other", LevelNotice},
		{"Failed publickey for ops from 192.0.2.1 port 1 ssh2: ED25519 SHA256:aaa", "", LevelWarn},
		{"Failed password for root from 192.0.2.1 port 1 ssh2", "", LevelWarn},
		{"Invalid user test from 192.0.2.1 port 1", "", LevelWarn},
	} {
		for i := 0; i < 5; i++ {
			d := sshLine(e, "n1", c.msg, t0.Add(time.Duration(i)*time.Second))
			if !d.Store || d.Rule != c.rule || d.Level != c.level {
				t.Fatalf("%q, time %d: %+v", c.msg, i, d)
			}
		}
	}
	if k := e.Counts("n1")["keep:auth-failure"].Kept; k != 15 {
		t.Fatalf("auth failures kept %d", k)
	}
}

// A transaction not committed remembers nothing; one machine's identities
// are bounded.
func TestSSHLoginTxAndCap(t *testing.T) {
	e, err := NewEngine(Options{Rules: PolicyRules(nil, nil), MaxSeenPerNode: 2})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1000, 0)
	k := Key{NodeID: "n1", Source: SourceJournal, Service: "ssh.service"}
	l := func(u string) Line {
		return Line{Source: SourceJournal, Service: "ssh.service", Level: "info", Msg: login(u, "192.0.2.1", "SHA256:aaa", 1)}
	}
	tx := e.Begin()
	tx.Decide(k, l("a"), t0, nil)
	if d := e.Begin().Decide(k, l("a"), t0, nil); !d.Store {
		t.Fatal("seen before commit")
	}
	tx.Commit()
	if d := e.Decide(k, l("a"), t0.Add(time.Second), nil); d.Store {
		t.Fatal("not seen after commit")
	}
	e.Decide(k, l("b"), t0.Add(2*time.Second), nil)
	e.Decide(k, l("c"), t0.Add(3*time.Second), nil) // forgets a, the least recently seen
	if d := e.Decide(k, l("a"), t0.Add(4*time.Second), nil); !d.Store {
		t.Fatal("cap not applied")
	}
}
