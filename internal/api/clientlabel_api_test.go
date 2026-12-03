package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// A client may label its requests with the X-Client-Label header
// (docs/design/request-client-label.md). The request log keeps the label on
// the row (client_label) and GET /api/requests?client=<prefix> lists the rows
// whose label starts with it. The label is only recorded: it is never passed
// on to the model server and never changes what is sent there. A value that
// is not 1 to 128 characters of letters, digits, '.', '-', '_', ':' or '/'
// (after trimming spaces) is ignored: the request is served and logged
// without a label.
//
// These tests use only HTTP and JSON, so they compile before the feature
// exists.

// labelUpstream answers like chatOK and records, per request under test, the
// X-Client-Label header it got and the body.
type labelUpstream struct {
	mu      sync.Mutex
	headers []string
	bodies  []string
}

func (u *labelUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if notUnderTest(w, r) {
		return
	}
	b, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.headers = append(u.headers, r.Header.Get("X-Client-Label"))
	u.bodies = append(u.bodies, string(b))
	u.mu.Unlock()
	chatOK(w, r)
}

func sendLabelled(t *testing.T, e *env, path, body, label string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", e.front.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if label != "" {
		req.Header.Set("X-Client-Label", label)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

// rowsOf is GET /api/requests<query> as plain maps (status code, rows).
func rowsOf(t *testing.T, e *env, query string) (int, []map[string]any) {
	t.Helper()
	resp := e.get("/api/requests" + query)
	text := body(t, resp)
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil
	}
	var p struct {
		Requests []map[string]any `json:"requests"`
	}
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatal(err)
	}
	return 200, p.Requests
}

func labelOf(row map[string]any) (string, bool) {
	v, ok := row["client_label"]
	s, _ := v.(string)
	return s, ok
}

func TestClientLabelAPI_RecordedListedNeverForwarded(t *testing.T) {
	up := &labelUpstream{}
	e, st := usageEnv(t, up, nil)
	const label = "runner/job-12/step-3/worker-b"
	if c := sendLabelled(t, e, "/v1/chat/completions", chat("alpha"), label); c != 200 {
		t.Fatalf("labelled /v1: %d", c)
	}
	if c := sendLabelled(t, e, "/v1/chat/completions", chat("alpha"), ""); c != 200 {
		t.Fatalf("plain /v1: %d", c)
	}
	if c := sendLabelled(t, e, "/upstream/alpha/v1/chat/completions", chat("alpha"), "upstream.one"); c != 200 {
		t.Fatalf("labelled /upstream: %d", c)
	}
	if c := sendLabelled(t, e, "/v1/chat/completions", chat("nope"), "refused:one"); c != 404 {
		t.Fatalf("unknown model: %d", c)
	}
	eventually(t, "four ended", func() bool { return e.api.reqs.Ended() == 4 })
	flushT(t, st)

	_, rows := rowsOf(t, e, "")
	if len(rows) != 4 {
		t.Fatalf("%d rows", len(rows))
	}
	got := map[string]int{}
	var labelledID any
	for _, r := range rows {
		l, has := labelOf(r)
		if has && l == "" {
			t.Fatalf("an empty client_label is written; leave it out: %v", r)
		}
		got[fmt.Sprint(r["kind"], "/", r["status"], "/", l)]++
		if l == label {
			labelledID = r["id"]
		}
	}
	for _, want := range []string{"v1/done/" + label, "v1/done/", "upstream/done/upstream.one", "v1/refused/refused:one"} {
		if got[want] != 1 {
			t.Fatalf("want one row %q, rows by kind/status/label: %v", want, got)
		}
	}
	var one map[string]any
	json.Unmarshal([]byte(body(t, e.get(fmt.Sprintf("/api/requests/%.0f", labelledID)))), &one)
	if l, _ := labelOf(one); l != label {
		t.Fatalf("GET /api/requests/{id}: %v", one)
	}

	// The model server never sees the header, and the body it gets is the
	// one the client sent, label or not.
	up.mu.Lock()
	defer up.mu.Unlock()
	if len(up.headers) != 3 {
		t.Fatalf("the model server got %d requests, want 3", len(up.headers))
	}
	for i, h := range up.headers {
		if h != "" {
			t.Errorf("request %d reached the model server with X-Client-Label %q", i, h)
		}
		if up.bodies[i] != chat("alpha") {
			t.Errorf("request %d body changed: %s", i, up.bodies[i])
		}
	}
}

func TestClientLabelAPI_InvalidLabelIsIgnored(t *testing.T) {
	e, st := usageEnv(t, chatOK, nil)
	cases := []struct{ sent, want string }{
		{"has space", ""},
		{"<b>x</b>", ""},
		{"semi;colon", ""},
		{"quote\"d", ""},
		{"café", ""},
		{strings.Repeat("a", 129), ""},
		{"   ", ""},
		{strings.Repeat("b", 128), strings.Repeat("b", 128)},
		{"  ok-1  ", "ok-1"},
		{"a.b-c_d:e/F9", "a.b-c_d:e/F9"},
	}
	for _, c := range cases {
		if code := sendLabelled(t, e, "/v1/chat/completions", chat("alpha"), c.sent); code != 200 {
			t.Fatalf("label %q: status %d, want the request served", c.sent, code)
		}
	}
	eventually(t, "all ended", func() bool { return e.api.reqs.Ended() == uint64(len(cases)) })
	flushT(t, st)
	_, rows := rowsOf(t, e, "?limit=50")
	if len(rows) != len(cases) {
		t.Fatalf("%d rows, want %d", len(rows), len(cases))
	}
	// newest first: rows[i] is cases[len-1-i]
	for i, c := range cases {
		r := rows[len(cases)-1-i]
		l, has := labelOf(r)
		if l != c.want || (c.want == "" && has) {
			t.Errorf("sent %q: stored client_label %q (present %v), want %q", c.sent, l, has, c.want)
		}
	}
}

func TestClientLabelAPI_FilterParam(t *testing.T) {
	e, st := usageEnv(t, chatOK, nil)
	for _, l := range []string{"runner/r7/t1", "runner/r7/t2", "person", ""} {
		if c := sendLabelled(t, e, "/v1/chat/completions", chat("alpha"), l); c != 200 {
			t.Fatalf("label %q: %d", l, c)
		}
	}
	eventually(t, "four ended", func() bool { return e.api.reqs.Ended() == 4 })
	flushT(t, st)
	for _, c := range []struct {
		query string
		code  int
		rows  int
	}{
		{"", 200, 4},
		{"?client=", 200, 4},
		{"?client=runner/r7/", 200, 2},
		{"?client=" + url.QueryEscape("runner/r7/"), 200, 2},
		{"?client=runner/r7/t2", 200, 1},
		{"?client=person&status=done", 200, 1},
		{"?client=nobody", 200, 0},
		{"?client=" + url.QueryEscape("bad label"), 400, 0},
		{"?client=" + url.QueryEscape("<x>"), 400, 0},
		{"?client=" + strings.Repeat("a", 129), 400, 0},
	} {
		code, rows := rowsOf(t, e, c.query)
		if code != c.code || len(rows) != c.rows {
			t.Errorf("GET /api/requests%s: %d with %d rows, want %d with %d", c.query, code, len(rows), c.code, c.rows)
		}
	}
}
