package fitparams

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/harness"
)

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}

func runFake(t *testing.T, env []string, timeout time.Duration) (Result, error) {
	t.Helper()
	argv := []string{harness.BuildFakeLlama(t), "--model", "m.gguf", "--fit", "off",
		"--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1", "--fit-print", "on"}
	return Run(context.Background(), argv, append(os.Environ(), env...), timeout)
}

// The JSON form through the fake tool; a tool that refuses json is
// RefusedJSON, and its text form still runs.
func TestRunJSONAndRefusal(t *testing.T) {
	argv := []string{harness.BuildFakeLlama(t), "--model", "m.gguf", "--fit", "off",
		"--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1", "--fit-print", "json"}
	env := append(os.Environ(), "FAKELLAMA_FIT_PRINT=RPC0:2684:150:111,RPC1:10000:1051:203;Host:303:0:12", "FAKELLAMA_FIT_LAZY=300")
	res, err := Run(context.Background(), argv, env, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(res.Stdout, []string{"RPC0", "RPC1"}, 13000*mib)
	if err != nil {
		t.Fatal(err)
	}
	if !p.LazySplit || p.Host.LazyMiB != 300 || p.Host.ResidentMiB != 3 || p.Devices[1].SelfMiB != 11254 || p.Build != "a01665d30" {
		t.Fatalf("%+v", p)
	}
	textOnly := append(env, "FAKELLAMA_FIT_TEXT_ONLY=1")
	res, err = Run(context.Background(), argv, textOnly, 0)
	if !RefusedJSON(argv, res, err) {
		t.Fatalf("not a refusal: %+v %v", res, err)
	}
	text, _ := TextArgv(argv)
	if RefusedJSON(text, res, err) {
		t.Fatal("a text run is a json refusal")
	}
	res, err = Run(context.Background(), text, textOnly, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := Parse(res.Stdout, []string{"RPC0", "RPC1"}, 13000*mib); err != nil || p.LazySplit {
		t.Fatalf("%+v %v", p, err)
	}
	// a timeout is no refusal
	_, err = Run(context.Background(), argv, append(env, "FAKELLAMA_FIT_HANG=1"), 300*time.Millisecond)
	if RefusedJSON(argv, Result{}, err) {
		t.Fatal("a timeout is a refusal")
	}
}

func TestRunAndParseFake(t *testing.T) {
	res, err := runFake(t, []string{"FAKELLAMA_FIT_PRINT=RPC0:2684:150:111,RPC1:10000:1051:203;Host:303:0:12"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(res.Stdout, []string{"RPC0", "RPC1"}, 13000*mib)
	if err != nil {
		t.Fatal(err)
	}
	if p.Devices[1].ModelMiB != 10000 || res.Took <= 0 {
		t.Fatalf("%+v took %v", p, res.Took)
	}
}

func TestRunNonZeroExit(t *testing.T) {
	_, err := runFake(t, []string{"FAKELLAMA_FIT_EXIT=3"}, 0)
	var re *RunError
	if !errors.As(err, &re) || !strings.Contains(err.Error(), "the tool failed") || !strings.Contains(re.Stderr, "simulated llama-fit-params failure") {
		t.Fatalf("err %v", err)
	}
}

func TestRunTimeoutKills(t *testing.T) {
	start := time.Now()
	_, err := runFake(t, []string{"FAKELLAMA_FIT_HANG=1"}, 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no answer within 300ms") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
}

func TestRunMissingProgram(t *testing.T) {
	_, err := Run(context.Background(), []string{"potluck-no-such-tool-xyz"}, os.Environ(), 0)
	if err == nil || !strings.Contains(err.Error(), "could not be started") {
		t.Fatalf("err %v", err)
	}
	if _, err := Run(context.Background(), nil, nil, 0); err == nil {
		t.Fatal("empty argv accepted")
	}
}

func TestRunGarbageFailsParse(t *testing.T) {
	res, err := runFake(t, []string{"FAKELLAMA_FIT_GARBAGE=some log line", "FAKELLAMA_FIT_PRINT=auto"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(res.Stdout, []string{"RPC0", "RPC1"}, 2000*mib); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestCapBufferNotesOverflow(t *testing.T) {
	c := &capBuffer{max: 4}
	c.Write([]byte("abc"))
	c.Write([]byte("de"))
	if c.String() != "abcd" || !c.over {
		t.Fatalf("%q over=%v", c.String(), c.over)
	}
}

// The tool's own error line leads the summary, ahead of start-up noise.
func TestRunErrorPutsTheToolsErrorFirst(t *testing.T) {
	e := &RunError{Reason: "the tool failed (exit status 1)", Stderr: "E ggml_cuda_init: failed to initialize CUDA\nload_backend: loaded RPC\nwarn: x\nError: invalid argument: --spec-type\n"}
	if got := e.Error(); !strings.Contains(got, "stderr: Error: invalid argument: --spec-type | E ggml_cuda_init") {
		t.Fatal(got)
	}
}
