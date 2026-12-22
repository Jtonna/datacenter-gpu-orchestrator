package scheduler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/placer"
)

// The words of evictheld.go, checked on their own (not wired into plan):
// one loaded model "busy" and a queued profile "m" that does not fit beside
// it on the one node. Right after h.ready("busy") the model has one request
// in flight and was ready 0 s ago; min_hold is 30 s and drain_after 1 min.

func heldWordsHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	return h
}

func TestEvictHeldWords_Hold(t *testing.T) {
	h := heldWordsHarness(t)
	p := h.c.cfg.Profiles["m"]
	h.release(h.ready("busy"))
	h.drain()
	if got, want := h.c.whyNotEvictable(p, h.inst("busy"), 0), "busy is in its hold (ready 0s of 30s)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	h.advance(10 * time.Second)
	if got, want := h.c.whyNotEvictable(p, h.inst("busy"), 0), "busy is in its hold (ready 10s of 30s)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestEvictHeldWords_Busy(t *testing.T) {
	h := heldWordsHarness(t)
	p := h.c.cfg.Profiles["m"]
	g := h.ready("busy")
	h.advance(time.Hour)
	if got, want := h.c.whyNotEvictable(p, h.inst("busy"), 0), "busy is busy (1 in flight) and the request has waited 0s of drain_after 1m0s"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := h.c.whyNotEvictable(p, h.inst("busy"), h.cfg.Defaults.DrainAfter); got != "" {
		t.Fatalf("at drain_after: got %q, want \"\"", got)
	}
	_ = g
}

func TestEvictHeldWords_StateNotReady(t *testing.T) {
	h := heldWordsHarness(t)
	p := h.c.cfg.Profiles["m"]
	g := h.ready("busy")
	h.advance(time.Hour)
	h.c.insts["busy"].state = stDraining
	if got, want := h.c.whyNotEvictable(p, h.inst("busy"), time.Hour), "busy is draining"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	_ = g
}

// whyNotEvictable says "" exactly for an instance evictables offers.
func TestEvictHeldWords_AgreesWithEvictables(t *testing.T) {
	offered := func(h *harness, clock time.Duration) bool {
		return slices.ContainsFunc(h.c.evictables(h.c.cfg.Profiles["m"], clock), func(e placer.Evictable) bool { return e.Instance == "busy" })
	}
	check := func(name string, h *harness, clock time.Duration) {
		t.Helper()
		why := h.c.whyNotEvictable(h.c.cfg.Profiles["m"], h.inst("busy"), clock)
		if (why == "") != offered(h, clock) {
			t.Fatalf("%s: whyNotEvictable %q but evictables offers it: %v", name, why, offered(h, clock))
		}
	}
	hold := heldWordsHarness(t)
	hold.release(hold.ready("busy"))
	hold.drain()
	check("hold", hold, 0)

	busy := heldWordsHarness(t)
	g := busy.ready("busy")
	busy.advance(time.Hour)
	check("busy at 0", busy, 0)
	check("busy at drain_after", busy, busy.cfg.Defaults.DrainAfter)
	_ = g

	idle := heldWordsHarness(t)
	idle.release(idle.ready("busy"))
	idle.advance(time.Minute) // past its hold, well inside its ttl
	check("idle", idle, 0)
}

func TestEvictHeldWords_NoEvictableText(t *testing.T) {
	h := heldWordsHarness(t)
	p := h.c.cfg.Profiles["m"]
	text, names := h.c.noEvictableText(p, 0)
	if text != "eviction held back: no loaded model to evict" || names != nil {
		t.Fatalf("none loaded: %q %v", text, names)
	}
	h.release(h.ready("busy"))
	h.drain()
	text, names = h.c.noEvictableText(p, 0)
	if want := "eviction held back: no loaded model can be evicted for it now: busy is in its hold (ready 0s of 30s)"; text != want {
		t.Fatalf("got %q, want %q", text, want)
	}
	if !slices.Equal(names, []string{"busy"}) {
		t.Fatalf("names %v", names)
	}
}

func TestEvictHeldWords_VictimsWords(t *testing.T) {
	h := heldWordsHarness(t)
	g := h.ready("busy")
	if got, want := h.c.victimsWords([]string{"busy"}), "busy (busy, 1 in flight)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	h.release(g)
	h.advance(10 * time.Second)
	if got, want := h.c.victimsWords([]string{"busy", "gone"}), "busy (idle 10s), gone"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := h.c.victimsWords(nil); got != "" {
		t.Fatalf("no victims: %q", got)
	}
}

// noteHeld logs once per key (rule and model names, no figures), keeps the
// latest text, and changes nothing else.
func TestEvictHeldWords_NoteHeldLogsOncePerKey(t *testing.T) {
	h := heldWordsHarness(t)
	e := &entry{prof: h.c.cfg.Profiles["m"]}
	changed := h.c.changed
	count := func() int { return len(h.logs.find("eviction held back", "profile", "m")) }
	h.c.noteHeld(e, heldNoEvictable, []string{"busy"}, "x1")
	h.c.noteHeld(e, heldNoEvictable, []string{"busy"}, "x2")
	if count() != 1 {
		t.Fatalf("%d log records, want 1", count())
	}
	if e.held.text != "x2" || e.held.key != "no_evictable:busy" || e.held.rule != heldNoEvictable {
		t.Fatalf("held %+v", e.held)
	}
	h.c.noteHeld(e, heldTightFit, []string{"busy"}, "x3")
	h.c.noteHeld(e, heldNoEvictable, []string{"other"}, "x4")
	if count() != 3 {
		t.Fatalf("%d log records, want 3", count())
	}
	r := h.logs.find("eviction held back", "rule", heldTightFit)
	if len(r) != 1 || r[0].Attrs["reason"] != "x3" {
		t.Fatalf("tight fit record %+v", r)
	}
	for _, k := range []string{"profile", "rule", "reason", "waited", "waiters"} {
		if _, ok := r[0].Attrs[k]; !ok {
			t.Fatalf("record lacks %q: %v", k, r[0].Attrs)
		}
	}
	if h.c.changed != changed {
		t.Fatal("noteHeld set c.changed")
	}
	if !strings.HasPrefix(heldPrefix, "eviction held back") {
		t.Fatalf("prefix %q", heldPrefix)
	}
}
