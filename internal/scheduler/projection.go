package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/instance"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// Projected per-node memory (docs/design/projected-node-memory.md). For a
// placement of two or more nodes with no trusted per-node figures of its
// own, llama.cpp's llama-fit-params, run with the host's real arguments plus
// --fit-print json (on, for a build before the JSON form), says what each
// device takes: model, context, compute and output MiB. That projection becomes a per-node basis of its own, BasisProjected,
// below every figure a real load measured (peaks, learned per-node figures)
// and above the estimate (need x split fraction).
//
// This file keeps the projections: their key, trust, restore, forget and
// store writes. projshares.go turns one into per-node shares; projpass.go
// runs the tool; projresidual.go measures the device runtime beyond it.
//
// Any doubt keeps today's estimate: the setting off, a scope this version
// does not cover, the tool missing or of another build, a failed or
// implausible run, a row of another llama build or model file.

// BasisProjected is a reserved figure from a projection (reserve.go).
const BasisProjected = "projected"

// projRow is one projection, of this run or restored at start.
type projRow struct {
	needstore.Projection
	restored bool
	oracle   bool // made by the test oracle: not self-checked (selfcheck.go)
}

// projFail is a failed projection of one key, kept in memory only: no new
// run for that key until the llama build, the model file or the
// arguments change (each changes the key) or the shape is forgotten.
type projFail struct {
	shape  string
	reason string
	at     time.Time
}

// projState is what the core keeps about projections.
type projState struct {
	bin, build, toolErr string // fit_params_bin, its llama build, and why it cannot be used ("" when it can)

	rows      map[string]*projRow     // by key
	failed    map[string]projFail     // by key
	passes    map[uint64]*projPass    // running passes by job (projpass.go)
	residuals map[residKey]*hostOH    // measured device runtime by node and build (projresidual.go)
	stateOf   map[string]projectionAt // profile -> its last pass outcome, for the plan
	// oracle answers a projection no pass has made (tests only:
	// testProjectionOracle).
	oracle func(p *core.Profile, pl core.Placement, in projInput) *projRow
	// missing is, by profile, the placements a decision asked a projection
	// of and found none (by key): the next passes run for them
	// (projectionWaits).
	missing map[string]map[string]projWant
}

// residKey is a residual's key: the node and the llama build.
type residKey struct {
	node  core.NodeID
	build string
}

// projPass is one running projection: short worker launches on the
// placement's remote nodes (no expect_mib), the tool, then their stop.
type projPass struct {
	job     uint64
	profile string
	nodes   []core.NodeID
	in      projInput
	started time.Time
}

// projectionAt is the outcome of a profile's last pass.
type projectionAt struct {
	state, reason string
	at            time.Time
}

// ProjectionStore keeps projections and residuals (needstore.Store). A
// NeedStore without it keeps them for the run only.
type ProjectionStore interface {
	AllProjection() ([]needstore.Projection, []needstore.Skipped, error)
	PutProjection(needstore.Projection) error
	DeleteProjection(key string) error
	AllResidual() ([]needstore.Residual, error)
	PutResidual(needstore.Residual) error
}

// testProjectionOracle, when set (by the package's tests, never in a
// build), gives every new core an oracle: a projection no pass has made.
var testProjectionOracle func(c *schedCore, p *core.Profile, pl core.Placement, in projInput) *projRow

// projWant is a placement a decision found no projection of, with the
// profile it was asked for (a hosted copy is projected as itself).
type projWant struct {
	prof *core.Profile
	pl   core.Placement
}

// maxWants bounds the placements kept per profile in missing.
const maxWants = 8

// wantProjection notes that a decision on p asked for a projection of pl
// and found none.
func (c *schedCore) wantProjection(p *core.Profile, pl core.Placement, key string) {
	if key == "" || p.Kind != core.KindLlama {
		return
	}
	if c.proj.missing == nil {
		c.proj.missing = map[string]map[string]projWant{}
	}
	m := c.proj.missing[p.Name]
	if m == nil {
		m = map[string]projWant{}
		c.proj.missing[p.Name] = m
	}
	if _, ok := m[key]; ok || len(m) >= maxWants {
		return
	}
	m[key] = projWant{prof: p, pl: pl}
	c.changed = true // the queue looks at it in this step's pass, not at the next event
}

