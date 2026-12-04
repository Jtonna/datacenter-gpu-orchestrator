package bench

import (
	"sort"
)

type CompareSide struct {
	ID        string       `json:"id"`
	Number    int          `json:"number"`
	StartedAt int64        `json:"started_at"`
	Name      string       `json:"name"`
	Env       *Environment `json:"env"`
}
type CompareEnvRow struct {
	Key string `json:"key"`
	A   string `json:"a"`
	B   string `json:"b"`
}
type CompareUse struct {
	Use         string `json:"use"`
	BenchmarkID string `json:"benchmark_id"`
	Profile     string `json:"profile"`
	NodeCount   int    `json:"node_count"`
}
type CompareRow struct {
	Use         string   `json:"use"`
	BenchmarkID string   `json:"benchmark_id"`
	Profile     string   `json:"profile"`
	NodeCount   int      `json:"node_count"`
	Phase       string   `json:"phase"`
	PhaseIdx    int      `json:"phase_idx"`
	Metric      string   `json:"metric"`
	Node        string   `json:"node,omitempty"`
	Unit        string   `json:"unit"`
	A           *float64 `json:"a"`
	B           *float64 `json:"b"`
	Diff        *float64 `json:"diff"`
	Pct         *float64 `json:"pct"`
	NA          int      `json:"n_a"`
	NB          int      `json:"n_b"`
}
type RunComparison struct {
	A     CompareSide     `json:"a"`
	B     CompareSide     `json:"b"`
	Env   []CompareEnvRow `json:"env"`
	Rows  []CompareRow    `json:"rows"`
	OnlyA []CompareUse    `json:"only_a"`
	OnlyB []CompareUse    `json:"only_b"`
}

// useKey is a composite key for determining shared uses.
type useKey struct {
	use       string
	profile   string
	nodeCount int
}

// sideData collects measurements grouped by use and by key for one side.
type sideData struct {
	// use -> (profile, benchmarkID, nodeCount)
	uses      map[string]*CompareUse
	// composite useKey -> CompareUse (for shared-use matching)
	useByKey map[useKey]*CompareUse
	// set of composite useKeys seen
	useSet map[useKey]bool
	// keyAgg -> agg (mean and count)
	aggBySide map[keyAgg]*agg
}

// keyAgg is an internal grouping key for measurements.
type keyAgg struct {
	use         string
	profile     string
	nodeCount   int
	phaseIdx    int
	phaseName   string
	metric      string
	node        string
}

// agg holds the aggregated value and counts for one key on one side.
type agg struct {
	sum   float64
	count int
}

// metricPos returns the position of a metric name in Metrics.
// Returns (index, true) if found, or (len(Metrics)+offset, false) for unknown.
func metricPos(name string) int {
	for i, d := range Metrics {
		if d.Name == name {
			return i
		}
	}
	return len(Metrics)
}

