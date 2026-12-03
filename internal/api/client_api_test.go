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

// The request log names the client of each request from what the standard
// OpenAI-compatible request already carries (docs/design/request-client-label.md):
// the body's "user" field when it is 1 to 64 characters of letters, digits,
// '.', '-', '_', ':' or '/' (after trimming spaces); else the product of the
// User-Agent header, lowercased ("pi/1.7.0 (...)" is "pi"; when the product's
// version is a word, as in "OpenAI/Python 3.63.0", it is "openai-python");
// else nothing. GET /api/requests?client=<prefix> lists the rows whose client
// starts with it. Nothing about the request changes: the body (with its
// "user") and the headers go to the model server as before.
//
// These tests use only HTTP and JSON.

// clientUpstream answers like chatOK and records the body and the
// User-Agent of each request under test.
type clientUpstream struct {
	mu     sync.Mutex
	bodies []string
	agents []string
}

func (u *clientUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if notUnderTest(w, r) {
		return
	}
	b, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.bodies = append(u.bodies, string(b))
	u.agents = append(u.agents, r.Header.Get("User-Agent"))
	u.mu.Unlock()
	chatOK(w, r)
}

// sendAs posts body with this User-Agent ("" sends none) and extra headers.
func sendAs(t *testing.T, e *env, path, body, agent string, extra map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", e.front.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", agent) // empty: Go sends no User-Agent at all
	for k, v := range extra {
		req.Header.Set(k, v)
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

func clientOf(row map[string]any) (string, bool) {
	v, ok := row["client"]
	s, _ := v.(string)
	return s, ok
}

func chatWithUser(user string) string {
	return fmt.Sprintf(`{"model":"alpha","user":%s,"messages":[{"role":"user","content":"hi"}]}`, user)
}

func TestClientAPI_FromUserOrUserAgent(t *testing.T) {
	up := &clientUpstream{}
	e, st := usageEnv(t, up, nil)
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	cases := []struct {
		path, body, agent string
		extra             map[string]string
		want              string
	}{
		{"/v1/chat/completions", chatWithUser(q("software-factory")), "pi/1.7.0 (win32; node/v26.13.1; x64)", nil, "software-factory"},
		{"/v1/chat/completions", chat("alpha"), "pi/1.7.0 (win32; node/v26.13.1; x64)", nil, "pi"},
		{"/v1/chat/completions", chat("alpha"), "OpenAI/Python 3.63.0", nil, "openai-python"},
		{"/v1/chat/completions", chat("alpha"), "OpenAI/JS 7.59.0", nil, "openai-js"},
		{"/v1/chat/completions", chat("alpha"), "curl/8.17.0", nil, "curl"},
		{"/v1/chat/completions", chat("alpha"), "python-requests/2.31.0", nil, "python-requests"},
		{"/v1/chat/completions", chat("alpha"), "Mozilla/5.0 (X11; Linux x86_64)", nil, "mozilla"},
		{"/v1/chat/completions", chat("alpha"), "Go-http-client/1.1", nil, "go-http-client"},
		{"/v1/chat/completions", chat("alpha"), "", nil, ""},
		{"/v1/chat/completions", chat("alpha"), "we<ird>/1.0", nil, ""},
		{"/v1/chat/completions", chatWithUser(q("has space")), "curl/8.17.0", nil, "curl"},
		{"/v1/chat/completions", chatWithUser(q("<b>x</b>")), "curl/8.17.0", nil, "curl"},
		{"/v1/chat/completions", chatWithUser(q(strings.Repeat("u", 65))), "", nil, ""},
		{"/v1/chat/completions", chatWithUser(q(strings.Repeat("u", 64))), "", nil, strings.Repeat("u", 64)},
		{"/v1/chat/completions", chatWithUser(q("  sf-1  ")), "", nil, "sf-1"},
		{"/v1/chat/completions", chatWithUser("123"), "curl/8.17.0", nil, "curl"},
		{"/v1/chat/completions", chatWithUser("null"), "curl/8.17.0", nil, "curl"},
		// a made-up header is not a standard signal: it is not read
		{"/v1/chat/completions", chat("alpha"), "curl/8.17.0", map[string]string{"X-Client-Label": "other"}, "curl"},
		{"/v1/embeddings", `{"model":"alpha","input":"hi","user":"embedder"}`, "curl/8.17.0", nil, "embedder"},
		{"/v1/completions", `{"model":"alpha","prompt":"hi","user":"completer"}`, "curl/8.17.0", nil, "completer"},
	}
	for i, c := range cases {
		if code := sendAs(t, e, c.path, c.body, c.agent, c.extra); code != 200 {
			t.Fatalf("case %d: status %d, want the request served", i, code)
		}
	}
	// a passthrough (no body is read there): the User-Agent alone
	if code := sendAs(t, e, "/upstream/alpha/v1/chat/completions", chatWithUser(q("ignored-here")), "curl/8.17.0", nil); code != 200 {
		t.Fatalf("upstream: %d", code)
	}
	// a refused request (unknown model) is named too
	if code := sendAs(t, e, "/v1/chat/completions", `{"model":"nope","user":"refused-one","messages":[]}`, "curl/8.17.0", nil); code != 404 {
		t.Fatalf("unknown model: %d", code)
	}
	n := len(cases) + 2
	eventually(t, "all ended", func() bool { return e.api.reqs.Ended() == uint64(n) })
	flushT(t, st)
	_, rows := rowsOf(t, e, "?limit=100")
	if len(rows) != n {
		t.Fatalf("%d rows, want %d", len(rows), n)
	}
	// newest first: rows[n-1-i] is case i
	for i, c := range cases {
		got, has := clientOf(rows[n-1-i])
		if got != c.want || (c.want == "" && has) {
			t.Errorf("case %d (%s, User-Agent %q): client %q (present %v), want %q", i, c.body, c.agent, got, has, c.want)
		}
	}
	if got, _ := clientOf(rows[1]); got != "curl" || rows[1]["kind"] != "upstream" {
		t.Errorf("upstream row: %v", rows[1])
	}
	if got, _ := clientOf(rows[0]); got != "refused-one" || rows[0]["status"] != "refused" {
		t.Errorf("refused row: %v", rows[0])
	}
	var one map[string]any
	json.Unmarshal([]byte(body(t, e.get(fmt.Sprintf("/api/requests/%.0f", rows[n-1]["id"])))), &one)
	if got, _ := clientOf(one); got != "software-factory" {
		t.Errorf("GET /api/requests/{id}: %v", one)
	}

	// The model server gets each request as the client sent it: the body
	// with its "user", and the User-Agent.
	up.mu.Lock()
	defer up.mu.Unlock()
	if len(up.bodies) != len(cases)+1 {
		t.Fatalf("the model server got %d requests, want %d", len(up.bodies), len(cases)+1)
	}
	for i, c := range cases {
		if up.bodies[i] != c.body {
			t.Errorf("case %d: body changed on the way: %s", i, up.bodies[i])
		}
		if c.agent != "" && up.agents[i] != c.agent {
			t.Errorf("case %d: User-Agent %q on the way, sent %q", i, up.agents[i], c.agent)
		}
	}
}

func TestClientAPI_FilterParam(t *testing.T) {
	e, st := usageEnv(t, chatOK, nil)
	for _, c := range []struct{ user, agent string }{{"software-factory", "pi/1.7.0"}, {"software-x", "curl/8"}, {"", "pi/1.7.0"}, {"", ""}} {
		b := chat("alpha")
		if c.user != "" {
			b = chatWithUser(`"` + c.user + `"`)
		}
		if code := sendAs(t, e, "/v1/chat/completions", b, c.agent, nil); code != 200 {
			t.Fatalf("%v: %d", c, code)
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
		{"?client=software", 200, 2},
		{"?client=software-factory", 200, 1},
		{"?client=pi", 200, 1},
		{"?client=pi&status=done", 200, 1},
		{"?client=nobody", 200, 0},
		{"?client=" + url.QueryEscape("bad name"), 400, 0},
		{"?client=" + url.QueryEscape("<x>"), 400, 0},
		{"?client=" + strings.Repeat("a", 65), 400, 0},
	} {
		code, rows := rowsOf(t, e, c.query)
		if code != c.code || len(rows) != c.rows {
			t.Errorf("GET /api/requests%s: %d with %d rows, want %d with %d", c.query, code, len(rows), c.code, c.rows)
		}
	}
}
