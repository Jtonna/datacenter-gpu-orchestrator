// Package history keeps the scheduler's safety and lifecycle events: a JSON
// Lines file set on disk (rotated by size, oldest deleted), the newest events
// in memory for queries, and the query and summary functions behind
// GET /api/history (design 9.1).
//
// Recording never blocks and never fails: Record only appends to a bounded
// in-memory ring and hands the event to a buffered channel that a writer
// goroutine drains; when the channel is full the event is counted as dropped.
// A bad directory or a write error warns once and history continues without
// the file part.
package history

import (
	"slices"
	"strings"
)

// Severities, in increasing order.
const (
	Info  = "info"
	Warn  = "warn"
	Error = "error"
)

// SeverityRank orders the severities; an unknown one ranks as info.
func SeverityRank(s string) int {
	switch s {
	case Warn:
		return 1
	case Error:
		return 2
	}
	return 0
}

// Event types.
const (
	TSchedulerStarted  = "schedulerStarted"
	TSchedulerStopping = "schedulerStopping"
	TLoadStarted       = "loadStarted"
	TLoadFinished      = "loadFinished"
	TRequestRefused    = "requestRefused"
	TLoadStalled       = "loadStalled"
	TLoadLowMemory     = "loadCancelledLowMemory"
	TNodeLost          = "nodeLost"
	TEviction          = "eviction"
	TInstanceUnloaded  = "instanceUnloaded"
	TChildExited       = "childExited"
	TWorkerHealth      = "workerHealth"
	TNodeQuarantined   = "nodeQuarantined"
	TQuarantineEnded   = "quarantineEnded"
	TProfileBackedOff  = "profileBackedOff"
	TRecoveryRequest   = "recoveryRequest"
	TRecoveryResponse  = "recoveryResponse"
	TRecoveryOutcome   = "recoveryOutcome"
	TRecoveryStopped   = "recoverySequenceStopped"
	// TOccupiedOnly: a request's only option was a console another
	// instance held; recorded once when the case ends (scheduler/occupied.go).
	TOccupiedOnly       = "occupiedOnly"
	TFleetViewStale     = "fleetViewStale"
	TFleetViewRecovered = "fleetViewRecovered"
	TFleetFeedDown      = "fleetFeedDisconnected"
	TFleetFeedRecovered = "fleetFeedRecovered"
	TPreflightFailed    = "preflightFailed"
	TLearnedNeed        = "learnedNeed"
	TNeedsMiBTooLow     = "needsMibTooLow"
	TNodeMemory         = "nodeMemory"
	TProjection         = "nodeMemoryProjection" // a llama-fit-params run (scheduler projpass.go)
	TBenchRunStarted    = "benchRunStarted"
	TBenchStepFinished  = "benchStepFinished"
	TBenchRunFinished   = "benchRunFinished"

	// Agents membership (agent contract): a worker launch refused or
	// failed, a launch that exited, node membership changes and the
	// operator's node actions.
	TWorkerLaunchFailed = "workerLaunchFailed"
	TWorkerExited       = "workerExited"
	TNodeMembership     = "nodeMembership"
	TNodeAdmin          = "nodeAdmin"

	// A background task of the scheduler failed and was recovered
	// (restarted, or its one-shot result turned into a failure), or the
	// failure ended the process (internal/supervise).
	TInternalFailure = "internalFailure"

	// TLoopSlowStep: one step of the scheduler's core loop took longer than
	// loop_step_warn_ms (at most one a minute; scheduler/loophealth.go).
	TLoopSlowStep = "loopSlowStep"

	// TContextMismatch: after a load, the model server reports (/props) a
	// context per slot other than the one the plan was for (warn). Data:
	// ctx (planned), served_ctx, and ctx_asked when the plan used the
	// trained context (scheduler/realctx.go).
	TContextMismatch = "contextMismatch"

	// An MCP access key expires within 7 days (sent once), within 1 day
	// (once), or has expired (once). Data: agent_id, name, key_hint,
	// expires_at, days_left; never the key (api/keyexpiry.go).
	TAgentKeyExpiring = "agentKeyExpiring"
	TAgentKeyExpired  = "agentKeyExpired"

	// TKnownMachines: at a start, the machines the scheduler knows from its
	// previous run (data machines: [{id, name, last_seen}]). One event for
	// the fleet, naming no node.
	TKnownMachines = "knownMachines"

	// TModelRemoved: a model file was erased from the models trash for good,
	// by "Remove for good" or by the timed clearing (models slice 4). Data:
	// file, trash_id, size_bytes, reason (owner or clearing), profiles,
	// deleted_at, removed_by. Model file: the file.
	TModelRemoved = "modelRemoved"

	// TPlacementChosen: a new instance was created on a placement, before any
	// launch (scheduler/trace.go). Data: nodes (ids), budgets_mib, need_mib,
	// measured, host_choice (when the host is chosen at load time),
	// cause_request_id and request_ids (the requests it is started for). It
	// carries the instance key, so a load that fails before its child starts
	// still has its decision and its cause on record.
	TPlacementChosen = "placementChosen"
)

