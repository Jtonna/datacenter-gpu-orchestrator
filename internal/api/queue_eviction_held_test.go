package api

import (
	"net/http"
	"strings"
	"testing"
)

// GET /api/status shows why a queued load evicts nothing: alpha is loaded
// with a request in flight, beta:64k does not fit beside it on the one test
// node, and its wait_reason is today's placer text followed by the
// held-back reason that names alpha and drain_after.
func TestStatusQueueEvictionHeld(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	e := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if notUnderTest(w, r) {
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	// runs before the servers close (t.Cleanup), also when the test fails
	defer close(release)
	post := func(model string) {
		resp, err := http.Post(e.front.URL+"/v1/chat/completions", "application/json", strings.NewReader(chat(model)))
		if err == nil {
			resp.Body.Close()
		}
	}
	go post("alpha")
	<-started // alpha is loaded, one request in flight
	go post("beta:64k")

	const held = "; eviction held back: no loaded model can be evicted for it now: alpha is busy (1 in flight) and the request has waited "
	var reason string
	eventually(t, "the held-back reason in the queue", func() bool {
		q, _ := jsonOf(t, body(t, e.get("/api/status")))["queue"].([]any)
		if len(q) != 1 {
			return false
		}
		entry, _ := q[0].(map[string]any)
		if entry["profile"] != "beta:64k" || entry["claimed"] != false {
			t.Fatalf("queue entry %v", entry)
		}
		reason, _ = entry["wait_reason"].(string)
		return strings.Contains(reason, held)
	})
	if !strings.HasPrefix(reason, "placer: need 7000 MiB") || !strings.Contains(reason, " of drain_after 1m0s") {
		t.Fatalf("wait_reason %q", reason)
	}
}