// projectionOn: every llama placement is decided on llama.cpp's
// projection (the placer rewrite: node_memory_projection is no longer read).
func (c *schedCore) projectionOn() bool { return true }

// toolReady says why the tool cannot be used now, or "".
func (c *schedCore) toolReady() string {
	switch {
	case c.proj.toolErr != "":
		return c.proj.toolErr
	case c.proj.bin == "" || c.proj.build == "":
		return "llama-fit-params was not checked at start"
	case !c.buildsAgree(c.proj.build):
		return fmt.Sprintf("llama-fit-params is llama build %s, not the host program's build %s", c.proj.build, c.llamaBuild)
	}
	return ""
}

// projectionScope says why placement pl of p is outside what is projected,
// or "": agents membership, a llama profile, on one node or many, hosted on
// the scheduler's machine or on a node, with a split that does not follow
// live budgets; node_memory_projection forced takes forced placements only.
func (c *schedCore) projectionScope(p *core.Profile, pl core.Placement) string {
	switch {
	case p.Kind != core.KindLlama:
		return "only a llama profile is projected"
	case len(pl.Nodes) == 0:
		return "the placement has no nodes"
	}
	return ""
}

// projKeyDoc is everything that changes a projection's answer; the key is
// its hash. It names device kinds, not nodes (core.Node.DeviceKind): nodes
// of one kind in the same positions take the same buffers, so one pass
// serves every node set of those kinds.
type projKeyDoc struct {
	Shape      string   `json:"shape"`
	Kinds      []string `json:"kinds"`     // --device order
	HostedAt   int      `json:"hosted_at"` // the host's position in that order when hosted on a node, else -1
	Argv       []string `json:"argv"`      // without the program; the model path relative, the RPC list as kinds
	Env        []string `json:"env"`
	LlamaBuild string   `json:"llama_build"`
	ModelBytes int64    `json:"model_bytes"`
}

// projInput is what one run of the tool for p on pl needs, and its key.
type projInput struct {
	key     string
	keyDoc  json.RawMessage
	shape   string
	argv    []string // as run, with the program
	stored  []string // argv as stored and keyed
	env     []string
	devices []string // the --device list as passed (line order of the tool's output)
	kinds   []string // the device kind of each line
	// order maps line i of the tool's output to placement node order[i]
	// (instance.DeviceOrder, instance.ProjectArgsHosted). A stored
	// projection is in device order; order places it on a placement.
	order []int
	// hostedAt is the line of the host's device for a host on a node, else -1.
	hostedAt int
	bytes    int64
}

// projectionInput builds the run of the tool for p on pl and its key.
// modelBytes is the model file's size. An error says why there is none.
func (c *schedCore) projectionInput(p *core.Profile, pl core.Placement, modelBytes int64) (projInput, error) {
	bin := c.proj.bin
	if bin == "" {
		bin = c.cfg.Defaults.FitParamsBin
	}
	if modelBytes <= 0 {
		return projInput{}, fmt.Errorf("the model file's size is not known")
	}
	in := projInput{shape: shapeOf(p), bytes: modelBytes, hostedAt: -1}
	// a plan's placement may not carry the addresses: the key names device
	// kinds, and a pass runs on the nodes' own addresses
	pl.Nodes = slices.Clone(pl.Nodes)
	for i, pn := range pl.Nodes {
		if pn.Addr == "" && !pn.Local {
			if n, ok := c.node(pn.ID); ok {
				pl.Nodes[i].Addr = n.Addr
			}
		}
	}
	var argv []string
	var err error
	if h := hostOf(p, pl); h != "" {
		// deviceorder.go: the hosted load names the host's device last
		// when its agent can (host_device_last)
		host := slices.IndexFunc(pl.Nodes, func(n core.PlacedNode) bool { return n.ID == h })
		last := c.deviceOrderOf(p, pl) == DeviceOrderHostLast
		argv, in.devices, in.order, err = instance.ProjectArgsHosted(*p, pl, host, last, c.cfg.Defaults.HostNoMmap, c.build, bin)
		in.hostedAt = slices.Index(in.order, host)
	} else {
		pl = c.withDeviceOrder(p, pl) // deviceorder.go: the order the load would run with
		argv, in.devices, err = instance.ProjectArgs(*p, pl, c.build, bin)
		in.order = instance.DeviceOrder(*p, pl, c.build)
	}
	if err != nil {
		return projInput{}, projArgsError{err}
	}
	if len(in.order) != len(pl.Nodes) {
		return projInput{}, fmt.Errorf("the device order does not cover the placement")
	}
	in.argv = argv
	in.env = append(instance.ChildEnvOverrides(*p, pl), c.projectionFileLoadEnv(pl)...)
	var remotes []string
	for _, j := range in.order {
		pn := pl.Nodes[j]
		kind := c.kindOf(pn.ID)
		if kind == "" {
			return projInput{}, fmt.Errorf("%s reports no device kind", c.nodeName(pn.ID))
		}
		in.kinds = append(in.kinds, kind)
		if !pn.Local || in.hostedAt >= 0 {
			remotes = append(remotes, kind)
		}
	}
	in.stored = slices.Clone(argv[1:])
	for i := 0; i+1 < len(in.stored); i++ {
		switch in.stored[i] {
		case "--model":
			in.stored[i+1] = p.Model
		case "--rpc":
			in.stored[i+1] = strings.Join(remotes, ",")
		}
	}
	// the key names the text form (--fit-print on): the JSON form prints the
	// same projection, so the rows made before it keep their keys
	keyArgv, _ := fitparams.TextArgv(in.stored)
	doc, err := json.Marshal(projKeyDoc{Shape: in.shape, Kinds: in.kinds, HostedAt: in.hostedAt, Argv: keyArgv, Env: in.env, LlamaBuild: c.llamaBuild, ModelBytes: modelBytes})
	if err != nil {
		return projInput{}, err
	}
	sum := sha256.Sum256(doc)
	in.key, in.keyDoc = hex.EncodeToString(sum[:]), doc
	return in, nil
}

