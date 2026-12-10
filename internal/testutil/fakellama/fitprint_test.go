package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fitPrint(t *testing.T, env map[string]string, args ...string) (*proc, int) {
	t.Helper()
	p := startProc(t, env, append([]string{"--model", "m.gguf", "--fit", "off", "--fit-print", "on"}, args...)...)
	return p, p.waitExit(t)
}

func TestFitPrintAutoOneLinePerDeviceThenHost(t *testing.T) {
	log := filepath.Join(t.TempDir(), "starts.jsonl")
	p, code := fitPrint(t, map[string]string{"FAKELLAMA_START_LOG": log},
		"--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1")
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, p.stderr.String())
	}
	if got, want := p.stdout.String(), "RPC0 1000 200 100\nRPC1 1000 200 100\nHost 0 0 0\n"; got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
	entries := readStartLog(t, log)
	if len(entries) != 1 || entries[0]["mode"] != "fit-print" {
		t.Fatalf("start log %v", entries)
	}
}

func TestFitPrintDefaultDevicesWithoutDeviceFlag(t *testing.T) {
	p, _ := fitPrint(t, nil, "--rpc", "192.0.2.2:50052")
	if got, want := p.stdout.String(), "RPC0 1000 200 100\nCUDA0 1000 200 100\nHost 0 0 0\n"; got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
}

func TestFitPrintScripted(t *testing.T) {
	p, code := fitPrint(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:2684:150:111,RPC1:10000:1051:203;Host:303:0:12"})
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got, want := p.stdout.String(), "RPC0 2684 150 111\nRPC1 10000 1051 203\nHost 303 0 12\n"; got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
}

func TestFitPrintScriptedWithoutHost(t *testing.T) {
	p, _ := fitPrint(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:1:2:3"})
	if got := p.stdout.String(); got != "RPC0 1 2 3\n" {
		t.Fatalf("stdout %q", got)
	}
}

func TestFitPrintExit(t *testing.T) {
	p, code := fitPrint(t, map[string]string{"FAKELLAMA_FIT_EXIT": "4"})
	if code != 4 || p.stdout.String() != "" || p.stderr.String() == "" {
		t.Fatalf("exit %d stdout %q stderr %q", code, p.stdout.String(), p.stderr.String())
	}
}

func TestFitPrintGarbageComesFirst(t *testing.T) {
	p, _ := fitPrint(t, map[string]string{"FAKELLAMA_FIT_GARBAGE": "not a line", "FAKELLAMA_FIT_PRINT": "CUDA0:1:2:3;Host:0:0:0"})
	if got := p.stdout.String(); got != "not a line\nCUDA0 1 2 3\nHost 0 0 0\n" {
		t.Fatalf("stdout %q", got)
	}
}

func TestFitPrintHang(t *testing.T) {
	p := startProc(t, map[string]string{"FAKELLAMA_FIT_HANG": "1"}, "--fit-print", "on")
	time.Sleep(300 * time.Millisecond) // negative check: it must still be alive
	if p.exited() || p.stdout.String() != "" {
		t.Fatalf("exited %v stdout %q", p.exited(), p.stdout.String())
	}
}

func TestFitPrintAutoSidecarSetsContextAndCompute(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "big.gguf")
	if err := os.WriteFile(model, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".fit", []byte("context=9001\ncompute=50\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := startProc(t, nil, "--model", model, "--fit", "off", "--fit-print", "on",
		"--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1")
	if code := p.waitExit(t); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, p.stderr.String())
	}
	// the 1-byte file rounds to 0 MiB of model; 9001 MiB of context split evenly
	if got, want := p.stdout.String(), "RPC0 0 4500 50\nRPC1 0 4501 50\nHost 0 0 0\n"; got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
}

func TestFitPrintAutoSidecarContextFollowsTensorSplit(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "big.gguf")
	if err := os.WriteFile(model, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model+".fit", []byte("context=8000"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := startProc(t, nil, "--model", model, "--fit", "off", "--fit-print", "on",
		"--rpc", "192.0.2.2:50052,192.0.2.3:50052", "--device", "RPC0,RPC1", "--tensor-split", "3,1")
	if code := p.waitExit(t); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, p.stderr.String())
	}
	if got, want := p.stdout.String(), "RPC0 0 6000 100\nRPC1 0 2000 100\nHost 0 0 0\n"; got != want {
		t.Fatalf("stdout %q, want %q", got, want)
	}
}

func fitPrintJSONRun(t *testing.T, env map[string]string, args ...string) (*proc, int) {
	t.Helper()
	p := startProc(t, env, append([]string{"--model", "m.gguf", "--fit", "off", "--fit-print", "json"}, args...)...)
	return p, p.waitExit(t)
}

// --fit-print json: the spec's figures as one potluck-fit/1 object.
func TestFitPrintJSON(t *testing.T) {
	p, code := fitPrintJSONRun(t, map[string]string{"FAKELLAMA_FIT_PRINT": "RPC0:2684:150:111,CUDA0:10000:1051:203;Host:303:0:12", "FAKELLAMA_FIT_LAZY": "300"})
	if code != 0 {
		t.Fatalf("exit %d stderr %s", code, p.stderr.String())
	}
	out := strings.TrimSpace(p.stdout.String())
	var o struct {
		Schema  string                  `json:"schema"`
		Unit    string                  `json:"unit"`
		Build   struct{ Commit string } `json:"build"`
		Devices []struct {
			Index                                 int
			Name, Kind, Backend                   string
			Model, Context, Compute, Output, Self int
		} `json:"devices"`
		Host struct {
			Model         int `json:"model"`
			ModelResident int `json:"model_resident"`
			ModelLazy     int `json:"model_mapped_lazy"`
			Self          int `json:"self"`
		} `json:"host"`
	}
	if strings.Count(out, "\n") != 0 || json.Unmarshal([]byte(out), &o) != nil {
		t.Fatalf("stdout %q", out)
	}
	if o.Schema != "potluck-fit/1" || o.Unit != "MiB" || o.Build.Commit != "a01665d30" || len(o.Devices) != 2 {
		t.Fatalf("%+v", o)
	}
	if d := o.Devices[1]; d.Index != 1 || d.Name != "CUDA0" || d.Backend != "CUDA" || d.Kind != "gpu" || d.Model != 10000 || d.Self != 11254 || d.Output != 0 {
		t.Fatalf("device %+v", d)
	}
	if h := o.Host; h.Model != 303 || h.ModelResident != 3 || h.ModelLazy != 300 || h.Self != 15 {
		t.Fatalf("host %+v", h)
	}
}

// FAKELLAMA_FIT_TEXT_ONLY: json is refused as an older build does; on works.
func TestFitPrintTextOnlyRefusesJSON(t *testing.T) {
	p, code := fitPrintJSONRun(t, map[string]string{"FAKELLAMA_FIT_TEXT_ONLY": "1"})
	if code != 1 || p.stdout.String() != "" || !strings.Contains(p.stderr.String(), "unknown value for --fit-print") {
		t.Fatalf("exit %d stdout %q stderr %q", code, p.stdout.String(), p.stderr.String())
	}
	p, code = fitPrint(t, map[string]string{"FAKELLAMA_FIT_TEXT_ONLY": "1", "FAKELLAMA_FIT_PRINT": "CUDA0:1:2:3;Host:0:0:0"})
	if code != 0 || p.stdout.String() != "CUDA0 1 2 3\nHost 0 0 0\n" {
		t.Fatalf("exit %d stdout %q", code, p.stdout.String())
	}
}
