package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/agentproto"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/config"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/core"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/fitparams"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/history"
)

// fitPrint is llama-fit-params output for a pass: one line per device of
// the pass, in its order, then the host line.
func fitPrint(devices []string, figs [][3]int, host [3]int) string {
	var b strings.Builder
	for i, d := range devices {
		fmt.Fprintf(&b, "%s %d %d %d\n", d, figs[i][0], figs[i][1], figs[i][2])
	}
	fmt.Fprintf(&b, "Host %d %d %d\n", host[0], host[1], host[2])
	return b.String()
}

// loopPrint is the reported case's projection: the model sizes add up to
// the 13,000 MiB file (2684 + 10000 + 316 on the host).
func (h *harness) loopPrint(ef effProject) string {
	return fitPrint(h.passDevices(ef), [][3]int{{2684, 150, 111}, {10000, 1051, 203}}, [3]int{316, 0, 12})
}

func (h *harness) passDevices(ef effProject) []string {
	h.t.Helper()
	ps := h.c.proj.passes[ef.job]
	if ps == nil {
		h.t.Fatalf("pass %d is not running", ef.job)
	}
	return ps.in.devices
}

// passStopSeen is the view after the pass's launches ended: the stop seen
// and two readings since, so its nodes' figures are current again.
func (h *harness) passStopSeen() {
	now := h.c.now
	for _, id := range []core.NodeID{"a", "b"} {
		h.view.modify(id, func(n *core.Node) { n.FigureAt, n.StopSeenAt, n.FiguresSinceStop = now, now, 2 })
	}
	h.viewChanged()
}

func (h *harness) lastProject() effProject {
	h.t.Helper()
	if len(h.projects) == 0 {
		h.t.Fatalf("no projection pass started")
	}
	return h.projects[len(h.projects)-1]
}

// The reported case end to end in the core: a pass runs before the first
// load with no expect_mib, its nodes are not free while it runs, its outcome
// is kept and the load sends the projected expect_mib to new launches.
func TestProjectionPass_RunsBeforeTheFirstLoadThenTheLoadUsesIt(t *testing.T) {
	h := loopTight(t)
	w := h.request("loop")
	if len(h.wlaunches) != 0 {
		t.Fatalf("the load launched before its projection: %+v", h.wlaunches)
	}
	ef := h.lastProject()
	if ef.spec.Label != "projection: loop.gguf" || len(ef.spec.Workers) != 2 {
		t.Fatalf("pass spec %+v", ef.spec)
	}
	for _, wt := range ef.spec.Workers {
		if wt.ExpectMiB != 0 || wt.MinMemAvailableMiB <= 0 {
			t.Fatalf("pass target %+v: want no expect_mib and the floor kept", wt)
		}
	}
	if ef.argv[0] != "llama-fit-params" || !strings.Contains(strings.Join(ef.argv, " "), "--fit-print on") {
		t.Fatalf("argv %q", ef.argv)
	}
	if h.c.isFree("a") || h.c.isFree("b") {
		t.Fatal("a node is free while its pass runs")
	}
	if _, answered := h.peek(w); answered {
		t.Fatal("the request was answered while its pass runs")
	}
	// a second request for the profile waits for the same pass
	h.request("loop")
	if len(h.projects) != 1 {
		t.Fatalf("%d passes", len(h.projects))
	}
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef), Took: 900 * time.Millisecond}})
	if len(h.c.proj.passes) != 0 || h.c.nodes["a"].projecting != 0 {
		t.Fatal("the pass was not cleared")
	}
	// the load waits until the view shows the pass's launches ended
	if len(h.wlaunches) != 0 {
		t.Fatal("the load was sent before the pass's launches were seen ended")
	}
	h.passStopSeen()
	l := h.lastLaunch()
	if l.spec.IID == ef.job {
		t.Fatal("the pass's launch was reused for the load")
	}
	ts := targets(l)
	if ts["a"].ExpectMiB != 2684+150+111+600 || ts["b"].ExpectMiB != 10000+1051+203+600 {
		t.Fatalf("expect_mib a %d b %d", ts["a"].ExpectMiB, ts["b"].ExpectMiB)
	}
	if len(h.c.proj.rows) != 1 {
		t.Fatalf("rows %d", len(h.c.proj.rows))
	}
	ev := h.histTypes(history.TProjection)
	if len(ev) != 2 || ev[1].Severity != history.Info || !strings.Contains(ev[1].Summary, "Projected the memory of loop") {
		t.Fatalf("history %+v", ev)
	}
}

