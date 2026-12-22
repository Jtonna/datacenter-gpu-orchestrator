package bench

// The context_fill phase (B8, slice F1): a conversation that fills the
// model's context to a share of its size with generated filler, one turn per
// mark, reading every machine's available memory after each turn, so the
// memory the context takes per token is measured rather than guessed. The
// last turn asks back the facts planted in the filler. A stop line keeps the
// machines safe: before a turn, a machine that would fall below it with the
// turn's expected growth stops the step; during a turn, a sample below it
// cuts the turn off. The step then fails, and the model is unloaded.

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/benchspec"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/supervise"
)

// FillResult is what a context_fill phase filled and read.
type FillResult struct {
	Ctx int `json:"ctx"`
	// CtxServed is the context per slot the model server itself reports
	// (/props, read by the scheduler after the load), checked before the
	// first turn; nil when the scheduler does not know it. CtxNote is what
	// the scheduler says about the context (the instance's or the plan's
	// ctx_note).
	CtxServed *int   `json:"ctx_served,omitempty"`
	CtxNote   string `json:"ctx_note,omitempty"`
	Parallel  int    `json:"parallel,omitempty"`
	FillPct   int    `json:"fill_pct"`
	MarksPct  []int  `json:"marks_pct"`
	Seed      int64  `json:"seed"`
	// The filler as sent (its hash covers the paragraphs in order, joined by a blank line).
	FillerSHA256 string `json:"filler_sha256"`
	FillerChars  int    `json:"filler_chars"`
	// TemplateTokens is what the chat template added to the first turn
	// (its prompt tokens less the tokenizer's count of its text).
	TemplateTokens *int `json:"template_tokens,omitempty"`
	StopLineMiB    int  `json:"stop_available_mib"`
	// TargetTokens is fill_pct of the context; ReachedTokens the tokens held
	// after the last turn that finished.
	TargetTokens  int    `json:"target_tokens"`
	ReachedTokens int    `json:"reached_tokens"`
	Recall        int    `json:"recall"` // facts planted and asked back
	RecallCorrect *int   `json:"recall_correct,omitempty"`
	Answer        string `json:"answer,omitempty"` // the last turn's answer (first 2,000 characters)
	// FinishReason and ReasoningChars are the last turn's finish_reason and
	// the length of its reasoning_content; RecallNote says why a recall is
	// not a result (the answer was cut while the model was thinking).
	FinishReason   string `json:"finish_reason,omitempty"`
	ReasoningChars int    `json:"reasoning_chars"`
	RecallNote     string `json:"recall_note"`
	// GrowthFloorKiBPerToken is the growth per token the stop check assumes
	// before a turn (a machine's own reading in this run raises it there);
	// GrowthFloorBasis says where it came from (fillGrowthFloor).
	GrowthFloorKiBPerToken float64 `json:"growth_floor_kib_per_token"`
	GrowthFloorBasis       string  `json:"growth_floor_basis"`
	// StoppedBecause says why the phase stopped before the target (empty: it got there).
	// SettleHoldMS is the hold asked after the load before the first turn
	// (settle_s, else the scheduler's free_average_window); SettleHeldMS how
	// long it took until the "before" reading (the hold and the wait for a
	// report newer than its end).
	SettleHoldMS   int64      `json:"settle_hold_ms"`
	SettleHeldMS   int64      `json:"settle_held_ms"`
	StoppedBecause string     `json:"stopped_because,omitempty"`
	Marks          []FillMark `json:"marks"`
}

// FillMark is one turn: the tokens held after it and every machine's memory.
type FillMark struct {
	Pct    int `json:"pct"`
	Target int `json:"target_tokens"`
	// TokensHeld is the prompt (processed and reused) and the answer;
	// PromptTokens the prompt alone.
	TokensHeld   int      `json:"tokens_held"`
	PromptTokens int      `json:"prompt_tokens"`
	PromptN      int      `json:"prompt_n"`
	CacheN       int      `json:"cache_n"`
	PredictedN   int      `json:"predicted_n"`
	PrefillTPS   float64  `json:"prefill_tps,omitempty"`
	TTFTMS       *float64 `json:"ttft_ms,omitempty"`
	WallMS       float64  `json:"wall_ms"`
	Status       int      `json:"status"`
	// TurnStartedAt and TurnEndedAt bound the turn (UTC, ms): "lowest" counts
	// the reports taken between them, "after" is a report newer than the end.
	TurnStartedAt string     `json:"turn_started_at,omitempty"`
	TurnEndedAt   string     `json:"turn_ended_at,omitempty"`
	Error         string     `json:"error,omitempty"`
	Nodes         []FillNode `json:"nodes"`
}

