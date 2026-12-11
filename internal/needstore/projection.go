package needstore

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// Projected per-node memory (scheduler projection.go, docs/design/
// projected-node-memory.md): what llama.cpp's llama-fit-params said each
// device of a placement would take, one row per projection key (a hash of
// everything that changes the answer: the shape, the node set in device
// order, the split weights, the arguments, the environment, the llama
// build and the model file's size). And the device runtime a ready load
// showed beyond its projection, one row per (node, llama build), by the
// keep-the-higher rule of HostOverhead.Add.
//
// Both tables live under a ledger of their own, needs_projection_migrations;
// releases before it never look at them and open the file as before.
// Delete(shape) drops the shape's projections; DeleteResidual(node) a
// node's residuals.

// ProjectionSchema is the version of ProjectionDoc this build writes and
// reads. 2: keyed by device kind, not node (the placer rewrite); version 1
// rows are deleted by migration 2.
const ProjectionSchema = 2

// MaxProjectionMiB bounds one figure of a projection (fitparams.MaxMiB).
const MaxProjectionMiB = 1 << 20

// ProjectionFigures is one line of a projection, in MiB. The fields after
// ComputeMiB come from the tool's JSON form (fitparams) and are absent on
// rows written before it (zero): OutputMiB is the graph's output buffer,
// SelfMiB what stays resident (model + context + compute + output, any
// draft included; on a text row model + context + compute), and on the
// host line ResidentMiB and LazyMiB split ModelMiB into the resident part
// and the tensors read on demand (ProjectionDoc.LazySplit). Draft is a
// draft model's part, already in SelfMiB.
type ProjectionFigures struct {
	ModelMiB    int              `json:"model_mib"`
	ContextMiB  int              `json:"context_mib"`
	ComputeMiB  int              `json:"compute_mib"`
	OutputMiB   int              `json:"output_mib,omitempty"`
	SelfMiB     int              `json:"self_mib,omitempty"`
	ResidentMiB int              `json:"resident_mib,omitempty"`
	LazyMiB     int              `json:"lazy_mib,omitempty"`
	ScratchMiB  int              `json:"scratch_mib,omitempty"` // backend run-time memory, not in SelfMiB
	Draft       *ProjectionDraft `json:"draft,omitempty"`
}

// ProjectionDraft is a draft model's buffers in a projection line, in MiB.
type ProjectionDraft struct {
	ModelMiB   int `json:"model_mib"`
	ContextMiB int `json:"context_mib"`
	ComputeMiB int `json:"compute_mib"`
	OutputMiB  int `json:"output_mib"`
	SelfMiB    int `json:"self_mib"`
	ScratchMiB int `json:"scratch_mib,omitempty"`
}

// DeviceMiB is what the line's device holds: SelfMiB when the row has it,
// else (a row written before it) model + context + compute.
func (f ProjectionFigures) DeviceMiB() int {
	if f.SelfMiB > 0 {
		return f.SelfMiB
	}
	return f.ModelMiB + f.ContextMiB + f.ComputeMiB
}

// ProjectionDevice is one device line with the device kind it stands for
// (core.Node.DeviceKind) and, for reading only, the node the pass ran on.
// ToolKind and Backend are what the tool's JSON form says of the device
// (gpu, cpu, ...; CUDA, RPC, ...), for reading only.
type ProjectionDevice struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Node     string `json:"node,omitempty"`
	ToolKind string `json:"tool_kind,omitempty"`
	Backend  string `json:"backend,omitempty"`
	ProjectionFigures
}

// ProjectionDoc is the stored document of one projection.
type ProjectionDoc struct {
	Schema     int                `json:"schema"`
	Key        json.RawMessage    `json:"key"` // the readable key the row's hash was taken of
	Profile    string             `json:"profile"`
	Argv       []string           `json:"argv"` // as run, the model path relative, without the program
	Env        []string           `json:"env"`
	Devices    []ProjectionDevice `json:"devices"`
	Host       ProjectionFigures  `json:"host"`
	LlamaBuild string             `json:"llama_build"`
	Release    string             `json:"release"`
	ModelBytes int64              `json:"model_bytes"`
	MeasuredAt time.Time          `json:"measured_at"`
	ToolMS     int64              `json:"tool_ms"`
	// LazySplit: the Host line's model is reported as ResidentMiB and
	// LazyMiB apart (the tool's JSON form); a row without it (text form, or
	// written before it) is charged by the model's own tensor list.
	LazySplit bool `json:"lazy_split,omitempty"`
	// ScratchKnown: the lines carry the backends' scratch (fitparams);
	// NCtx and FlashAttn as the tool printed them (workers' flash-attention
	// dequant buffer, projshares.go).
	ScratchKnown bool `json:"scratch_known,omitempty"`
	NCtx         int  `json:"n_ctx,omitempty"`
	FlashAttn    bool `json:"flash_attn,omitempty"`
	KVQuant      bool `json:"kv_quant,omitempty"`
	// FitBuild is the build commit the tool's JSON form named; Fit is that
	// object as printed, fields this build does not read included.
	FitBuild string          `json:"fit_build,omitempty"`
	Fit      json.RawMessage `json:"fit,omitempty"`
	// SelfCheck is set when a load planned with this projection logged
	// per-device buffers that disagreed with it (the scheduler's self-check
	// after a load is ready): the key is planned with the logged figures
	// from then on. The key holds the llama build, so a new build starts
	// over. A build before it ignores the field.
	SelfCheck *ProjectionSelfCheck `json:"self_check,omitempty"`
}

