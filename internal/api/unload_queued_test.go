package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// queued returns the number of waiters for profile in the scheduler's status
// queue (0 when there is no entry).
func queued(e *env, profile string) int {
	st, err := e.sched.Status(e.t.Context())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, q := range st.Queue {
		if q.Profile == profile {
			return q.Waiters
		}
	}
	return 0
}

func TestUnloadQueued_HandLoadWithdrawn(t *testing.T) {
	e := newEnv(t, chatOK)
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	e.launcher.setHold(hold)
	t.Cleanup(release)

	// beta:64k (7000 MiB) stays loading because of hold and fills the one test node.
	go func() {
		http.Post(e.front.URL+"/v1/chat/completions", "application/json",
			strings.NewReader(chat("beta:64k")))
	}()
	eventually(t, "beta:64k starting", func() bool {
		st, _ := e.sched.Status(e.t.Context())
		for _, i := range st.Instances {
			if i.Profile == "beta:64k" && i.State == "starting" {
				return true
			}
		}
		return false
	})

	// POST /api/load for alpha queues.
	resp := e.post("/api/load", `{"model":"alpha"}`)
	if resp.StatusCode != 202 {
		t.Fatalf("load alpha: %d %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()
	eventually(t, "alpha queued", func() bool { return queued(e, "alpha") == 1 })

	// POST /api/unload should withdraw the queued hand load.
	resp = e.post("/api/unload", `{"model":"alpha"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("unload alpha: %d %s", resp.StatusCode, body(t, resp))
	}
	b := jsonOf(t, body(t, resp))
	if b["msg"] != "withdrawn" {
		t.Fatalf("msg = %v", b["msg"])
	}
	if b["model"] != "alpha" {
		t.Fatalf("model = %v", b["model"])
	}
	if b["withdrawn_queued_loads"] != float64(1) {
		t.Fatalf("withdrawn_queued_loads = %v", b["withdrawn_queued_loads"])
	}
	if b["cancelled_queued_requests"] != float64(0) {
		t.Fatalf("cancelled_queued_requests = %v", b["cancelled_queued_requests"])
	}
	if b["still_queued"] != float64(0) {
		t.Fatalf("still_queued = %v", b["still_queued"])
	}
	if queued(e, "alpha") != 0 {
		t.Fatalf("after unload queued(e, alpha) = %d", queued(e, "alpha"))
	}
	// beta:64k should still be starting (not completed).
	eventually(t, "beta:64k still starting", func() bool {
		st, _ := e.sched.Status(e.t.Context())
		for _, i := range st.Instances {
			if i.Profile == "beta:64k" && i.State == "starting" {
				return true
			}
		}
		return false
	})
	release()
}

func TestUnloadQueued_ClientRequestIs409WithoutForce(t *testing.T) {
	e := newEnv(t, chatOK)
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	e.launcher.setHold(hold)
	t.Cleanup(release)

	// beta:64k stays loading because of hold and fills the one test node.
	go func() {
		http.Post(e.front.URL+"/v1/chat/completions", "application/json",
			strings.NewReader(chat("beta:64k")))
	}()
	eventually(t, "beta:64k starting", func() bool {
		st, _ := e.sched.Status(e.t.Context())
		for _, i := range st.Instances {
			if i.Profile == "beta:64k" && i.State == "starting" {
				return true
			}
		}
		return false
	})

	// Send a chat request for alpha in the background; it queues.
	ans := make(chan answerOf, 1)
	go func() {
		resp, err := http.Post(e.front.URL+"/v1/chat/completions", "application/json",
			strings.NewReader(`{"model":"alpha","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			ans <- answerOf{status: -1, reason: err.Error()}
			return
		}
		b := body(t, resp)
		var m map[string]any
		json.Unmarshal([]byte(b), &m)
		r, _ := errOf(m)["reason"].(string)
		ans <- answerOf{status: resp.StatusCode, reason: r}
	}()
	eventually(t, "alpha queued", func() bool { return queued(e, "alpha") == 1 })

	// POST /api/unload without force should return 409 (ErrQueued).
	resp := e.post("/api/unload", `{"model":"alpha"}`)
	if resp.StatusCode != 409 {
		t.Fatalf("unload alpha without force: %d %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	// Now force-unload to clean up.
	resp = e.post("/api/unload", `{"model":"alpha","force":true}`)
	if resp.StatusCode != 200 {
		t.Fatalf("unload alpha with force: %d %s", resp.StatusCode, body(t, resp))
	}
	resp.Body.Close()

	// The queued client request should have been answered 503.
	a := <-ans
	if a.status != 503 {
		t.Fatalf("queued client request status = %d, reason %s", a.status, a.reason)
	}

	// Release beta:64k so it can finish loading (the env cleanup will stop it).
	release()
}