// CompareRuns compares two runs' measurements, aligned on key.
// Returns nil when both sides have no measurements and no common uses.
func CompareRuns(a, b *Run, ma, mb []Measurement) *RunComparison {
	// Build side info.
	sideA := CompareSide{
		ID:        a.ID,
		Number:    a.Number,
		StartedAt: a.StartedAt,
		Name:      a.SuiteName,
		Env:       a.Env,
	}
	sideB := CompareSide{
		ID:        b.ID,
		Number:    b.Number,
		StartedAt: b.StartedAt,
		Name:      b.SuiteName,
		Env:       b.Env,
	}

	// Group measurements by key for each side.
	sd := sideData{
		uses:      make(map[string]*CompareUse),
		useByKey:  make(map[useKey]*CompareUse),
		aggBySide: make(map[keyAgg]*agg),
		useSet:    make(map[useKey]bool),
	}
	sdAgg(&sd, ma)

	sd2 := sideData{
		uses:      make(map[string]*CompareUse),
		useByKey:  make(map[useKey]*CompareUse),
		aggBySide: make(map[keyAgg]*agg),
		useSet:    make(map[useKey]bool),
	}
	sdAgg(&sd2, mb)

	// Build env rows.
	env := buildEnv(a.Env, b.Env)

	// Build rows and only lists.
	rows := make([]CompareRow, 0)
	onlyA := make([]CompareUse, 0)
	onlyB := make([]CompareUse, 0)

	// Collect all useKeys from both sides.
	allUseKeys := make(map[useKey]bool)
	for uk := range sd.useSet {
		allUseKeys[uk] = true
	}
	for uk := range sd2.useSet {
		allUseKeys[uk] = true
	}

	// Separate shared uses and only-A / only-B uses.
	var sharedKeys []useKey
	for uk := range allUseKeys {
		if sd.useSet[uk] && sd2.useSet[uk] {
			sharedKeys = append(sharedKeys, uk)
		}
	}
	sort.Slice(sharedKeys, func(i, j int) bool {
		ui := sharedKeys[i]
		uj := sharedKeys[j]
		if ui.use != uj.use {
			return ui.use < uj.use
		}
		if ui.profile != uj.profile {
			return ui.profile < uj.profile
		}
		return ui.nodeCount < uj.nodeCount
	})

	for _, uk := range sharedKeys {
		useInfo := sd.useByKey[uk]
		// Find all keys for this use on side A
		var keysA []keyAgg
		for k := range sd.aggBySide {
			if k.use == uk.use && k.profile == uk.profile && k.nodeCount == uk.nodeCount {
				keysA = append(keysA, k)
			}
		}
		var keysB []keyAgg
		for k := range sd2.aggBySide {
			if k.use == uk.use && k.profile == uk.profile && k.nodeCount == uk.nodeCount {
				keysB = append(keysB, k)
			}
		}

		// Merge keys (both sides)
		keySet := make(map[keyAgg]bool)
		for _, k := range keysA {
			keySet[k] = true
		}
		for _, k := range keysB {
			keySet[k] = true
		}

		for k := range keySet {
			aAgg, hasA := sd.aggBySide[k]
			bAgg, hasB := sd2.aggBySide[k]

			// Find metric definition for unit
			unit := ""
			for _, d := range Metrics {
				if d.Name == k.metric {
					unit = d.Unit
					break
				}
			}

			row := CompareRow{
				Use:         uk.use,
				BenchmarkID: useInfo.BenchmarkID,
				Profile:     useInfo.Profile,
				NodeCount:   useInfo.NodeCount,
				Phase:       k.phaseName,
				PhaseIdx:    k.phaseIdx,
				Metric:      k.metric,
				Node:        k.node,
				Unit:        unit,
			}

			if hasA {
				v := aAgg.sum / float64(aAgg.count)
				row.A = &v
				row.NA = aAgg.count
			}
			if hasB {
				v := bAgg.sum / float64(bAgg.count)
				row.B = &v
				row.NB = bAgg.count
			}

			// Only compute diff/pct when both sides present
			if hasA && hasB {
				if row.A != nil && row.B != nil {
					diff := *row.B - *row.A
					row.Diff = &diff
					if *row.A != 0 {
						pct := diff / *row.A * 100
						row.Pct = &pct
					}
				}
			}

			rows = append(rows, row)
		}
	}

	// Only-A uses
	for uk := range sd.useSet {
		if !sd2.useSet[uk] {
			onlyA = append(onlyA, *sd.useByKey[uk])
		}
	}
	sort.Slice(onlyA, func(i, j int) bool {
		if onlyA[i].Use != onlyA[j].Use {
			return onlyA[i].Use < onlyA[j].Use
		}
		if onlyA[i].Profile != onlyA[j].Profile {
			return onlyA[i].Profile < onlyA[j].Profile
		}
		return onlyA[i].NodeCount < onlyA[j].NodeCount
	})

	// Only-B uses
	for uk := range sd2.useSet {
		if !sd.useSet[uk] {
			onlyB = append(onlyB, *sd2.useByKey[uk])
		}
	}
	sort.Slice(onlyB, func(i, j int) bool {
		if onlyB[i].Use != onlyB[j].Use {
			return onlyB[i].Use < onlyB[j].Use
		}
		if onlyB[i].Profile != onlyB[j].Profile {
			return onlyB[i].Profile < onlyB[j].Profile
		}
		return onlyB[i].NodeCount < onlyB[j].NodeCount
	})

	// Sort rows: use, profile, nodeCount, phaseIdx (so -1 first), phaseName,
	// metric position (known first), node
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Use != rows[j].Use {
			return rows[i].Use < rows[j].Use
		}
		if rows[i].Profile != rows[j].Profile {
			return rows[i].Profile < rows[j].Profile
		}
		if rows[i].NodeCount != rows[j].NodeCount {
			return rows[i].NodeCount < rows[j].NodeCount
		}
		if rows[i].PhaseIdx != rows[j].PhaseIdx {
			return rows[i].PhaseIdx < rows[j].PhaseIdx
		}
		if rows[i].Phase != rows[j].Phase {
			return rows[i].Phase < rows[j].Phase
		}
		ip := metricPos(rows[i].Metric)
		jp := metricPos(rows[j].Metric)
		if ip != jp {
			return ip < jp
		}
		return rows[i].Node < rows[j].Node
	})

	return &RunComparison{
		A:     sideA,
		B:     sideB,
		Env:   env,
		Rows:  rows,
		OnlyA: onlyA,
		OnlyB: onlyB,
	}
}