// ProjectionSelfCheck is a projection a load's log disagreed with: when,
// which profile's load, why, and what the log put on each device, in the
// row's device order (model, context and compute only).
type ProjectionSelfCheck struct {
	At      time.Time           `json:"at"`
	Profile string              `json:"profile"`
	Reason  string              `json:"reason"`
	Devices []ProjectionFigures `json:"devices"`
}

// Projection is one stored row.
type Projection struct {
	Key   string // the hash
	Shape string
	Doc   ProjectionDoc
}

// Residual is one node's measured device runtime beyond a projection for
// one llama build. Shape and Devices are not used; MiB is the figure in
// force and LogHostMiB the log's part of the latest reading.
type Residual = HostOverhead

// MaxResidualMiB is the largest residual kept. The residual is the device
// runtime beyond the projected model, context and compute buffers: the
// driver's own allocations, a few hundred MiB on the devices seen (about
// 190 MiB measured by hand on a shared-memory console, against a 600 MiB
// stand-in). A reading above this says the free figure moved for another
// reason (another process, memory not given back), not the runtime: it is
// discarded and the figure in force (or device_overhead_mib) stays.
const MaxResidualMiB = 1536

var projectionMigrations = []func(*sql.Tx) error{
	execMigration(`
CREATE TABLE needs_projection (
  key          TEXT PRIMARY KEY,
  shape        TEXT NOT NULL,
  devices      INTEGER NOT NULL,
  doc          TEXT NOT NULL,
  measured_at  INTEGER NOT NULL,
  llama_build  TEXT NOT NULL,
  model_bytes  INTEGER NOT NULL
);
CREATE TABLE needs_projection_residual (
  node         TEXT NOT NULL,
  llama_build  TEXT NOT NULL,
  mib          INTEGER NOT NULL,
  log_part_mib INTEGER NOT NULL,
  measured_at  INTEGER NOT NULL,
  release      TEXT NOT NULL,
  profile      TEXT NOT NULL,
  cause        TEXT NOT NULL,
  readings     TEXT NOT NULL,
  PRIMARY KEY (node, llama_build)
);
`),
	// the placer rewrite: projections are keyed by device kind; the rows
	// keyed by node are not read again
	execMigration(`DELETE FROM needs_projection;`),
}

// usableProjection says why d cannot be used, or "".
func usableProjection(d ProjectionDoc) string {
	if d.Schema != ProjectionSchema {
		return fmt.Sprintf("document version %d, this build reads %d", d.Schema, ProjectionSchema)
	}
	if len(d.Devices) < 1 || d.LlamaBuild == "" || d.ModelBytes <= 0 {
		return "no usable projection"
	}
	figs := []ProjectionFigures{d.Host}
	for _, x := range d.Devices {
		if x.Kind == "" {
			return "a device without a kind"
		}
		figs = append(figs, x.ProjectionFigures)
	}
	if sc := d.SelfCheck; sc != nil {
		if len(sc.Devices) != len(d.Devices) {
			return "a self-check of another device count"
		}
		figs = append(figs, sc.Devices...)
	}
	for _, f := range figs {
		vs := []int{f.ModelMiB, f.ContextMiB, f.ComputeMiB, f.OutputMiB, f.SelfMiB, f.ResidentMiB, f.LazyMiB}
		if dr := f.Draft; dr != nil {
			vs = append(vs, dr.ModelMiB, dr.ContextMiB, dr.ComputeMiB, dr.OutputMiB, dr.SelfMiB)
		}
		for _, v := range vs {
			if v < 0 || v > MaxProjectionMiB {
				return "a figure out of range"
			}
		}
	}
	return ""
}

