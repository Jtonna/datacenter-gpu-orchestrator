package obsrec

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/supervise"
)

// The stats sampler (S3): every PollEvery (2 s, the heartbeat rate) it reads
// what the agents last pushed, from memory; every Every (10 s) it writes one
// record per machine with the last reading and, for the thermal fields, the
// extreme of the window (temperature and power maxima, clock minima), so a
// peak or a clock drop between two records is kept.

// Defaults.
const (
	DefaultEvery     = 10 * time.Second
	DefaultPollEvery = 2 * time.Second
	// CooldownFor: a machine whose load ended this recently is in phase
	// cooldown rather than idle.
	CooldownFor = 15 * time.Minute
	maxGPUs     = 2
	maxTemps    = 16
	maxFans     = 8
)

// Phases of a machine in a stats record.
const (
	PhaseIdle       = "idle"
	PhaseLoading    = "loading"
	PhaseServing    = "serving"     // an instance is ready and has requests in flight
	PhaseLoadedIdle = "loaded_idle" // an instance is ready, nothing in flight
	PhaseCooldown   = "cooldown"    // free, its last load ended within CooldownFor
	PhaseDown       = "down"
	PhaseOff        = "off"
)

// NodeSample is one machine as Potluck holds it now.
type NodeSample struct {
	ID, Name, Platform, Release, Group string
	// Zone is the availability state (free, in_use, loading, lost,
	// set_aside, off); Busy the requests in flight over the slots.
	Zone string
	Busy float64
	// Role is what the agent reports (host, helper, ...); LaunchID,
	// Profile and InstanceKey the one launch Potluck holds for it.
	Role, LaunchID, Profile, InstanceKey string
	// PlacedRole is the part Potluck gave the machine (host or worker):
	// from the placement of an instance and the launches it holds, known
	// before the agent reports a role of its own; "" for none.
	PlacedRole string
	// Stats is the agent's last stats object (stats contract), raw.
	Stats json.RawMessage
}

// SamplerOptions configure a Sampler.
type SamplerOptions struct {
	// Read returns every machine now. It must only read memory; it runs on
	// the sampler's goroutine. zones is false on the polls between two
	// records, where only the stats are needed (Zone, Busy may be empty).
	Read      func(ctx context.Context, zones bool) ([]NodeSample, error)
	Writer    *Writer
	Every     time.Duration
	PollEvery time.Duration
	Now       func() time.Time
}

// Sampler builds the stats records. Create it with NewSampler.
type Sampler struct {
	o   SamplerOptions
	win map[string]*window
	// lastBusy is when each machine was last seen loading or in use.
	lastBusy map[string]time.Time
}

// NewSampler builds a sampler; Run starts it.
func NewSampler(o SamplerOptions) *Sampler {
	if o.Every <= 0 {
		o.Every = DefaultEvery
	}
	if o.PollEvery <= 0 || o.PollEvery > o.Every {
		o.PollEvery = min(DefaultPollEvery, o.Every)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Sampler{o: o, win: map[string]*window{}, lastBusy: map[string]time.Time{}}
}

// window holds the extremes of one machine since its last record.
type window struct {
	gpuTempMax, gpuClockMin, gpuPowerMax [maxGPUs]float64
	gpuUtilSum                           [maxGPUs]float64
	gpuUtilN                             [maxGPUs]int
	cpuTempMax, headlineMax              float64
	polls                                int
}

func newWindow() *window {
	w := &window{cpuTempMax: math.NaN(), headlineMax: math.NaN()}
	for i := range maxGPUs {
		w.gpuTempMax[i], w.gpuClockMin[i], w.gpuPowerMax[i] = math.NaN(), math.NaN(), math.NaN()
	}
	return w
}

func fmax(a, b float64) float64 {
	if math.IsNaN(a) {
		return b
	}
	return max(a, b)
}

func fmin(a, b float64) float64 {
	if math.IsNaN(a) {
		return b
	}
	return min(a, b)
}

// observe adds one reading to the window.
func (w *window) observe(st *agentproto.Stats) {
	w.polls++
	for i, g := range st.GPUs {
		if i >= maxGPUs {
			break
		}
		if g.TempC != nil {
			w.gpuTempMax[i] = fmax(w.gpuTempMax[i], *g.TempC)
		}
		if g.ClockMHz != nil {
			w.gpuClockMin[i] = fmin(w.gpuClockMin[i], *g.ClockMHz)
		}
		if g.PowerW != nil {
			w.gpuPowerMax[i] = fmax(w.gpuPowerMax[i], *g.PowerW)
		}
		if g.UtilPercent != nil {
			w.gpuUtilSum[i] += *g.UtilPercent
			w.gpuUtilN[i]++
		}
	}
	if t, ok := cpuTemp(st); ok {
		w.cpuTempMax = fmax(w.cpuTempMax, t)
	}
	if st.HeadlineTempC != nil {
		w.headlineMax = fmax(w.headlineMax, *st.HeadlineTempC)
	}
}

// cpuTemp is the hottest processor sensor: the stats contract's CPU-chip
// rule (4.6): chip k10temp, coretemp or zenpower, or a label starting with
// Tctl, Tdie or Package.
func cpuTemp(st *agentproto.Stats) (float64, bool) {
	t, ok := math.Inf(-1), false
	for _, s := range st.Temps {
		if s.ChipName == "k10temp" || s.ChipName == "coretemp" || s.ChipName == "zenpower" ||
			strings.HasPrefix(s.Label, "Tctl") || strings.HasPrefix(s.Label, "Tdie") || strings.HasPrefix(s.Label, "Package") {
			t, ok = max(t, s.Celsius), true
		}
	}
	return t, ok
}

func parseStats(raw json.RawMessage) (*agentproto.Stats, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var st agentproto.Stats
	if json.Unmarshal(raw, &st) != nil || st.StatsVersion != agentproto.StatsVersion {
		return nil, false
	}
	return &st, true
}

// Run polls and writes until ctx ends. Nothing is read while the writer is
// off (central logging off).
func (s *Sampler) Run(ctx context.Context) {
	supervise.Go(ctx, supervise.Spec{Name: "obsrec.stats", Policy: supervise.Restart}, func(ctx context.Context) {
		t := time.NewTicker(s.o.PollEvery)
		defer t.Stop()
		next := s.o.Now().Truncate(s.o.Every).Add(s.o.Every)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if !s.o.Writer.On() {
				clear(s.win)
				continue
			}
			now := s.o.Now()
			emit := !now.Before(next)
			s.Poll(ctx, now, emit)
			if emit {
				next = now.Truncate(s.o.Every).Add(s.o.Every)
			}
		}
	})
}

