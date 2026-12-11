package obsrec

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/usage"
)

// store is a fake log store intake that keeps every line it gets.
type store struct {
	mu    sync.Mutex
	lines []map[string]any
	query []string
	fail  bool
}

func (s *store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	s.query = append(s.query, r.URL.RawQuery)
	sc := bufio.NewScanner(r.Body)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
			s.lines = append(s.lines, m)
		}
	}
	io.Copy(io.Discard, r.Body)
}

func (s *store) got() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.lines...)
}

func TestWriterSendsAndKeepsOnFailure(t *testing.T) {
	st := &store{fail: true}
	srv := httptest.NewServer(st)
	defer srv.Close()
	w := New(Options{URL: func() string { return srv.URL + "/insert/jsonline?_stream_fields=source,node_id" }})
	w.Add(map[string]any{"source": "event", "node_id": "n1", "_msg": "hello"})
	if ok := w.sendOnce(context.Background()); ok {
		t.Fatal("a failed post must report failure")
	}
	if f := w.Figures(); f.Queued != 1 || f.Failed != 1 || f.LastError == "" {
		t.Fatalf("the record must stay queued after a failed post: %+v", f)
	}
	st.mu.Lock()
	st.fail = false
	st.mu.Unlock()
	if !w.sendOnce(context.Background()) {
		t.Fatal("second post should succeed")
	}
	got := st.got()
	if len(got) != 1 || got[0]["_msg"] != "hello" || got[0]["_time"] == nil {
		t.Fatalf("got %v", got)
	}
	if f := w.Figures(); f.Queued != 0 || f.Sent != 1 {
		t.Fatalf("figures %+v", f)
	}
}

func TestWriterOffDropsWithoutWork(t *testing.T) {
	w := New(Options{URL: func() string { return "" }})
	w.Add(map[string]any{"source": "event"})
	if f := w.Figures(); f.Queued != 0 {
		t.Fatalf("an off writer must not queue: %+v", f)
	}
	var nilW *Writer
	nilW.Add(map[string]any{"source": "event"}) // no panic
}

func TestWriterBoundDropsOldest(t *testing.T) {
	w := New(Options{URL: func() string { return "http://x" }, MaxBytes: 300})
	for i := range 20 {
		w.Add(map[string]any{"source": "stats", "i": i, "pad": strings.Repeat("x", 40)})
	}
	f := w.Figures()
	if f.Dropped == 0 || f.Queued == 0 || f.Queued >= 20 {
		t.Fatalf("bound not kept: %+v", f)
	}
	var last map[string]any
	json.Unmarshal(w.q[len(w.q)-1], &last)
	if last["i"].(float64) != 19 {
		t.Fatalf("the newest record must be kept, got %v", last["i"])
	}
}

func TestEventRecordCarriesTraceIDs(t *testing.T) {
	e := history.Event{Ts: 1796918533432, Seq: 7, Type: history.TLoadStarted, Severity: "info", Profile: "qwen4-35b",
		Nodes: []string{"desktop-llm", "ps5-a"}, SessionID: "ld-1-56", InstanceKey: "in-1796918533432-56", Summary: "Loading.",
		Data: map[string]any{"cause_request_id": int64(1796918533000001), "request_ids": []int64{1796918533000001, 2},
			"bytes_total": float64(10), "host_choice": map[string]any{"host": "desktop-llm"}}}
	idOf := func(n string) (string, bool) {
		if n == "desktop-llm" {
			return "b4:2e:99:34:4d:d0", true
		}
		return "", false
	}
	rec := EventRecord(e, Local{ID: "omen-runner", Name: "omen-runner"}, idOf)
	want := map[string]any{"source": "event", "node_id": "omen-runner", "type": "loadStarted", "instance_key": "in-1796918533432-56",
		"session_id": "ld-1-56", "profile": "qwen4-35b", "nodes": "desktop-llm,ps5-a", "node_ids": "b4:2e:99:34:4d:d0", // ps5-a is not known: left out
		"cause_request_id": "1796918533000001", "_msg": "Loading.", "data.bytes_total": float64(10)}
	for k, v := range want {
		if rec[k] != v {
			t.Errorf("%s = %v, want %v", k, rec[k], v)
		}
	}
	if s, _ := rec["data.host_choice"].(string); !strings.Contains(s, `"host":"desktop-llm"`) {
		t.Errorf("nested data must be a JSON string, got %v", rec["data.host_choice"])
	}
	if rec["_time"] != "2026-12-10T16:02:13.432Z" {
		t.Errorf("_time = %v", rec["_time"])
	}
}