// PutProjection stores p, replacing the row of its key.
func (s *Store) PutProjection(p Projection) error {
	if p.Key == "" || p.Shape == "" {
		return fmt.Errorf("projection: no key or shape")
	}
	if why := usableProjection(p.Doc); why != "" {
		return fmt.Errorf("projection %s: not storable: %s", p.Key, why)
	}
	doc, err := json.Marshal(p.Doc)
	if err != nil {
		return err
	}
	return s.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO needs_projection (key, shape, devices, doc, measured_at, llama_build, model_bytes) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET shape = excluded.shape, devices = excluded.devices, doc = excluded.doc,
		measured_at = excluded.measured_at, llama_build = excluded.llama_build, model_bytes = excluded.model_bytes`,
			p.Key, p.Shape, len(p.Doc.Devices), string(doc), ms(p.Doc.MeasuredAt), p.Doc.LlamaBuild, p.Doc.ModelBytes)
		return err
	})
}

// AllProjection returns every usable row, ordered by shape and key, and
// the keys of the rows it skipped with why (left in place).
func (s *Store) AllProjection() ([]Projection, []Skipped, error) {
	rows, err := s.db.DB().Query(`SELECT key, shape, doc FROM needs_projection ORDER BY shape, key`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []Projection
	var skipped []Skipped
	for rows.Next() {
		var p Projection
		var doc string
		if err := rows.Scan(&p.Key, &p.Shape, &doc); err != nil {
			return nil, nil, err
		}
		why := ""
		if err := json.Unmarshal([]byte(doc), &p.Doc); err != nil {
			why = "unreadable: " + err.Error()
		} else {
			why = usableProjection(p.Doc)
		}
		if why != "" {
			skipped = append(skipped, Skipped{Profile: p.Key, Reason: why})
			continue
		}
		out = append(out, p)
	}
	return out, skipped, rows.Err()
}

// DeleteProjection drops the row of one key; no row is not an error.
func (s *Store) DeleteProjection(key string) error {
	return s.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM needs_projection WHERE key = ?`, key)
		return err
	})
}

func usableResidual(mib int) bool { return mib >= 0 && mib <= MaxResidualMiB }

// PutResidual stores r, replacing the row of its node and llama build.
func (s *Store) PutResidual(r Residual) error {
	if r.Node == "" || r.LlamaBuild == "" || !usableResidual(r.MiB) {
		return fmt.Errorf("projection residual %d MiB for node %q: not storable (0 to %d MiB, with a node and a llama build)", r.MiB, r.Node, MaxResidualMiB)
	}
	rs := r.Readings
	if rs == nil {
		rs = []HostReading{}
	}
	doc, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	return s.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO needs_projection_residual (node, llama_build, mib, log_part_mib, measured_at, release, profile, cause, readings)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(node, llama_build) DO UPDATE SET mib = excluded.mib, log_part_mib = excluded.log_part_mib, measured_at = excluded.measured_at,
		release = excluded.release, profile = excluded.profile, cause = excluded.cause, readings = excluded.readings`,
			r.Node, r.LlamaBuild, r.MiB, r.LogHostMiB, ms(r.MeasuredAt), r.Release, r.Profile, r.Cause, string(doc))
		return err
	})
}

// AllResidual returns every usable row, ordered by node and llama build.
func (s *Store) AllResidual() ([]Residual, error) {
	rows, err := s.db.DB().Query(`SELECT node, llama_build, mib, log_part_mib, measured_at, release, profile, cause, readings
		FROM needs_projection_residual ORDER BY node, llama_build`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Residual
	for rows.Next() {
		var r Residual
		var at int64
		var doc string
		if err := rows.Scan(&r.Node, &r.LlamaBuild, &r.MiB, &r.LogHostMiB, &at, &r.Release, &r.Profile, &r.Cause, &doc); err != nil {
			return nil, err
		}
		r.MeasuredAt = fromMS(at)
		if json.Unmarshal([]byte(doc), &r.Readings) != nil {
			r.Readings = nil
		}
		if usableResidual(r.MiB) {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// DeleteResidual drops node's rows (every llama build); it reports how
// many there were.
func (s *Store) DeleteResidual(node string) (int, error) {
	n := 0
	err := s.db.Write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM needs_projection_residual WHERE node = ?`, node)
		if err != nil {
			return err
		}
		c, _ := res.RowsAffected()
		n = int(c)
		return nil
	})
	return n, err
}
