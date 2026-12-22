package scheduler

import (
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// memLastFileStore is a NeedStore with last-file rows, in memory
// (memProjStore is in projection_key_test.go).
type memLastFileStore struct {
	memProjStore
	last map[string]needstore.LastFile
}

func (m *memLastFileStore) AllLastFile() ([]needstore.LastFile, error) {
	var out []needstore.LastFile
	for _, r := range m.last {
		out = append(out, r)
	}
	return out, nil
}

func (m *memLastFileStore) PutLastFile(r needstore.LastFile) error {
	if m.last == nil {
		m.last = map[string]needstore.LastFile{}
	}
	m.last[r.Node] = r
	return nil
}

// fcrConsole is reloadConsole (rules_reloadcache_test.go) with an optional
// store restored and node a's cache figure and boot id set.
func fcrConsole(t *testing.T, st NeedStore, boot string) *harness {
	h := reloadConsole(t, true, 2.7, 2.9)
	if st != nil {
		h.c.restoreNeeds(st)
	}
	h.view.modify("a", func(n *core.Node) { n.CachedMiB, n.CachedKnown, n.BootID = 6959, true, boot })
	h.viewChanged()
	return h
}

// fcrLoad loads profile on node a until ready, then unloads it (as
// TestReloadPlanCacheLastFile does).
func fcrLoad(h *harness, profile string) {
	h.t.Helper()
	w := h.request(profile)
	h.launched(WorkerResult{LaunchIDs: map[core.NodeID]string{"a": "l-" + profile}})
	h.healthy(profile)
	h.release(h.granted(w))
	if err := h.c.unload(profile, false); err != nil {
		h.t.Fatalf("unload %s: %v", profile, err)
	}
	h.step(evTick{})
	h.wantState(profile, "absent")
	h.advance(4 * time.Second)
}

func storedM(boot string) *memLastFileStore {
	return &memLastFileStore{last: map[string]needstore.LastFile{"a": {Node: "a", File: "m.gguf", BootID: boot}}}
}

// A load that becomes ready with a store attached queues one row for its
// node with the file and the node's boot id.
func TestFileCacheRestartReadyLoadQueuesRow(t *testing.T) {
	st := &memLastFileStore{}
	h := fcrConsole(t, st, "b1")
	fcrLoad(h, "m")
	ops := h.c.takeNeedOps()
	var got []needOp
	for _, op := range ops {
		if op.lastFile != nil {
			got = append(got, op)
		}
	}
	if len(got) != 1 {
		t.Fatalf("last-file ops %+v", got)
	}
	op := got[0]
	if op.lastFile.Node != "a" || op.lastFile.File != "m.gguf" || op.lastFile.BootID != "b1" || op.lastFile.At.IsZero() ||
		op.shapeDelete() || op.key() != "\x00lastfile\x00a" {
		t.Fatalf("op %+v key %q", *op.lastFile, op.key())
	}
	applyNeedOps(st, ops, nil)
	if st.last["a"].File != "m.gguf" {
		t.Fatalf("stored %+v", st.last)
	}
}

// Without a store nothing is queued and the plan still names the file.
func TestFileCacheRestartNoStoreNoRow(t *testing.T) {
	h := fcrConsole(t, nil, "b1")
	fcrLoad(h, "m")
	for _, op := range h.c.takeNeedOps() {
		if op.lastFile != nil {
			t.Fatalf("queued without a store: %+v", *op.lastFile)
		}
	}
	if r := h.c.dryPlan("m").ReloadFromCache[0]; r.CacheLastFile != "m.gguf" {
		t.Fatalf("plan %+v", r)
	}
}

// After a restart on the same boot the stored file is used.
func TestFileCacheRestartSameBootRestored(t *testing.T) {
	h := fcrConsole(t, storedM("b1"), "b1")
	r := h.c.dryPlan("m").ReloadFromCache[0]
	if r.CacheLastFile != "m.gguf" || r.CacheNote != CacheNoteSameFile || r.CacheOccupied {
		t.Fatalf("plan %+v", r)
	}
	if !h.c.warmFor("a", h.cfg.Profiles["m"]) {
		t.Fatal("not warm")
	}
}

// The node rebooted (another boot id): the stored file is not used.
func TestFileCacheRestartOtherBootIgnored(t *testing.T) {
	h := fcrConsole(t, storedM("b1"), "b2")
	r := h.c.dryPlan("m").ReloadFromCache[0]
	if r.CacheLastFile != "" || r.CacheNote != CacheNoteUnknown || !r.CacheOccupied {
		t.Fatalf("plan %+v", r)
	}
	if h.c.warmFor("a", h.cfg.Profiles["m"]) {
		t.Fatal("warm on another boot")
	}
}

// An unknown boot id on either side: not used.
func TestFileCacheRestartUnknownBootIgnored(t *testing.T) {
	for _, stored := range []string{"b1", ""} {
		h := fcrConsole(t, storedM(stored), "")
		if r := h.c.dryPlan("m").ReloadFromCache[0]; r.CacheLastFile != "" {
			t.Fatalf("stored boot %q: plan %+v", stored, r)
		}
		if h.c.warmFor("a", h.cfg.Profiles["m"]) {
			t.Fatalf("stored boot %q: warm", stored)
		}
	}
}

// A load that becomes ready in the new run replaces the restored row.
func TestFileCacheRestartLiveLoadWins(t *testing.T) {
	h := fcrConsole(t, storedM("b1"), "b1")
	h.llama("other", 3000)
	fcrLoad(h, "other")
	r := h.c.dryPlan("m").ReloadFromCache[0]
	if r.CacheLastFile != "other.gguf" || r.CacheNote != "last load on this node was other.gguf" {
		t.Fatalf("plan %+v", r)
	}
	if _, ok := h.c.restoredLast["a"]; ok {
		t.Fatal("restored row kept")
	}
}

// Restored facts never change any profile's plan action, and a warm node
// that is short of memory is still not chosen.
func TestFileCacheRestartNeverChangesAction(t *testing.T) {
	build := func(st NeedStore) *harness {
		h := stableHarness(t, stableTol)
		if st != nil {
			h.c.restoreNeeds(st)
		}
		fleet := stableFleet(nil, 0)
		for i := range fleet {
			fleet[i].BootID = "boot-" + string(fleet[i].ID)
		}
		fleet[1].FreeMiB = 4500 // short for small, as in TestStable_ShortWarmConsoleNotChosen
		h.nodes(fleet...)
		h.viewChanged()
		return h
	}
	rows := map[string]needstore.LastFile{}
	for _, n := range stableFleet(nil, 0) {
		file := "mid.gguf"
		if n.ID == "ps5-b" {
			file = "small.gguf"
		}
		rows[string(n.ID)] = needstore.LastFile{Node: string(n.ID), File: file, BootID: "boot-" + string(n.ID)}
	}
	plain, restored := build(nil), build(&memLastFileStore{last: rows})
	if !restored.c.warmFor("ps5-b", restored.cfg.Profiles["small"]) {
		t.Fatal("the restored row is not used")
	}
	for name := range plain.cfg.Profiles {
		if a, b := plain.c.dryPlan(name).Action, restored.c.dryPlan(name).Action; a != b {
			t.Fatalf("%s: action %s without restored facts, %s with them", name, a, b)
		}
	}
	if got := restored.c.dryPlan("small"); len(got.Placement) == 0 || got.Placement[0].ID == "ps5-b" {
		t.Fatalf("short warm node chosen: %+v", got.Placement)
	}
}
