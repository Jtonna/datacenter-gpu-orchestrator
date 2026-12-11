package api

import (
	"net/http"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logrelay"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/pool"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/proxy"
)

// Central logging (CR-10, docs/architecture.md section 6, agent contract 11.3). Potluck is the
// pass-through in front of the log store:
//
//	GET  /api/pool/nodes/{id}/logs     the node's logs object
//	POST /api/pool/nodes/{id}/logs     a node's log lines (?source=agent|launch|journal[&launch_id=...])
//	GET  /api/logs/config              the clients' logs object
//	POST /api/logs                     a client's log lines
//	GET  /api/logs/query               a read-only LogsQL query, passed to the store
//	     /logs/...                     the store's own pages and query API, read only
//
// The work is in internal/logrelay. These handlers take no lock of the pool
// or of the scheduler: the relay reads the pool's published snapshot and the
// configuration snapshot, and a log flood is stopped by the relay's cap, not
// by anything the scheduler waits for. With no relay, or while logging is
// off, every route answers 404.

func (s *Server) logRoutes(m *http.ServeMux) {
	off := func(w http.ResponseWriter, r *http.Request) bool {
		if s.opts.Logs != nil {
			return false
		}
		proxy.WriteError(w, http.StatusNotFound, "no such path: "+r.URL.Path, "invalid_request_error", "not found", nil)
		return true
	}
	m.HandleFunc("GET /api/pool/nodes/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServeNodeObject(w, r, r.PathValue("id"))
		}
	})
	m.HandleFunc("POST /api/pool/nodes/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServeNode(w, r, r.PathValue("id"))
		}
	})
	m.HandleFunc("GET "+agentproto.PathClientLogsConfig, func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServeClientObject(w, r)
		}
	})
	m.HandleFunc("POST "+agentproto.PathClientLogs, func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServeClient(w, r)
		}
	})
	// The read side (design section 7): the store's own search page and
	// query API under /logs/ (read only), and one query passed through.
	m.HandleFunc("GET "+agentproto.PathLogsQuery, func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServeQuery(w, r)
		}
	})
	m.HandleFunc(agentproto.PathLogsPages, func(w http.ResponseWriter, r *http.Request) {
		if !off(w, r) {
			s.opts.Logs.ServePages(w, r)
		}
	})
}

// LogLookups are the relay's two lookups, read from the pool's published
// snapshot. Neither takes the pool's lock. get may return nil (fleet
// membership: no node is known).
func LogLookups(get func() *pool.Pool) (node func(id string) (logrelay.Node, bool), launch func(launchID, nodeID string) (string, bool)) {
	node = func(id string) (logrelay.Node, bool) {
		p := get()
		if p == nil {
			return logrelay.Node{}, false
		}
		n, ok := p.LogSnapshot().Node(id)
		return logrelay.Node{StartID: n.StartID, Name: n.Name, Platform: n.Platform, Release: n.Release}, ok
	}
	launch = func(launchID, nodeID string) (string, bool) {
		p := get()
		if p == nil {
			return "", false
		}
		return p.LogSnapshot().Profile(launchID, nodeID)
	}
	return node, launch
}

// LogRoleLookups are the relay's role lookups (logrelay.Options Role and
// LaunchRole), read from the pool's log snapshot without a lock.
func LogRoleLookups(get func() *pool.Pool) (role func(nodeID string) string, launchRole func(launchID, nodeID string) string) {
	role = func(nodeID string) string {
		if p := get(); p != nil {
			return p.LogSnapshot().Role(nodeID)
		}
		return ""
	}
	launchRole = func(launchID, nodeID string) string {
		if p := get(); p != nil {
			return p.LogSnapshot().LaunchRole(launchID, nodeID)
		}
		return ""
	}
	return role, launchRole
}

// LogTraceLookups are the relay's trace lookups (logrelay.Options LaunchKey
// and Current), read from the pool's log snapshot without a lock.
func LogTraceLookups(get func() *pool.Pool) (launchKey func(launchID, nodeID string) string, current func(nodeID string) (string, string, string, bool)) {
	launchKey = func(launchID, nodeID string) string {
		if p := get(); p != nil {
			return p.LogSnapshot().InstanceKey(launchID, nodeID)
		}
		return ""
	}
	current = func(nodeID string) (string, string, string, bool) {
		if p := get(); p != nil {
			return p.LogSnapshot().Current(nodeID)
		}
		return "", "", "", false
	}
	return launchKey, current
}

// logFacts adds what the log route counted for each node to its facts.
func (s *Server) logFacts(facts []pool.NodeFacts) {
	rl := s.opts.Logs
	if rl == nil {
		return
	}
	on := rl.On()
	for i := range facts {
		c, sent := rl.NodeCounters(facts[i].ID)
		if !sent && !on && facts[i].Logs == nil {
			continue
		}
		if facts[i].Logs == nil {
			facts[i].Logs = &pool.NodeLogs{}
		}
		if c.Refused == nil {
			c.Refused = map[string]int64{}
		}
		facts[i].Logs.AcceptedBytes, facts[i].Logs.AcceptedRequests, facts[i].Logs.Refused = c.AcceptedBytes, c.AcceptedRequests, c.Refused
		facts[i].Logs.Rules = rl.RuleCounts(facts[i].ID)
	}
}

// logStatus adds the relay's own figures to a status view, when logging is
// on or Potluck has a log store address.
func (s *Server) logStatus(v map[string]any) {
	if rl := s.opts.Logs; rl != nil && (rl.On() || rl.HasStore()) {
		v["logs"] = rl.Status()
	}
}
