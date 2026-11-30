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
