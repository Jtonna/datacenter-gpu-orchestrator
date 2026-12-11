package main

import (
	"context"
	"log/slog"
	"runtime"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/availability"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/groups"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logrelay"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/obsrec"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/pool"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/scheduler"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/usage"
)

// obsDeps is what the observability records are made from. Any of relay,
// pool and groups may be nil.
type obsDeps struct {
	relay  *logrelay.Relay
	conf   func() *config.Config
	hist   *history.Store
	reqs   *usage.Recorder
	sched  *scheduler.Scheduler
	pool   *pool.Pool
	groups *groups.Store
	log    *slog.Logger
}

// startObservability writes Potluck's observability records to the log store
// (internal/obsrec; observability plan S1 to S3): every history event, every
// finished request and a stats sample per machine every 10 s, with the trace
// ids. It writes nothing while there is no log store (logs_store_url may be
// set later) or logs_enabled is off. Every producer only reads memory and
// queues.
func startObservability(ctx context.Context, d obsDeps) *obsrec.Writer {
	if d.relay == nil {
		return nil
	}
	w := obsrec.New(obsrec.Options{URL: d.relay.RecordURL, Logger: d.log})
	w.Run(ctx)
	d.relay.SetRecordFigures(func() any { return w.Figures() })
	local := func() obsrec.Local {
		name := "local"
		if c := d.conf(); c != nil && c.LocalNodeName() != "" {
			name = c.LocalNodeName()
		}
		return obsrec.Local{ID: name, Name: name, Platform: runtime.GOOS + "-" + runtime.GOARCH, Release: potluckRelease}
	}
	var idOf obsrec.IDOf
	if d.pool != nil {
		p := d.pool
		idOf = func(name string) (string, bool) { return p.LogSnapshot().IDByName(name) }
	}
	// S1: the history events, as recorded (the subscriber runs on the
	// recording goroutine: it only encodes and queues).
	if d.hist != nil && d.hist.On() {
		d.hist.Subscribe(func(e history.Event) {
			if w.On() {
				w.Add(obsrec.EventRecord(e, local(), idOf))
			}
		})
	}
	// S2: every finished request.
	if d.reqs != nil {
		d.reqs.SetSink(func(r usage.Request) {
			if w.On() {
				w.Add(obsrec.RequestRecord(r, local()))
			}
		})
	}
	// S3: the stats sampler, from the agents' last heartbeats.
	if d.pool != nil && d.sched != nil {
		obsrec.NewSampler(obsrec.SamplerOptions{Writer: w, Read: func(ctx context.Context, zones bool) ([]obsrec.NodeSample, error) {
			return readNodes(ctx, d, zones)
		}}).Run(ctx)
	}
	return w
}

// readNodes is every machine of the pool as obsrec needs it: the pool's facts
// (the agents' last stats), with the zone state from the scheduler's status
// when zones is true (one read-only status query, as the availability
// sampler makes). Removed machines are left out.
func readNodes(ctx context.Context, d obsDeps, zones bool) ([]obsrec.NodeSample, error) {
	facts := d.pool.Facts()
	state := map[string]availability.Sample{}
	var stPtr *scheduler.Status
	if zones {
		st, err := d.sched.Status(ctx)
		if err != nil {
			return nil, err
		}
		stPtr = &st
		for _, s := range availability.Classify(&st, facts) {
			state[s.Node] = s
		}
	}
	var member map[string]string
	if zones && d.groups != nil {
		member = d.groups.Memberships()
	}
	snap := d.pool.LogSnapshot()
	out := make([]obsrec.NodeSample, 0, len(facts))
	placed := placedRoles(stPtr)
	for _, f := range facts {
		if f.State == pool.StateRemoved {
			continue
		}
		n := obsrec.NodeSample{ID: f.ID, Name: f.Name, Platform: f.Platform, Release: f.Release, Role: f.Role, Stats: f.Stats}
		// Before the agent reports its role: the instance's placement, else
		// the launches Potluck holds for it.
		n.PlacedRole = placed[f.ID]
		if n.PlacedRole == "" {
			if r := snap.Role(f.ID); r != logschema.RoleIdle {
				n.PlacedRole = r
			}
		}
		if s, ok := state[f.ID]; ok {
			n.Zone, n.Busy = string(s.State), s.Busy
		}
		n.Group = member[f.ID]
		if lid, prof, key, ok := snap.Current(f.ID); ok {
			n.LaunchID, n.Profile, n.InstanceKey = lid, prof, key
		}
		out = append(out, n)
	}
	return out, nil
}

// placedRoles is the part each machine plays in the instances of st: host
// for the machine an instance's llama-server runs on, worker for the other
// machines of its placement. nil st: none.
func placedRoles(st *scheduler.Status) map[string]string {
	out := map[string]string{}
	if st == nil {
		return out
	}
	for i := range st.Instances {
		in := &st.Instances[i]
		for _, m := range in.Nodes {
			if out[string(m.ID)] == "" {
				out[string(m.ID)] = logschema.RoleWorker
			}
		}
		if h := availability.HostOf(st, in); h != "" {
			out[string(h)] = logschema.RoleHost
		}
	}
	return out
}