// FillNode is a machine's available memory at a mark: at the phase's start
// (Before), after the turn (After) and the lowest seen during it. Growth is
// Before less After for a machine the model uses, and KiBPerToken that
// growth over the tokens held.
type FillNode struct {
	ID          string   `json:"id"`
	Node        string   `json:"node"`
	InUse       bool     `json:"in_use"`
	Kind        string   `json:"kind,omitempty"`
	BeforeMiB   *int64   `json:"before_mib,omitempty"`
	AfterMiB    *int64   `json:"after_mib,omitempty"`
	LowestMiB   *int64   `json:"lowest_mib,omitempty"`
	GrowthMiB   *int64   `json:"growth_mib,omitempty"`
	KiBPerToken *float64 `json:"kib_per_token,omitempty"`
	// When the agent took the before and after figures (its report; UTC, ms),
	// and how long the mark waited after the turn's end for that report.
	BeforeSampledAt string `json:"before_sampled_at,omitempty"`
	AfterSampledAt  string `json:"after_sampled_at,omitempty"`
	// BeforeReadAfter and AfterReadAfter: the figure was certainly read after
	// this time (the report before it reached the scheduler then, less a GPU
	// figure's age). after_sampled_at is when its report reached the scheduler.
	BeforeReadAfter string   `json:"before_read_after,omitempty"`
	AfterReadAfter  string   `json:"after_read_after,omitempty"`
	AfterWaitMS     *float64 `json:"after_wait_ms,omitempty"`
	// SamplesDuringTurn is how many reports were taken inside the turn
	// (zero is said); LowestMiB is the lowest of them, absent when none.
	SamplesDuringTurn int `json:"samples_during_turn"`
	// Stale: no report newer than the turn's end came within two report
	// intervals (or the before figure was not newer than the hold); growth
	// and KiB per token are then not given.
	Stale       bool   `json:"stale,omitempty"`
	StaleReason string `json:"stale_reason,omitempty"`
	// NoSampleTime: the figure has no sample time (the scheduler's own
	// machine, a GPU machine without one): it cannot be checked fresh, so
	// growth and KiB per token are not given; it is not stale.
	NoSampleTime bool `json:"no_sample_time,omitempty"`
}

// DefaultFillSettle is the settle hold when neither settle_s nor the
// scheduler's free_average_window is given (the window's default).
// DefaultFillReportEvery is how often an agent reports (the heartbeat,
// pool.HeartbeatEvery).
const (
	DefaultFillSettle      = 30 * time.Second
	DefaultFillReportEvery = 2 * time.Second
)

// fillNoHistoryKiBPerToken is the growth per token the stop check assumes
// for a shape with no stored growth reading (reviewer's order: four runs of
// one shape measured up to 9.73).
const fillNoHistoryKiBPerToken = 12.0

// fillGrowthFloor is the growth per token the stop check assumes, and where
// it came from: the highest stored reading for the plan's shape, or 12 with
// no history; never less than fill_reserve_kib_per_token.
func fillGrowthFloor(plan *PlanInfo) (float64, string) {
	h, basis := fillNoHistoryKiBPerToken, "no history for this shape: 12 KiB per token"
	lower := "no history for this shape; 12 is lower"
	switch g := plan.Growth; {
	case g == nil:
		basis = "no history (the scheduler does not report it): 12 KiB per token"
		lower = "the scheduler does not report history; 12 is lower"
	case g.Readings > 0:
		h = g.KiBPerToken
		word := "readings"
		if g.Readings == 1 {
			word = "reading"
		}
		// Each row keeps its latest 16 cycles (growthKeep): "highest ever" would be untrue.
		basis = fmt.Sprintf("highest of the latest 16 cycles' readings for this shape (%d %s): %s KiB per token", g.Readings, word, kibStr(h))
		lower = fmt.Sprintf("the highest reading, %s, is lower", kibStr(h))
	}
	if s := plan.ReserveKiB; s != nil && float64(*s) > h {
		return float64(*s), fmt.Sprintf("the setting: %d KiB per token (%s)", *s, lower)
	}
	return h, basis
}

