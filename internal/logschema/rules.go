package logschema

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The noise policy (log audit part 2.4). A rule engine decides, line by
// line, whether a line goes to the store as it is, is dropped, is sampled,
// or is folded into a count. A keep list is checked first: a line on it is
// never dropped or folded. Every decision is counted per machine and rule,
// so a silent drop can always be seen.

// Actions of a rule.
const (
	ActionDrop   = "drop"   // the line is not stored (counted)
	ActionSample = "sample" // the first line of each period is stored, the rest dropped (counted)
	ActionCount  = "count"  // the first Allow lines of each period are stored, the rest folded into one count record
	ActionKeep   = "keep"   // the line is stored; SetLevel, when given, replaces its level
	// ActionFirst keeps the first line of each identity (the Regex's
	// capture groups, per machine) not seen in the last Remember, at
	// SetLevel; any other line of that identity is folded into one count
	// record per identity and Period.
	ActionFirst = "first"
)

// Rule is one rule of the noise policy. A line matches when every given
// condition holds: Sources, Services (exact, or a pattern with "*" for any
// run of characters, as in "user-*.slice"),
// Match (any of the substrings), Regex, and its level is at most MaxLevel
// (default notice, so a warning or worse is never caught by a rule that
// does not say so).
type Rule struct {
	Name     string
	Action   string
	Sources  []string
	Services []string
	Match    []string
	Regex    string
	MaxLevel string
	// Period is the window of sample and count (default 60 s); Allow is how
	// many lines of a window a count rule lets through before folding (default 1).
	Period time.Duration
	Allow  int
	// ByMessage gives sample and count one window per message (numbers
	// ignored) instead of one per stream.
	ByMessage bool
	// NotServices are services the rule never applies to (patterns as in
	// Services); Unless is a regex of lines it never applies to.
	NotServices []string
	Unless      string
	// SetLevel, for keep and first, replaces the line's level.
	SetLevel string
	// Remember, for first: how long an identity counts as seen after its
	// last line (default 7 days).
	Remember time.Duration

	re, unless *regexp.Regexp
}

// Line is what the engine looks at.
type Line struct {
	Source, Service, Level, Msg string
}

// Decision is the engine's answer for one line.
type Decision struct {
	Store bool   // store the line (with Level and Rule below)
	Level string // the level to store (the line's own unless a rule set it)
	Rule  string // the rule that matched, "" for none; set on stored lines a rule let through
}

// Summary is a count record that is due: Repeat lines of Key's stream that
// rule Rule folded in the window that ended at At.
type Summary struct {
	ID     uint64 // for Done
	Key    Key
	Tag    any // what the caller gave with the first line of the window (its trusted fields)
	Rule   string
	Level  string // the highest level of the lines of the window
	Repeat int
	Msg    string
	At     time.Time // the end of the window
}

// Key names a stream for the engine: the machine, the program and, for a
// launch's or a child's output, that launch or child (a window never spans
// two of them, so a count record belongs to one).
type Key struct {
	NodeID, Source, Service, Launch string
}

// RuleCounts are an engine's counts for one machine and rule.
type RuleCounts struct {
	Dropped int64 `json:"dropped"`
	Sampled int64 `json:"sampled"`
	Folded  int64 `json:"folded"`
	Kept    int64 `json:"kept"` // lines the keep list or a keep rule let through
}

func (c *RuleCounts) add(d RuleCounts) {
	c.Dropped += d.Dropped
	c.Sampled += d.Sampled
	c.Folded += d.Folded
	c.Kept += d.Kept
}

// Keep-list patterns: security lines that are always stored.
var keepPatterns = []struct {
	name  string
	re    *regexp.Regexp
	level string // raised to at least this level
}{
	{"auth-failure", regexp.MustCompile(`Invalid user |Failed \S+ for |authentication failure|Connection closed by authenticating user|\[preauth\]|maximum authentication attempts|BREAK-IN ATTEMPT|Disconnecting invalid user`), LevelWarn},
	{"sudo-refused", regexp.MustCompile(`NOT in sudoers|incorrect password attempt|a password is required|command not allowed`), LevelWarn},
	{"kernel-fault", regexp.MustCompile(`(?i)Out of memory|oom-kill|invoked oom-killer|killed by the OOM killer|segfault at|general protection|Kernel panic|BUG: |Oops: |Call Trace:|hardware error|Machine check`), LevelWarn},
}

