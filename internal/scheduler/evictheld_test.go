package scheduler

import (
	"strings"
	"testing"
	"time"
)

func TestWhyNotEvictable_BusyBeforeDrainAfter(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]

	g := h.ready("busy")
	if in := h.inst("busy"); in.inFlight != 1 {
		t.Fatalf("busy.inFlight = %d, want 1", in.inFlight)
	}

	// Advance past hold so the hold check doesn't fire first.
	h.advance(31 * time.Second)

	// Directly check whyNotEvictable with clock=0.
	why := h.c.whyNotEvictable(p, h.inst("busy"), 0)
	if why == "" {
		t.Fatal("whyNotEvictable should return non-empty for busy instance with clock=0")
	}
	if !strings.Contains(why, "busy") {
		t.Fatalf("whyNotEvictable = %q should mention busy", why)
	}
	if !strings.Contains(why, "in flight") {
		t.Fatalf("whyNotEvictable = %q should mention in flight", why)
	}
	_ = g
}

func TestWhyNotEvictable_BusyWithDrainAfter(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]
	_ = p

	g := h.ready("busy")
	if in := h.inst("busy"); in.inFlight != 1 {
		t.Fatalf("busy.inFlight = %d, want 1", in.inFlight)
	}

	// Advance past hold so the hold check doesn't fire first.
	h.advance(31 * time.Second)

	// With clock >= drain_after (60s), busy IS evictable.
	why := h.c.whyNotEvictable(p, h.inst("busy"), 61*time.Second)
	if why != "" {
		t.Fatalf("whyNotEvictable with clock=61s should be empty for busy, got %q", why)
	}
	_ = g
}

func TestWhyNotEvictable_StateNotReady(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]
	_ = p

	g := h.ready("busy")
	if in := h.inst("busy"); in.inFlight != 1 {
		t.Fatalf("busy.inFlight = %d, want 1", in.inFlight)
	}

	// Advance past hold so the hold check doesn't fire first.
	h.advance(31 * time.Second)

	// Make it draining: set state manually.
	h.c.insts["busy"].state = stDraining

	why := h.c.whyNotEvictable(p, h.inst("busy"), 0)
	if why == "" {
		t.Fatal("whyNotEvictable should return non-empty for draining instance")
	}
	if !strings.Contains(why, "draining") {
		t.Fatalf("whyNotEvictable = %q should mention draining", why)
	}
	_ = g
}

func TestNoEvictableText_NoneLoaded(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]

	text, names := h.c.noEvictableText(p, 0)
	if text != heldPrefix+"no loaded model to evict" {
		t.Fatalf("noEvictableText = %q, want %q", text, heldPrefix+"no loaded model to evict")
	}
	if names != nil {
		t.Fatalf("names = %v, want nil", names)
	}
	_ = p
}

func TestNoEvictableText_AllHeld(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]

	g := h.ready("busy")
	if in := h.inst("busy"); in.inFlight != 1 {
		t.Fatalf("busy.inFlight = %d, want 1", in.inFlight)
	}

	// Advance past hold so the hold check doesn't fire first.
	h.advance(31 * time.Second)

	text, names := h.c.noEvictableText(p, 0)
	if !strings.Contains(text, "no loaded model can be evicted") {
		t.Fatalf("noEvictableText = %q, want it to say no loaded model can be evicted", text)
	}
	if len(names) != 1 || names[0] != "busy" {
		t.Fatalf("names = %v, want [\"busy\"]", names)
	}
	_ = g
}

func TestNoEvictableText_MixedHeld(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]

	g := h.ready("busy")
	if in := h.inst("busy"); in.inFlight != 1 {
		t.Fatalf("busy.inFlight = %d, want 1", in.inFlight)
	}

	// Advance past hold so the hold check doesn't fire first.
	h.advance(31 * time.Second)

	// busy is in flight (clock=0 < drain_after) => not evictable
	text, names := h.c.noEvictableText(p, 0)
	if !strings.Contains(text, "busy") {
		t.Fatalf("noEvictableText = %q should mention busy", text)
	}
	_ = names
	_ = g
}

func TestVictimsWords(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("idleModel", 8000)
	h.llama("busyModel", 8000)

	gIdle := h.ready("idleModel")
	_ = gIdle
	gBusy := h.ready("busyModel")
	_ = gBusy

	// busyModel is inFlight=1 after ready. Make it inFlight=2.
	h.c.insts["busyModel"].inFlight++
	if h.c.insts["busyModel"].inFlight != 2 {
		t.Fatalf("busyModel.inFlight = %d, want 2", h.c.insts["busyModel"].inFlight)
	}

	victims := []string{"idleModel", "busyModel", "missing"}
	words := h.c.victimsWords(victims)
	if !strings.Contains(words, "idleModel") {
		t.Fatalf("victimsWords %q should mention idleModel", words)
	}
	if !strings.Contains(words, "(idle") {
		t.Fatalf("victimsWords %q should contain idle status for idleModel", words)
	}
	if !strings.Contains(words, "busyModel") {
		t.Fatalf("victimsWords %q should mention busyModel", words)
	}
	if !strings.Contains(words, "busy") {
		t.Fatalf("victimsWords %q should contain busy status for busyModel", words)
	}
	if !strings.Contains(words, "missing") {
		t.Fatalf("victimsWords %q should mention missing", words)
	}
	_ = gIdle
	_ = gBusy
}

func TestNoteHeld_LogsOncePerKey(t *testing.T) {
	h := newHarness(t).nodes(ps5("a", 2, 15000))
	h.llama("busy", 8000)
	h.llama("m", 8000)
	p := h.c.cfg.Profiles["m"]
	_ = p

	g := h.ready("busy")
	// Advance past hold.
	h.advance(31 * time.Second)
	h.request("m")
	e := h.entry("m")

	names := []string{"busy"}
	h.c.noteHeld(e, heldNoEvictable, names, "busy is busy (1 in flight)")
	if !e.heldLogged[heldNoEvictable+":busy"] {
		t.Fatal("heldLogged should have key after first noteHeld")
	}
	if e.held.rule != heldNoEvictable {
		t.Fatalf("held.rule = %q, want %q", e.held.rule, heldNoEvictable)
	}

	h.c.noteHeld(e, heldNoEvictable, names, "busy is busy (1 in flight)")
	if !e.heldLogged[heldNoEvictable+":busy"] {
		t.Fatal("heldLogged should still have key")
	}
	if e.held.rule != heldNoEvictable {
		t.Fatalf("held.rule = %q, want %q", e.held.rule, heldNoEvictable)
	}

	differentNames := []string{"other"}
	h.c.noteHeld(e, heldNoEvictable, differentNames, "other is busy (1 in flight)")
	if !e.heldLogged[heldNoEvictable+":other"] {
		t.Fatal("heldLogged should have new key")
	}
	_ = g
}
