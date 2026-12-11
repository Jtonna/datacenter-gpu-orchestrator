package logrelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
)

// TestReplay puts an export of live node lines (JSON lines of the store's
// query API, oldest first, with node_id, node_name, source, launch_id,
// profile) through the logging standard into a scratch store, at their own
// times: the test on a copy of live. It runs only when LOGRELAY_REPLAY
// names the export and LOGRELAY_REPLAY_STORE the scratch store's intake
// (http://host:port/logs/insert/jsonline).
//
//	LOGRELAY_REPLAY=export.jsonl LOGRELAY_REPLAY_STORE=http://127.0.0.1:19428/logs/insert/jsonline go test ./internal/logrelay -run TestReplay -v
func TestReplay(t *testing.T) {
	file, store := os.Getenv("LOGRELAY_REPLAY"), os.Getenv("LOGRELAY_REPLAY_STORE")
	if file == "" || store == "" {
		t.Skip("LOGRELAY_REPLAY and LOGRELAY_REPLAY_STORE not set")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	type line struct {
		at   time.Time
		node string
		name string
		src  string
		lid  string
		prof string
		body []byte
	}
	var lines []line
	workers := map[string]bool{} // launches of rpc-server
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		str := func(k string) string { s, _ := m[k].(string); return s }
		at, err := time.Parse(time.RFC3339Nano, str("_time"))
		if err != nil {
			continue
		}
		l := line{at: at, node: str("node_id"), name: str("node_name"), src: str("source"), lid: str("launch_id"), prof: str("profile")}
		if l.src == "launch" && strings.Contains(str("_msg"), "Starting RPC server") {
			workers[l.lid] = true
		}
		// The line as a sender wrote it: no trusted field, no store field.
		keep := map[string]any{}
		for _, k := range []string{"_time", "_msg", "level", "unit", "stream", "truncated", "time_source"} {
			if v, ok := m[k]; ok && v != "" {
				keep[k] = v
			}
		}
		l.body, _ = json.Marshal(keep)
		lines = append(lines, l)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].at.Before(lines[j].at) })
	if len(lines) == 0 {
		t.Fatal("no lines in the export")
	}

	clock := lines[0].at
	r, err := New(Options{StoreURL: strings.TrimSuffix(store, "/insert/jsonline"), Config: config.DefaultLogs, Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	r.insert = store
	post := func(fields []Field, body []byte) {
		req, _ := http.NewRequest(http.MethodPost, store+"?"+storeQuery(fields), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/stream+json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("store answered %d", resp.StatusCode)
		}
	}

	out := 0
	for i := 0; i < len(lines); {
		// One batch: lines of one node, source and launch within 2 s, as an agent pushes them.
		first := lines[i]
		var body bytes.Buffer
		j := i
		for ; j < len(lines) && j-i < 500; j++ {
			l := lines[j]
			if l.node != first.node || l.src != first.src || l.lid != first.lid || l.at.Sub(first.at) > 2*time.Second {
				break
			}
			body.Write(l.body)
			body.WriteByte('\n')
		}
		last := lines[j-1]
		i = j
		clock = last.at
		src := first.src
		b := batch{nodeID: first.node, source: src}
		role := logschema.RoleIdle
		switch src {
		case "host": // Potluck's own child before the standard: now source child
			src, b.source, b.launchRole, role = agentproto.LogSourceChild, agentproto.LogSourceLaunch, logschema.RoleHost, logschema.RoleHost
		case agentproto.LogSourceLaunch:
			b.launchRole, role = logschema.RoleHost, logschema.RoleHost
			if workers[first.lid] {
				b.launchRole, role = logschema.RoleWorker, logschema.RoleWorker
			}
		}
		fields := []Field{{FieldHost, first.name}, {FieldNodeID, first.node}, {FieldNodeName, first.name}, {FieldSource, src}, {FieldRole, role}}
		if first.lid != "" {
			fields = append(fields, Field{FieldLaunchID, first.lid})
		}
		if first.prof != "" {
			fields = append(fields, Field{FieldProfile, first.prof})
		}
		b.fields = fields
		b.launchID = first.lid
		got, kept, tx := r.normalize(body.Bytes(), b)
		out += kept
		if kept > 0 {
			post(fields, got)
		}
		tx.Commit()
	}
	clock = clock.Add(2 * time.Hour)
	r.flushRules(context.Background())

	totals := map[string]logschema.RuleCounts{}
	for _, n := range nodeIDs(lines, func(l line) string { return l.node }) {
		for rule, c := range r.RuleCounts(n) {
			s := totals[rule]
			s.Dropped += c.Dropped
			s.Sampled += c.Sampled
			s.Folded += c.Folded
			s.Kept += c.Kept
			totals[rule] = s
		}
	}
	names := make([]string, 0, len(totals))
	for k := range totals {
		names = append(names, k)
	}
	sort.Strings(names)
	t.Logf("%d lines in, %d records out (before the flush of open windows), %s to %s", len(lines), out, lines[0].at.Format(time.RFC3339), clock.Add(-2*time.Hour).Format(time.RFC3339))
	for _, k := range names {
		c := totals[k]
		t.Logf("rule %-22s dropped %8d sampled %8d folded %8d kept %6d", k, c.Dropped, c.Sampled, c.Folded, c.Kept)
	}
}

func nodeIDs[T any](ls []T, id func(T) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range ls {
		if k := id(l); !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}