// sudoBy reads the user of a sudo command line ("admin : PWD=... ; COMMAND=...").
var sudoBy = regexp.MustCompile(`^\s*(\S+) : .*COMMAND=`)

// repeatExempt are lines the repeat guard never folds: llama's per-device
// load and memory lines and its per-request timings differ only in numbers
// that matter (device, address, size, speed).
var repeatExempt = regexp.MustCompile(`load_tensors|sched_reserve|print_timing|llama_kv_cache|llama_context|graph_reserve|llama_model_load`)

// Options of an engine.
type Options struct {
	Rules []Rule
	// SudoUsers are the users whose sudo command lines are ordinary (the
	// fleet's own tooling); a command line of any other user is kept at warn.
	SudoUsers []string
	// RepeatGuard folds any message (numbers ignored) a stream repeats more
	// than RepeatAllow times in RepeatPeriod; 0 turns it off.
	RepeatAllow  int
	RepeatPeriod time.Duration
	// MaxPerNode bounds the open windows of one machine (default 2000; a
	// window holds at most about 400 bytes). When a machine has that many,
	// its oldest window is closed early (its count record is written).
	MaxPerNode int
	// MaxPending bounds the count records waiting to be written (default
	// 20000); past it the oldest are dropped and counted (Lost).
	MaxPending int
	// MaxSeenPerNode bounds the identities a first rule remembers per
	// machine (default 1000); past it the least recently seen is forgotten
	// (its next line is kept again).
	MaxSeenPerNode int
}

// Engine applies the rules. It is safe for concurrent use. Decisions are
// made in a transaction (Begin) and take effect at Commit, so a batch the
// store did not take is decided again the same way when it is resent.
type Engine struct {
	o     Options
	rules []Rule

	mu      sync.Mutex
	win     map[winKey]*window
	perNode map[string]int
	counts  map[string]map[string]*RuleCounts // node id -> rule -> counts
	pending []Summary
	seen    map[seenKey]time.Time // first rules: an identity's last line
	nSeen   map[string]int        // node id -> identities remembered
	nextID  uint64
	nextGen uint64
	lost    int64
	next    *Engine // set by Adopt: the engine that took this one's state
}

type seenKey struct {
	node, rule, id string
}

type winKey struct {
	Key
	rule string
	msg  uint64 // hash of the folded message (ByMessage rules, the repeat guard)
}

type window struct {
	gen    uint64 // the engine's number for this window; 0 in a transaction until committed
	start  time.Time
	period time.Duration
	passed int
	folded int
	first  string // cut to maxFirst bytes
	level  string // the highest level seen in the window
	tag    any
}

const maxFirst = 300

// NewEngine builds an engine; a rule with a bad regex or action is an error.
func NewEngine(o Options) (*Engine, error) {
	if o.MaxPerNode <= 0 {
		o.MaxPerNode = 2000
	}
	if o.MaxPending <= 0 {
		o.MaxPending = 20000
	}
	if o.RepeatPeriod <= 0 {
		o.RepeatPeriod = time.Minute
	}
	if o.MaxSeenPerNode <= 0 {
		o.MaxSeenPerNode = 1000
	}
	e := &Engine{o: o, win: map[winKey]*window{}, perNode: map[string]int{}, counts: map[string]map[string]*RuleCounts{},
		seen: map[seenKey]time.Time{}, nSeen: map[string]int{}}
	for _, r := range o.Rules {
		switch r.Action {
		case ActionDrop, ActionSample, ActionCount, ActionKeep, ActionFirst:
		default:
			return nil, fmt.Errorf("logschema: rule %q: unknown action %q", r.Name, r.Action)
		}
		var err error
		if r.Regex != "" {
			if r.re, err = regexp.Compile(r.Regex); err != nil {
				return nil, fmt.Errorf("logschema: rule %q: %v", r.Name, err)
			}
		}
		if r.Unless != "" {
			if r.unless, err = regexp.Compile(r.Unless); err != nil {
				return nil, fmt.Errorf("logschema: rule %q: %v", r.Name, err)
			}
		}
		if r.Action == ActionFirst && (r.re == nil || r.re.NumSubexp() == 0) {
			return nil, fmt.Errorf("logschema: rule %q: a first rule needs a regex with capture groups", r.Name)
		}
		if r.Period <= 0 {
			r.Period = time.Minute
		}
		if r.Remember <= 0 {
			r.Remember = 7 * 24 * time.Hour
		}
		if r.Allow <= 0 {
			r.Allow = 1
		}
		if r.MaxLevel == "" {
			r.MaxLevel = LevelNotice
		}
		e.rules = append(e.rules, r)
	}
	return e, nil
}

