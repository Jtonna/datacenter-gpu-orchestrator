package obsrec

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/logschema"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/usage"
)

// Local names Potluck's own machine on records that are about the fleet or
// the scheduler (as source=scheduler lines do).
type Local struct {
	ID, Name, Platform, Release string
}

// IDOf resolves a node name to its id (MAC); ok false when unknown. Must
// not block (pool.LogSnapshot).
type IDOf func(name string) (id string, ok bool)

func (l Local) base(source string) map[string]any {
	// The standard base fields (internal/logschema): a record is Potluck's
	// own until a builder names the machine it is about.
	rec := map[string]any{logschema.FieldSource: source, logschema.FieldNodeID: l.ID, logschema.FieldNodeName: l.Name,
		logschema.FieldHost: l.Name, logschema.FieldService: logschema.ServicePotluck, logschema.FieldRole: logschema.RoleScheduler,
		logschema.FieldLevel: string(logschema.LevelInfo), logschema.FieldLevelFrom: logschema.LevelFromDefault}
	if l.Platform != "" {
		rec["platform"] = l.Platform
	}
	if l.Release != "" {
		rec["release"] = l.Release
	}
	return rec
}

// EventRecord is the record of one history event (S1). Its stream is
// Potluck's own (node_id is the local node); the machines it names are in
// nodes and node_ids. data is flattened one level: a scalar value becomes
// data.<key>, anything else data.<key> as a JSON string (read it back with
// unpack_json).
func EventRecord(e history.Event, l Local, idOf IDOf) map[string]any {
	rec := l.base(SourceEvent)
	rec["_time"] = msTime(e.Ts)
	rec["_msg"] = e.Summary
	rec["type"] = e.Type
	if lv, ok := logschema.ParseLevel(e.Severity); ok {
		rec[logschema.FieldLevel] = string(lv)
	}
	rec["seq"] = e.Seq
	put(rec, "profile", e.Profile)
	put(rec, "model_file", e.ModelFile)
	put(rec, "session_id", e.SessionID)
	put(rec, "instance_key", e.InstanceKey)
	if len(e.Nodes) > 0 {
		rec["nodes"] = strings.Join(e.Nodes, ",")
		var ids []string
		for _, n := range e.Nodes {
			if idOf != nil {
				if id, ok := idOf(n); ok {
					ids = append(ids, id) // a name not known is left out
				}
			}
		}
		if len(ids) > 0 {
			rec["node_ids"] = strings.Join(ids, ",")
		}
	}
	for k, v := range e.Data {
		key := "data." + k
		switch x := v.(type) {
		case nil:
		case float64:
			if !math.IsNaN(x) && !math.IsInf(x, 0) { // JSON has no NaN or Inf: the record would not encode
				rec[key] = x
			}
		case float32:
			if f := float64(x); !math.IsNaN(f) && !math.IsInf(f, 0) {
				rec[key] = x
			}
		case string, bool, int, int64, uint64, int32, uint32, json.Number:
			rec[key] = x
		default:
			if b, err := json.Marshal(x); err == nil {
				rec[key] = string(b)
			}
		}
	}
	// The cause of a load as a plain field too, so a query need not know
	// the data. prefix (trace section e).
	if v, ok := e.Data["cause_request_id"]; ok {
		rec["cause_request_id"] = fmt.Sprint(v)
	}
	return rec
}

