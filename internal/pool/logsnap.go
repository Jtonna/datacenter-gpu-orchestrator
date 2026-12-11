package pool

import (
	"encoding/json"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/supervise"
)

// Central logging (CR-10, design section 4.4): the log routes must never wait
// for the pool. The pool publishes what they need as an immutable snapshot
// behind an atomic pointer, each time one of these facts changes: a
// registration, a node leaving or being removed, a launch starting or ending.
// A heartbeat changes none of them and publishes nothing.

// LogNode is what the log routes need to know about a node.
type LogNode struct {
	StartID  string // agent_start_id of the node's registration
	Name     string
	Platform string
	Release  string // the agent's release
}

// logLaunch is a launch as the log routes see it. role is host (a
// llama-server the agent started) or worker (an rpc-server).
type logLaunch struct{ node, profile, key, role string }

// launchRole is the logging role of a launch (logschema.RoleHost or RoleWorker).
func launchRole(l *launch) string {
	if l.host {
		return "host"
	}
	return "worker"
}

// LogSnapshot is the pool's state as the log routes see it. It is never
// changed after it was published.
type LogSnapshot struct {
	nodes    map[string]LogNode
	launches map[string]logLaunch
	// current is the one launch a node holds now, by node id; a node with
	// none or with more than one is not in it.
	current map[string]string
	// roles is host or worker for every node that holds a launch.
	roles map[string]string
}

// Node returns a node whose heartbeat would be accepted: registered, not
// left, not removed.
func (s *LogSnapshot) Node(id string) (LogNode, bool) {
	n, ok := s.nodes[id]
	return n, ok
}

// Profile returns the profile of a launch Potluck holds, or held until
// lately, on that node.
func (s *LogSnapshot) Profile(launchID, nodeID string) (string, bool) {
	l, ok := s.launches[launchID]
	if !ok || l.node != nodeID {
		return "", false
	}
	return l.profile, true
}

// IDByName returns the id of the node with that name; a name that is
// already a node id is returned as it is.
func (s *LogSnapshot) IDByName(name string) (string, bool) {
	if _, ok := s.nodes[name]; ok {
		return name, true
	}
	for id, n := range s.nodes {
		if n.Name == name {
			return id, true
		}
	}
	return "", false
}

// InstanceKey returns the trace key of the instance a launch of that node
// belongs to (scheduler/trace.go); "" when not known.
func (s *LogSnapshot) InstanceKey(launchID, nodeID string) string {
	l, ok := s.launches[launchID]
	if !ok || l.node != nodeID {
		return ""
	}
	return l.key
}

// Current returns the one launch a node holds now: its id, profile and
// instance key. ok is false when the node holds none or more than one.
func (s *LogSnapshot) Current(nodeID string) (launchID, profile, key string, ok bool) {
	id, ok := s.current[nodeID]
	if !ok {
		return "", "", "", false
	}
	l := s.launches[id]
	return id, l.profile, l.key, true
}

// LaunchRole returns the role of a launch of that node: host or worker; ""
// when not known.
func (s *LogSnapshot) LaunchRole(launchID, nodeID string) string {
	l, ok := s.launches[launchID]
	if !ok || l.node != nodeID {
		return ""
	}
	return l.role
}

// Role returns the part a node plays now: host when it holds a host launch,
// worker when it holds worker launches only, idle when it holds none.
func (s *LogSnapshot) Role(nodeID string) string {
	if r, ok := s.roles[nodeID]; ok {
		return r
	}
	return "idle"
}

// LogSnapshot returns the current snapshot. It takes no lock and never
// returns nil.
func (p *Pool) LogSnapshot() *LogSnapshot { return p.logSnap.Load() }

// keepEndedLaunches is how many ended launches stay in the snapshot: the
// last lines of a launch (the ones that say why it ended) arrive after
// Potluck has dropped it.
const keepEndedLaunches = 256

type endedLaunch struct {
	id string
	logLaunch
}

// endLaunchLocked drops a launch from the pool and remembers its profile for
// the log routes. confirmed: the launch is known not to run any more (the
// agent reported it exited or no longer has it, was reset, or never started
// it); only then is the stop seen (core.Node.StopSeenAt). A worker still
// stopping when the wait gave up leaves it unseen: its memory may still be
// held, and the scheduler then waits to the end of the window (TS1).
func (p *Pool) endLaunchLocked(l *launch, confirmed bool) {
	if _, held := p.launches[l.id]; !held {
		return
	}
	delete(p.launches, l.id)
	supervise.Point("pool.end_launch", l.id) // test hook: a panic half-way, under p.mu
	if a := p.agents[string(l.node)]; a != nil {
		if confirmed && !l.probe { // a probe's end is not the node's launch ending
			a.stopSeen, a.figsSinceStop = p.o.Clock(), 0
		}
		p.rebuildLocked()
	}
	p.ended = append(p.ended, endedLaunch{l.id, logLaunch{string(l.node), l.profile, l.key, launchRole(l)}})
	if n := len(p.ended) - keepEndedLaunches; n > 0 {
		p.ended = append(p.ended[:0:0], p.ended[n:]...)
	}
}

// publishLogSnapLocked builds and publishes a new snapshot.
func (p *Pool) publishLogSnapLocked() {
	s := &LogSnapshot{nodes: make(map[string]LogNode, len(p.agents)), launches: make(map[string]logLaunch, len(p.launches)+len(p.ended)),
		current: map[string]string{}, roles: map[string]string{}}
	for id, a := range p.agents {
		if a.left || p.admin[id].Removed {
			continue
		}
		s.nodes[id] = LogNode{StartID: a.reg.AgentStartID, Name: a.reg.Name, Platform: a.platform, Release: a.reg.AgentRelease}
	}
	for _, e := range p.ended {
		s.launches[e.id] = e.logLaunch
	}
	many := map[string]bool{}
	for id, l := range p.launches {
		role := launchRole(l)
		s.launches[id] = logLaunch{string(l.node), l.profile, l.key, role}
		n := string(l.node)
		if s.roles[n] != "host" {
			s.roles[n] = role
		}
		if _, dup := s.current[n]; dup {
			many[n] = true
		}
		s.current[n] = id
	}
	for n := range many {
		delete(s.current, n)
	}
	p.logSnap.Store(s)
}

// NodeLogs is the "logs" part of a node's status (CR-10): what Potluck's log
// route counted for the node, and what the node's agent reports about its
// own shipping.
type NodeLogs struct {
	AcceptedBytes    int64            `json:"accepted_bytes"`
	AcceptedRequests int64            `json:"accepted_requests"`
	Refused          map[string]int64 `json:"refused"` // by reason word
	// Rules is what the noise policy did with the node's lines, by rule
	// (logschema): dropped, sampled, folded into count records, and kept by
	// the keep list. Absent before any.
	Rules map[string]logschema.RuleCounts `json:"rules,omitempty"`
	// Agent is from the agent's last heartbeat; absent when it reports none
	// (release 0.1.0, or shipping is off).
	Agent *agentproto.LogShipping `json:"agent,omitempty"`
}

// parseShipping reads the heartbeat's logs object. Anything unreadable is
// taken as "not reported".
func parseShipping(raw json.RawMessage) *agentproto.LogShipping {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var v agentproto.LogShipping
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	if len(v.LastError) > 512 {
		v.LastError = v.LastError[:512]
	}
	return &v
}
