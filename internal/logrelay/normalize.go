package logrelay

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
)

// The logging standard at the relay (log audit 2026-12-10, part 2). A node's
// lines are read, named and filtered here before they go to the store, for
// every agent release alike:
//
//   - service: the program a line is about (logschema.Service for the
//     journal; potluck-agent; llama-server or rpc-server for a launch);
//   - level: always one of logschema's words, read from an explicit word at
//     the start of the text where the sender could not say (a program's
//     stdout in the journal, a launch's output);
//   - the noise policy (logschema.DefaultRules, logs_deny_services,
//     logs_rules_off): lines are dropped, sampled or folded into count
//     records, never a line on the keep list.
//
// The machine's name, id and role are trusted fields of the request
// (fields.go). The body is held in memory for this (at most MaxBodyBytes as
// sent and maxPlainBytes unpacked) and sent to the store uncompressed.

// maxPlainBytes bounds a body after gzip is undone.
const maxPlainBytes = 8 << 20

var errPlainTooLarge = errors.New("logrelay: the unpacked body is larger than the limit")

// policy is the rule engine in force and the settings it was built from.
type policy struct {
	mu  sync.Mutex
	sig string
	e   *logschema.Engine
}

// engine returns the rule engine of the settings in force, building a new
// one when they changed (its windows and counts start again).
func (r *Relay) engine() *logschema.Engine {
	c := r.o.Config()
	sig := strings.Join(c.DenyServices, "\x00") + "\x01" + strings.Join(c.RulesOff, "\x00")
	r.pol.mu.Lock()
	defer r.pol.mu.Unlock()
	if r.pol.e != nil && r.pol.sig == sig {
		return r.pol.e
	}
	allow := logschema.DefaultRepeatAllow
	if contains(c.RulesOff, "repeat-guard") {
		allow = 0
	}
	e, err := logschema.NewEngine(logschema.Options{Rules: logschema.PolicyRules(c.DenyServices, c.RulesOff),
		SudoUsers: logschema.DefaultSudoUsers, RepeatAllow: allow, RepeatPeriod: logschema.DefaultRepeatPeriod})
	if err != nil { // the built-in rules always compile; keep the last engine if not
		r.log.Error("log rules", "err", err)
		if r.pol.e == nil {
			r.pol.e, _ = logschema.NewEngine(logschema.Options{})
		}
		return r.pol.e
	}
	e.Adopt(r.pol.e) // open windows, waiting count records and counts carry over
	r.pol.e, r.pol.sig = e, sig
	return e
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// RuleCounts returns what the noise policy did with one node's lines, by
// rule (dropped, sampled, folded, kept by the keep list); nil before any.
func (r *Relay) RuleCounts(nodeID string) map[string]logschema.RuleCounts {
	e := r.currentEngine()
	if e == nil {
		return nil
	}
	c := e.Counts(nodeID)
	if len(c) == 0 {
		return nil
	}
	return c
}

// DecideOwn decides one line of Potluck's own child output by the noise
// policy (selflog). tag is the line's trusted fields ([]Field): the count
// records RunRules writes for its window carry them.
func (r *Relay) DecideOwn(k logschema.Key, l logschema.Line, tag any) logschema.Decision {
	return r.engine().Decide(k, l, r.o.Now(), tag)
}

// batch is one node request as the normaliser sees it.
type batch struct {
	nodeID, source string
	launchID       string  // for source launch: windows are per launch
	launchRole     string  // host or worker, for source launch
	fields         []Field // the request's trusted fields (a count record's own, later)
}

// line fields the normaliser reads.
type rawLine struct {
	Msg       string `json:"_msg"`
	Time      string `json:"_time"`
	Level     string `json:"level"`
	Unit      string `json:"unit"`
	UserUnit  string `json:"user_unit"`
	Subject   string `json:"subject_unit"`
	Ident     string `json:"ident"`
	Transport string `json:"transport"`
}

// lineTime is when a line was written: its _time, kept within the last
// hour (a clock far off counts as now), else now.
func lineTime(s string, now time.Time) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.After(now) || now.Sub(t) > time.Hour {
		return now
	}
	return t
}