func sdAgg(sd *sideData, meas []Measurement) {
	for _, m := range meas {
		// Use is Variant when set, else BenchmarkID
		use := m.BenchmarkID
		if m.Variant != "" {
			use = m.Variant
		}
		uk := useKey{use: use, profile: m.Profile, nodeCount: m.NodeCount}
		if !sd.useSet[uk] {
			sd.useSet[uk] = true
			sd.uses[use] = &CompareUse{
				Use:         use,
				BenchmarkID: m.BenchmarkID,
				Profile:     m.Profile,
				NodeCount:   m.NodeCount,
			}
			sd.useByKey[uk] = sd.uses[use]
		}
		// PhaseIdx: *m.Phase or -1
		phaseIdx := -1
		if m.Phase != nil {
			phaseIdx = *m.Phase
		}
		// Phase name: PhaseLabel when Phase is set (non-nil), else PhaseType when Phase is nil.
		// When Phase is nil, use "step".
		var phaseName string
		if m.Phase != nil {
			phaseName = m.PhaseLabel
			if phaseName == "" {
				phaseName = m.PhaseType
			}
		} else {
			phaseName = "step"
		}

		k := keyAgg{
			use:       use,
			profile:   m.Profile,
			nodeCount: m.NodeCount,
			phaseIdx:  phaseIdx,
			phaseName: phaseName,
			metric:    m.Metric,
			node:      m.Node,
		}
		a, ok := sd.aggBySide[k]
		if !ok {
			a = &agg{}
			sd.aggBySide[k] = a
		}
		a.sum += m.Value
		a.count++
	}
}

func buildEnv(ea, eb *Environment) []CompareEnvRow {
	result := make([]CompareEnvRow, 0)
	// Three fixed fields in order
	result = append(result, CompareEnvRow{
		Key: "scheduler_version",
		A:   envField(ea, "scheduler_version"),
		B:   envField(eb, "scheduler_version"),
	})
	result = append(result, CompareEnvRow{
		Key: "config_revision",
		A:   envField(ea, "config_revision"),
		B:   envField(eb, "config_revision"),
	})
	result = append(result, CompareEnvRow{
		Key: "llama_binary",
		A:   envField(ea, "llama_binary"),
		B:   envField(eb, "llama_binary"),
	})
	// workers: sorted node names joined with ", "
	result = append(result, CompareEnvRow{
		Key: "workers",
		A:   envWorkers(ea),
		B:   envWorkers(eb),
	})
	// rpc_server_version per node of either run
	nodeVersions := make(map[string]string)
	if ea != nil {
		for _, w := range ea.Workers {
			nodeVersions[w.Node] = w.RPCServerVersion
		}
	}
	if eb != nil {
		for _, w := range eb.Workers {
			nodeVersions[w.Node] = w.RPCServerVersion
		}
	}
	var nodes []string
	for n := range nodeVersions {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)
	for _, n := range nodes {
		result = append(result, CompareEnvRow{
			Key: "rpc_server_version " + n,
			A:   envNodeRPC(ea, n),
			B:   envNodeRPC(eb, n),
		})
	}
	return result
}

func envField(e *Environment, field string) string {
	if e == nil {
		return ""
	}
	switch field {
	case "scheduler_version":
		return e.SchedulerVersion
	case "config_revision":
		return e.ConfigRevision
	case "llama_binary":
		return e.LlamaBinary
	}
	return ""
}

func envWorkers(e *Environment) string {
	if e == nil {
		return ""
	}
	nodes := make([]string, 0, len(e.Workers))
	for _, w := range e.Workers {
		nodes = append(nodes, w.Node)
	}
	sort.Strings(nodes)
	// Deduplicate and join
	seen := make(map[string]bool)
	var unique []string
	for _, n := range nodes {
		if !seen[n] {
			seen[n] = true
			unique = append(unique, n)
		}
	}
	// Already sorted due to sort above
	var result string
	for i, n := range unique {
		if i > 0 {
			result += ", "
		}
		result += n
	}
	return result
}

func envNodeRPC(e *Environment, node string) string {
	if e == nil {
		return ""
	}
	for _, w := range e.Workers {
		if w.Node == node {
			return w.RPCServerVersion
		}
	}
	return ""
}