// kibStr writes a KiB-per-token figure as stored (9.73, 12).
func kibStr(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// fillShortAnswer is the answer budget of the turns before the last.
const fillShortAnswer = 8

// sharedShapeRefusal is why the step is refused before anything loads. A
// step with a context_fill phase never runs on a profile a person wrote: its
// memory peak would become that profile's stored peak. So it is refused,
// whatever refuse_shared_shape says, when its own profile is not generated
// or the plan does not say; and, with refuse_shared_shape (the default),
// when the plan names a written profile of the same shape, or does not say
// which profiles share it. Empty: go on.
func sharedShapeRefusal(b *benchspec.Benchmark, plan *PlanInfo) string {
	fills, wants := false, false
	for _, p := range b.Expand() {
		if p.Type == benchspec.PhaseContextFill {
			fills = true
			wants = wants || p.RefusesSharedShape()
		}
	}
	if !fills {
		return ""
	}
	switch {
	case plan.Generated == nil:
		return fmt.Sprintf("context_fill refuses to run: the scheduler's plan does not say whether profile %s was generated (an older scheduler), and a fill must never run on a profile a person wrote; use the recipe context-fill-recipe on a newer scheduler", b.Profile)
	case !*plan.Generated:
		return fmt.Sprintf("context_fill refuses to run: profile %s is a profile a person wrote, and the fill's memory peak would become its stored peak; use the recipe context-fill-recipe, which makes a generated profile, at a context no written profile has", b.Profile)
	case !wants:
		return ""
	}
	if plan.SharedWith == nil {
		return "context_fill refuses to run: the scheduler's plan does not say which profiles share this shape (an older scheduler), so the fill's memory peak could move another profile's plan; set refuse_shared_shape to false to run anyway"
	}
	var people []string
	for _, s := range *plan.SharedWith {
		if !s.Generated {
			people = append(people, s.ID)
		}
	}
	if len(people) == 0 {
		return ""
	}
	return fmt.Sprintf("context_fill refuses to run: profile %s has the same shape (model, context, parallel and options), and the fill's memory peak would become its stored peak; use a shape no written profile has, or set refuse_shared_shape to false", strings.Join(people, ", "))
}

// groupInt writes n with thousands separators (12,345).
func groupInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// fillTrip watches the samples of one turn: the lowest figure of every
// machine, and the first one below the stop line, which cuts the turn off.
type fillTrip struct {
	line   int64
	inUse  map[string]bool
	cancel func()
	start  time.Time    // the turn's start: reports read after it are kept
	reps   *fillReports // every report the phase has seen

	mu  sync.Mutex
	low map[string]map[int64]tripSample // by node: the report's first-seen time (unix ns)
	why string
}

// tripSample is a report seen during the turn: its figure and when it was
// certainly read after (fillReports.readAfter).
type tripSample struct {
	v     int64
	after time.Time
	at    time.Time
}

// lowest is a node's lowest report read inside the turn (read after its
// start, received by its end) and how many such reports there were.
func (t *fillTrip) lowest(id string, end time.Time) (*int64, int) {
	var low *int64
	n := 0
	for _, s := range t.low[id] {
		if s.at.After(end) || s.after.Before(t.start) {
			continue
		}
		n++
		if low == nil || s.v < *low {
			x := s.v
			low = &x
		}
	}
	return low, n
}

func (t *fillTrip) see(s *StatusInfo) {
	if t.reps != nil {
		t.reps.note(s)
	}
	t.mu.Lock()
	defer supervise.Unlocked("bench", t.mu.Unlock)
	for _, w := range s.Workers {
		if w.AvailMiB == nil || (w.Local && !t.inUse[w.ID]) {
			continue
		}
		v := *w.AvailMiB
		if t.reps != nil {
			if after, ok := t.reps.readAfter(w); ok && !after.Before(t.start) {
				if t.low[w.ID] == nil {
					t.low[w.ID] = map[int64]tripSample{}
				}
				at := t.reps.canon(w.ID, w.SampleAt)
				t.low[w.ID][at.UnixNano()] = tripSample{v: v, after: after, at: at}
			}
		}
		if v < t.line && t.why == "" {
			t.why = fmt.Sprintf("stopped at the stop line: %s had %s MiB available during the turn, below the stop line of %s MiB", nodeName(w), groupInt(v), groupInt(t.line))
			if t.cancel != nil {
				t.cancel()
			}
		}
	}
}

func (t *fillTrip) tripped() string {
	t.mu.Lock()
	defer supervise.Unlocked("bench", t.mu.Unlock)
	return t.why
}

func nodeName(w WorkerInfo) string {
	if w.Hostname != "" {
		return w.Hostname
	}
	return w.ID
}

// fillInUse are the nodes the model is on: the plan's and the instance's.
func (br *benchRun) fillInUse() map[string]bool {
	br.mu.Lock()
	defer supervise.Unlocked("bench", br.mu.Unlock)
	out := map[string]bool{}
	if br.plan != nil {
		for _, id := range br.plan.Nodes {
			out[id] = true
		}
	}
	for _, n := range br.nodes {
		out[n.ID] = true
	}
	return out
}

// fillStatus reads the status once (fed to the memory watch too).
func (br *benchRun) fillStatus() (*StatusInfo, error) {
	ctx, cancel := context.WithTimeout(br.ctx, 5*time.Second)
	defer cancel()
	s, err := br.x.m.o.API.Status(ctx)
	if err != nil {
		return nil, err
	}
	br.observe(s)
	return s, nil
}

// fillFresh reads the status until every node in need has a report whose
// figure was certainly read after `after` (fillReports.readAfter: the
// report before it was received after `after`), for at most three report
// intervals (the first report after `after` may hold a figure read just
// before it, the second cannot; plus one interval of slack). It returns the
// last status read either way. A node still without one is stale.
func (br *benchRun) fillFresh(after time.Time, need map[string]bool, reps *fillReports) (*StatusInfo, time.Time, error) {
	o := br.x.m.o
	began := o.Now()
	deadline := began.Add(3 * o.FillReportEvery)
	poll := min(max(o.FillReportEvery/8, 5*time.Millisecond), 250*time.Millisecond)
	for {
		s, err := br.fillStatus()
		if err != nil {
			return nil, began, err
		}
		reps.note(s)
		all := true
		for _, w := range s.Workers {
			if need[w.ID] && w.AvailMiB != nil && !w.SampleAt.IsZero() && !reps.fresh(w, after) {
				all = false
			}
		}
		if all || !o.Now().Before(deadline) {
			return s, began, nil
		}
		select {
		case <-br.ctx.Done():
			return s, began, nil
		case <-time.After(poll):
		}
	}
}

// isoMS is a time as UTC with milliseconds ("" for zero).
func isoMS(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

// sleepCtx waits d, or less when the run ends.
func (br *benchRun) sleepCtx(d time.Duration) {
	if d <= 0 {
		return
	}
	select {
	case <-br.ctx.Done():
	case <-time.After(d):
	}
}

func (br *benchRun) phaseContextFill(i int, p *benchspec.Phase, pr *PhaseResult) {
	if !br.ensureLoaded() {
		return
	}
	tz, ok := br.x.m.o.API.(Tokenizer)
	if !ok {
		br.fail(OutcomeError, "context_fill: this scheduler API cannot count tokens")
		return
	}
	var plan *PlanInfo
	func() {
		br.mu.Lock()
		defer supervise.Unlocked("bench", br.mu.Unlock)
		plan = br.plan
	}()
	if plan == nil || plan.Ctx <= 0 {
		br.fail(OutcomeError, "context_fill: the scheduler's plan does not give the profile's context size (an older scheduler)")
		return
	}
	ctxSize, answer := plan.Ctx, p.FillAnswerTokens()
	ceiling := ctxSize - answer - 32
	marks := p.FillMarks()
	line := int64(p.StopLine())
	res := &FillResult{Ctx: ctxSize, Parallel: plan.Parallel, FillPct: p.FillTarget(), MarksPct: marks, Seed: p.FillSeed(),
		StopLineMiB: int(line), TargetTokens: ctxSize * p.FillTarget() / 100}
	pr.Fill = res
	floorKiB, floorBasis := fillGrowthFloor(plan) // the stop check's growth per token before a turn
	res.GrowthFloorKiBPerToken, res.GrowthFloorBasis = floorKiB, floorBasis
	// The server's own context, before any request: a fill past it would be
	// answered 400 "exceeds the available context size".
	res.CtxNote = plan.CtxNote
	if served, note := br.fillServedCtx(); served != nil || note != "" {
		res.CtxServed = served
		if note != "" {
			res.CtxNote = note
		}
		if served != nil && *served < ctxSize {
			why := fmt.Sprintf("context_fill: the model server runs at %s tokens per slot, the plan says %s: refused before any request (a turn past %s tokens would be answered 400)", groupInt(int64(*served)), groupInt(int64(ctxSize)), groupInt(int64(*served)))
			res.StoppedBecause = why
			br.st.Reason = why
			br.fail(OutcomeFailed, why)
			return
		}
	}
	fl := newFiller(p.FillSeed(), p.RecallCount(), res.TargetTokens)
	inUse := br.fillInUse()
	tok := func(s string) (int, error) {
		ctx, cancel := context.WithTimeout(br.ctx, 60*time.Second)
		defer cancel()
		return tz.Tokenize(ctx, br.b.Profile, s)
	}
	stop := func(why string) {
		res.StoppedBecause = why
		br.st.Reason = why
		br.fail(OutcomeFailed, why)
	}

	// The settle hold: the scheduler takes the cycle's settle use one
	// free_average_window after ready, so the first turn waits that long
	// (settle_s overrides). Then the readings at the start: what every
	// machine has before the fill, from reports taken after the hold.
	hold, given := p.SettleHold()
	if !given {
		hold = br.x.m.o.FillSettle()
	}
	res.SettleHoldMS = hold.Milliseconds()
	holdStart := br.x.m.o.Now()
	if hold > 0 {
		br.x.setDetail(br.track, map[string]any{"text": fmt.Sprintf("Context fill: settle hold of %s s before the first turn", fmtNum(hold.Seconds()))})
	}
	br.sleepCtx(hold)
	holdEnd := br.x.m.o.Now()
	reps := &fillReports{tol: min(250*time.Millisecond, br.x.m.o.FillReportEvery/4)}
	s0, _, err := br.fillFresh(holdEnd, inUse, reps)
	if err != nil {
		br.fail(OutcomeError, "context_fill: status: "+err.Error())
		return
	}
	res.SettleHeldMS = br.x.m.o.Now().Sub(holdStart).Milliseconds()
	base := map[string]int64{}
	baseAt := map[string]time.Time{}
	baseAfter := map[string]time.Time{}
	baseStale := map[string]bool{}
	kinds := map[string]string{}
	for _, w := range s0.Workers {
		if w.AvailMiB != nil {
			base[w.ID], kinds[w.ID], baseAt[w.ID] = *w.AvailMiB, w.AvailKind, w.SampleAt
			baseStale[w.ID] = !reps.fresh(w, holdEnd)
			if lo, ok := reps.readAfter(w); ok {
				baseAfter[w.ID] = lo
			}
		}
	}
	kib := map[string]float64{} // measured growth per token so far, by node
	// Thinking is off on every turn unless the recipe asked for it: thinking
	// tokens are unbounded, would sit in the context past the last mark, and
	// take the recall turn's whole max_tokens before any answer.
	noThink := !(br.b.Applied != nil && br.b.Applied.Thinking != nil && *br.b.Applied.Thinking)

	var hist []benchspec.Message
	var used []string // the filler paragraphs sent, in order
	next := 0         // the next paragraph of the filler
	heldPrev, overhead := 0, -1
	ratio := 4.0 // characters per token, measured as the turns go
	br.x.setUnits(br.track, len(marks), fmt.Sprintf("Context fill: 0 of %d marks", len(marks)))
	for j, pct := range marks {
		if br.x.a.cancelled() {
			br.fail(OutcomeCancelled, "cancelled")
			return
		}
		last := j == len(marks)-1
		target := ctxSize * pct / 100
		if target > ceiling {
			target = ceiling
		}
		instr, maxTok := "Reply with OK.", fillShortAnswer
		if last {
			maxTok = answer
			if fl.recall > 0 {
				instr = "That is the end of the text. List the harbour codes of all the records above, one per line, as 01: 1234."
			}
		}
		ovh := overhead
		if ovh < 0 {
			ovh = 16
		}
		room := target - heldPrev - ovh - fillShortAnswer
		// The paragraphs of this turn: as many as fit in room, counted with the model's tokenizer.
		var chunk []string
		content := func() string {
			if len(chunk) == 0 {
				return instr
			}
			return strings.Join(chunk, "\n\n") + "\n\n" + instr
		}
		n, err := tok(content())
		if err != nil {
			br.fail(OutcomeError, "context_fill: tokenize: "+err.Error())
			return
		}
		for capped := false; !capped && n < room; {
			added := 0
			est := n
			for est < room {
				para := fl.paragraph(next + len(chunk))
				pt := int(math.Ceil(float64(len(para)+2) / ratio))
				if est+pt > room && added > 0 {
					break
				}
				chunk = append(chunk, para)
				est += pt
				added++
			}
			before := n
			if n, err = tok(content()); err != nil {
				br.fail(OutcomeError, "context_fill: tokenize: "+err.Error())
				return
			}
			if grew := n - before; grew > 0 {
				chars := 0
				for _, c := range chunk[len(chunk)-added:] {
					chars += len(c) + 2
				}
				ratio = float64(chars) / float64(grew)
			}
			for n > room && len(chunk) > 0 {
				chunk = chunk[:len(chunk)-1]
				capped = true
				if n, err = tok(content()); err != nil {
					br.fail(OutcomeError, "context_fill: tokenize: "+err.Error())
					return
				}
			}
		}
		text := content()

		// Before the turn: every machine must keep the stop line with the turn's expected growth.
		sb, err := br.fillStatus()
		if err != nil {
			br.fail(OutcomeError, "context_fill: status: "+err.Error())
			return
		}
		turnTokens := n + ovh + maxTok
		for _, w := range sb.Workers {
			if w.AvailMiB == nil || (w.Local && !inUse[w.ID]) {
				continue
			}
			var need int64
			per, basis := floorKiB, floorBasis
			if kib[w.ID] > per { // this run's own reading on the machine is higher
				per, basis = kib[w.ID], "this run's own reading on "+nodeName(w)
			}
			if inUse[w.ID] {
				need = int64(math.Ceil(float64(turnTokens) * per / 1024))
			}
			if *w.AvailMiB < line+need {
				stop(fmt.Sprintf("stopped at the stop line before the turn to %d %%: %s has %s MiB available, and the turn (about %s tokens) would take about %s MiB more at %s KiB per token (%s), below the stop line of %s MiB",
					pct, nodeName(w), groupInt(*w.AvailMiB), groupInt(int64(turnTokens)), groupInt(need), kibStr(per), basis, groupInt(line)))
				return
			}
		}

		// The turn, with the stop line watched while it runs.
		user := benchspec.Message{Role: "user", Content: text}
		msgs := append(append([]benchspec.Message(nil), hist...), user)
		temp := 0.0
		seed := p.FillSeed()
		cache, stream := true, true
		req := benchspec.Request{Name: fmt.Sprintf("fill %d%%", pct), Messages: msgs, MaxTokens: maxTok, Temperature: &temp, Seed: &seed, CachePrompt: &cache, Stream: &stream, NoThinking: noThink}
		paras := chunk
		func() {
			br.mu.Lock()
			defer supervise.Unlocked("bench", br.mu.Unlock)
			if br.redact == nil {
				br.redact = map[string]string{}
			}
			chars := 0
			for _, c := range paras {
				chars += len(c)
			}
			br.redact[text] = fmt.Sprintf("filler: seed %d, paragraphs %d to %d, %d chars, sha256 %s\n\n%s", seed, next+1, next+len(paras), chars, fillerDigest(paras), instr)
		}()
		br.x.setDetail(br.track, map[string]any{"turn": j + 1, "turns": len(marks), "text": fmt.Sprintf("Context fill: to %d %% (%s of %s tokens)", pct, groupInt(int64(target)), groupInt(int64(ctxSize)))})
		tctx, cancel := context.WithCancel(br.ctx)
		turnStart := br.x.m.o.Now()
		trip := &fillTrip{line: line, inUse: inUse, cancel: cancel, start: turnStart, reps: reps, low: map[string]map[int64]tripSample{}}
		hook := trip.see
		br.watch.hook.Store(&hook)
		rr, resp, err := br.send(tctx, req, PhaseFill, i, j+1)
		br.watch.hook.Store(nil)
		cancel()
		turnEnd := br.x.m.o.Now()

		mark := FillMark{Pct: pct, Target: target, TurnStartedAt: isoMS(turnStart), TurnEndedAt: isoMS(turnEnd)}
		if rr != nil {
			mark.Status, mark.Error, mark.WallMS, mark.TTFTMS = rr.Status, rr.Error, rr.WallMS, rr.TTFTMS
			mark.PromptN, mark.CacheN, mark.PredictedN, mark.PrefillTPS = rr.PromptN, rr.CacheN, rr.PredictedN, rr.PromptTPS
			mark.PromptTokens = rr.PromptN + rr.CacheN
			mark.TokensHeld = mark.PromptTokens + rr.PredictedN
		}
		// The readings after the turn: reports taken after its end (the
		// agents' next ones, up to two report intervals). After the last mark
		// this is also the hold before the unload, so the scheduler has seen
		// the figure the fill read.
		br.x.setDetail(br.track, map[string]any{"turn": j + 1, "turns": len(marks), "text": fmt.Sprintf("Context fill: reading memory after the turn to %d %%", pct)})
		if sa, _, err := br.fillFresh(turnEnd, inUse, reps); err == nil {
			waited := float64(br.x.m.o.Now().Sub(turnEnd).Microseconds()) / 1000
			trip.see(sa) // the after figure counts for the stop line too (not for the lowest: it is after the turn)
			mark.Nodes = fillNodes(sa, fillBase{mib: base, at: baseAt, after: baseAfter, stale: baseStale, kinds: kinds}, inUse, trip, reps, turnEnd, waited, mark.TokensHeld, kib)
		}
		res.Marks = append(res.Marks, mark)
		if why := trip.tripped(); why != "" {
			if mark.Status == 200 && mark.TokensHeld > 0 {
				res.ReachedTokens = mark.TokensHeld
			}
			stop(why)
			return
		}
		if !br.judge(resp, err) {
			res.StoppedBecause = br.st.Error
			return
		}
		res.ReachedTokens = mark.TokensHeld
		used = append(used, paras...)
		res.FillerSHA256, res.FillerChars = fillerDigest(used), 0
		for _, u := range used {
			res.FillerChars += len(u)
		}
		if j == 0 {
			t := mark.PromptTokens - n
			res.TemplateTokens = &t
			overhead = max(t, 0)
		} else if t := mark.PromptTokens - heldPrev - n; t > overhead {
			overhead = t
		}
		heldPrev = mark.TokensHeld
		next += len(paras)
		reply := resp.Text
		if reply == "" {
			reply = "(no answer)"
		}
		hist = append(msgs, benchspec.Message{Role: "assistant", Content: reply})
		if last {
			res.Recall = fl.planted
			res.Answer = Head(resp.Text, 2000)
			res.FinishReason, res.ReasoningChars = resp.FinishReason, utf8.RuneCountInString(resp.Reasoning)
			if fl.recall > 0 && resp.FinishReason == "length" && resp.Reasoning != "" {
				res.RecallNote = fmt.Sprintf("the answer was cut at max_tokens %d while the model was thinking (%d characters of reasoning): recall is not a result", maxTok, res.ReasoningChars)
			}
			if fl.recall > 0 {
				c := fl.score(resp.Text)
				res.RecallCorrect = &c
			}
		}
		br.x.unitDone(br.track, fmt.Sprintf("Context fill: %d of %d marks", j+1, len(marks)))
	}
}

// fillBase is every machine's reading before the first turn: its figure,
// when its report reached the scheduler, when it was certainly read after,
// whether it was not certainly read after the hold's end (stale), and which
// memory it is.
type fillBase struct {
	mib   map[string]int64
	at    map[string]time.Time
	after map[string]time.Time
	stale map[string]bool
	kinds map[string]string
}

// fillNodes are the readings of every machine with a known figure after a
// turn. A machine whose after figure was not certainly read after the turn's
// end (fillReports), or whose before figure was not certainly read after the
// hold, is stale: its growth and KiB per token are not given (and kib keeps
// what it had). The lowest is of the reports read inside the turn only.
func fillNodes(s *StatusInfo, base fillBase, inUse map[string]bool, trip *fillTrip, reps *fillReports, turnEnd time.Time, waitedMS float64, held int, kib map[string]float64) []FillNode {
	var out []FillNode
	trip.mu.Lock()
	defer supervise.Unlocked("bench", trip.mu.Unlock)
	for _, w := range s.Workers {
		if w.AvailMiB == nil || (w.Local && !inUse[w.ID]) {
			continue
		}
		fn := FillNode{ID: w.ID, Node: nodeName(w), InUse: inUse[w.ID], Kind: base.kinds[w.ID]}
		after := *w.AvailMiB
		fn.AfterMiB = &after
		fn.AfterSampledAt = isoMS(w.SampleAt)
		lo, known := reps.readAfter(w)
		if known {
			fn.AfterReadAfter = isoMS(lo)
		}
		wm := waitedMS
		fn.AfterWaitMS = &wm
		fn.LowestMiB, fn.SamplesDuringTurn = trip.lowest(w.ID, turnEnd)
		switch {
		case w.SampleAt.IsZero():
			fn.NoSampleTime = true
		case !known || lo.Before(turnEnd):
			fn.Stale, fn.StaleReason = true, "no fresh sample after the turn: no report was certainly read after the turn ended (the first report after the end may hold a figure read before it)"
		}
		b, ok := base.mib[w.ID]
		if ok {
			bv := b
			fn.BeforeMiB = &bv
			fn.BeforeSampledAt = isoMS(base.at[w.ID])
			fn.BeforeReadAfter = isoMS(base.after[w.ID])
			if base.stale[w.ID] && !fn.Stale && !fn.NoSampleTime {
				fn.Stale, fn.StaleReason = true, "no fresh sample before the first turn: no report was certainly read after the settle hold ended"
			}
		}
		if ok && fn.InUse && !fn.Stale && !fn.NoSampleTime {
			g := b - after
			fn.GrowthMiB = &g
			if held > 0 && g >= 0 {
				k := math.Round(float64(g)*1024/float64(held)*100) / 100
				fn.KiBPerToken = &k
				kib[w.ID] = k
			}
		}
		out = append(out, fn)
	}
	return out
}

// fillRows are the measurement rows of a context_fill phase: per finished
// mark the tokens held, the turn's speed, and each used machine's growth.
func fillRows(p *PhaseResult, add func(*PhaseResult, string, float64, string, func(*Measurement)), afterLoad func(*Measurement), cond func(...any) func(*Measurement)) {
	f := p.Fill
	if f == nil {
		return
	}
	for k, mk := range f.Marks {
		if mk.Status != 200 {
			continue
		}
		turn := k + 1
		mod := func(m *Measurement) {
			m.Subject, m.Seq = fmt.Sprintf("fill %d%%", mk.Pct), turn
			afterLoad(m)
			cond("fill_pct", mk.Pct, "ctx", f.Ctx)(m)
		}
		add(p, "fill_tokens", float64(mk.TokensHeld), "tokens", mod)
		add(p, "prompt_tokens", float64(mk.PromptTokens), "tokens", mod)
		if mk.TTFTMS != nil {
			add(p, "ttft_ms", *mk.TTFTMS, "ms", mod)
		}
		if mk.PrefillTPS > 0 {
			add(p, "prefill_tps", mk.PrefillTPS, "tok/s", mod)
		}
		add(p, "wall_ms", mk.WallMS, "ms", mod)
		for _, n := range mk.Nodes {
			if !n.InUse {
				continue
			}
			node, kind := n.Node, n.Kind
			if kind == "" {
				kind = MemKindSystem
			}
			nmod := func(m *Measurement) { mod(m); m.Node = node; cond("memory", kind)(m) }
			if n.GrowthMiB != nil {
				add(p, "fill_growth_mib", float64(*n.GrowthMiB), "MiB", nmod)
			}
			if n.KiBPerToken != nil {
				add(p, "fill_kib_per_token", *n.KiBPerToken, "KiB", nmod)
			}
		}
	}
	if f.RecallCorrect != nil {
		of := float64(f.Recall)
		add(p, "recall_correct", float64(*f.RecallCorrect), "count", func(m *Measurement) {
			m.Of, m.Subject = &of, "recall"
			afterLoad(m)
			cond("fill_pct", f.FillPct, "ctx", f.Ctx)(m)
		})
	}
}

// fillMD writes a context_fill phase's readings: the settings, one row per
// mark and machine, and how it ended.
func fillMD(b *strings.Builder, f *FillResult) {
	fmt.Fprintf(b, "Context %s tokens, filled to %d %% (%s tokens): reached %s. Filler: seed %d, %s characters, sha256 `%s`. Stop line %s MiB. Settle hold %s s (%s s until the first reading).\n\n",
		groupInt(int64(f.Ctx)), f.FillPct, groupInt(int64(f.TargetTokens)), groupInt(int64(f.ReachedTokens)), f.Seed, groupInt(int64(f.FillerChars)), f.FillerSHA256, groupInt(int64(f.StopLineMiB)),
		fmtNum(float64(f.SettleHoldMS)/1000), fmtNum(float64(f.SettleHeldMS)/1000))
	if f.CtxServed != nil || f.CtxNote != "" {
		served := "not known"
		if f.CtxServed != nil {
			served = groupInt(int64(*f.CtxServed)) + " tokens per slot"
		}
		fmt.Fprintf(b, "Model server context: %s", served)
		if f.CtxNote != "" {
			fmt.Fprintf(b, " (%s)", mdCell(f.CtxNote))
		}
		b.WriteString(".\n\n")
	}
	b.WriteString("| Mark | Tokens held | Prefill tok/s | Machine | In use | Before MiB | After MiB | Lowest MiB | Growth MiB | KiB per token | Samples in turn |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	opt := func(v *int64) string {
		if v == nil {
			return ""
		}
		return groupInt(*v)
	}
	for _, m := range f.Marks {
		held := groupInt(int64(m.TokensHeld))
		if m.Status != 200 {
			held = "cut off"
		}
		if len(m.Nodes) == 0 {
			fmt.Fprintf(b, "| %d %% | %s | %s | | | | | | | | |\n", m.Pct, held, fmtNum(m.PrefillTPS))
		}
		for _, n := range m.Nodes {
			kib := ""
			if n.KiBPerToken != nil {
				kib = fmtNum(*n.KiBPerToken)
			}
			growth := opt(n.GrowthMiB)
			if n.Stale {
				growth, kib = "stale", "stale"
			} else if n.NoSampleTime {
				growth, kib = "no sample time", "no sample time"
			}
			fmt.Fprintf(b, "| %d %% | %s | %s | %s | %v | %s | %s | %s | %s | %s | %d |\n", m.Pct, held, fmtNum(m.PrefillTPS), mdCell(n.Node), n.InUse,
				opt(n.BeforeMiB), opt(n.AfterMiB), opt(n.LowestMiB), growth, kib, n.SamplesDuringTurn)
		}
	}
	b.WriteString("\n")
	if f.RecallCorrect != nil {
		fmt.Fprintf(b, "Recall: %d of %d planted facts given back right.\n\n", *f.RecallCorrect, f.Recall)
	}
	if f.RecallNote != "" {
		fmt.Fprintf(b, "Recall note: %s.\n\n", mdCell(f.RecallNote))
	}
	if f.GrowthFloorBasis != "" {
		fmt.Fprintf(b, "Stop check: before each turn every machine in use must keep the stop line with the turn's tokens at %s KiB per token (%s), or at the machine's own reading in this run when higher.\n\n",
			kibStr(f.GrowthFloorKiBPerToken), mdCell(f.GrowthFloorBasis))
	}
	if f.StoppedBecause != "" {
		fmt.Fprintf(b, "Stopped: %s.\n\n", mdCell(f.StoppedBecause))
	}
}

// fillServedCtx is the profile's instance's own context per slot as the
// scheduler read it after the load (/props), and the scheduler's note. The
// read runs just after the load is ready, so the fill waits for it a short
// while (FillCtxWait); an older scheduler (no ctx on the instance) is not
// waited for.
func (br *benchRun) fillServedCtx() (*int, string) {
	o := br.x.m.o
	deadline := o.Now().Add(o.FillCtxWait)
	poll := min(max(o.FillReportEvery/8, 5*time.Millisecond), 250*time.Millisecond)
	for {
		s, err := br.fillStatus()
		if err != nil {
			return nil, ""
		}
		in := s.Instance(br.b.Profile)
		if in == nil || in.Ctx == 0 {
			return nil, "" // an older scheduler: no context on the instance
		}
		if in.CtxServed != nil || strings.HasPrefix(in.CtxNote, "context not confirmed") || !o.Now().Before(deadline) {
			return in.CtxServed, in.CtxNote
		}
		select {
		case <-br.ctx.Done():
			return nil, ""
		case <-time.After(poll):
		}
	}
}
