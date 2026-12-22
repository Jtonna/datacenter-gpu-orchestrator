package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/history"
)

// Transaction ids for tracing (observability plan, section e). A request
// keeps the id the request log gave it at the front door (usage row id); an
// instance gets an instance key when it is created, before any launch, so
// every launch, event and request of that instance can carry it. A load
// started for waiting requests names them as its cause. None of this changes
// a scheduling decision.

type requestIDKey struct{}

// WithRequestID returns ctx carrying the request log's id of a request
// (usage row id); AcquireFor copies it onto the waiter. 0 is no id.
func WithRequestID(ctx context.Context, id int64) context.Context {
	if id == 0 {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFrom is the id WithRequestID put on ctx, 0 when none.
func RequestIDFrom(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	id, _ := ctx.Value(requestIDKey{}).(int64)
	return id
}

// instanceKey is unique across restarts: the instance's creation time in
// unix ms plus its id (which restarts from 1 with the scheduler).
func instanceKey(at time.Time, iid uint64) string {
	return fmt.Sprintf("in-%d-%d", at.UnixMilli(), iid)
}

// maxCauseIDs bounds request_ids on one event (a burst of queued requests).
const maxCauseIDs = 50

// causeData adds the requests a load was started for: cause_request_id (the
// first waiter with a request id), request_ids (the first maxCauseIDs such
// waiters) and request_count (all of them). A load asked for by POST
// /api/load has none and gets none of these fields.
func causeData(in *inst, data map[string]any) {
	var ids []int64
	n := 0
	for _, w := range in.waiters {
		if w.reqID != 0 {
			n++
			if len(ids) < maxCauseIDs {
				ids = append(ids, w.reqID)
			}
		}
	}
	if n == 0 {
		return
	}
	data["cause_request_id"] = ids[0]
	data["request_ids"] = ids
	data["request_count"] = n
}

// instanceKeyOfSession is the key of the instance whose load session is s,
// "" when none is current.
func (c *schedCore) instanceKeyOfSession(s string) string {
	if s == "" {
		return ""
	}
	for _, in := range c.insts {
		if in.sessionID == s {
			return in.key
		}
	}
	return ""
}

// historyPlacement records the placement chosen for a new instance, with its
// key and the requests it is started for (history.TPlacementChosen).
func (c *schedCore) historyPlacement(in *inst, budgets []int, need int, measured bool) {
	ids := make([]string, len(in.placement.Nodes))
	for i, n := range in.placement.Nodes {
		ids[i] = string(n.ID)
	}
	data := map[string]any{"nodes": ids, "budgets_mib": budgets, "need_mib": need, "measured": measured}
	if in.hostAuto != "" {
		host := c.serverName()
		if in.placement.Host != "" {
			host = c.nodeName(in.placement.Host)
		}
		data["host_choice"] = map[string]any{"on_node": in.placement.Host != "", "host": host, "why": in.hostAuto}
	}
	causeData(in, data)
	c.recordInst(in, history.TPlacementChosen, history.Info,
		fmt.Sprintf("Placement chosen for %s: %s.", in.prof.Name, joinNames(c.placementNames(in))), data)
}
