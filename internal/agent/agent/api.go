package agent

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agent/filecache"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agent/launch"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/agentproto"
)

// ReasonNotCurrent answers a stop of an id that is not the current launch.
// CONTRACT-QUESTION: 6.5 gives the 409 but no reason word; the agent uses
// "not_current".
const ReasonNotCurrent = "not_current"

// ReasonStarting answers 503 while the agent has not yet re-adopted a launch
// left by an earlier agent process: the launch state is not known yet.
const ReasonStarting = "agent_starting"

// ReasonForbidden answers a request from an address that is not allowed.
const ReasonForbidden = "forbidden"

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func refusalBody(reason, msg string) agentproto.LaunchRefusal {
	return agentproto.LaunchRefusal{Reason: reason, Message: msg}
}

// Allowed reports whether a request's source address may call the agent API
// (contract 2.2): the configured Potluck address, or an --allow-from entry.
func (a *Agent) Allowed(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	if pl, ok := netip.AddrFromSlice(a.potluckIP); ok && pl.Unmap() == ip {
		return true
	}
	for _, p := range a.opt.AllowFrom {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Handler serves Potluck's calls on the node's address (port 50060).
// GET /status is not served here: it is answered on 127.0.0.1 only.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /launch", a.postLaunch)
	mux.HandleFunc("GET /launch", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, a.Launch.State()) })
	mux.HandleFunc("GET /launch/log", a.getLog)
	mux.HandleFunc("POST /launch/{id}/lease", func(w http.ResponseWriter, r *http.Request) {
		if !a.Launch.Renew(r.PathValue("id")) {
			writeJSON(w, 404, refusalBody(ReasonNotCurrent, "not the current launch"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /launch/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, err := a.Launch.Stop(r.PathValue("id"), r.URL.Query().Get("force") == "1")
		if errors.Is(err, launch.ErrNotCurrent) {
			writeJSON(w, 409, refusalBody(ReasonNotCurrent, "not the current launch; nothing stopped"))
			return
		}
		writeJSON(w, 200, st)
	})
	a.probeRoutes(mux)
	mux.HandleFunc("POST "+agentproto.PathCacheEvict, a.postCacheEvict)
	mux.HandleFunc("POST /reset", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.Launch.Reset(r.Context()))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.Allowed(r.RemoteAddr) {
			writeJSON(w, 403, refusalBody(ReasonForbidden, "source address not allowed"))
			return
		}
		a.noteSource(r)
		// POST /reset needs no launch state and stays open.
		if r.URL.Path != "/reset" && !a.launchRecovered() {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, http.StatusServiceUnavailable, refusalBody(ReasonStarting, "the agent is starting; the launch state is not read yet"))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// LocalHandler serves 127.0.0.1:50060: GET /status only (6.9). Like the
// Potluck-facing API it does not answer from a launch state that is not read
// yet: right after an agent restart it waits for the re-adoption (a moment),
// and answers 503 when that takes longer than 2 s. A launch that runs is
// never shown as role idle.
func (a *Agent) LocalHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != agentproto.PathStatus {
			writeJSON(w, 403, refusalBody(ReasonForbidden, "only GET /status is answered on 127.0.0.1"))
			return
		}
		wait := a.statusWait
		if wait == 0 {
			wait = 2 * time.Second
		}
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-a.recovered:
		case <-r.Context().Done():
			return
		case <-t.C:
			w.Header().Set("Retry-After", "1")
			writeJSON(w, http.StatusServiceUnavailable, refusalBody(ReasonStarting, "the agent is starting; the launch state is not read yet"))
			return
		}
		writeJSON(w, 200, a.Status())
	})
}