// Adopt takes over the open windows, waiting count records and counts of
// old (an engine built from earlier settings), so a settings change loses
// no count. A transaction begun on old and committed later commits here.
func (e *Engine) Adopt(old *Engine) {
	if old == nil || old == e {
		return
	}
	old.mu.Lock()
	defer old.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.win, e.perNode, e.counts, e.pending, e.nextID, e.nextGen, e.lost = old.win, old.perNode, old.counts, old.pending, old.nextID, old.nextGen, old.lost
	e.seen, e.nSeen = old.seen, old.nSeen
	old.win, old.perNode, old.counts, old.pending = map[winKey]*window{}, map[string]int{}, map[string]map[string]*RuleCounts{}, nil
	old.seen, old.nSeen = map[seenKey]time.Time{}, map[string]int{}
	old.next = e
}

// successor is the engine that took e's state, nil when none did.
func (e *Engine) successor() *Engine {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.next
}

// current is the engine that holds e's state now (e, or the last engine
// that adopted it).
func (e *Engine) current() *Engine {
	for {
		n := e.successor()
		if n == nil {
			return e
		}
		e = n
	}
}

func (r *Rule) matches(l Line) bool {
	if Rank(l.Level) > Rank(r.MaxLevel) {
		return false
	}
	if len(r.Sources) > 0 && !contains(r.Sources, l.Source) {
		return false
	}
	if len(r.Services) > 0 && !anyGlob(r.Services, l.Service) {
		return false
	}
	if anyGlob(r.NotServices, l.Service) {
		return false
	}
	if len(r.Match) > 0 {
		ok := false
		for _, m := range r.Match {
			if strings.Contains(l.Msg, m) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if r.unless != nil && r.unless.MatchString(l.Msg) {
		return false
	}
	return r.re == nil || r.re.MatchString(l.Msg)
}

func anyGlob(patterns []string, name string) bool {
	for _, p := range patterns {
		if globMatch(p, name) {
			return true
		}
	}
	return false
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// keep reports whether the keep list holds the line, and its level then.
func (e *Engine) keep(l Line) (string, string, bool) {
	for _, k := range keepPatterns {
		if k.re.MatchString(l.Msg) {
			return k.name, maxLevel(l.Level, k.level), true
		}
	}
	if m := sudoBy.FindStringSubmatch(l.Msg); m != nil && len(e.o.SudoUsers) > 0 && !contains(e.o.SudoUsers, m[1]) {
		return "sudo-other-user", maxLevel(l.Level, LevelWarn), true
	}
	return "", "", false
}

// maxLevel is the higher of two levels ("" is lower than any).
func maxLevel(a, b string) string {
	if a == "" || (b != "" && Rank(b) > Rank(a)) {
		return b
	}
	return a
}

var digits = regexp.MustCompile(`[0-9]+`)

func foldHash(msg string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(digits.ReplaceAllString(msg, "#")))
	return h.Sum64()
}

func cut(s string) string {
	if len(s) <= maxFirst {
		return s
	}
	i := maxFirst
	for i > 0 && s[i]&0xC0 == 0x80 { // back to a character boundary
		i--
	}
	return s[:i] + "…"
}

// Tx is a set of decisions that take effect together at Commit. It is not
// safe for concurrent use; one machine's lines are decided by one
// transaction at a time (the relay takes one request per node at a time).
type Tx struct {
	e      *Engine
	win    map[winKey]*txWin
	counts map[[2]string]*RuleCounts
	ended  []Summary // windows opened and closed in this transaction
	now    time.Time // the latest line time decided
	seen   map[seenKey]time.Time
}

// txWin is a transaction's view of one window. The engine may close the
// window it copied (Flush, a full machine) before Commit: gen tells, and
// base is how many lines that copy had folded, so Commit adds only this
// transaction's lines and nothing is counted twice.
type txWin struct {
	w      *window // the open window (a copy, or new with gen 0)
	gen    uint64  // the engine window copied; 0: there was none
	base   int     // its folded lines when copied
	closed *window // the copied window, when this transaction closed it
}

// Begin starts a transaction.
func (e *Engine) Begin() *Tx {
	return &Tx{e: e, win: map[winKey]*txWin{}, counts: map[[2]string]*RuleCounts{}, seen: map[seenKey]time.Time{}}
}

func (t *Tx) count(node, rule string) *RuleCounts {
	k := [2]string{node, rule}
	c := t.counts[k]
	if c == nil {
		c = &RuleCounts{}
		t.counts[k] = c
	}
	return c
}

// window returns the transaction's copy of wk's open window, opening one,
// after closing a window whose period ended by now.
func (t *Tx) window(wk winKey, period time.Duration, now time.Time) *window {
	if now.After(t.now) {
		t.now = now
	}
	tw := t.win[wk]
	if tw == nil {
		tw = &txWin{}
		if c := t.e.current().windowCopy(wk); c != nil {
			tw.w, tw.gen, tw.base = c, c.gen, c.folded
		}
		t.win[wk] = tw
	}
	if w := tw.w; w != nil && now.Sub(w.start) >= w.period {
		if w.gen != 0 {
			tw.closed = w // the engine's window: settled at Commit
		} else if s, ok := summary(wk, w, w.folded, w.start.Add(w.period)); ok {
			t.ended = append(t.ended, s)
		}
		tw.w = nil
	}
	if tw.w == nil {
		tw.w = &window{start: now, period: period}
	}
	return tw.w
}

// lastSeen is when an identity's last line was, in this transaction or
// before it.
func (t *Tx) lastSeen(k seenKey) (time.Time, bool) {
	if at, ok := t.seen[k]; ok {
		return at, true
	}
	return t.e.current().seenAt(k)
}

func (e *Engine) seenAt(k seenKey) (time.Time, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	at, ok := e.seen[k]
	return at, ok
}

// windowCopy is a copy of wk's open window, nil when there is none.
func (e *Engine) windowCopy(wk winKey) *window {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ew := e.win[wk]; ew != nil {
		c := *ew
		return &c
	}
	return nil
}

// Decide decides one line of stream k. now is the line's own time (windows
// count lines by when they were written, not when they arrived); tag is
// kept with a window and comes back on its Summary (the caller's trusted
// fields).
func (t *Tx) Decide(k Key, l Line, now time.Time, tag any) Decision {
	d := Decision{Store: true, Level: l.Level}
	e := t.e
	if name, lv, ok := e.keep(l); ok {
		t.count(k.NodeID, "keep:"+name).Kept++
		d.Level = lv
		return d
	}
	for i := range e.rules {
		r := &e.rules[i]
		if !r.matches(l) {
			continue
		}
		c := t.count(k.NodeID, r.Name)
		switch r.Action {
		case ActionKeep:
			c.Kept++
			if r.SetLevel != "" {
				d.Level = r.SetLevel
			}
			d.Rule = r.Name
			return d
		case ActionDrop:
			c.Dropped++
			return Decision{}
		case ActionFirst:
			m := r.re.FindStringSubmatch(l.Msg)
			sk := seenKey{node: k.NodeID, rule: r.Name, id: cut(strings.Join(m[1:], " "))}
			last, seen := t.lastSeen(sk)
			if !seen || now.After(last) {
				t.seen[sk] = now
			}
			if !seen || now.Sub(last) >= r.Remember {
				c.Kept++
				if r.SetLevel != "" {
					d.Level = r.SetLevel
				}
				d.Rule = r.Name
				return d
			}
			wk := winKey{Key: k, rule: r.Name, msg: foldHash(sk.id)}
			w := t.window(wk, r.Period, now)
			if w.folded == 0 && w.passed == 0 {
				w.first, w.tag = cut(l.Msg), tag
			}
			w.level = maxLevel(w.level, l.Level)
			w.folded++
			c.Folded++
			return Decision{}
		case ActionSample, ActionCount:
			wk := winKey{Key: k, rule: r.Name}
			if r.ByMessage {
				wk.msg = foldHash(l.Msg)
			}
			w := t.window(wk, r.Period, now)
			w.level = maxLevel(w.level, l.Level)
			allow := r.Allow
			if r.Action == ActionSample {
				allow = 1
			}
			if w.passed < allow {
				if w.passed == 0 {
					w.first, w.tag = cut(l.Msg), tag
				}
				w.passed++
				d.Rule = r.Name
				return d
			}
			if r.Action == ActionSample {
				c.Sampled++
				return Decision{}
			}
			w.folded++
			c.Folded++
			return Decision{}
		}
	}
	// The repeat guard: any message a stream says too often.
	if e.o.RepeatAllow > 0 && Rank(l.Level) <= Rank(LevelNotice) && !repeatExempt.MatchString(l.Msg) {
		wk := winKey{Key: k, rule: "repeat-guard", msg: foldHash(l.Msg)}
		w := t.window(wk, e.o.RepeatPeriod, now)
		w.level = maxLevel(w.level, l.Level)
		if w.passed < e.o.RepeatAllow {
			if w.passed == 0 {
				w.first, w.tag = cut(l.Msg), tag
			}
			w.passed++
			return d
		}
		w.folded++
		t.count(k.NodeID, "repeat-guard").Folded++
		return Decision{}
	}
	return d
}

// Commit makes the transaction's decisions take effect: its windows, its
// counts and the count records of the windows it closed. A transaction
// that is not committed changes nothing.
func (t *Tx) Commit() {
	for !t.e.current().commit(t) {
	}
	t.win, t.counts, t.ended = map[winKey]*txWin{}, map[[2]string]*RuleCounts{}, nil
}

// commit applies t to e; false when e was adopted meanwhile (try its
// successor).
func (e *Engine) commit(t *Tx) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.next != nil {
		return false
	}
	for wk, tw := range t.win {
		cur := e.win[wk]
		live := tw.gen != 0 && cur != nil && cur.gen == tw.gen
		if c := tw.closed; c != nil {
			if live { // still open here: its record stands for all its lines
				if s, ok := summary(wk, c, c.folded, c.start.Add(c.period)); ok {
					e.queueLocked(s)
				}
				delete(e.win, wk)
				e.perNode[wk.NodeID]--
				cur, live = nil, false
			} else if s, ok := summary(wk, c, c.folded-tw.base, c.start.Add(c.period)); ok {
				e.queueLocked(s) // the engine wrote the rest
			}
		}
		w := tw.w
		switch {
		case w.gen != 0 && live:
			e.win[wk] = w
		case w.gen != 0: // the engine closed it meanwhile: only this transaction's lines are left
			if s, ok := summary(wk, w, w.folded-tw.base, minTime(w.start.Add(w.period), t.now)); ok {
				e.queueLocked(s)
			}
		case cur != nil: // another window opened meanwhile: add to it
			cur.passed += w.passed
			cur.folded += w.folded
			cur.level = maxLevel(cur.level, w.level)
		default:
			if e.perNode[wk.NodeID] >= e.o.MaxPerNode {
				e.evictOldestLocked(wk.NodeID, t.now)
			}
			e.nextGen++
			w.gen = e.nextGen
			e.win[wk] = w
			e.perNode[wk.NodeID]++
		}
	}
	for k, c := range t.counts {
		e.countLocked(k[0], k[1]).add(*c)
	}
	for _, s := range t.ended {
		e.queueLocked(s)
	}
	for k, at := range t.seen {
		e.rememberLocked(k, at)
	}
	return true
}

// rememberLocked records an identity's last line; past MaxSeenPerNode the
// machine's least recently seen identity is forgotten.
func (e *Engine) rememberLocked(k seenKey, at time.Time) {
	old, ok := e.seen[k]
	if ok {
		if at.After(old) {
			e.seen[k] = at
		}
		return
	}
	if e.nSeen[k.node] >= e.o.MaxSeenPerNode {
		var oldest seenKey
		var ot time.Time
		found := false
		for sk, st := range e.seen {
			if sk.node == k.node && (!found || st.Before(ot)) {
				oldest, ot, found = sk, st, true
			}
		}
		if found {
			delete(e.seen, oldest)
			e.nSeen[k.node]--
		}
	}
	e.seen[k] = at
	e.nSeen[k.node]++
}

func minTime(a, b time.Time) time.Time {
	if !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// Decide decides one line and commits at once (for a caller that never
// sends a line twice).
func (e *Engine) Decide(k Key, l Line, now time.Time, tag any) Decision {
	t := e.Begin()
	d := t.Decide(k, l, now, tag)
	t.Commit()
	return d
}

func (e *Engine) countLocked(node, rule string) *RuleCounts {
	m := e.counts[node]
	if m == nil {
		m = map[string]*RuleCounts{}
		e.counts[node] = m
	}
	c := m[rule]
	if c == nil {
		c = &RuleCounts{}
		m[rule] = c
	}
	return c
}

// evictOldestLocked closes the oldest open window of a machine early; its
// record is stamped when it was closed (now), not at the window's end.
func (e *Engine) evictOldestLocked(node string, now time.Time) {
	var oldest winKey
	var ow *window
	for wk, w := range e.win {
		if wk.NodeID == node && (ow == nil || w.start.Before(ow.start)) {
			oldest, ow = wk, w
		}
	}
	if ow == nil {
		return
	}
	if s, ok := summary(oldest, ow, ow.folded, minTime(ow.start.Add(ow.period), now)); ok {
		e.queueLocked(s)
	}
	delete(e.win, oldest)
	e.perNode[node]--
}

func (e *Engine) queueLocked(s Summary) {
	e.nextID++
	s.ID = e.nextID
	e.pending = append(e.pending, s)
	if n := len(e.pending) - e.o.MaxPending; n > 0 {
		e.lost += int64(n)
		e.pending = append(e.pending[:0:0], e.pending[n:]...)
	}
}

// summary is the count record of n folded lines of window w, stamped at.
func summary(wk winKey, w *window, n int, at time.Time) (Summary, bool) {
	if n <= 0 {
		return Summary{}, false
	}
	return Summary{Key: wk.Key, Tag: w.tag, Rule: wk.rule, Level: w.level, Repeat: n, At: at,
		Msg: fmt.Sprintf("%d more lines like this in %s (rule %s): %s", n, w.period, wk.rule, w.first)}, true
}

// Flush closes every window that has ended by now and returns the count
// records waiting to be written, oldest first. They stay waiting until Done
// is called with them (after the store took them).
func (e *Engine) Flush(now time.Time) []Summary {
	e.mu.Lock()
	defer e.mu.Unlock()
	var ended []Summary
	for wk, w := range e.win {
		if now.Sub(w.start) < w.period {
			continue
		}
		if s, ok := summary(wk, w, w.folded, w.start.Add(w.period)); ok {
			ended = append(ended, s)
		}
		delete(e.win, wk)
		e.perNode[wk.NodeID]--
	}
	// Identities not seen for longer than their rule remembers are
	// forgotten (their next line is kept anyway).
	keep := map[string]time.Duration{}
	for _, r := range e.rules {
		if r.Action == ActionFirst {
			keep[r.Name] = r.Remember
		}
	}
	for sk, at := range e.seen {
		if d, ok := keep[sk.rule]; !ok || now.Sub(at) >= d {
			delete(e.seen, sk)
			e.nSeen[sk.node]--
		}
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].At.Before(ended[j].At) })
	for _, s := range ended {
		e.queueLocked(s)
	}
	return append([]Summary(nil), e.pending...)
}