// Poll reads every machine once; with emit it writes their records and
// starts new windows. Exported for tests.
func (s *Sampler) Poll(ctx context.Context, now time.Time, emit bool) {
	nodes, err := s.o.Read(ctx, emit)
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for i := range nodes {
		n := &nodes[i]
		seen[n.ID] = true
		w := s.win[n.ID]
		if w == nil {
			w = newWindow()
			s.win[n.ID] = w
		}
		st, ok := parseStats(n.Stats)
		if ok {
			w.observe(st)
		}
		if !emit {
			continue
		}
		if n.Zone == "loading" || n.Zone == "in_use" {
			s.lastBusy[n.ID] = now
		}
		s.o.Writer.Add(s.record(n, st, w, now))
		s.win[n.ID] = newWindow()
	}
	for id := range s.win {
		if !seen[id] {
			delete(s.win, id)
		}
	}
	for id := range s.lastBusy {
		if !seen[id] {
			delete(s.lastBusy, id)
		}
	}
}

// phase is what the machine is doing, in the words of the plan.
func (s *Sampler) phase(n *NodeSample, now time.Time) (string, float64, bool) {
	var since float64
	last, had := s.lastBusy[n.ID]
	if had {
		since = now.Sub(last).Seconds()
	}
	switch n.Zone {
	case "loading":
		return PhaseLoading, 0, had
	case "in_use":
		if n.Busy > 0 {
			return PhaseServing, 0, had
		}
		return PhaseLoadedIdle, 0, had
	case "free":
		if had && now.Sub(last) <= CooldownFor {
			return PhaseCooldown, since, true
		}
		return PhaseIdle, since, had
	case "off":
		return PhaseOff, since, had
	case "lost", "set_aside":
		return PhaseDown, since, had
	}
	return n.Zone, since, had
}

