package logship

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agent/launch"
)

// The 0.1.13 readers on real input, offline (no live machine is touched):
//
//	LOGSHIP_REPLAY_JOURNAL=journal.json   a capture of `journalctl -o json
//	    --output-fields=MESSAGE,PRIORITY,_SYSTEMD_UNIT,_SYSTEMD_USER_UNIT,UNIT,
//	    USER_UNIT,SYSLOG_IDENTIFIER,_PID,_TRANSPORT,_BOOT_ID,
//	    __MONOTONIC_TIMESTAMP,__REALTIME_TIMESTAMP`
//	LOGSHIP_REPLAY_LAUNCH=export.jsonl    the log store's export of launch
//	    lines (source, launch_id, _time, _msg): each launch's output is
//	    written back to a launch log and read by the launch reader
//
// Each logs what went in, what was shipped, how many records were joined
// and the largest ones.

func replayRig(t *testing.T) *rig {
	r := newRig(t, 256<<20)
	obj := testObj(1)
	obj.Limits.MaxBatchBytes = 1 << 20
	obj.Limits.MaxLineBytes = 8 << 10
	obj.Limits.MaxBytesPerS = 1 << 40
	r.register(obj)
	return r
}

// settle waits until the shipped lines stop growing.
func settle(r *rig) []map[string]any {
	last := -1
	for {
		time.Sleep(500 * time.Millisecond)
		n := len(r.sink.msgs(nil))
		if n == last {
			return r.sink.msgs(nil)
		}
		last = n
	}
}

func joinReport(t *testing.T, in int, out []map[string]any) {
	t.Helper()
	joined, joinedLines, maxLines := 0, 0, 0
	type ex struct {
		n   int
		msg string
		lvl string
	}
	var exs []ex
	for _, m := range out {
		s, _ := m["lines"].(string)
		if s == "" {
			continue
		}
		var n int
		json.Unmarshal([]byte(s), &n)
		joined++
		joinedLines += n
		maxLines = max(maxLines, n)
		lvl, _ := m["level"].(string)
		exs = append(exs, ex{n, msgOf(m), lvl})
	}
	t.Logf("%d entries in, %d records shipped, %d of them joined from %d lines (largest %d lines)", in, len(out), joined, joinedLines, maxLines)
	sort.Slice(exs, func(i, j int) bool { return exs[i].n > exs[j].n })
	seen := map[string]bool{}
	shown := 0
	for _, e := range exs {
		head := e.msg
		if i := strings.IndexByte(head, '\n'); i >= 0 {
			head = head[:i]
		}
		if len(head) > 90 {
			head = head[:90]
		}
		if seen[head] || shown >= 12 {
			continue
		}
		seen[head] = true
		shown++
		t.Logf("  %4d lines, level %-6s first line %q", e.n, e.lvl, head)
	}
}

func TestReplayJournal(t *testing.T) {
	file := os.Getenv("LOGSHIP_REPLAY_JOURNAL")
	if file == "" {
		t.Skip("LOGSHIP_REPLAY_JOURNAL not set")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// The boot of the newest entry is "this boot"; its last stamp is "now".
	var boot string
	var mono int64
	in := 0
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e struct {
			Boot string `json:"_BOOT_ID"`
			Mono string `json:"__MONOTONIC_TIMESTAMP"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			in++
			boot = e.Boot
			json.Unmarshal([]byte(e.Mono), &mono)
		}
	}
	r := replayRig(t)
	j := &Journal{Ship: r.ship, BootID: boot, MaxRead: 64 << 10, Retry: time.Hour, Check: 10 * time.Millisecond,
		Start: func(ctx context.Context, dir string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(string(raw))), nil
		},
		Monotonic: func() (time.Duration, error) { return time.Duration(mono+1e6) * time.Microsecond, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); j.Run(ctx) }()
	out := settle(r)
	cancel()
	wg.Wait()
	joinReport(t, in, out)
}

func TestReplayLaunch(t *testing.T) {
	file := os.Getenv("LOGSHIP_REPLAY_LAUNCH")
	if file == "" {
		t.Skip("LOGSHIP_REPLAY_LAUNCH not set")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	type line struct {
		at  string
		msg string
	}
	byLaunch := map[string][]line{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	in := 0
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil || m["source"] != "launch" {
			continue
		}
		lid, _ := m["launch_id"].(string)
		at, _ := m["_time"].(string)
		msg, _ := m["_msg"].(string)
		if lid == "" {
			continue
		}
		byLaunch[lid] = append(byLaunch[lid], line{at, msg})
		in++
	}
	dir := t.TempDir()
	ids := make([]string, 0, len(byLaunch))
	for id, ls := range byLaunch {
		sort.SliceStable(ls, func(i, j int) bool { return ls[i].at < ls[j].at })
		ids = append(ids, id)
	}
	sort.Strings(ids)

	r := replayRig(t)
	empty := &launch.LogFile{Path: filepath.Join(dir, "none.log")}
	os.WriteFile(empty.Path, nil, 0o644)
	cur := &current{}
	cur.set("ln-none", empty)
	tail := &LaunchTail{Ship: r.ship, Current: cur.get, Every: 5 * time.Millisecond}
	tail.Begin()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { tail.Run(ctx); close(done) }()
	for _, id := range ids {
		var b strings.Builder
		for _, l := range byLaunch[id] {
			b.WriteString(l.msg)
			b.WriteByte('\n')
		}
		lf := &launch.LogFile{Path: filepath.Join(dir, id+".log")}
		os.WriteFile(lf.Path, []byte(b.String()), 0o644)
		cur.set(id, lf)
		settle(r) // this launch read to its end before the next one starts
	}
	out := settle(r)
	cancel()
	<-done
	t.Logf("%d launches", len(ids))
	joinReport(t, in, out)
}