// Event is one history record. Ts is unix milliseconds; Seq is monotonic per
// process (events loaded from an earlier run keep theirs).
type Event struct {
	Ts        int64    `json:"ts"`
	Seq       uint64   `json:"seq"`
	Type      string   `json:"type"`
	Severity  string   `json:"severity"`
	Profile   string   `json:"profile,omitempty"`
	ModelFile string   `json:"model_file,omitempty"`
	Nodes     []string `json:"nodes"`
	SessionID string   `json:"session_id,omitempty"`
	// InstanceKey is the trace key of the instance the event is about
	// (scheduler/trace.go); absent for other events and older files.
	InstanceKey string         `json:"instance_key,omitempty"`
	Summary     string         `json:"summary"`
	Data        map[string]any `json:"data"`
}

// Query selects events. Zero fields do not filter.
type Query struct {
	Since, Until int64    // unix ms, inclusive
	Types        []string // any of
	MinSeverity  string
	Node         string
	NodeAliases  []string // other names of Node (its id or hostname); an event naming any of them matches
	Profile      string
	SessionID    string
	Text         string // substring of the summary, case-insensitive
	Limit        int    // default 200, at most MaxLimit
	Asc          bool   // oldest first; default newest first
}

// Default and maximum query limits.
const (
	DefaultLimit = 200
	MaxLimit     = 2000
)

func (q Query) limit() int {
	switch {
	case q.Limit <= 0:
		return DefaultLimit
	case q.Limit > MaxLimit:
		return MaxLimit
	}
	return q.Limit
}

// Match reports whether e passes the filters (not Limit or order).
func (q Query) Match(e *Event) bool {
	if q.Since > 0 && e.Ts < q.Since {
		return false
	}
	if q.Until > 0 && e.Ts > q.Until {
		return false
	}
	if len(q.Types) > 0 {
		ok := false
		for _, t := range q.Types {
			if t == e.Type {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if q.MinSeverity != "" && SeverityRank(e.Severity) < SeverityRank(q.MinSeverity) {
		return false
	}
	if q.Profile != "" && e.Profile != q.Profile {
		return false
	}
	if q.SessionID != "" && e.SessionID != q.SessionID {
		return false
	}
	if q.Node != "" {
		ok := false
		for _, n := range e.Nodes {
			if n == q.Node || slices.Contains(q.NodeAliases, n) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if q.Text != "" && !strings.Contains(strings.ToLower(e.Summary), strings.ToLower(q.Text)) {
		return false
	}
	return true
}

// Result is the answer to a query.
type Result struct {
	Events []Event `json:"events"`
	// TotalMatching counts the matching events inside the in-memory window
	// plus those found in any file part that had to be read; when Truncated is
	// true there may be more.
	TotalMatching int    `json:"total_matching"`
	OldestTs      int64  `json:"oldest_ts"`
	History       string `json:"history"` // "on" or "off"
	Truncated     bool   `json:"truncated"`
}