// Every way a run can fail leaves today's decision: the estimate refuses
// the reported case with the same figure as with the setting off, and the
// run is not repeated for the key.
func TestProjectionPass_FailuresFallBackToTheEstimate(t *testing.T) {
	for name, out := range map[string]func(h *harness, ef effProject) evProjected{
		"tool error": func(_ *harness, ef effProject) evProjected {
			return evProjected{job: ef.job, err: &fitparams.RunError{Reason: "exit status 1", Stderr: "boom"}}
		},
		"launch failed": func(_ *harness, ef effProject) evProjected {
			return evProjected{job: ef.job, err: errors.New("worker launch on b: internal_error: x")}
		},
		"garbage": func(_ *harness, ef effProject) evProjected {
			return evProjected{job: ef.job, res: fitparams.Result{Stdout: "not a projection\n"}}
		},
		"wrong device count": func(h *harness, ef effProject) evProjected {
			return evProjected{job: ef.job, res: fitparams.Result{Stdout: fitPrint(h.passDevices(ef)[:1], [][3]int{{12684, 1, 1}}, [3]int{316, 0, 0})}}
		},
		"implausible sum": func(h *harness, ef effProject) evProjected {
			return evProjected{job: ef.job, res: fitparams.Result{Stdout: fitPrint(h.passDevices(ef), [][3]int{{1000, 150, 111}, {1000, 1051, 203}}, [3]int{316, 0, 0})}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := loopTight(t)
			w := h.request("loop")
			ef := h.lastProject()
			h.step(out(h, ef))
			if len(h.c.proj.rows) != 0 {
				t.Fatal("a failed run was kept")
			}
			if _, answered := h.peek(w); answered {
				t.Fatal("decided before the view saw the pass's launches end")
			}
			h.passStopSeen()
			e := h.failed(w, 503, ReasonForcedDoesNotFit)
			if !strings.Contains(e.Message, "node b is expected to take 14376 MiB") {
				t.Fatalf("message %q", e.Message)
			}
			ev := h.histTypes(history.TProjection)
			if len(ev) != 2 || ev[1].Severity != history.Warn {
				t.Fatalf("history %+v", ev)
			}
			h.request("loop")
			if len(h.projects) != 1 {
				t.Fatal("a failed run was repeated for the same key")
			}
		})
	}
}

// A run whose output arrives after the llama build in use changed is not
// kept.
func TestProjectionPass_BuildChangedDuringTheRun(t *testing.T) {
	h := loopTight(t)
	h.request("loop")
	ef := h.lastProject()
	h.c.servedBuild = "bbbbbbb2"
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef)}})
	if len(h.c.proj.rows) != 0 {
		t.Fatal("a run of another build was kept")
	}
}

// A pass needs its nodes free and never stops a load for that (decision 2):
// with a node not free no pass starts, and a refusal on the estimate says
// why there is no projection.
func TestProjectionPass_NeverWithANodeInUse(t *testing.T) {
	h := loopTight(t)
	p := h.cfg.Profiles["loop"]
	pl := h.forcedPlacement("loop")
	h.c.ns("b").settle = setWaiting // b settles after a load: not free
	h.c.ns("b").settleAt = h.c.now.Add(time.Hour)
	if h.c.projectionWaits(&entry{prof: p}) {
		t.Fatal("a pass started on a node that is not free")
	}
	if note := h.c.projectionHeldNote(p, pl); !strings.Contains(note, "a projection needs the nodes free") {
		t.Fatalf("note %q", note)
	}
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff
	if note := h.c.projectionHeldNote(p, pl); note != "" {
		t.Fatalf("note with the setting off %q", note)
	}
}

// No pass when the tool is missing or of another build, loads are gated,
// the file size is not known, or the placement is out of scope.
func TestProjectionPass_NotWanted(t *testing.T) {
	for name, mod := range map[string]func(h *harness){
		"tool missing":    func(h *harness) { h.c.proj.toolErr = "llama-fit-params: not found" },
		"tool build":      func(h *harness) { h.c.proj.build = "bbbbbbb2" },
		"load gate":       func(h *harness) { h.c.loadGate = func() error { return errors.New("no verified release") } },
		"no file size":    func(h *harness) { h.needs["loop"] = NeedInfo{Need: h.needs["loop"].Need} },
		"budget split":    func(h *harness) { h.cfg.Profiles["loop"].TensorSplit = nil },
		"host on a node":  func(h *harness) { h.cfg.Profiles["loop"].Host = core.HostNode },
		"projector file":  func(h *harness) { h.cfg.Profiles["loop"].ExtraArgs = []string{"--mmproj", "x.gguf"} },
		"fit flag in use": func(h *harness) { h.cfg.Profiles["loop"].ExtraArgs = []string{"--fit", "on"} },
		"setting off":     func(h *harness) { h.cfg.Defaults.NodeMemoryProjection = config.ProjectionOff },
	} {
		t.Run(name, func(t *testing.T) {
			h := loopTight(t)
			mod(h)
			h.request("loop")
			if len(h.projects) != 0 {
				t.Fatalf("a pass started")
			}
		})
	}
}

