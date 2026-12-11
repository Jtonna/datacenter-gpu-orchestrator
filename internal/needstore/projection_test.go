package needstore

import (
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
)

func projSample(key, shape string) Projection {
	return Projection{Key: key, Shape: shape, Doc: ProjectionDoc{Schema: ProjectionSchema, Key: json.RawMessage(`{"shape":"` + shape + `"}`),
		Profile: "q", Argv: []string{"--model", "m.gguf", "--fit-print", "on"}, Env: []string{"CUDA_VISIBLE_DEVICES="},
		Devices: []ProjectionDevice{{Name: "RPC0", Kind: "vulkan-14912", Node: "a", ProjectionFigures: ProjectionFigures{ModelMiB: 2684, ContextMiB: 150, ComputeMiB: 111}},
			{Name: "RPC1", Kind: "vulkan-14912", Node: "b", ProjectionFigures: ProjectionFigures{ModelMiB: 10000, ContextMiB: 1051, ComputeMiB: 203}}},
		Host: ProjectionFigures{ModelMiB: 303, ComputeMiB: 12}, LlamaBuild: "aaaaaaa1", Release: "0.1.12", ModelBytes: 13000 << 20, MeasuredAt: t0, ToolMS: 2100}}
}

// The release before this build (the five ledgers of the per-device build)
// opens the file this build wrote, and this build opens it again with the
// rows kept.
func olderLedgers(db interface {
	Write(func(*sql.Tx) error) error
}) error {
	return db.Write(func(tx *sql.Tx) error {
		for _, l := range []struct {
			table string
			list  []func(*sql.Tx) error
		}{{"needs_migrations", migrations}, {"needs_shape_migrations", shapeMigrations}, {"needs_host_migrations", hostMigrations},
			{"needs_host_count_migrations", hostCountMigrations}, {"needs_device_migrations", deviceMigrations}} {
			if err := migrate(tx, l.table, l.list); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestProjection_OwnLedgerAndTheWayBack(t *testing.T) {
	db := openDB(t)
	if err := olderLedgers(db); err != nil {
		t.Fatal(err)
	}
	st, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if v := ledger(t, db, "needs_projection_migrations"); !slices.Equal(v, []int{1, 2}) {
		t.Fatalf("ledger %v", v)
	}
	for _, p := range []Projection{projSample("k1", "S"), projSample("k2", "S"), projSample("k3", "T")} {
		if err := st.PutProjection(p); err != nil {
			t.Fatal(err)
		}
	}
	got, skipped, err := st.AllProjection()
	if err != nil || len(got) != 3 || len(skipped) != 0 {
		t.Fatalf("rows %+v skipped %v err %v", got, skipped, err)
	}
	if d := got[0].Doc; got[0].Key != "k1" || d.Devices[1].Node != "b" || d.Devices[1].ModelMiB != 10000 || d.Host.ModelMiB != 303 ||
		!d.MeasuredAt.Equal(t0) || d.ToolMS != 2100 || d.LlamaBuild != "aaaaaaa1" || string(d.Key) != `{"shape":"S"}` {
		t.Fatalf("round trip %+v", got[0])
	}
	// Put replaces the row of its key.
	p := projSample("k1", "S")
	p.Doc.Devices[0].ContextMiB = 999
	if err := st.PutProjection(p); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.AllProjection(); len(got) != 3 || got[0].Doc.Devices[0].ContextMiB != 999 {
		t.Fatalf("replace %+v", got)
	}
	if err := olderLedgers(db); err != nil {
		t.Fatalf("the release before: %v", err)
	}
	if _, err := Open(db); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("S"); err != nil {
		t.Fatal(err)
	}
	if left, _, _ := st.AllProjection(); len(left) != 1 || left[0].Shape != "T" {
		t.Fatalf("after Delete(S) %+v", left)
	}
	if err := st.DeleteProjection("k3"); err != nil {
		t.Fatal(err)
	}
	if left, _, _ := st.AllProjection(); len(left) != 0 {
		t.Fatalf("after DeleteProjection %+v", left)
	}
}

func TestProjection_RefusesAndSkipsUnusableRows(t *testing.T) {
	st, err := Open(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	bad := []func(*Projection){
		func(p *Projection) { p.Key = "" },
		func(p *Projection) { p.Doc.Schema = 1 },
		func(p *Projection) { p.Doc.Devices = nil },
		func(p *Projection) { p.Doc.LlamaBuild = "" },
		func(p *Projection) { p.Doc.ModelBytes = 0 },
		func(p *Projection) { p.Doc.Devices[0].Kind = "" },
		func(p *Projection) { p.Doc.Devices[1].ComputeMiB = -1 },
		func(p *Projection) { p.Doc.Host.ModelMiB = MaxProjectionMiB + 1 },
		func(p *Projection) { p.Doc.Host.LazyMiB = -1 },
		func(p *Projection) { p.Doc.Devices[0].SelfMiB = MaxProjectionMiB + 1 },
		func(p *Projection) { p.Doc.Devices[0].Draft = &ProjectionDraft{OutputMiB: -1} },
		func(p *Projection) {
			p.Doc.SelfCheck = &ProjectionSelfCheck{Devices: []ProjectionFigures{{ModelMiB: 1}}}
		},
		func(p *Projection) {
			p.Doc.SelfCheck = &ProjectionSelfCheck{Devices: []ProjectionFigures{{ModelMiB: 1}, {ContextMiB: -1}}}
		},
	}
	for i, f := range bad {
		p := projSample("k", "S")
		f(&p)
		if err := st.PutProjection(p); err == nil {
			t.Errorf("case %d stored", i)
		}
	}
	// A row another build wrote with another document version is skipped.
	if err := st.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO needs_projection (key, shape, devices, doc, measured_at, llama_build, model_bytes) VALUES ('x','S',2,'{"schema":9}',0,'b',1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, skipped, err := st.AllProjection()
	if err != nil || len(got) != 0 || len(skipped) != 1 || skipped[0].Profile != "x" {
		t.Fatalf("rows %+v skipped %+v err %v", got, skipped, err)
	}
}

func TestResidual_RoundTripAndDeleteByNode(t *testing.T) {
	st, err := Open(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	mk := func(node, build string, mib int) Residual {
		r := Residual{Node: node, LlamaBuild: build, LogHostMiB: 40, Release: "0.1.12", Profile: "q"}
		r.Add(HostReading{MiB: mib, At: t0, Cause: CauseLoad}, false)
		return r
	}
	for _, r := range []Residual{mk("a", "b1", 188), mk("a", "b2", 200), mk("b", "b1", 90)} {
		if err := st.PutResidual(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PutResidual(mk("a", "", 10)); err == nil {
		t.Fatal("stored a residual without a build")
	}
	if err := st.PutResidual(mk("a", "b1", MaxResidualMiB+1)); err == nil {
		t.Fatal("stored a residual over the cap")
	}
	got, err := st.AllResidual()
	if err != nil || len(got) != 3 || got[0].MiB != 188 || got[0].LogHostMiB != 40 || len(got[0].Readings) != 1 || got[2].Node != "b" {
		t.Fatalf("rows %+v %v", got, err)
	}
	// Put replaces the row of its node and build.
	if err := st.PutResidual(mk("a", "b1", 250)); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AllResidual(); len(got) != 3 || got[0].MiB != 250 {
		t.Fatalf("replace %+v", got)
	}
	if n, err := st.DeleteResidual("a"); err != nil || n != 2 {
		t.Fatalf("DeleteResidual %d %v", n, err)
	}
	if left, _ := st.AllResidual(); len(left) != 1 || left[0].Node != "b" {
		t.Fatalf("after DeleteResidual %+v", left)
	}
}

// A row of the tool's JSON form keeps its new figures, draft and object; a
// row written before them (no such fields) still loads, with them zero.
func TestProjection_JSONFiguresRoundTripAndOldRowsLoad(t *testing.T) {
	st, err := Open(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	p := projSample("k1", "S")
	p.Doc.Devices[0].OutputMiB, p.Doc.Devices[0].SelfMiB, p.Doc.Devices[0].ToolKind, p.Doc.Devices[0].Backend = 2, 3447, "gpu", "RPC"
	p.Doc.Devices[0].Draft = &ProjectionDraft{ModelMiB: 400, ContextMiB: 60, ComputeMiB: 40, SelfMiB: 500}
	p.Doc.Host = ProjectionFigures{ModelMiB: 11260, ComputeMiB: 55, OutputMiB: 1, SelfMiB: 328, ResidentMiB: 273, LazyMiB: 10987}
	p.Doc.LazySplit, p.Doc.FitBuild, p.Doc.Fit = true, "602c4ba02", json.RawMessage(`{"schema":"potluck-fit/1","future":1}`)
	if err := st.PutProjection(p); err != nil {
		t.Fatal(err)
	}
	// a row as the build before wrote it
	old := `{"schema":2,"key":{"shape":"S"},"profile":"q","argv":["--fit-print","on"],"env":[],` +
		`"devices":[{"name":"RPC0","kind":"vulkan-14912","model_mib":2684,"context_mib":150,"compute_mib":111}],` +
		`"host":{"model_mib":303,"context_mib":0,"compute_mib":12},"llama_build":"aaaaaaa1","release":"0.1.12","model_bytes":13631488000,"measured_at":"2026-01-01T00:00:00Z","tool_ms":5}`
	if err := st.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO needs_projection (key, shape, devices, doc, measured_at, llama_build, model_bytes) VALUES ('k0','S',1,?,0,'aaaaaaa1',13631488000)`, old)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, skipped, err := st.AllProjection()
	if err != nil || len(got) != 2 || len(skipped) != 0 {
		t.Fatalf("rows %+v skipped %v err %v", got, skipped, err)
	}
	o, n := got[0].Doc, got[1].Doc
	if o.LazySplit || o.FitBuild != "" || o.Fit != nil || o.Host.SelfMiB != 0 || o.Devices[0].DeviceMiB() != 2945 || o.Devices[0].Draft != nil {
		t.Fatalf("old row %+v", o)
	}
	d := n.Devices[0]
	if !n.LazySplit || n.FitBuild != "602c4ba02" || string(n.Fit) != `{"schema":"potluck-fit/1","future":1}` || d.DeviceMiB() != 3447 || d.OutputMiB != 2 ||
		d.ToolKind != "gpu" || d.Backend != "RPC" || d.Draft == nil || d.Draft.SelfMiB != 500 || n.Host.ResidentMiB != 273 || n.Host.LazyMiB != 10987 {
		t.Fatalf("new row %+v", n)
	}
}

// A self-check mark round-trips with the row; a row without one has none.
func TestProjection_SelfCheckRoundTrip(t *testing.T) {
	st, err := Open(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	p := projSample("k", "S")
	p.Doc.SelfCheck = &ProjectionSelfCheck{At: t0, Profile: "q", Reason: "b off by 900 MiB",
		Devices: []ProjectionFigures{{ModelMiB: 2684, ContextMiB: 150, ComputeMiB: 111}, {ModelMiB: 10900, ContextMiB: 1051, ComputeMiB: 203}}}
	if err := st.PutProjection(p); err != nil {
		t.Fatal(err)
	}
	if err := st.PutProjection(projSample("k2", "S")); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.AllProjection()
	if err != nil || len(got) != 2 {
		t.Fatalf("rows %+v err %v", got, err)
	}
	sc := got[0].Doc.SelfCheck
	if sc == nil || !sc.At.Equal(t0) || sc.Profile != "q" || sc.Reason != "b off by 900 MiB" || len(sc.Devices) != 2 || sc.Devices[1].ModelMiB != 10900 {
		t.Fatalf("self-check %+v", sc)
	}
	if got[1].Doc.SelfCheck != nil {
		t.Fatalf("a row without a mark has one: %+v", got[1].Doc.SelfCheck)
	}
}
