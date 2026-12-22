package bench

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/benchspec"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/supervise"
)

// activeRun is the run being executed.
type activeRun struct {
	mu       sync.Mutex
	run      *Run
	plan     *runPlan
	cancelCh chan struct{}
	// cancelBy and cancelWhy: who cancelled the run and why (under mu)
	cancelBy, cancelWhy string
	cancelOnce          sync.Once
	reason              string
	timedOut            bool
	loaded              map[string]bool // profiles this run loaded and has not unloaded yet
	total               int
	done                int
	counts              RunCounts      // outcomes so far (the progress document)
	step                map[string]any // the step in flight (the first one, for a parallel step)
	paused              string         // why the run is paused, when it is

	// progress model (progress.go)
	items    []*itemPlan
	cur      int                    // the suite entry in flight; -1 before the first
	tracks   map[string]*benchTrack // by benchmark id
	lastEmit time.Time
	maxPct   float64
	env      Environment
	hosts    map[string]string // node id to host name, from the status
}

func (a *activeRun) cancel(reason string) {
	a.cancelOnce.Do(func() {
		func() {
			a.mu.Lock()
			defer supervise.Unlocked("bench", a.mu.Unlock)
			a.reason = reason
		}()
		close(a.cancelCh)
	})
}

func (a *activeRun) cancelled() bool {
	select {
	case <-a.cancelCh:
		return true
	default:
		return false
	}
}

func (a *activeRun) cancelReason() string {
	a.mu.Lock()
	defer supervise.Unlocked("bench", a.mu.Unlock)
	return a.reason
}

func (a *activeRun) snapshot() *Run {
	a.mu.Lock()
	defer supervise.Unlocked("bench", a.mu.Unlock)
	cp := *a.run
	return &cp
}

func (a *activeRun) progress() map[string]any {
	a.mu.Lock()
	defer supervise.Unlocked("bench", a.mu.Unlock)
	p := map[string]any{"steps_total": a.total, "steps_done": a.done}
	if a.step != nil {
		p["step"] = a.step
	}
	if a.paused != "" {
		p["paused_because"] = a.paused
	}
	return p
}

func (a *activeRun) setRun(f func(r *Run)) {
	func() {
		a.mu.Lock()
		defer supervise.Unlocked("bench", a.mu.Unlock)
		f(a.run)
	}()
}

func (a *activeRun) markLoaded(profile string, v bool) {
	func() {
		a.mu.Lock()
		defer supervise.Unlocked("bench", a.mu.Unlock)
		if v {
			a.loaded[profile] = true
		} else {
			delete(a.loaded, profile)
		}
	}()
}

func (a *activeRun) loadedSet() map[string]bool {
	a.mu.Lock()
	defer supervise.Unlocked("bench", a.mu.Unlock)
	out := make(map[string]bool, len(a.loaded))
	for k := range a.loaded {
		out[k] = true
	}
	return out
}

// suiteExec carries one run through its suite.
type suiteExec struct {
	m    *Manager
	a    *activeRun
	base map[string]*Step // the baseline run's steps by benchmark id
}

// sleep waits for d or until the run is cancelled; false means cancelled.
func (x *suiteExec) sleep(d time.Duration) bool {
	if d <= 0 {
		return !x.a.cancelled()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-x.a.cancelCh:
		return false
	}
}

