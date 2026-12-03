package needstore

import (
	"slices"
	"testing"
	"time"
)

// TestLastFileStoreRoundTrip: write two nodes, read back ordered by node.
func TestLastFileStoreRoundTrip(t *testing.T) {
	db := openDB(t)
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.PutLastFile(LastFile{Node: "n2", File: "b.gguf", BootID: "boot2", At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutLastFile(LastFile{Node: "n1", File: "a.gguf", BootID: "", At: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	got, err := st.AllLastFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2", len(got))
	}
	want := []LastFile{
		{Node: "n1", File: "a.gguf", BootID: "", At: t0.Add(time.Minute)},
		{Node: "n2", File: "b.gguf", BootID: "boot2", At: t0},
	}
	for i, w := range want {
		g := got[i]
		if g.Node != w.Node || g.File != w.File || g.BootID != w.BootID || !g.At.Equal(w.At) {
			t.Fatalf("row %d: %+v, want %+v", i, g, w)
		}
	}
}

// TestLastFileStorePutReplaces: second Put for the same node replaces.
func TestLastFileStorePutReplaces(t *testing.T) {
	st, err := Open(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.PutLastFile(LastFile{Node: "n1", File: "a.gguf", BootID: "boot1", At: t0}); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(time.Hour)
	if err := st.PutLastFile(LastFile{Node: "n1", File: "c.gguf", BootID: "boot2", At: t1}); err != nil {
		t.Fatal(err)
	}
	got, err := st.AllLastFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1", len(got))
	}
	if got[0].File != "c.gguf" || got[0].BootID != "boot2" || !got[0].At.Equal(t1) {
		t.Fatalf("after replace %+v", got[0])
	}
}

// TestLastFileStoreRefusesEmpty: empty node or file returns error, existing rows kept.
func TestLastFileStoreRefusesEmpty(t *testing.T) {
	db := openDB(t)
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.PutLastFile(LastFile{Node: "n1", File: "a.gguf", BootID: "b1", At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutLastFile(LastFile{Node: "", File: "x.gguf", BootID: "b", At: t0}); err == nil {
		t.Fatal("stored with empty node")
	}
	if err := st.PutLastFile(LastFile{Node: "n2", File: "", BootID: "b", At: t0}); err == nil {
		t.Fatal("stored with empty file")
	}
	got, err := st.AllLastFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1", len(got))
	}
	if got[0].Node != "n1" || got[0].File != "a.gguf" {
		t.Fatalf("row %+v, want n1/a.gguf", got[0])
	}
}

// TestLastFileStoreOwnLedger: older release opens the file, then this build
// writes, then the older release again, then this build again: no error,
// rows kept.
func TestLastFileStoreOwnLedger(t *testing.T) {
	db := openDB(t)
	if err := olderLedgers(db); err != nil {
		t.Fatal(err)
	}
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if v := ledger(t, db, "needs_lastfile_migrations"); !slices.Equal(v, []int{1}) {
		t.Fatalf("ledger %v", v)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := st.PutLastFile(LastFile{Node: "n1", File: "a.gguf", BootID: "b1", At: t0}); err != nil {
		t.Fatal(err)
	}
	if err := olderLedgers(db); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(db); err != nil {
		t.Fatal(err)
	}
	got, err := st.AllLastFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].File != "a.gguf" {
		t.Fatalf("after rollback reopen %+v", got)
	}
}
