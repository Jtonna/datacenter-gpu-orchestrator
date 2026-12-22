package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/harness"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/testutil/progtree"
)

// The same-build rule (agent contract 5.1) against fakellama's --version.
func TestHostBuildCheck(t *testing.T) {
	fake := harness.BuildFakeLlama(t)
	full := "a01665d30de2885879a64eae999067ef3ef5fd4b"
	got, problem := hostBuildCheck(context.Background(), fake, full)
	if got != "a01665d30" || problem != "" {
		t.Fatalf("same build: %q %q", got, problem)
	}
	t.Setenv("FAKELLAMA_BUILD", "deadbeef1")
	got, problem = hostBuildCheck(context.Background(), fake, full)
	if got != "deadbeef1" || !strings.Contains(problem, "deadbeef1") || !strings.Contains(problem, full) {
		t.Fatalf("other build: %q %q", got, problem)
	}
	if _, problem := hostBuildCheck(context.Background(), "", full); problem == "" {
		t.Fatal("no server_bin passed the check")
	}
}

func TestLoadProgramsReportsWhyNothingIsServed(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{Defaults: config.DefaultDefaults()}
	if pr := loadPrograms(context.Background(), cfg, log); pr.Release != nil || !strings.Contains(pr.Err, "--programs-dir") {
		t.Fatalf("%+v", pr)
	}
	cfg.ProgramsDir = progtree.Write(t, t.TempDir(), progtree.Tree{Release: potluckRelease, Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b",
		Folders: map[string]map[string][]byte{"linux-amd64-vulkan": {"llama-server": []byte("l"), "rpc-server": []byte("r")}}})
	cfg.Defaults.ServerBin = harness.BuildFakeLlama(t)
	pr := loadPrograms(context.Background(), cfg, log)
	if pr.Release == nil || pr.HostErr != "" || pr.HostBuild != "a01665d30" {
		t.Fatalf("%+v", pr)
	}
}

// The projection's tool is checked like the host program (missing, another
// build, the same build); a problem leaves it unavailable, nothing else.
func TestFitParamsCheck(t *testing.T) {
	fake := harness.BuildFakeLlama(t)
	full := "a01665d30de2885879a64eae999067ef3ef5fd4b"
	if got, problem := fitParamsCheck(context.Background(), fake, full); got != "a01665d30" || problem != "" {
		t.Fatalf("same build: %q %q", got, problem)
	}
	if _, problem := fitParamsCheck(context.Background(), "", full); !strings.Contains(problem, "fit_params_bin is empty") {
		t.Fatalf("empty: %q", problem)
	}
	if _, problem := fitParamsCheck(context.Background(), "potluck-no-such-fit-params", full); !strings.Contains(problem, "cannot be read") {
		t.Fatalf("missing: %q", problem)
	}
	t.Setenv("FAKELLAMA_BUILD", "deadbeef1")
	got, problem := fitParamsCheck(context.Background(), fake, full)
	if got != "deadbeef1" || !strings.Contains(problem, "deadbeef1") || !strings.Contains(problem, full) {
		t.Fatalf("other build: %q %q", got, problem)
	}
}

func TestLoadProgramsChecksTheFitParamsTool(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{Defaults: config.DefaultDefaults()}
	cfg.ProgramsDir = progtree.Write(t, t.TempDir(), progtree.Tree{Release: potluckRelease, Llama: "a01665d30de2885879a64eae999067ef3ef5fd4b",
		Folders: map[string]map[string][]byte{"linux-amd64-vulkan": {"llama-server": []byte("l"), "rpc-server": []byte("r")}}})
	cfg.Defaults.ServerBin = harness.BuildFakeLlama(t)
	cfg.Defaults.FitParamsBin = cfg.Defaults.ServerBin
	pr := loadPrograms(context.Background(), cfg, log)
	if pr.FitParamsBin != cfg.Defaults.FitParamsBin || pr.FitParamsBuild != "a01665d30" || pr.FitParamsErr != "" {
		t.Fatalf("%+v", pr)
	}
	cfg.Defaults.FitParamsBin = "potluck-no-such-fit-params"
	if pr := loadPrograms(context.Background(), cfg, log); pr.FitParamsErr == "" || pr.HostErr != "" {
		t.Fatalf("a missing tool must not touch the host check: %+v", pr)
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	harness.Cleanup()
	os.Exit(code)
}