func (m *Manager) execute(ctx context.Context, q *queued) {
	r := q.run
	ar := &activeRun{run: r, plan: q.plan, cancelCh: make(chan struct{}), loaded: map[string]bool{}, cur: -1, tracks: map[string]*benchTrack{}}
	for _, it := range q.plan.Suite.Benchmarks {
		ar.total += len(leafBenchmarks(q.plan, it))
	}
	ar.items = m.planItems(q.plan)
	ar.env = Environment{SchedulerVersion: m.o.Version}
	func() {
		m.mu.Lock()
		defer supervise.Unlocked("bench", m.mu.Unlock)
		m.cur = ar
	}()
	defer func() {
		m.mu.Lock()
		defer supervise.Unlocked("bench", m.mu.Unlock)
		m.cur = nil
	}()
	fin := make(chan struct{})
	defer close(fin)
	go func() {
		select {
		case <-ctx.Done():
			ar.cancel("scheduler shutting down")
		case <-fin:
		}
	}()
	maxRun := m.maxRun()
	maxTimer := time.AfterFunc(maxRun, func() {
		func() {
			ar.mu.Lock()
			defer supervise.Unlocked("bench", ar.mu.Unlock)
			ar.timedOut = true
		}()
		ar.cancel(fmt.Sprintf("the run took longer than max_run_minutes (%s)", maxRun))
	})
	defer maxTimer.Stop()

	x := &suiteExec{m: m, a: ar, base: map[string]*Step{}}
	// Whatever this run loaded is unloaded at the end, however it ended (a
	// failure included: deferred, so it runs while the panic unwinds).
	cleanup := sync.OnceFunc(x.cleanup)
	defer cleanup()
	now := m.o.Now().UnixMilli()
	ar.setRun(func(r *Run) { r.State, r.StartedAt = RunRunning, now })
	if err := m.o.Store.SetRunState(r.ID, RunRunning, now, 0, ""); err != nil {
		m.log.Error("cannot start a benchmark run", "run", r.ID, "err", err)
	}
	// The baseline: the run asked for, else the previous completed run of the suite.
	var baseRun *Run
	if r.BaselineRunID != "" {
		baseRun, _ = m.o.Store.GetRun(r.BaselineRunID)
	} else if prev, err := m.o.Store.PreviousCompletedOf(runKind(r), runTarget(r), r.ID); err == nil && prev != nil {
		baseRun = prev
		ar.setRun(func(r *Run) { r.BaselineRunID = prev.ID })
		m.o.Store.SetRunSummary(r.ID, nil, prev.ID)
	}
	if baseRun != nil {
		for i := range baseRun.Steps {
			st := &baseRun.Steps[i]
			if _, dup := x.base[st.BenchmarkID]; !dup {
				x.base[st.BenchmarkID] = st
			}
		}
	}
	x.captureEnv()
	m.publishRun(ar.snapshot())
	m.emitProgress(ar, true)
	tickCtx, tickDone := context.WithCancel(context.Background())
	defer tickDone()
	// Keeps the progress message coming (twice a second) while nothing else
	// changes; a failure restarts it alone.
	supervise.Go(tickCtx, supervise.Spec{Name: "bench.progress", Policy: supervise.Restart}, func(ctx context.Context) {
		t := time.NewTicker(progressEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.emitProgress(ar, false)
			case <-ctx.Done():
				return
			}
		}
	})
	startData := map[string]any{"bench_run": r.ID, "suite": r.SuiteID, "steps": ar.total, "trigger": r.Trigger, "baseline": ar.snapshot().BaselineRunID}
	if st := q.plan.Start; st != nil && (st.By != "" || st.Comment != "") {
		startData["started_by"], startData["start_comment"] = st.By, st.Comment
	}
	what := "suite"
	if r.BenchmarkID != "" {
		what, startData["benchmark"], startData["kind"] = "benchmark", r.BenchmarkID, RunKindBenchmark
	}
	m.record(history.TBenchRunStarted, history.Info, "", fmt.Sprintf("Benchmark run %s of %s %s started (%d steps).", r.ID, what, r.SuiteName, ar.total), startData)

	suite := q.plan.Suite
	var steps []*Step
	state, errText := RunCompleted, ""
	items := suite.Benchmarks