// projArgsError is a placement whose load arguments cannot be built: no
// projection (and no load) can ever be made of it, unlike a node that has
// not reported its device kind yet.
type projArgsError struct{ err error }

func (e projArgsError) Error() string { return e.err.Error() }

// projectionFileLoadEnv is the host child's LLAMA_RPC_FILE_LOAD for a load
// with agent workers on pl (rpcFileLoadEnv), which the tool gets too.
func (c *schedCore) projectionFileLoadEnv(pl core.Placement) []string {
	for _, n := range pl.Nodes {
		if !n.Local {
			if c.cfg.Defaults.WorkerModelDir {
				return []string{EnvRPCFileLoad + "=required"}
			}
			return []string{EnvRPCFileLoad + "=0"}
		}
	}
	return nil
}

// projectionFor is the trusted projection of p on pl and its input, or why
// there is none. A row of another llama build is ignored (it neither raises
// nor lowers); so is one whose devices do not name pl's nodes in order.
func (c *schedCore) projectionFor(p *core.Profile, pl core.Placement, modelBytes int64) (*projRow, projInput, string) {
	if why := c.projectionScope(p, pl); why != "" {
		return nil, projInput{}, why
	}
	in, err := c.projectionInput(p, pl, modelBytes)
	if err != nil {
		return nil, in, err.Error()
	}
	row := c.proj.rows[in.key]
	if row == nil && c.proj.oracle != nil {
		if row = c.proj.oracle(p, pl, in); row != nil {
			row.oracle = true
		}
	}
	if row == nil {
		return nil, in, noProjectionYet
	}
	d := row.Doc
	if d.ModelBytes != modelBytes || len(d.Devices) != len(pl.Nodes) {
		return nil, in, "the projection is of another model file or device count"
	}
	for i, dev := range d.Devices {
		if dev.Kind != in.kinds[i] {
			return nil, in, "the projection names other device kinds"
		}
	}
	return row, in, ""
}

// kindOf is node id's device kind (core.Node.DeviceKind): the backend and
// total its agent reports, else (a node seen through the fleet view, or a
// figure fetched without it) its memory kind and total; "" for an unknown
// node.
func (c *schedCore) kindOf(id core.NodeID) string {
	n, ok := c.node(id)
	if !ok {
		return ""
	}
	if n.DeviceKind != "" {
		return n.DeviceKind
	}
	if k, ok := c.kinds[id]; ok {
		return k
	}
	switch {
	case n.Local:
		return core.DeviceKindOf("local", int64(n.TotalMiB))
	case n.SharedMemory:
		return core.DeviceKindOf("shared", int64(n.TotalMiB))
	}
	return core.DeviceKindOf("dedicated", int64(n.TotalMiB))
}

