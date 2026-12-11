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

// srcTest is a source of the engine tests' own rules (testRules): the
// engine is generic, the built-in rules are about launches only.
const srcTest = "test"

// testRules are the built-in rules plus count rules the engine tests use:
// "count-test" folds "limiting the clock" (to warn) into one record a
// minute, "count-hour" folds two scan lines (to error) into one an hour.
func testRules() []Rule {
	return append(PolicyRules(nil),
		Rule{Name: "count-test", Action: ActionCount, Sources: []string{srcTest}, MaxLevel: LevelWarn, Match: []string{"limiting the clock"}},
		Rule{Name: "count-hour", Action: ActionCount, Sources: []string{srcTest}, MaxLevel: LevelError, Period: time.Hour, Match: []string{"START SCAN", "abnormal driver state"}})
}

func engine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine(Options{Rules: testRules(), RepeatAllow: DefaultRepeatAllow, RepeatPeriod: DefaultRepeatPeriod})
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
		{SourceLaunch, "llama-server", "info", "31.04.693.102 I srv  update_slots: all slots are idle", false, ""},
		{SourceChild, "llama-server", "info", "31.04.693.102 I srv  update_slots: all slots are idle", false, ""},
		{SourceLaunch, "rpc-server", "info", "[file_load] progress bytes=1 total=2 tensors=1 tensors_total=2 elapsed_ms=3", true, "info"},
		{SourceLaunch, "rpc-server", "info", "[file_load] progress bytes=2 total=2 tensors=2 tensors_total=2 elapsed_ms=4", false, ""},
		{SourceLaunch, "llama-server", "warn", "0.00.485.600 W model has unused tensor", true, "warn"},
		{SourceLaunch, "rpc-server", "info", "Accepted client connection", true, "info"},
		{SourceLaunch, "rpc-server", "info", "Client connection closed", false, ""},
		{SourceLaunch, "rpc-server", "warn", "!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!", false, ""},
		{SourceLaunch, "llama-server", "info", "   ", false, ""},
		// Nothing else is Potluck's to drop: an agent line of any kind is kept.
		{SourceAgent, "potluck-agent", "info", "registered", true, "info"},
		{SourceAgent, "potluck-agent", "info", "Accepted publickey for admin from 192.0.2.1 port 1 ssh2", true, "info"},
	}
	for i, x := range cases {
		d := e.Decide(Key{NodeID: "n1", Source: x.src, Service: x.svc}, Line{Source: x.src, Service: x.svc, Level: x.lvl, Msg: x.msg}, now.Add(time.Duration(i)*time.Millisecond), nil)
		if d.Store != x.store || (x.store && d.Level != x.level) {
			t.Errorf("%d %q: store=%v level=%q, want store=%v level=%q", i, x.msg, d.Store, d.Level, x.store, x.level)
		}
	}
	cnt := e.Counts("n1")
	if cnt["llama-idle"].Dropped != 2 || cnt["rpc-banner"].Dropped != 1 || cnt["empty"].Dropped != 1 {
		t.Errorf("counts %+v", cnt)
	}
}

// The built-in rules are Potluck's own: no rule about a machine's system
// log is left.
func TestRuleNamesAreLaunchOnly(t *testing.T) {
	want := "llama-idle,llama-progress,rpc-conn,rpc-banner,empty,repeat-guard"
	if got := strings.Join(RuleNames(), ","); got != want {
		t.Fatalf("RuleNames %s, want %s", got, want)
	}
}

func TestCountSummary(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	stored := 0
	for i := 0; i < 50; i++ {
		d := e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "soc-thermal soc-thermal: SoC at 86 C, limiting the clock"}, t0.Add(time.Duration(i)*time.Second), "tag")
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
	d := e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(61*time.Second), "tag2")
	got := e.Flush(t0.Add(61 * time.Second))
	if !d.Store || len(got) != 1 || got[0].Repeat != 49 || got[0].Tag != "tag" || got[0].Rule != "count-test" || got[0].Level != "warn" {
		t.Fatalf("decision %+v summaries %+v", d, got)
	}
	// Not written yet: it is offered again until Done.
	if again := e.Flush(t0.Add(62 * time.Second)); len(again) != 1 || again[0].ID != got[0].ID {
		t.Fatalf("again %+v", again)
	}
	e.Done(got)
	for i := 0; i < 5; i++ {
		e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(62*time.Second), "tag2")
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
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	batch := func() (stored int, tx *Tx) {
		tx = e.Begin()
		for i := 0; i < 10; i++ {
			if tx.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}, t0.Add(time.Duration(i)*time.Second), nil).Store {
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
	if c := e.Counts("n1")["count-test"]; c.Folded != 0 {
		t.Fatalf("counted before commit: %+v", c)
	}
	tx.Commit()
	if c := e.Counts("n1")["count-test"]; c.Folded != 9 {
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
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	t0 := time.Unix(1000, 0)
	e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "info", Msg: "scan: START SCAN"}, t0, nil)
	e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "error", Msg: "Block woal_cfg80211_scan in abnormal driver state"}, t0.Add(time.Second), nil)
	e.Decide(k, Line{Source: srcTest, Service: "kernel", Level: "info", Msg: "scan: START SCAN"}, t0.Add(2*time.Second), nil)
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

func TestRulesOff(t *testing.T) {
	e, err := NewEngine(Options{Rules: PolicyRules([]string{"llama-idle"})})
	if err != nil {
		t.Fatal(err)
	}
	d := e.Decide(Key{NodeID: "n"}, Line{Source: SourceLaunch, Service: "llama-server", Level: "info", Msg: "I srv  update_slots: all slots are idle"}, time.Now(), nil)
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

// Re-check R1: a window the flusher closes while a transaction holds a copy
// of it is not counted twice; the transaction's own lines get their record.
func TestCommitAfterFlushCountsOnce(t *testing.T) {
	e := engine(t)
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	l := Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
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
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	l := Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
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
	k := Key{NodeID: "n1", Source: srcTest, Service: "kernel"}
	l := Line{Source: srcTest, Service: "kernel", Level: "warn", Msg: "limiting the clock"}
	t0 := time.Unix(1000, 0)
	tx := old.Begin()
	for i := 0; i < 5; i++ {
		tx.Decide(k, l, t0.Add(time.Duration(i)*time.Second), nil)
	}
	e := engine(t)
	e.Adopt(old)
	tx.Commit()
	if c := e.Counts("n1")["count-test"]; c.Folded != 4 {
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