run:
	for i, it := range items {
		if ar.cancelled() {
			break
		}
		if i > 0 && !x.sleep(suite.Cooldown()) {
			break
		}
		if suite.WaitsForIdle() {
			switch x.waitIdle(suite.IdleWait()) {
			case idleCancelled:
				break run
			case idleTimeout:
				state, errText = RunSkipped, fmt.Sprintf("the scheduler was not idle within idle_wait_s (%s): something else was using it", suite.IdleWait())
				break run
			}
		}
		func() {
			ar.mu.Lock()
			defer supervise.Unlocked("bench", ar.mu.Unlock)
			ar.cur = i
			supervise.Point("bench.cur", ar.run.ID) // test hook, under ar.mu
		}()
		supervise.Point("bench.item", ar.run.ID)
		got := x.runItem(i, it)
		steps = append(steps, got...)
		if suite.StopOnFailure {
			for _, st := range got {
				if st.Outcome == OutcomeRefusedByExclusion {
					continue // not a failure: the configuration keeps the machine out
				}
				if st.Outcome == OutcomeError || (st.Expect != nil && !st.Expect.Pass) {
					state, errText = RunFailed, fmt.Sprintf("stopped after %q did not pass (stop_on_failure)", st.BenchmarkID)
					break run
				}
			}
		}
	}
	// Steps that never ran are recorded as skipped, so the run shows the whole suite.
	ran := map[int]bool{}
	for _, st := range steps {
		ran[st.Idx] = true
	}
	for i, it := range items {
		if ran[i] {
			continue
		}
		for _, b := range leafBenchmarks(q.plan, it) {
			st := &Step{RunID: r.ID, Idx: i, BenchmarkID: b.ID, Name: b.Title(), Profile: b.Profile, State: StepSkipped, Outcome: OutcomeSkipped, Spec: b}
			if err := m.o.Store.AddStep(st); err == nil {
				steps = append(steps, st)
				func() {
					ar.mu.Lock()
					defer supervise.Unlocked("bench", ar.mu.Unlock)
					ar.counts.add(&factStep{outcome: OutcomeSkipped, state: StepSkipped})
				}()
			}
		}
	}
	cleanup()

	var timedOut bool
	func() {
		ar.mu.Lock()
		defer supervise.Unlocked("bench", ar.mu.Unlock)
		timedOut = ar.timedOut
	}()
	switch {
	case timedOut:
		state, errText = RunFailed, ar.cancelReason()
	case ar.cancelled():
		state, errText = RunCancelled, ar.cancelReason()
	}
	sum := &RunSummary{Steps: len(steps)}
	for _, st := range steps {
		if st.Outcome == OutcomeSkipped {
			continue
		}
		if st.Outcome == OutcomeRefusedByExclusion {
			sum.RefusedByExclusion++
			continue
		}
		sum.Ran++
		if st.Expect != nil && st.Expect.Pass {
			sum.Passed++
		} else {
			sum.Failed++
		}
		if st.Comparison != nil && st.Comparison.Regression {
			sum.Regressions++
		}
	}
	end := m.o.Now().UnixMilli()
	// The final environment is stored before the run is marked finished: a
	// reader that waits for the finished state must find the llama binary and
	// the workers the run saw, not the environment noted when it started.
	env := x.envSnapshot()
	if err := m.o.Store.SetRunEnv(r.ID, env); err != nil {
		m.log.Warn("cannot store a run environment", "run", r.ID, "err", err)
	}
	ar.setRun(func(r *Run) { r.Env = env })
	if err := m.o.Store.SetRunSummary(r.ID, sum, ""); err != nil {
		m.log.Warn("cannot store a run summary", "run", r.ID, "err", err)
	}
	if err := m.o.Store.SetRunState(r.ID, state, 0, end, errText); err != nil {
		m.log.Error("cannot finish a benchmark run", "run", r.ID, "err", err)
	}
	ar.setRun(func(r *Run) { r.State, r.FinishedAt, r.Error, r.Summary = state, end, errText, sum })
	m.publishRun(ar.snapshot())
	m.emitProgress(ar, true)
	var ids []string
	seenID := map[string]bool{}
	for _, st := range steps {
		if st.Outcome != OutcomeSkipped && !seenID[st.BenchmarkID] {
			seenID[st.BenchmarkID] = true
			ids = append(ids, st.BenchmarkID)
		}
	}
	m.emit(map[string]any{"kind": "aggregate_updated", "run_id": r.ID, "suite_id": r.SuiteID, "state": state, "benchmarks": ids})
	sev := history.Info
	if state == RunFailed || sum.Failed > 0 || sum.Regressions > 0 {
		sev = history.Warn
	}
	summary := fmt.Sprintf("Benchmark run %s %s: %d steps, %d passed, %d failed", r.ID, state, sum.Steps, sum.Passed, sum.Failed)
	if sum.RefusedByExclusion > 0 {
		summary += fmt.Sprintf(", %d not judged (refused by an exclusion)", sum.RefusedByExclusion)
	}
	summary += fmt.Sprintf(", %d regressions.", sum.Regressions)
	if errText != "" {
		summary += " " + strings.TrimRight(errText, ".") + "."
	}
	data := map[string]any{"bench_run": r.ID, "suite": r.SuiteID, "state": state, "error": errText,
		"steps": sum.Steps, "passed": sum.Passed, "failed": sum.Failed, "refused_by_exclusion": sum.RefusedByExclusion, "regressions": sum.Regressions, "duration_s": float64(end-r.QueuedAt) / 1000}
	if r.BenchmarkID != "" {
		data["benchmark"], data["kind"] = r.BenchmarkID, RunKindBenchmark
	}
	func() {
		ar.mu.Lock()
		defer supervise.Unlocked("bench", ar.mu.Unlock)
		if state == RunCancelled && (ar.cancelBy != "" || ar.cancelWhy != "") {
			data["cancelled_by"], data["cancel_comment"] = ar.cancelBy, ar.cancelWhy
		}
	}()
	m.record(history.TBenchRunFinished, sev, "", summary, data)
}