// Done forgets count records that were written.
func (e *Engine) Done(written []Summary) {
	if len(written) == 0 {
		return
	}
	e = e.current() // the records moved with an Adopt
	ids := make(map[uint64]bool, len(written))
	for _, s := range written {
		ids[s.ID] = true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.pending[:0]
	for _, s := range e.pending {
		if !ids[s.ID] {
			out = append(out, s)
		}
	}
	e.pending = out
}

// Drop forgets count records the store refused for good, and counts them
// as lost.
func (e *Engine) Drop(refused []Summary) {
	e = e.current()
	e.Done(refused)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lost += int64(len(refused))
}

// Lost is how many count records were dropped: too many waited, or the
// store refused them.
func (e *Engine) Lost() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lost
}

// Counts returns a copy of the counts of one machine, by rule.
func (e *Engine) Counts(nodeID string) map[string]RuleCounts {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]RuleCounts{}
	for r, c := range e.counts[nodeID] {
		out[r] = *c
	}
	return out
}

// globMatch matches name against a pattern where "*" stands for any run of
// characters (unit names have no path separators, so no other wildcards).
func globMatch(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(name, mid)
		if i < 0 {
			return false
		}
		name = name[i+len(mid):]
	}
	return len(name) >= len(last) && strings.HasSuffix(name, last)
}
