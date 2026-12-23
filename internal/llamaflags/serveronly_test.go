package llamaflags

import (
	"slices"
	"testing"
)

func TestStripServerOnly(t *testing.T) {
	cases := []struct{ in, want []string }{
		{nil, []string{}},
		{[]string{"--jinja", "--threads", "4"}, []string{"--threads", "4"}},
		{[]string{"-lv", "4", "-b", "512"}, []string{"-b", "512"}},
		{[]string{"--cache-ram", "0", "--ctx_checkpoints", "3", "--no-mmap"}, []string{"--no-mmap"}},
		{[]string{"--alias=x", "--override-kv", "a.b=int:3"}, []string{"--override-kv", "a.b=int:3"}},
		{[]string{"--no-webui", "--metrics", "--swa-full"}, []string{"--swa-full"}},
		{[]string{"--chat-template", "chatml", "-ub", "256"}, []string{"-ub", "256"}},
		{[]string{"--timeout"}, []string{}},
	}
	for _, c := range cases {
		if got := StripServerOnly(c.in); !slices.Equal(got, c.want) {
			t.Errorf("StripServerOnly(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestOtherModelFileAndFitFlag(t *testing.T) {
	if f := OtherModelFile([]string{"--threads", "4", "--mmproj", "p.gguf"}); f != "--mmproj" {
		t.Fatalf("got %q", f)
	}
	if f := OtherModelFile([]string{"--lora=a.gguf"}); f != "--lora=a.gguf" {
		t.Fatalf("got %q", f)
	}
	if f := OtherModelFile([]string{"--threads", "4"}); f != "" {
		t.Fatalf("got %q", f)
	}
	if f := FitFlag([]string{"--fit-target", "512"}); f != "--fit-target" {
		t.Fatalf("got %q", f)
	}
	if f := FitFlag([]string{"--no-mmap"}); f != "" {
		t.Fatalf("got %q", f)
	}
}

// Every alias of a flag that loads a second model file is caught, in both
// the two-argument and the "=" form.
func TestOtherModelFileAliases(t *testing.T) {
	for _, flag := range []string{
		"-mm", "--mmproj", "-mmu", "--mmproj-url",
		"-md", "--model-draft", "--spec-draft-model",
		"-hfd", "-hfrd", "--hf-repo-draft", "--spec-draft-hf",
		"--lora", "--lora-scaled", "--control-vector", "--control-vector-scaled",
		"-mv", "--model-vocoder", "-hfv", "--hf-repo-v",
	} {
		t.Run(flag, func(t *testing.T) {
			if f := OtherModelFile([]string{"--threads", "4", flag, "x.gguf"}); f != flag {
				t.Fatalf("two-argument form: got %q", f)
			}
			if f := OtherModelFile([]string{flag + "=x.gguf"}); f != flag+"=x.gguf" {
				t.Fatalf("= form: got %q", f)
			}
		})
	}
	// The presets take no value.
	for _, flag := range []string{"--fim-qwen-7b-spec", "--fim-qwen-14b-spec"} {
		t.Run(flag, func(t *testing.T) {
			if f := OtherModelFile([]string{"--threads", "4", flag}); f != flag {
				t.Fatalf("got %q", f)
			}
		})
	}
	// Draft settings that load no file are not caught.
	for _, flag := range []string{"--spec-draft-ngl", "--spec-draft-n-max", "--spec-type", "--spec-draft-device"} {
		t.Run(flag, func(t *testing.T) {
			if f := OtherModelFile([]string{flag, "1"}); f != "" {
				t.Fatalf("got %q", f)
			}
		})
	}
}
