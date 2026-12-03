package api

import (
	"net/http"
	"strings"
	"testing"
)

// TestStatusQueueEvictionHeld proves that GET /api/status shows the
// held-back reason in queue[].wait_reason when a queued load cannot
// evict a busy model.
func TestStatusQueueEvictionHeld(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)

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

	// Load alpha: it fits on the test node (1000 MiB needed, 8000 MiB free).
	go func() {
		resp, err := http.Post(e.front.URL+"/v1/chat/completions", "application/json", strings.NewReader(chat("alpha")))
		if err == nil {
			resp.Body.Close()
		}
	}()

	// Wait for alpha to start.
	<-started

	// Queue beta:64k: it needs 7000 MiB. Alpha (1000 MiB) +
	// beta:64k (7000 MiB) = 8000 MiB, but alpha is still busy,
	// so beta:64k queues and its eviction is held back.
	// Send in a goroutine because AcquireFor blocks until the model is placed.
	go func() {
		_, _ = http.Post(e.front.URL+"/v1/chat/completions", "application/json", strings.NewReader(chat("beta:64k")))
	}()

	// Wait until the status body contains "eviction held back".
	// The second request is still in AcquireFor; we poll the status
	// endpoint instead of waiting for the upstream handler.
	eventually(t, "eviction held back in status", func() bool {
		b := body(t, e.get("/api/status"))
		return strings.Contains(b, "eviction held back")
	})

	// Decode the status JSON and inspect the queue entries.
	bodyBytes := body(t, e.get("/api/status"))
	status := jsonOf(t, bodyBytes)

	queueRaw, ok := status["queue"]
	if !ok {
		t.Fatal("status lacks queue key")
	}
	queueSlice, ok := queueRaw.([]any)
	if !ok {
		t.Fatalf("queue is not an array: %T", queueRaw)
	}
	if len(queueSlice) != 1 {
		t.Fatalf("expected 1 queue entry, got %d: %v", len(queueSlice), queueSlice)
	}

	entry, ok := queueSlice[0].(map[string]any)
	if !ok {
		t.Fatalf("queue entry is not an object: %v", queueSlice[0])
	}

	// Profile must be "beta:64k".
	if entry["profile"] != "beta:64k" {
		t.Fatalf("expected profile beta:64k, got %v", entry["profile"])
	}

	// The entry must not be claimed yet.
	if entry["claimed"] != false {
		t.Fatalf("beta:64k should not be claimed, got %v", entry["claimed"])
	}

	// wait_reason must start with "placer: need 7000 MiB".
	waitReason, ok := entry["wait_reason"].(string)
	if !ok {
		t.Fatalf("wait_reason not a string: %v", entry["wait_reason"])
	}
	if !strings.HasPrefix(waitReason, "placer: need 7000 MiB") {
		t.Fatalf("wait_reason should start with 'placer: need 7000 MiB', got: %q", waitReason)
	}

	// wait_reason must contain the held-back text.
	if !strings.Contains(waitReason, "eviction held back") {
		t.Fatalf("wait_reason should contain 'eviction held back': %q", waitReason)
	}

	// wait_reason must contain the busy model name "alpha".
	if !strings.Contains(waitReason, "alpha") {
		t.Fatalf("wait_reason should mention alpha: %q", waitReason)
	}

	// wait_reason must mention "in flight".
	if !strings.Contains(waitReason, "in flight") {
		t.Fatalf("wait_reason should mention in flight: %q", waitReason)
	}

	// wait_reason must contain "drain_after".
	if !strings.Contains(waitReason, "drain_after") {
		t.Fatalf("wait_reason should mention drain_after: %q", waitReason)
	}

	// Clean up: release the blocked upstream handler (alpha's request).
	close(release)
}