// noProjectionYet is projectionFor's answer when no projection of the key
// is kept.
const noProjectionYet = "no projection for this node set and split yet"

// putProjection keeps row and queues it for the store.
func (c *schedCore) putProjection(row *projRow) {
	if c.proj.rows == nil {
		c.proj.rows = map[string]*projRow{}
	}
	c.proj.rows[row.Key] = row
	delete(c.proj.failed, row.Key)
	for _, m := range c.proj.missing {
		delete(m, row.Key)
	}
	c.changed = true
	if c.persist {
		pr := row.Projection
		c.needOps = append(c.needOps, needOp{shape: row.Shape, proj: &pr})
	}
}

// restoreProjections reads the stored projections and residuals
// (restoreNeeds). A store that cannot be read only warns.
func (c *schedCore) restoreProjections(st NeedStore) {
	ps, ok := st.(ProjectionStore)
	if !ok {
		return
	}
	rows, skipped, err := ps.AllProjection()
	if err != nil {
		c.log.Warn("stored node memory projections cannot be read; each llama placement is projected again before its next load", "err", err)
	}
	if len(skipped) > 0 {
		c.log.Warn("some stored node memory projections were ignored", "count", len(skipped))
	}
	for _, r := range rows {
		if c.proj.rows == nil {
			c.proj.rows = map[string]*projRow{}
		}
		c.proj.rows[r.Key] = &projRow{Projection: r, restored: true}
	}
	res, err := ps.AllResidual()
	if err != nil {
		c.log.Warn("stored projection residuals cannot be read; projected loads plan with device_overhead_mib", "err", err)
	}
	for _, r := range res {
		if c.proj.residuals == nil {
			c.proj.residuals = map[residKey]*hostOH{}
		}
		c.proj.residuals[residKey{core.NodeID(r.Node), r.LlamaBuild}] = &hostOH{HostOverhead: r, restored: true}
	}
	if len(rows)+len(res) > 0 {
		c.log.Info("node memory projections restored", "projections", len(rows), "residuals", len(res))
	}
}

// forgetProjections drops shape's projections and failed runs in memory
// (the store's rows go with the shape's delete); it reports whether there
// were any.
func (c *schedCore) forgetProjections(shape string) bool {
	had := false
	for k, r := range c.proj.rows {
		if r.Shape == shape {
			delete(c.proj.rows, k)
			had = true
		}
	}
	for k, f := range c.proj.failed {
		if f.shape == shape {
			delete(c.proj.failed, k)
			had = true
		}
	}
	if had {
		c.changed = true
	}
	return had
}

// dropOtherModelProjections drops p's projections of a model file of
// another size than bytes (checkModelBytes), in memory and in the store.
func (c *schedCore) dropOtherModelProjections(p *core.Profile, bytes int64) {
	if bytes <= 0 {
		return
	}
	shape := shapeOf(p)
	for k, r := range c.proj.rows {
		if r.Shape == shape && r.Doc.ModelBytes != bytes {
			delete(c.proj.rows, k)
			c.changed = true
			if c.persist {
				c.needOps = append(c.needOps, needOp{shape: shape, projDel: k})
			}
			c.log.Info("node memory projection dropped: the model file changed", "profile", p.Name, "was_bytes", r.Doc.ModelBytes, "now_bytes", bytes)
		}
	}
}

// hasProjections: shape has projections in memory.
func (c *schedCore) hasProjections(shape string) bool {
	for _, r := range c.proj.rows {
		if r.Shape == shape {
			return true
		}
	}
	return false
}

// Values of PlanProjection.State.
const (
	ProjectionUsed      = "used"      // the plan's per-node figures are projected
	ProjectionNone      = "none"      // out of scope or not wanted: the reason says why
	ProjectionNotRun    = "not_run"   // wanted, not run yet (its nodes are in use)
	ProjectionRunning   = "running"   // a pass runs now
	ProjectionFailed    = "failed"    // the last run for this key failed
	ProjectionUntrusted = "untrusted" // a row is kept but its build is not the one in use
)

// setProjState keeps the outcome of a profile's last pass, for the plan.
func (c *schedCore) setProjState(profile, state, reason string) {
	if c.proj.stateOf == nil {
		c.proj.stateOf = map[string]projectionAt{}
	}
	c.proj.stateOf[profile] = projectionAt{state: state, reason: reason, at: c.now}
}
