package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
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