// leafBenchmarks are the plain benchmarks an item runs (a parallel step expands to its members).
func leafBenchmarks(p *runPlan, it benchspec.SuiteItem) []*benchspec.Benchmark {
	b := it.Inline
	if b == nil {
		b = p.Benchmarks[it.Ref]
	}
	if b == nil {
		return nil
	}
	if !b.IsParallel() {
		return []*benchspec.Benchmark{b}
	}
	var out []*benchspec.Benchmark
	for _, id := range b.Parallel {
		if mb := p.Benchmarks[id]; mb != nil {
			out = append(out, mb)
		}
	}
	return out
}

// ---- idle ----

type idleResult int

const (
	idleOK idleResult = iota
	idleTimeout
	idleCancelled
)

// busy says why the scheduler is in use by something other than this run, or "".
// With evictOthers a model of someone else that is loaded and idle does not
// count: the run's load may make the scheduler unload it.
func busyReason(st *StatusInfo, ours map[string]bool, evictOthers bool, may func(string) bool) string {
	var why []string
	for _, in := range st.Instances {
		switch {
		case !ours[in.Profile] && evictOthers && in.State == "ready" && in.InFlight == 0 && in.Waiters == 0 && may != nil && !may(in.Profile):
			why = append(why, fmt.Sprintf("%s is ready and was not named among the models this run may unload", in.Profile))
		case !ours[in.Profile] && evictOthers && in.State == "ready" && in.InFlight == 0 && in.Waiters == 0:
		case !ours[in.Profile] && evictOthers && in.State == "ready":
			why = append(why, fmt.Sprintf("%s has %d requests in flight or waiting (not this run's)", in.Profile, in.InFlight+in.Waiters))
		case !ours[in.Profile]:
			why = append(why, fmt.Sprintf("%s is %s (not loaded by this run)", in.Profile, in.State))
		case in.InFlight > 0 || in.Waiters > 0:
			why = append(why, fmt.Sprintf("%s has %d requests in flight or waiting that are not this run's", in.Profile, in.InFlight+in.Waiters))
		}
	}
	if st.QueueLen > 0 {
		why = append(why, fmt.Sprintf("%d queue entries", st.QueueLen))
	}
	sort.Strings(why)
	return strings.Join(why, "; ")
}