func TestRequestRecordHasNoTextAndLinksInstance(t *testing.T) {
	in, out := 120, 40
	tps := 31.234
	r := usage.Request{ID: 1796918533000001, Status: "done", Kind: "v1", Path: "/v1/chat/completions", Profile: "qwen4-35b",
		QueuedAt: 1000, StartedAt: 1500, FirstTokenAt: 2300, EndedAt: 5000, WaitMS: 500, DurationMS: 3500,
		TokensIn: &in, TokensOut: &out, DecodeTPS: &tps, SchedID: 9, Instance: 56, InstanceKey: "in-1-56", Session: "ld-2-56",
		HostNode: "b4:2e", Nodes: []usage.Node{{ID: "b4:2e", Name: "desktop-llm", Role: "host", Share: 0.25}, {ID: "50:b0", Name: "ps5-c", Role: "helper", Share: 0.75}},
		Message: "secret prompt words"}
	rec := RequestRecord(r, Local{ID: "omen-runner", Name: "omen-runner"})
	for k, v := range map[string]any{"request_id": "1796918533000001", "instance_key": "in-1-56", "session_id": "ld-2-56",
		"node_id": "b4:2e", "node_name": "desktop-llm", "ttft_ms": int64(800), "tokens_in": 120, "decode_tps": 31.23,
		"node_ids": "b4:2e,50:b0", "status": "done"} {
		if rec[k] != v {
			t.Errorf("%s = %v (%T), want %v", k, rec[k], rec[k], v)
		}
	}
	b, _ := json.Marshal(rec)
	if strings.Contains(string(b), "secret") {
		t.Errorf("the record must not carry the row's message text: %s", b)
	}
}

func f64(v float64) *float64 { return &v }

func statsJSON(temp, clock float64) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"stats_version": 1, "sources": map[string]any{"node": map[string]any{"status": "ok", "age_ms": 700}},
		"temps": []map[string]any{{"id": "k/temp1", "label": "Tctl", "chip_name": "k10temp", "celsius": temp - 1},
			{"id": "f/temp1", "label": "MainSoC", "chip_name": "ps5_fan", "celsius": temp + 1}},
		"fans": []map[string]any{{"id": "platform_ps5_fan/pwm1", "duty_percent": 16.5}},
		"gpus": []map[string]any{{"id": "pci:0000:20:00.0", "vendor": "amd", "kind": "integrated", "mem_total_bytes": 1, "mem_used_bytes": 0,
			"mem_source": "drm_vram_gtt", "temp_c": temp, "clock_mhz": clock, "util_percent": 50}}})
	return b
}

