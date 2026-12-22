package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
)

// Transaction ids (observability plan, section e): a load names the requests
// it was started for, and every event of the instance carries its key.

func TestTrace_LoadNamesItsCauseAndCarriesTheInstanceKey(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	w1 := &waiter{profile: "m", reply: make(chan answer, 2), reqID: 1796918533000001}
	w2 := &waiter{profile: "m", reply: make(chan answer, 2), reqID: 1796918533000002}
	h.step(evAcquire{w: w1})
	h.step(evAcquire{w: w2})
	h.wantState("m", "starting")
	in := h.c.insts["m"]
	if want := instanceKey(in.created, in.iid); in.key != want || !strings.HasPrefix(in.key, "in-") {
		t.Fatalf("instance key %q", in.key)
	}
	h.advance(1)
	h.healthy("m")
	st := h.of(history.TLoadStarted)
	if len(st) != 1 || st[0].Data["cause_request_id"] != int64(1796918533000001) || st[0].InstanceKey != in.key {
		t.Fatalf("loadStarted %+v", st)
	}
	if ids, _ := st[0].Data["request_ids"].([]int64); len(ids) < 1 || ids[0] != 1796918533000001 {
		t.Fatalf("request_ids %v", st[0].Data["request_ids"])
	}
	pc := h.of(history.TPlacementChosen)
	if len(pc) != 1 || pc[0].InstanceKey != in.key || pc[0].Data["cause_request_id"] != int64(1796918533000001) || pc[0].Data["need_mib"] == nil {
		t.Fatalf("placementChosen %+v", pc)
	}
	for _, e := range h.of(history.TLoadFinished) {
		if e.InstanceKey != in.key {
			t.Fatalf("loadFinished without the key: %+v", e)
		}
	}
	a := <-w1.reply
	if a.grant == nil || a.grant.InstanceKey != in.key {
		t.Fatalf("grant %+v", a.grant)
	}
}

func TestTrace_LoadWithoutRequestHasNoCause(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	h.request("m")
	h.advance(1)
	h.healthy("m")
	for _, e := range h.of(history.TLoadStarted) {
		if _, ok := e.Data["cause_request_id"]; ok {
			t.Fatalf("a load with no request id names a cause: %+v", e)
		}
	}
}

func TestTrace_RequestIDOnContext(t *testing.T) {
	if RequestIDFrom(context.Background()) != 0 || RequestIDFrom(WithRequestID(context.Background(), 0)) != 0 {
		t.Fatal("no id must read 0")
	}
	if RequestIDFrom(WithRequestID(context.Background(), 42)) != 42 {
		t.Fatal("id lost")
	}
}

// A session-less event about a profile is not given the key of the
// profile's current instance (a projection, a refusal); only keyLast keys
// one, for an event about that instance.
func TestTrace_SessionlessEventIsKeylessUnlessKeyed(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	h.request("m")
	in := h.c.insts["m"]
	if in == nil {
		t.Fatal("no instance")
	}
	h.c.record("requestRefused", "warn", "m", "x", nil, "", nil)
	if got := h.c.hist[len(h.c.hist)-1].InstanceKey; got != "" {
		t.Fatalf("a session-less event got key %q", got)
	}
	h.c.record("workerLaunchFailed", "warn", "m", "x", nil, "", nil)
	h.c.keyLast(in)
	if got := h.c.hist[len(h.c.hist)-1].InstanceKey; got != in.key {
		t.Fatalf("keyLast = %q, want %q", got, in.key)
	}
	h.c.record("x", "info", "m", "x", nil, "ld-unknown", nil)
	if got := h.c.hist[len(h.c.hist)-1].InstanceKey; got != "" {
		t.Fatalf("an unknown session must not get a key, got %q", got)
	}
}