// waitIdle waits until the scheduler has no instance this run did not load,
// no request in flight that is not this run's and nothing queued, for at most
// max. While it waits the run is paused.
func (x *suiteExec) waitIdle(max time.Duration) idleResult {
	deadline := time.Now().Add(max)
	paused := false
	defer func() {
		if paused {
			x.setPaused("")
			x.a.setRun(func(r *Run) { r.State = RunRunning })
			x.m.o.Store.SetRunState(x.a.run.ID, RunRunning, 0, 0, "")
			x.m.publishRun(x.a.snapshot())
		}
	}()
	for {
		if x.a.cancelled() {
			return idleCancelled
		}
		st, err := x.m.o.API.Status(context.Background())
		why := ""
		if err != nil {
			why = "the scheduler's status could not be read: " + err.Error()
		} else {
			why = busyReason(st, x.a.loadedSet(), x.a.plan.Suite.EvictsOthers(), x.a.plan.Start.mayEvict)
		}
		if why == "" {
			return idleOK
		}
		if !time.Now().Before(deadline) {
			return idleTimeout
		}
		if !paused {
			paused = true
			x.a.setRun(func(r *Run) { r.State = RunPaused })
			x.m.o.Store.SetRunState(x.a.run.ID, RunPaused, 0, 0, "")
			x.setPaused(why)
			x.m.publishRun(x.a.snapshot())
		} else {
			x.setPaused(why)
		}
		if !x.sleep(x.m.o.IdlePoll) {
			return idleCancelled
		}
	}
}

func (x *suiteExec) setPaused(why string) {
	func() {
		x.a.mu.Lock()
		defer supervise.Unlocked("bench", x.a.mu.Unlock)
		x.a.paused = why
	}()
}

// cleanup unloads every profile this run loaded and still has loaded.
func (x *suiteExec) cleanup() {
	loaded := x.a.loadedSet()
	var names []string
	for p := range loaded {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		ctx, cancel := context.WithTimeout(WithRun(context.Background(), x.a.run.ID), 30*time.Second)
		res, err := x.m.o.API.Unload(ctx, p, true)
		cancel()
		switch {
		case err != nil:
			x.m.log.Warn("benchmark run could not unload what it loaded", "profile", p, "err", err)
		case res.Status != 200:
			x.m.log.Warn("benchmark run could not unload what it loaded", "profile", p, "status", res.Status, "msg", res.Msg)
		}
		x.a.markLoaded(p, false)
	}
}

// ---- steps ----

type gate struct {
	n       int
	arrived sync.WaitGroup
	once    []sync.Once
	open    chan struct{}
}

func newGate(n int) *gate {
	g := &gate{n: n, once: make([]sync.Once, n), open: make(chan struct{})}
	g.arrived.Add(n)
	go func() { g.arrived.Wait(); close(g.open) }()
	return g
}

// arrive says member i is ready (idempotent); wait blocks until all are.
func (g *gate) arrive(i int) { g.once[i].Do(g.arrived.Done) }
func (g *gate) wait()        { <-g.open }

func (x *suiteExec) runItem(idx int, it benchspec.SuiteItem) []*Step {
	b := it.Inline
	if b == nil {
		b = x.a.plan.Benchmarks[it.Ref]
	}
	if !b.IsParallel() {
		return []*Step{x.runBenchmark(b, idx, "", nil, 0)}
	}
	members := leafBenchmarks(x.a.plan, it)
	g := newGate(len(members))
	out := make([]*Step, len(members))
	var wg sync.WaitGroup
	fan := supervise.NewFanout("bench.member") // one group's members count once toward escalation
	for i, mb := range members {
		fan.Go(&wg, func() {
			supervise.Point("bench.member", x.a.run.ID) // test hook, per run
			out[i] = x.runBenchmark(mb, idx, b.ID, g, i)
		}, func(any) { // a failure ends this member with an error; the others are not held at the gate
			out[i] = &Step{RunID: x.a.run.ID, Idx: idx, Group: b.ID, BenchmarkID: mb.ID, Name: mb.Title(), Profile: mb.Profile,
				State: StepFailed, Outcome: OutcomeError, Error: "internal error"}
			g.arrive(i)
		})
	}
	wg.Wait()
	return out
}

// maxRun is the run time limit for a run starting now: the setting as it is
// now (MaxRunSetting), else the limit given at start.
func (m *Manager) maxRun() time.Duration {
	if m.o.MaxRunSetting != nil {
		if d := m.o.MaxRunSetting(); d > 0 {
			return d
		}
	}
	return m.o.MaxRun
}
