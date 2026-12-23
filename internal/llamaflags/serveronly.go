package llamaflags

import "strings"

// serverOnly lists the model-server flags llama-fit-params is not given
// when it projects a load's memory (the scheduler's projection, docs/design/
// projected-node-memory.md 2.1): each one shapes only the server's HTTP side,
// its log or the host process's own prompt cache and restore points, never
// device memory. The value says whether the flag takes the next argument.
//
// The list is closed on purpose. A flag not on it is passed to the tool as
// it is; if the tool does not know it, the run fails with the tool's own
// message and the scheduler keeps its estimate. A flag that could change
// device memory (a batch size, an override) must never be added here.
// Not verified against the tool at the served build: which of these it
// refuses. Removing them is safe either way, as none reaches a device.
var serverOnly = map[string]bool{
	"--jinja": false, "--no-jinja": false,
	"-lv": true, "--verbosity": true, "--log-verbosity": true,
	"-ctxcp": true, "--ctx-checkpoints": true, "--swa-checkpoints": true,
	"-cram": true, "--cache-ram": true,
	CheckpointNearMinStep: true, CtxCheckpointsDevice: true,
	"--chat-template": true, "--chat-template-file": true, "--chat-template-kwargs": true,
	"--reasoning-format": true, "--reasoning-budget": true,
	"-a": true, "--alias": true,
	"--host": true, "--port": true, "--path": true, "--api-prefix": true,
	"--api-key": true, "--api-key-file": true,
	"--ssl-key-file": true, "--ssl-cert-file": true,
	"-to": true, "--timeout": true, "--threads-http": true,
	"--metrics": false, "--slots": false, "--no-slots": false, "--props": false,
	"--webui": false, "--no-webui": false,
	"--slot-save-path": true, "--cache-reuse": true,
	"-sps": true, "--slot-prompt-similarity": true,
	"--log-file": true,
}

// The checkpoint cost flags of llama build potluck-llama-v0.4.4 and later
// (settings checkpoint_near_min_step and ctx_checkpoints_device). They have
// one spelling each. They change when the server makes a checkpoint and
// where it is kept, not what a load takes at load time, so they are not
// part of a measurement's shape (StripCheckpointCost) and the projection
// tool is not given them (serverOnly).
const (
	CheckpointNearMinStep = "--checkpoint-near-min-step"
	CtxCheckpointsDevice  = "--ctx-checkpoints-device"
)

// HasFlag reports whether args carry flag (one of the two constants above).
func HasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// StripCheckpointCost is args without the two checkpoint cost flags and
// their values.
func StripCheckpointCost(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == CheckpointNearMinStep || args[i] == CtxCheckpointsDevice {
			i++ // its value
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// otherModelFile lists the flags that load a second file beside the model
// (a projector, a draft model, an adapter, a vocoder). The projection's
// plausibility rule compares the model buffers with the model file alone,
// so a profile that carries one of these gets no projection. It holds every
// alias the llama fork's common/arg.cpp gives these options, including its
// own --spec-draft-* spellings and the two server presets that set a draft
// model; the vocoder flags are upstream spellings the fork does not have.
var otherModelFile = []string{
	"-mm", "--mmproj", "-mmu", "--mmproj-url",
	"-md", "--model-draft", "--spec-draft-model",
	"-hfd", "-hfrd", "--hf-repo-draft", "--spec-draft-hf",
	"--fim-qwen-7b-spec", "--fim-qwen-14b-spec",
	"--lora", "--lora-scaled", "--control-vector", "--control-vector-scaled",
	"-mv", "--model-vocoder", "-hfv", "--hf-repo-v",
}

// fitFlags are llama.cpp's own fitting flags. The projection sets them
// itself (--fit off, --fit-print on); a profile that sets one gets none.
var fitFlags = []string{"-fit", "--fit", "-fitp", "--fit-print", "-fitt", "--fit-target", "-fitc", "--fit-ctx"}

// spelling is arg's flag name as llama.cpp reads it: the part before "="
// with a long flag's underscores read as dashes.
func spelling(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	if strings.HasPrefix(name, "--") {
		name = strings.ReplaceAll(name, "_", "-")
	}
	return name
}

// StripServerOnly is args without every server-only flag and its value
// (both the two-argument and the "=" form). Every other argument stays, in
// order.
func StripServerOnly(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if takesValue, ok := serverOnly[spelling(a)]; ok {
				if takesValue && !strings.Contains(a, "=") && i+1 < len(args) {
					i++ // its value
				}
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

// IsServerOnly reports whether arg spells a server-only flag.
func IsServerOnly(arg string) bool {
	_, ok := serverOnly[spelling(arg)]
	return ok
}

// OtherModelFile is the first flag in args that loads a second model file,
// or "".
func OtherModelFile(args []string) string { return firstOf(args, otherModelFile) }

// FitFlag is the first of llama.cpp's fitting flags in args, or "".
func FitFlag(args []string) string { return firstOf(args, fitFlags) }

func firstOf(args, names []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		s := spelling(a)
		for _, n := range names {
			if s == n {
				return a
			}
		}
	}
	return ""
}