// normalize rewrites a body of JSON lines. Lines that are not JSON objects
// are passed on as they are (the store decides). kept is how many lines go
// to the store. The decisions take effect when tx is committed: after the
// store took the lines, so a batch sent again is decided the same way.
func (r *Relay) normalize(body []byte, b batch) (out []byte, kept int, tx *logschema.Tx) {
	tx = r.engine().Begin()
	now := r.o.Now()
	var buf bytes.Buffer
	buf.Grow(len(body) + len(body)/4)
	for len(body) > 0 {
		var ln []byte
		if i := bytes.IndexByte(body, '\n'); i >= 0 {
			ln, body = body[:i], body[i+1:]
		} else {
			ln, body = body, nil
		}
		ln = bytes.TrimRight(ln, "\r")
		if len(bytes.TrimSpace(ln)) == 0 {
			continue
		}
		var m map[string]json.RawMessage
		var raw rawLine
		if json.Unmarshal(ln, &m) != nil || json.Unmarshal(ln, &raw) != nil {
			buf.Write(ln)
			buf.WriteByte('\n')
			kept++
			continue
		}
		service, level, from := classify(b, raw)
		d := tx.Decide(logschema.Key{NodeID: b.nodeID, Source: b.source, Service: service, Launch: b.launchID},
			logschema.Line{Source: b.source, Service: service, Level: level, Msg: raw.Msg}, lineTime(raw.Time, now), b.fields)
		if !d.Store {
			continue
		}
		set := func(k, v string) {
			if v == "" {
				delete(m, k)
				return
			}
			q, _ := json.Marshal(v)
			m[k] = q
		}
		set(logschema.FieldService, service)
		set(logschema.FieldLevel, d.Level)
		set(logschema.FieldLevelFrom, from)
		if d.Rule != "" {
			set(logschema.FieldRule, d.Rule)
		}
		enc, err := json.Marshal(m)
		if err != nil {
			continue
		}
		buf.Write(enc)
		buf.WriteByte('\n')
		kept++
	}
	return buf.Bytes(), kept, tx
}

// classify names the program a line is about and decides its level.
func classify(b batch, l rawLine) (service, level, from string) {
	switch b.source {
	case agentproto.LogSourceJournal:
		service = logschema.Service(logschema.Journal{Unit: l.Unit, UserUnit: l.UserUnit, Subject: l.Subject, Ident: l.Ident}, l.Msg)
		// The journal's priority 6 is all a program's stdout gets: an
		// explicit word at the start of its text says more. An agent before
		// 0.1.13 does not send the transport, so priority 6 is taken as that.
		given := logschema.NormalizeLevel(l.Level)
		override := given == "" || (given == logschema.LevelInfo && (l.Transport == "" || l.Transport == "stdout"))
		level, from = logschema.DecideLevel(l.Level, l.Msg, override)
	case agentproto.LogSourceAgent:
		service = logschema.ServiceAgent
		level, from = logschema.DecideLevel(l.Level, l.Msg, false)
	case agentproto.LogSourceLaunch:
		service = logschema.ServiceLlama
		if b.launchRole == logschema.RoleWorker {
			service = logschema.ServiceRPC
		}
		given := logschema.NormalizeLevel(l.Level)
		level, from = logschema.DecideLevel(l.Level, l.Msg, given == "" || given == logschema.LevelInfo)
	default:
		service = b.source
		level, from = logschema.DecideLevel(l.Level, l.Msg, false)
	}
	return service, level, from
}