func TestSamplerKeepsWindowExtremesAndPhase(t *testing.T) {
	st := &store{}
	srv := httptest.NewServer(st)
	defer srv.Close()
	w := New(Options{URL: func() string { return srv.URL }})
	readings := []struct {
		temp, clock float64
		zone        string
	}{{50, 2230, "in_use"}, {71, 1250, "in_use"}, {60, 2230, "in_use"}}
	i := 0
	s := NewSampler(SamplerOptions{Writer: w, Read: func(ctx context.Context, zones bool) ([]NodeSample, error) {
		r := readings[min(i, len(readings)-1)]
		n := NodeSample{ID: "0c:70", Name: "ps5-80ed07ac", Platform: "linux-amd64-vulkan", LaunchID: "ln-1-56-3", Profile: "qwen4-35b",
			InstanceKey: "in-1-56", Role: "helper", Stats: statsJSON(r.temp, r.clock)}
		if zones {
			n.Zone, n.Busy = r.zone, 1
		}
		return []NodeSample{n}, nil
	}})
	t0 := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	s.Poll(context.Background(), t0, false)
	i++
	s.Poll(context.Background(), t0.Add(2*time.Second), false)
	i++
	s.Poll(context.Background(), t0.Add(10*time.Second), true)
	w.sendOnce(context.Background())
	got := st.got()
	if len(got) != 1 {
		t.Fatalf("want one record, got %d", len(got))
	}
	r := got[0]
	for k, v := range map[string]any{"source": "stats", "node_id": "0c:70", "phase": "serving", "gpu0_temp_c": 60.0, "gpu0_temp_c_max": 71.0,
		"gpu0_clock_mhz": 2230.0, "gpu0_clock_mhz_min": 1250.0, "cpu_temp_c": 59.0, "cpu_temp_c_max": 70.0, "temp_mainsoc_c": 61.0,
		"temp_tctl_c": 59.0, "fan0_duty_pct": 16.5, "instance_key": "in-1-56", "launch_id": "ln-1-56-3", "polls": 3.0} {
		if r[k] != v {
			t.Errorf("%s = %v, want %v", k, r[k], v)
		}
	}
	// After the load: free within the cooldown window is cooldown, with the seconds since.
	readings = []struct {
		temp, clock float64
		zone        string
	}{{55, 1250, "free"}}
	i = 0
	s.Poll(context.Background(), t0.Add(70*time.Second), true)
	w.sendOnce(context.Background())
	got = st.got()
	if r := got[len(got)-1]; r["phase"] != "cooldown" || r["since_load_end_s"] != 60.0 {
		t.Fatalf("phase %v since %v", r["phase"], r["since_load_end_s"])
	}
	s.Poll(context.Background(), t0.Add(70*time.Second+CooldownFor), true)
	w.sendOnce(context.Background())
	got = st.got()
	if r := got[len(got)-1]; r["phase"] != "idle" {
		t.Fatalf("after the cooldown window the phase is idle, got %v", r["phase"])
	}
}

func TestFieldWord(t *testing.T) {
	for in, want := range map[string]string{"Sensor 1": "sensor_1", "MainSoC": "mainsoc", "Tctl": "tctl", " x--y ": "x_y"} {
		if got := fieldWord(in); got != want {
			t.Errorf("fieldWord(%q) = %q, want %q", in, got, want)
		}
	}
}

// The stats objects of three real machines (captured from live /api/status on
// 2026-12-10): a PS5, desktop-llm (Nvidia) and alienware-llm (Nvidia plus an
// AMD integrated GPU) all map to the fields of the plan.
func TestStatsRecordFromLiveSamples(t *testing.T) {
	b, err := os.ReadFile("testdata/live_stats.json")
	if err != nil {
		t.Fatal(err)
	}
	var nodes []struct {
		Name  string          `json:"name"`
		Stats json.RawMessage `json:"stats"`
	}
	if err := json.Unmarshal(b, &nodes); err != nil || len(nodes) != 3 {
		t.Fatalf("testdata: %v (%d)", err, len(nodes))
	}
	s := NewSampler(SamplerOptions{Writer: New(Options{})})
	want := map[string][]string{
		"ps5-80ed07ac":  {"gpu0_temp_c", "gpu0_clock_mhz", "cpu_temp_c", "temp_mainsoc_c", "fan0_duty_pct", "net_rx_mbps"},
		"desktop-llm":   {"gpu0_temp_c", "gpu0_clock_mhz", "gpu0_power_w", "gpu0_fan_pct", "cpu_temp_c"},
		"alienware-llm": {"gpu0_temp_c", "gpu0_power_w", "gpu1_temp_c", "gpu1_power_w", "cpu_temp_c", "fan0_id"},
	}
	for _, n := range nodes {
		st, ok := parseStats(n.Stats)
		if !ok {
			t.Fatalf("%s: stats not parsed", n.Name)
		}
		w := newWindow()
		w.observe(st)
		rec := s.record(&NodeSample{ID: n.Name, Name: n.Name, Zone: "free"}, st, w, time.Now())
		for _, k := range want[n.Name] {
			if _, ok := rec[k]; !ok {
				t.Errorf("%s: no %s in %v", n.Name, k, rec)
			}
		}
		if rec["gpu0_temp_c_max"] != rec["gpu0_temp_c"] {
			t.Errorf("%s: one poll: max %v != last %v", n.Name, rec["gpu0_temp_c_max"], rec["gpu0_temp_c"])
		}
	}
}