// multi_node projects an automatic placement with a fixed split; forced
// does not.
func TestProjectionPass_MultiNodeAutomatic(t *testing.T) {
	h := projHarness(t)
	h.llama("auto", 0, func(p *core.Profile) { p.TensorSplit, p.TTL = []int{1, 1}, ptrDur(0) })
	h.needs["auto"] = NeedInfo{Need: h.needs["loop"].Need, FileBytes: projFileBytes}
	h.viewChanged()
	if pl, ok := h.c.projectionPlacement(h.cfg.Profiles["auto"]); ok {
		t.Fatalf("the forced setting projects an automatic placement: %+v", pl)
	}
	h.cfg.Defaults.NodeMemoryProjection = config.ProjectionMultiNode
	if _, ok := h.c.projectionPlacement(h.cfg.Profiles["auto"]); !ok {
		t.Fatal("multi_node does not project an automatic placement with a fixed split")
	}
}

// A pass launch the agent did not confirm ended keeps its node out of
// placements until the launch's lease has run out: the load is not sent to
// an agent that would refuse it as busy.
func TestProjectionPass_UnconfirmedStopHoldsTheNode(t *testing.T) {
	h := loopTight(t)
	w := h.request("loop")
	ef := h.lastProject()
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef)}, unstopped: []core.NodeID{"b"}})
	h.passStopSeen() // the view shows a stop on both, yet b's was not confirmed
	if len(h.wlaunches) != 0 || h.c.isFree("b") || !h.c.isFree("a") {
		t.Fatalf("launched %d, b free %v", len(h.wlaunches), h.c.isFree("b"))
	}
	if _, answered := h.peek(w); answered {
		t.Fatal("the request was answered")
	}
	h.advance(passStopHold + time.Second)
	if len(h.wlaunches) != 1 {
		t.Fatalf("%d launches after the hold", len(h.wlaunches))
	}
	// a pass whose outcome came from a panic: no launch is known ended
	h2 := loopTight(t)
	h2.request("loop")
	ef2 := h2.lastProject()
	h2.step(evProjected{job: ef2.job, err: errors.New("internal"), stopUnknown: true})
	if h2.c.isFree("a") || h2.c.isFree("b") {
		t.Fatal("a node of a pass with an unknown stop is free")
	}
}

// If the load's launch is still refused busy just after a pass (its launch
// still stopping), that is not a failed load: no backoff, the request
// stays queued and the load is sent again after a short hold.
func TestProjectionPass_BusyAfterThePassIsNotAFailedLoad(t *testing.T) {
	h := loopTight(t)
	w := h.request("loop")
	ef := h.lastProject()
	h.step(evProjected{job: ef.job, res: fitparams.Result{Stdout: h.loopPrint(ef)}})
	h.passStopSeen()
	l := h.lastLaunch()
	h.step(evWorkersLaunched{iid: l.spec.IID, res: WorkerResult{Node: "b", Reason: agentproto.ReasonBusy, Message: "launch ln-1 is stopping"}})
	if _, on := h.c.backoffActive("loop"); on {
		t.Fatal("backed off")
	}
	if _, answered := h.peek(w); answered {
		t.Fatal("the request was answered")
	}
	if n := len(h.histTypes(history.TWorkerLaunchFailed)); n != 0 {
		t.Fatalf("%d worker launch failures recorded", n)
	}
	h.advance(pausedRefusalHold + time.Second)
	if len(h.wlaunches) != 2 {
		t.Fatalf("%d launches, want the load sent again", len(h.wlaunches))
	}
	// long after a pass, busy is a failed load as before
	h2 := loopTight(t)
	h2.c.putProjection(h2.keyedRow("loop", loopFits))
	w2 := h2.request("loop")
	h2.step(evWorkersLaunched{iid: h2.lastLaunch().spec.IID, res: WorkerResult{Node: "b", Reason: agentproto.ReasonBusy, Message: "busy"}})
	if _, answered := h2.peek(w2); !answered {
		t.Fatal("busy without a pass was not a failed load")
	}
}
