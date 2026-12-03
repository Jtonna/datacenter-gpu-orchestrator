package usage

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A client may label its requests (the API reads the label from a request
// header; docs/design/request-client-label.md). The request log keeps the
// label on the row as it arrived: live, stored, after a restart, and in the
// JSON as client_label (absent when the client sent none). A list can ask
// for the rows whose label starts with a given text.
//
// This file does not compile until Begin.ClientLabel, Request.ClientLabel and
// Filter.Client exist.

const clLabel = "runner/job-12/step-3/worker-b"

func TestClientLabelStore_LiveStoredAndJSON(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	r, _ := recorderT(t, t.TempDir(), c)
	b := begin("qwen-8k")
	b.ClientLabel = clLabel
	labelled := r.Queued(b)
	plain := r.Queued(begin("qwen-8k"))

	byID := map[int64]Request{}
	for _, row := range r.Live() {
		byID[row.ID] = row
	}
	if byID[labelled.ID()].ClientLabel != clLabel || byID[plain.ID()].ClientLabel != "" {
		t.Fatalf("live rows %+v", r.Live())
	}
	if got, ok := r.LiveByID(labelled.ID()); !ok || got.ClientLabel != clLabel {
		t.Fatalf("live by id %+v %v", got, ok)
	}

	labelled.Started(Placement{SchedID: 3, Instance: 2}, nil)
	labelled.Ended(done(100, 0, 10))
	plain.Ended(done(5, 0, 1))
	if err := r.Flush(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(labelled.ID())
	if err != nil || got.ClientLabel != clLabel {
		t.Fatalf("stored %+v %v", got, err)
	}
	got, err = r.Get(plain.ID())
	if err != nil || got.ClientLabel != "" {
		t.Fatalf("stored plain %+v %v", got, err)
	}
	page, err := r.List(Filter{})
	if err != nil || len(page.Requests) != 2 {
		t.Fatalf("list %+v %v", page, err)
	}
	js, _ := json.Marshal(page.Requests)
	if !strings.Contains(string(js), `"client_label":"`+clLabel+`"`) || strings.Count(string(js), `"client_label"`) != 1 {
		t.Fatalf("rows as JSON (want client_label on the labelled row only): %s", js)
	}
}

// The column is the second step of the added-columns ledger
// (usage_ext_migrations), named request_client_label; usage_migrations stays
// at 4.
func TestClientLabelStore_ColumnAndLedger(t *testing.T) {
	st := openT(t, Options{Dir: t.TempDir()})
	var v, ext int
	st.DB().QueryRow(`SELECT MAX(version) FROM usage_migrations`).Scan(&v)
	st.DB().QueryRow(`SELECT MAX(version) FROM usage_ext_migrations`).Scan(&ext)
	if v != 4 || ext != 2 || ExtVersion() != 2 {
		t.Fatalf("usage_migrations %d, usage_ext_migrations %d, ExtVersion %d", v, ext, ExtVersion())
	}
	var name string
	st.DB().QueryRow(`SELECT name FROM usage_ext_migrations WHERE version = 2`).Scan(&name)
	if name != "request_client_label" {
		t.Fatalf("ext migration 2 is named %q", name)
	}
	if cols := columnsOf(t, st.DB(), "client_requests"); !strings.HasSuffix(cols, ",bench_run,ctx,client_label") {
		t.Fatalf("columns %s", cols)
	}
}

// Rows written by an older build (without the column's value) read with an
// empty label; the other columns are read as before.
func TestClientLabelStore_OlderRowsReadEmpty(t *testing.T) {
	dir := t.TempDir()
	c := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	st := openT(t, Options{Dir: dir, Now: c.now})
	now := c.now().UnixMilli()
	if _, err := st.DB().Exec(`INSERT INTO client_requests (`+rowColumns+`, ctx) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		9001, StatusDone, nil, nil, 200, KindV1, "/v1/chat/completions", 0, now, nil, nil, now,
		"qwen-8k", nil, "/models/Qwen_Qwen3.5-4B-Q4_K_M.gguf", 1, 0, 1, nil, nil, nil, nil, 0, 0, nil, nil, "[]", "anonymous", "default", nil, "run-1", 8192); err != nil {
		t.Fatalf("an older build's insert: %v", err)
	}
	st.Close()
	r, _ := recorderT(t, dir, c)
	got, err := r.Get(9001)
	if err != nil || got.ClientLabel != "" || got.Ctx != 8192 || got.BenchRun != "run-1" || got.Caller != "anonymous" {
		t.Fatalf("older row %+v %v", got, err)
	}
}

// A row a crash left running keeps its label when the next start closes it.
func TestClientLabelStore_RestartKeepsLabel(t *testing.T) {
	dir := t.TempDir()
	c := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	st := Open(Options{Dir: dir, Now: c.now})
	r := NewRecorder(st)
	b := begin("a")
	b.ClientLabel = clLabel
	tk := r.Queued(b)
	c.add(time.Second)
	tk.Started(Placement{}, nil) // stays running
	if err := st.Flush(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	st.Close() // a crash

	r2, _ := recorderT(t, dir, c)
	if err := r2.Flush(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	got, err := r2.Get(tk.ID())
	if err != nil || got.Status != StatusFailed || got.Reason != ReasonSchedulerRestart || got.ClientLabel != clLabel {
		t.Fatalf("closed row %+v %v", got, err)
	}
}

// Filter.Client keeps the rows whose label starts with it (case-sensitive,
// every character literal: '_' and '%' are not wildcards), live and stored.
// Empty means no filter.
func TestClientLabelStore_FilterByPrefix(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	r, st := recorderT(t, t.TempDir(), c)
	for _, x := range []struct {
		label  string
		failed bool
	}{{"runner/r7/t1", false}, {"runner/r7/t2", true}, {"runner/r70/t1", false}, {"person", false}, {"", false}, {"a_b%c", false}} {
		c.add(time.Minute)
		b := begin("a")
		b.ClientLabel = x.label
		e := done(10, 0, 10)
		if x.failed {
			e = End{Status: StatusFailed, Reason: "cut", TokensIn: -1, Reused: -1, TokensOut: -1, PrefillTPS: -1, DecodeTPS: -1}
		}
		r.Queued(b).Ended(e)
	}
	b := begin("a")
	b.ClientLabel = "runner/r7/t3"
	r.Queued(b) // live, queued
	if err := st.Flush(ctxT(t)); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		f    Filter
		want int
	}{
		{Filter{}, 7},
		{Filter{Client: "runner/r7/"}, 3},
		{Filter{Client: "runner/r7"}, 4},
		{Filter{Client: "runner/r7/t1"}, 1},
		{Filter{Client: "runner/r7/", Status: []string{StatusDone}}, 1},
		{Filter{Client: "runner/r7/", Status: []string{StatusQueued}}, 1},
		{Filter{Client: "Runner/"}, 0},
		{Filter{Client: "a_b%"}, 1},
		{Filter{Client: "a_"}, 1},
		{Filter{Client: "ab"}, 0},
		{Filter{Client: "a%"}, 0},
		{Filter{Client: "person"}, 1},
	} {
		p, err := r.List(x.f)
		if err != nil || len(p.Requests) != x.want {
			labels := []string{}
			for _, row := range p.Requests {
				labels = append(labels, row.ClientLabel)
			}
			t.Errorf("%+v: %d rows %q, want %d (%v)", x.f, len(p.Requests), labels, x.want, err)
		}
	}
	// Stored rows alone (a later page): the same rule in SQL.
	p, err := r.List(Filter{Client: "runner/r7/", Before: 1 << 62})
	if err != nil || len(p.Requests) != 2 {
		t.Fatalf("stored only: %d rows %v", len(p.Requests), err)
	}
}