// JSON has no NaN or Inf: such a value is left out, not the whole record.
func TestEventRecordDropsNonFiniteFloats(t *testing.T) {
	e := history.Event{Ts: 1, Type: "x", Data: map[string]any{"rate": math.NaN(), "inf": math.Inf(1), "ok": 1.5}}
	rec := EventRecord(e, Local{ID: "n", Name: "n"}, nil)
	if _, has := rec["data.rate"]; has {
		t.Fatal("NaN kept")
	}
	if _, has := rec["data.inf"]; has {
		t.Fatal("Inf kept")
	}
	if rec["data.ok"] != 1.5 {
		t.Fatalf("ok = %v", rec["data.ok"])
	}
	if _, err := json.Marshal(rec); err != nil {
		t.Fatal(err)
	}
}

// Every record has the standard base fields (internal/logschema).
func TestRecordsCarryTheStandardBaseFields(t *testing.T) {
	l := Local{ID: "omen-id", Name: "omen-runner"}
	ev := EventRecord(history.Event{Ts: 1, Type: "loadFinished", Severity: "warn"}, l, nil)
	if ev["host"] != "omen-runner" || ev["service"] != "potluck" || ev["role"] != "scheduler" || ev["level"] != "warn" || ev["level_from"] != "default" {
		t.Fatalf("event base %v", ev)
	}
	ok := RequestRecord(usage.Request{ID: 1, Status: usage.StatusDone, HostNode: "mac-a", Nodes: []usage.Node{{ID: "mac-a", Name: "ps5-a", Role: "host"}}}, l)
	if ok["host"] != "ps5-a" || ok["node_id"] != "mac-a" || ok["role"] != "host" || ok["level"] != "info" || ok["service"] != "potluck" {
		t.Fatalf("request base %v", ok)
	}
	for st, want := range map[string]string{usage.StatusRefused: "warn", usage.StatusCancelled: "warn", usage.StatusFailed: "error"} {
		r := RequestRecord(usage.Request{ID: 2, Status: st}, l)
		if r["level"] != want || r["host"] != "omen-runner" || r["role"] != "scheduler" {
			t.Fatalf("%s: %v", st, r)
		}
	}
	for _, c := range []struct{ agent, placed, phase, want string }{{"host", "", PhaseServing, "host"}, {"worker", "", PhaseServing, "worker"},
		{"idle", "", PhaseIdle, "idle"}, {"", "", PhaseOff, "off"}, {"", "", PhaseDown, "off"},
		// A load's first records: the agent has not reported its role yet.
		{"", "worker", PhaseLoading, "worker"}, {"idle", "host", PhaseLoading, "host"}, {"", "worker", PhaseDown, "off"},
		// The agent's own word wins when it has one.
		{"worker", "host", PhaseServing, "worker"}} {
		if got := statsRole(c.agent, c.placed, c.phase); got != c.want {
			t.Fatalf("statsRole(%q,%q,%q) = %q, want %q", c.agent, c.placed, c.phase, got, c.want)
		}
	}
}
