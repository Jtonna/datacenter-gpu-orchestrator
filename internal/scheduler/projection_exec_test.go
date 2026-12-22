package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/fitparams"
)

type passLauncher struct {
	res      WorkerResult
	launched []WorkerLaunchSpec
	stopped  []uint64
}

func (l *passLauncher) Launch(_ context.Context, spec WorkerLaunchSpec, _ func(WorkerReport)) WorkerResult {
	l.launched = append(l.launched, spec)
	return l.res
}
func (l *passLauncher) Stop(iid uint64, _ []core.NodeID) { l.stopped = append(l.stopped, iid) }
func (l *passLauncher) ForceNode(core.NodeID)            {}
func (l *passLauncher) LoadDone(uint64)                  {}

type passProjector struct {
	argv, env []string
	out       fitparams.Result
	err       error
}

func (p *passProjector) Project(_ context.Context, argv, env []string) (fitparams.Result, error) {
	p.argv, p.env = argv, env
	return p.out, p.err
}

func passScheduler(pr Projector) *Scheduler {
	s := &Scheduler{opts: Options{Projector: pr}}
	s.cfg.Store(&config.Config{Defaults: config.Defaults{WorkerStartTimeout: 0}})
	return s
}

// The pass's launches are always stopped, whatever the tool does; a failed
// launch does not run the tool.
func TestRunProjection_LaunchThenToolThenStop(t *testing.T) {
	ef := effProject{job: 7, spec: WorkerLaunchSpec{IID: 7, Workers: []WorkerTarget{{Node: "a"}}}, argv: []string{"llama-fit-params", "-m", "x"}, env: []string{"A=1"}}
	for _, toolErr := range []error{nil, errors.New("exit status 1")} {
		w, pr := &passLauncher{}, &passProjector{out: fitparams.Result{Stdout: "ok"}, err: toolErr}
		res, unstopped, err := passScheduler(pr).runProjection(context.Background(), w, ef)
		if !errors.Is(err, toolErr) || (toolErr == nil && res.Stdout != "ok") {
			t.Fatalf("res %+v err %v", res, err)
		}
		// a launcher that cannot wait for the stop: no node is known stopped
		if !slices.Equal(unstopped, []core.NodeID{"a"}) {
			t.Fatalf("unstopped %v", unstopped)
		}
		if len(w.launched) != 1 || w.launched[0].Workers[0].ExpectMiB != 0 || !slices.Equal(w.stopped, []uint64{7}) {
			t.Fatalf("launched %+v stopped %v", w.launched, w.stopped)
		}
		if !slices.Equal(pr.argv, ef.argv) || !slices.Equal(pr.env, ef.env) {
			t.Fatalf("tool argv %q env %q", pr.argv, pr.env)
		}
	}
	w, pr := &passLauncher{res: WorkerResult{Node: "a", Reason: "launch_failed", Message: "no"}}, &passProjector{}
	if _, _, err := passScheduler(pr).runProjection(context.Background(), w, ef); err == nil || !strings.Contains(err.Error(), "launch_failed") {
		t.Fatalf("err %v", err)
	}
	if pr.argv != nil || !slices.Equal(w.stopped, []uint64{7}) {
		t.Fatalf("the tool ran after a failed launch, or the launch was not stopped: %v %v", pr.argv, w.stopped)
	}
}

// The tool's environment: the scheduler's, without LLAMA_ARG_*, the
// overrides applied.
func TestProjectionEnv(t *testing.T) {
	got := projectionEnv([]string{"PATH=/bin", "LLAMA_ARG_CTX_SIZE=99", "llama_arg_x=1", "LLAMA_RPC_FILE_LOAD=0"}, []string{"LLAMA_RPC_FILE_LOAD=1"})
	if !slices.Equal(got, []string{"PATH=/bin", "LLAMA_RPC_FILE_LOAD=1"}) {
		t.Fatalf("env %q", got)
	}
}

type waitLauncher struct {
	passLauncher
	unstopped []core.NodeID
	waited    []uint64
}

func (l *waitLauncher) StopWait(iid uint64) []core.NodeID {
	l.waited = append(l.waited, iid)
	return l.unstopped
}

// With a launcher that waits for the agents (the pool), the pass's launches
// are stopped with StopWait before the outcome is posted, and the nodes it
// could not confirm are returned.
func TestRunProjection_WaitsForTheStop(t *testing.T) {
	ef := effProject{job: 9, spec: WorkerLaunchSpec{IID: 9, Workers: []WorkerTarget{{Node: "a"}, {Node: "b"}}}, argv: []string{"x"}}
	w := &waitLauncher{unstopped: []core.NodeID{"b"}}
	_, unstopped, err := passScheduler(&passProjector{}).runProjection(context.Background(), w, ef)
	if err != nil || !slices.Equal(w.waited, []uint64{9}) || len(w.stopped) != 0 || !slices.Equal(unstopped, []core.NodeID{"b"}) {
		t.Fatalf("err %v waited %v stopped %v unstopped %v", err, w.waited, w.stopped, unstopped)
	}
}