// RequestRecord is the record of one finished request (S2): the row of the
// request log, with no prompt, completion or header. node_id is the host
// machine (the local node when the scheduler's machine hosts or the request
// never ran).
func RequestRecord(r usage.Request, l Local) map[string]any {
	rec := l.base(SourceRequest)
	if r.EndedAt > 0 {
		rec["_time"] = msTime(r.EndedAt)
	}
	rec["request_id"] = strconv.FormatInt(r.ID, 10)
	rec["status"] = r.Status
	put(rec, "reason", r.Reason)
	rec["kind"] = r.Kind
	put(rec, "path", r.Path)
	rec["stream"] = r.Stream
	put(rec, "profile", r.Profile)
	put(rec, "requested", r.Requested)
	put(rec, "model_file", r.ModelFile)
	put(rec, "short_name", r.ShortName)
	if r.Ctx > 0 {
		rec["ctx"] = r.Ctx
	}
	if r.HTTPStatus > 0 {
		rec["http_status"] = r.HTTPStatus
	}
	if r.SchedID > 0 {
		rec["sched_id"] = r.SchedID
	}
	if r.Instance > 0 {
		rec["instance_id"] = r.Instance
	}
	put(rec, "instance_key", r.InstanceKey)
	put(rec, "session_id", r.Session)
	put(rec, "caller", r.Caller)
	put(rec, "client", r.Client)
	put(rec, "bench_run", r.BenchRun)
	rec["queued_at"] = msTime(r.QueuedAt)
	rec["wait_ms"] = r.WaitMS
	rec["duration_ms"] = r.DurationMS
	if r.FirstTokenAt > 0 && r.StartedAt > 0 {
		rec["ttft_ms"] = r.FirstTokenAt - r.StartedAt
		rec["ttft_from_queued_ms"] = r.FirstTokenAt - r.QueuedAt
	}
	putInt(rec, "tokens_in", r.TokensIn)
	putInt(rec, "tokens_reused", r.TokensReused)
	putInt(rec, "tokens_out", r.TokensOut)
	putFloat(rec, "prefill_tps", r.PrefillTPS)
	putFloat(rec, "decode_tps", r.DecodeTPS)
	if len(r.Nodes) > 0 {
		names, ids, shares := make([]string, len(r.Nodes)), make([]string, len(r.Nodes)), make([]string, len(r.Nodes))
		for i, n := range r.Nodes {
			names[i], ids[i] = n.Name, n.ID
			s := n.Role
			if n.Share > 0 {
				s += ":" + strconv.FormatFloat(n.Share, 'f', 3, 64)
			}
			shares[i] = n.Name + "=" + s
		}
		rec["nodes"] = strings.Join(names, ",")
		rec["node_ids"] = strings.Join(ids, ",")
		rec["node_roles"] = strings.Join(shares, ",")
	}
	if r.HostNode != "" {
		rec[logschema.FieldNodeID] = r.HostNode
		for _, n := range r.Nodes {
			if n.ID == r.HostNode {
				rec[logschema.FieldNodeName], rec[logschema.FieldHost] = n.Name, n.Name
			}
		}
	}
	if r.HostNode != "" || len(r.Nodes) > 0 || r.Instance > 0 {
		rec[logschema.FieldRole] = logschema.RoleHost // the machine that served it
	}
	rec[logschema.FieldLevel] = string(requestLevel(r))
	msg := fmt.Sprintf("%s %s", r.Status, r.Profile)
	if r.Reason != "" {
		msg += " (" + r.Reason + ")"
	}
	if r.TokensIn != nil || r.TokensOut != nil {
		msg += fmt.Sprintf(" in=%s out=%s", intStr(r.TokensIn), intStr(r.TokensOut))
	}
	if v, ok := rec["ttft_ms"]; ok {
		msg += fmt.Sprintf(" ttft=%dms", v)
	}
	rec["_msg"] = msg
	return rec
}

func put(rec map[string]any, k, v string) {
	if v != "" {
		rec[k] = v
	}
}

func putInt(rec map[string]any, k string, v *int) {
	if v != nil {
		rec[k] = *v
	}
}

func putFloat(rec map[string]any, k string, v *float64) {
	if v != nil {
		rec[k] = round2(*v)
	}
}

func intStr(v *int) string {
	if v == nil {
		return "-"
	}
	return strconv.Itoa(*v)
}

// requestLevel: done is info; turned away or left by its client (or a 4xx
// answer) is warn; anything else that ended (failed, a 5xx) is error.
func requestLevel(r usage.Request) logschema.Level {
	switch {
	case r.Status == usage.StatusDone && r.HTTPStatus < 400:
		return logschema.LevelInfo
	case r.Status == usage.StatusRefused || r.Status == usage.StatusCancelled || (r.HTTPStatus >= 400 && r.HTTPStatus < 500):
		return logschema.LevelWarn
	case r.Status == usage.StatusQueued || r.Status == usage.StatusRunning:
		return logschema.LevelInfo
	}
	return logschema.LevelError
}