// record is the stats record of one machine.
func (s *Sampler) record(n *NodeSample, st *agentproto.Stats, w *window, now time.Time) map[string]any {
	rec := map[string]any{logschema.FieldSource: SourceStats, "_time": now.UTC().Format(time.RFC3339Nano),
		logschema.FieldNodeID: n.ID, logschema.FieldNodeName: n.Name, logschema.FieldHost: n.Name,
		logschema.FieldService: logschema.ServicePotluck, logschema.FieldLevel: string(logschema.LevelInfo),
		logschema.FieldLevelFrom: logschema.LevelFromDefault}
	put(rec, "platform", n.Platform)
	put(rec, "release", n.Release)
	put(rec, "group", n.Group)
	put(rec, "zone_state", n.Zone)
	put(rec, "agent_role", n.Role) // the agent's own word, as heartbeated
	put(rec, "launch_id", n.LaunchID)
	put(rec, "profile", n.Profile)
	put(rec, "instance_key", n.InstanceKey)
	ph, since, had := s.phase(n, now)
	rec["phase"] = ph
	rec[logschema.FieldRole] = statsRole(n.Role, n.PlacedRole, ph)
	if ph == PhaseDown {
		rec[logschema.FieldLevel] = string(logschema.LevelWarn)
	}
	if had && since > 0 {
		rec["since_load_end_s"] = math.Round(since)
	}
	if n.Zone == "in_use" {
		rec["busy"] = round2(n.Busy)
	}
	rec["polls"] = w.polls
	msg := fmt.Sprintf("stats %s %s", n.Name, ph)
	if st == nil {
		rec["stats_status"] = "none"
		rec["_msg"] = msg + " (no stats)"
		return rec
	}
	if src, ok := st.Sources["node"]; ok {
		rec["stats_status"] = src.Status
		if src.AgeMS != nil {
			rec["stats_age_ms"] = *src.AgeMS
		}
	}
	for i, g := range st.GPUs {
		if i >= maxGPUs {
			break
		}
		p := "gpu" + strconv.Itoa(i) + "_"
		rec[p+"id"], rec[p+"vendor"], rec[p+"kind"] = g.ID, g.Vendor, g.Kind
		put(rec, p+"name", g.Name)
		putFloat(rec, p+"temp_c", g.TempC)
		putNum(rec, p+"temp_c_max", w.gpuTempMax[i])
		putFloat(rec, p+"clock_mhz", g.ClockMHz)
		putNum(rec, p+"clock_mhz_min", w.gpuClockMin[i])
		putFloat(rec, p+"power_w", g.PowerW)
		putNum(rec, p+"power_w_max", w.gpuPowerMax[i])
		putFloat(rec, p+"fan_pct", g.FanPercent)
		if w.gpuUtilN[i] > 0 {
			rec[p+"util_pct"] = round2(w.gpuUtilSum[i] / float64(w.gpuUtilN[i]))
		}
		rec[p+"mem_used_bytes"] = g.MemUsedBytes
		rec[p+"mem_total_bytes"] = g.MemTotalBytes
		if i == 0 && g.TempC != nil {
			msg += fmt.Sprintf(" gpu %.1fC", *g.TempC)
			if g.ClockMHz != nil {
				msg += fmt.Sprintf(" %.0fMHz", *g.ClockMHz)
			}
		}
	}
	if t, ok := cpuTemp(st); ok {
		rec["cpu_temp_c"] = round2(t)
		putNum(rec, "cpu_temp_c_max", w.cpuTempMax)
		msg += fmt.Sprintf(" cpu %.1fC", t)
	}
	putFloat(rec, "headline_temp_c", st.HeadlineTempC)
	putNum(rec, "headline_temp_c_max", w.headlineMax)
	used := map[string]int{}
	n2 := 0
	for _, t := range st.Temps {
		if t.Label == "" || n2 >= maxTemps {
			continue
		}
		k := "temp_" + fieldWord(t.Label)
		used[k]++
		if used[k] > 1 {
			k += "_" + strconv.Itoa(used[k])
		}
		rec[k+"_c"] = round2(t.Celsius)
		n2++
	}
	for i, f := range st.Fans {
		if i >= maxFans {
			break
		}
		p := "fan" + strconv.Itoa(i) + "_"
		rec[p+"id"] = f.ID
		putFloat(rec, p+"duty_pct", f.DutyPercent)
		putFloat(rec, p+"rpm", f.RPM)
	}
	if st.CPU != nil {
		putFloat(rec, "cpu_util_pct", st.CPU.UtilPercent)
	}
	if st.Load != nil {
		rec["load1"] = st.Load.Load1
	}
	if st.Memory != nil {
		rec["mem_available_bytes"] = st.Memory.AvailableBytes
		rec["mem_total_bytes"] = st.Memory.TotalBytes
	}
	for _, ni := range st.Net {
		if ni.Primary {
			put(rec, "net_if", ni.Name)
			putFloat(rec, "net_rx_mbps", ni.RxMbps)
			putFloat(rec, "net_tx_mbps", ni.TxMbps)
		}
	}
	rec["_msg"] = msg
	return rec
}

// fieldWord makes a sensor label a field name part: lower case, letters
// and digits, other runs as one underscore.
func fieldWord(s string) string {
	var b strings.Builder
	us := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			us = false
		} else if !us && b.Len() > 0 {
			b.WriteByte('_')
			us = true
		}
	}
	return strings.TrimSuffix(b.String(), "_")
}

func putNum(rec map[string]any, k string, v float64) {
	if !math.IsNaN(v) && !math.IsInf(v, 0) {
		rec[k] = round2(v)
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func msTime(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }

// statsRole is the standard role of a machine in a stats record: what its
// agent says it is (host, worker); else the part Potluck placed it in (a
// load's first records, before the agent reported its role); off when it is
// off or down; else idle.
func statsRole(agent, placed, phase string) string {
	switch {
	case agent == logschema.RoleHost || agent == logschema.RoleWorker:
		return agent
	case phase != PhaseOff && phase != PhaseDown && (placed == logschema.RoleHost || placed == logschema.RoleWorker):
		return placed
	case phase == PhaseOff || phase == PhaseDown:
		return logschema.RoleOff
	}
	return logschema.RoleIdle
}