func (a *Agent) postLaunch(w http.ResponseWriter, r *http.Request) {
	var req agentproto.LaunchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, 400, refusalBody(agentproto.ReasonInvalidRequest, "body: "+err.Error()))
		return
	}
	done := a.launchAccepted() // the busy file is written before the unit starts (6.14)
	st, ref := a.Launch.Start(r.Context(), req)
	done()
	if ref != nil {
		writeJSON(w, ref.Status, ref.Body)
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

// probeRoutes serves the probe (6.16) as the launch routes serve a launch,
// from the probe manager: no busy file, and a launch that runs is no
// reason to refuse it.
func (a *Agent) probeRoutes(mux *http.ServeMux) {
	p := agentproto.PathProbe
	mux.HandleFunc("POST "+p, func(w http.ResponseWriter, r *http.Request) {
		var req agentproto.LaunchRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSON(w, 400, refusalBody(agentproto.ReasonInvalidRequest, "body: "+err.Error()))
			return
		}
		st, ref := a.Probe.Start(r.Context(), req)
		if ref != nil {
			writeJSON(w, ref.Status, ref.Body)
			return
		}
		writeJSON(w, http.StatusAccepted, st)
	})
	mux.HandleFunc("GET "+p, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, a.Probe.State()) })
	mux.HandleFunc("GET "+agentproto.PathProbeLog, func(w http.ResponseWriter, r *http.Request) { a.serveLog(w, r, a.Probe) })
	mux.HandleFunc("POST "+p+"/{id}/lease", func(w http.ResponseWriter, r *http.Request) {
		if !a.Probe.Renew(r.PathValue("id")) {
			writeJSON(w, 404, refusalBody(ReasonNotCurrent, "not the current probe"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE "+p+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, err := a.Probe.Stop(r.PathValue("id"), r.URL.Query().Get("force") == "1")
		if errors.Is(err, launch.ErrNotCurrent) {
			writeJSON(w, 409, refusalBody(ReasonNotCurrent, "not the current probe; nothing stopped"))
			return
		}
		writeJSON(w, 200, st)
	})
}

const maxLogChunk = 1 << 20

func (a *Agent) getLog(w http.ResponseWriter, r *http.Request) { a.serveLog(w, r, a.Launch) }

func (a *Agent) serveLog(w http.ResponseWriter, r *http.Request, m *launch.Manager) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	data, next, dropped, ok := m.Log(since, maxLogChunk)
	if !ok {
		writeJSON(w, 404, refusalBody(ReasonNotCurrent, "no launch"))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set(agentproto.HeaderNextOffset, strconv.FormatInt(next, 10))
	if dropped > 0 {
		w.Header().Set(agentproto.HeaderDroppedBytes, strconv.FormatInt(dropped, 10))
	}
	w.WriteHeader(200)
	w.Write(data)
}

// postCacheEvict is POST /cache/evict (6.13): drop one model file from the
// page cache, counting its cached bytes before and after.
func (a *Agent) postCacheEvict(w http.ResponseWriter, r *http.Request) {
	if a.Cache == nil {
		writeJSON(w, http.StatusNotImplemented, refusalBody(agentproto.ReasonUnsupported, "this agent cannot drop files from the page cache (not Linux, or no model files on this node)"))
		return
	}
	var req agentproto.CacheEvictRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, 400, refusalBody(agentproto.ReasonInvalidRequest, "body: "+err.Error()))
		return
	}
	res, err := a.Cache.Evict(req.File)
	var fe *filecache.Error
	if errors.As(err, &fe) {
		a.log.Info("file cache eviction refused", "file", req.File, "reason", fe.Reason, "msg", fe.Message)
		if fe.Status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "10")
		}
		writeJSON(w, fe.Status, refusalBody(fe.Reason, fe.Message))
		return
	}
	if err != nil {
		writeJSON(w, 500, refusalBody(agentproto.ReasonEvictFailed, err.Error()))
		return
	}
	writeJSON(w, 200, agentproto.CacheEvictAnswer{File: res.File, FileBytes: res.FileBytes, CachedBefore: res.CachedBefore,
		CachedAfter: res.CachedAfter, DurationS: res.DurationS})
}

// sourceLogEvery is how often the DEBUG line of one source address repeats.
const sourceLogEvery = time.Minute

// noteSource names the source address of an allowed call at DEBUG, once per
// distinct source per minute (0.1.10): behind Docker Desktop every caller
// arrives from the gateway, and this shows which network the calls come
// from.
func (a *Agent) noteSource(r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	now := a.deps.Clock.Now()
	if !a.sourceDue(host, now) {
		return
	}
	a.log.Debug("agent API call allowed", "source", host, "method", r.Method, "path", r.URL.Path)
}

// sourceDue records host and reports whether its line is due. The table
// keeps only sources seen within the last minute once it grows.
func (a *Agent) sourceDue(host string, now time.Duration) bool {
	a.srcMu.Lock()
	defer a.srcMu.Unlock()
	if a.srcSeen == nil {
		a.srcSeen = map[string]time.Duration{}
	}
	if last, ok := a.srcSeen[host]; ok && now-last < sourceLogEvery {
		return false
	}
	if len(a.srcSeen) >= 256 {
		for k, t := range a.srcSeen {
			if now-t >= sourceLogEvery {
				delete(a.srcSeen, k)
			}
		}
	}
	a.srcSeen[host] = now
	return true
}