// writeSummary writes the count record of a folded window.
func writeSummary(buf *bytes.Buffer, s logschema.Summary) {
	lv := logschema.NormalizeLevel(s.Level)
	if lv == "" {
		lv = logschema.LevelInfo
	}
	rec := map[string]string{
		logschema.FieldTime: s.At.UTC().Format(time.RFC3339Nano), logschema.FieldMsg: s.Msg,
		logschema.FieldService: s.Key.Service, logschema.FieldLevel: lv, logschema.FieldLevelFrom: logschema.LevelFromPriority,
		logschema.FieldRule: s.Rule, logschema.FieldRepeat: strconv.Itoa(s.Repeat),
	}
	enc, _ := json.Marshal(rec)
	buf.Write(enc)
	buf.WriteByte('\n')
}

// unpack reads the whole body, undoing gzip; errTooLarge or errPlainTooLarge
// when a limit is passed.
func unpack(body io.Reader, enc string) ([]byte, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if enc != "gzip" {
		return data, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	plain, err := io.ReadAll(io.LimitReader(zr, maxPlainBytes+1))
	if err != nil {
		return nil, err
	}
	if len(plain) > maxPlainBytes {
		return nil, errPlainTooLarge
	}
	return plain, nil
}

// FlushEvery is how often the count records of windows that ended without a
// later line are written.
const FlushEvery = 15 * time.Second

// RunRules writes, every FlushEvery until ctx ends, the count records of the
// noise policy's windows that ended with no later line of their stream.
func (r *Relay) RunRules(ctx context.Context) {
	t := time.NewTicker(FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.flushRules(ctx)
		}
	}
}

// currentEngine is the engine built last, nil before any line.
func (r *Relay) currentEngine() *logschema.Engine {
	r.pol.mu.Lock()
	defer r.pol.mu.Unlock()
	return r.pol.e
}

func (r *Relay) flushRules(ctx context.Context) {
	e := r.currentEngine()
	if e == nil || !r.passOn() {
		return
	}
	// Records of one request's fields go together; a group is forgotten
	// only when the store took it (else it is tried again next time).
	type group struct {
		fields []Field
		buf    bytes.Buffer
		sums   []logschema.Summary
	}
	var groups []*group
	byKey := map[string]*group{}
	for _, s := range e.Flush(r.o.Now()) {
		f, _ := s.Tag.([]Field)
		k := fieldsKey(f)
		g := byKey[k]
		if g == nil {
			g = &group{fields: f}
			byKey[k] = g
			groups = append(groups, g)
		}
		writeSummary(&g.buf, s)
		g.sums = append(g.sums, s)
	}
	for _, g := range groups {
		cctx, cancel := context.WithTimeout(ctx, ForwardTimeout)
		req, err := http.NewRequestWithContext(cctx, http.MethodPost, r.insert+"?"+storeQuery(g.fields), bytes.NewReader(g.buf.Bytes()))
		if err == nil {
			req.Header.Set("Content-Type", "application/stream+json")
			resp, err := r.client.Do(req)
			switch {
			case err != nil:
				r.storeDown("op", "count records", "err", err)
			default:
				io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				switch {
				case resp.StatusCode/100 == 2:
					e.Done(g.sums)
				case resp.StatusCode/100 == 4 && resp.StatusCode != http.StatusTooManyRequests:
					// Refused for good (a bad record): sending it again
					// would be refused again. Dropped and counted.
					e.Drop(g.sums)
					r.storeDown("op", "count records refused, dropped", "status", resp.StatusCode, "records", len(g.sums))
				default:
					r.storeDown("op", "count records", "status", resp.StatusCode)
				}
			}
		}
		cancel()
	}
}

func fieldsKey(f []Field) string {
	var b strings.Builder
	for _, x := range f {
		b.WriteString(x.Name)
		b.WriteByte('=')
		b.WriteString(x.Value)
		b.WriteByte(0)
	}
	return b.String()
}

// denyUnits is the logs object's deny_units: the settings' deny list less
// the services that carry security lines (logschema.NeverDeny), which
// agents drop before sending (they match a unit or unit.service), before the
// relay's keep list could see them.
func denyUnits(c config.Logs) []string {
	return logschema.SafeDeny(c.DenyServices)
}
