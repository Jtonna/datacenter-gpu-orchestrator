package instance

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/config"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/llamaflags"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/modelpath"
)

// BuildOptions are the policy values the command builder needs besides the
// profile and placement (design 6 defaults, plus models_dir).
type BuildOptions struct {
	ServerBin   string // defaults.server_bin
	ModelsDir   string // models_dir
	LocalDevice string // defaults.local_device
	CacheRAMMiB int    // defaults.cache_ram_mib (a host on the scheduler's machine)
	// CtxCheckpoints is --ctx-checkpoints (defaults.ctx_checkpoints), always
	// passed: 0 is "keep none", not "unset".
	CtxCheckpoints int
	// Checkpoints are the checkpoint cost flags (CheckpointArgs).
	Checkpoints CheckpointOptions
	// HostDeviceFirst is defaults.host_device_first: name the local device
	// first, the order before release 0.1.13 (HostDeviceLast).
	HostDeviceFirst bool
}

// OptionsFromConfig extracts BuildOptions from a validated config.
func OptionsFromConfig(c *config.Config) BuildOptions {
	return BuildOptions{
		ServerBin:   c.Defaults.ServerBin,
		ModelsDir:   c.ModelsDir,
		LocalDevice: c.Defaults.LocalDevice,
		CacheRAMMiB: c.Defaults.CacheRAMMiB, CtxCheckpoints: c.Defaults.CtxCheckpoints,
		Checkpoints:     CheckpointOptionsFromConfig(c),
		HostDeviceFirst: c.Defaults.HostDeviceFirst,
	}
}

// WantHostDeviceLast reports whether a split load of p names its host's
// own device last in --device (and moves its --tensor-split weight with it)
// when settingFirst is defaults.host_device_first: unless the setting or
// the profile asks for the old order.
//
// Why: llama.cpp puts the output layer on the LAST device of the list
// (src/llama-model.cpp, dev_output = the last device), so with the host's
// device first every decoded token's logits (n_vocab x 4 bytes, about 1 MB
// for a 248k vocabulary) came back from the last RPC worker over the
// network: about 8.5 ms of a 31.7 ms token on qwen4 across three consoles.
// With the host's device last they stay on the host; the hidden state
// (n_embd x 4 bytes) crosses instead. Upstream llama.cpp orders RPC devices
// first by default for this reason ("add RPC servers at the front of the
// list to minimize network transfers"). Potluck's own model keeps the host
// as placement node 0 everywhere; only the argv is reordered.
func WantHostDeviceLast(p core.Profile, settingFirst bool) bool {
	return !settingFirst && !p.HostDeviceFirst
}

// LocalDeviceLast reports whether the command line of p on pl names the
// local device (the scheduler's own GPU, its host process's device) last:
// WantHostDeviceLast, a split placement, a local node in it, and the
// scheduler did not keep the old order for this load (pl.HostDeviceFirst).
func LocalDeviceLast(p core.Profile, pl core.Placement, o BuildOptions) bool {
	if len(pl.Nodes) < 2 || pl.HostDeviceFirst || !WantHostDeviceLast(p, o.HostDeviceFirst) {
		return false
	}
	for _, n := range pl.Nodes {
		if n.Local {
			return true
		}
	}
	return false
}

// DeviceOrder is, for each position of the --device list of p on pl, the
// placement node it names: 0, 1, ... n-1 (placement order), or with
// LocalDeviceLast the local node moved to the end. Line i of a projection,
// and the i-th --tensor-split value, belong to pl.Nodes[order[i]].
func DeviceOrder(p core.Profile, pl core.Placement, o BuildOptions) []int {
	order := make([]int, 0, len(pl.Nodes))
	last, local := LocalDeviceLast(p, pl, o), -1
	for i, n := range pl.Nodes {
		if last && n.Local && local < 0 {
			local = i
			continue
		}
		order = append(order, i)
	}
	if local >= 0 {
		order = append(order, local)
	}
	return order
}

// Permute returns v in the order order gives (v[order[0]], v[order[1]],
// ...); v is returned unchanged when the lengths differ.
func Permute[T any](v []T, order []int) []T {
	if len(v) != len(order) {
		return v
	}
	out := make([]T, len(v))
	for i, j := range order {
		out[i] = v[j]
	}
	return out
}

// Unpermute undoes Permute: given w = Permute(v, order) it returns v
// (out[order[i]] = w[i]); w is returned unchanged when the lengths differ
// or order is not a permutation.
func Unpermute[T any](w []T, order []int) []T {
	if len(w) != len(order) {
		return w
	}
	out := make([]T, len(w))
	seen := make([]bool, len(w))
	for i, j := range order {
		if j < 0 || j >= len(w) || seen[j] {
			return w
		}
		seen[j] = true
		out[j] = w[i]
	}
	return out
}

// HostOptions is what a host launch on a node takes from the configuration
// (HostLaunchArgs).
type HostOptions struct {
	NoMmap         bool // defaults.host_no_mmap
	CacheRAMMiB    int  // defaults.node_host_cache_ram_mib
	CtxCheckpoints int  // defaults.ctx_checkpoints, as on the scheduler's launch
	Checkpoints    CheckpointOptions
}

// CheckpointOptions are the fleet-wide checkpoint cost settings, the same
// on both launch paths and for every profile.
type CheckpointOptions struct {
	NearMinStep int // defaults.checkpoint_near_min_step, 0 = flag not passed
	Device      int // defaults.ctx_checkpoints_device, 0 = flag not passed
}

// CheckpointOptionsFromConfig extracts CheckpointOptions from a validated config.
func CheckpointOptionsFromConfig(c *config.Config) CheckpointOptions {
	return CheckpointOptions{NearMinStep: c.Defaults.CheckpointNearMinStep, Device: c.Defaults.CtxCheckpointsDevice}
}

// CheckpointArgs is --checkpoint-near-min-step and --ctx-checkpoints-device
// (llama build potluck-llama-v0.4.4 and later; an older llama-server refuses
// them, so a value of 0 leaves the flag off the line). A flag the profile
// sets in its own extra_args is left to the profile: never twice on one line.
func CheckpointArgs(o CheckpointOptions, p core.Profile) []string {
	var args []string
	if o.NearMinStep > 0 && !llamaflags.HasFlag(p.ExtraArgs, llamaflags.CheckpointNearMinStep) {
		args = append(args, llamaflags.CheckpointNearMinStep, strconv.Itoa(o.NearMinStep))
	}
	if o.Device > 0 && !llamaflags.HasFlag(p.ExtraArgs, llamaflags.CtxCheckpointsDevice) {
		args = append(args, llamaflags.CtxCheckpointsDevice, strconv.Itoa(o.Device))
	}
	return args
}

// HostOptionsFromConfig extracts HostOptions from a validated config.
func HostOptionsFromConfig(c *config.Config) HostOptions {
	return HostOptions{NoMmap: c.Defaults.HostNoMmap, CacheRAMMiB: c.Defaults.NodeHostCacheRAMMiB, CtxCheckpoints: c.Defaults.CtxCheckpoints,
		Checkpoints: CheckpointOptionsFromConfig(c)}
}

// LlamaLogVerbosity is the --verbosity (-lv) threshold every kind: llama child
// is started with. It is the MINIMUM that prints the three buffer-size lines
// the load-log reader needs (design 7.4), at llama.cpp
// 330f0189c9fc71ef631f40211660a87d99251cc1:
//
//	src/llama-model.cpp:2109, src/llama-kv-cache.cpp:279 and
//	src/llama-context.cpp:918 all use LLAMA_LOG_INFO (GGML_LOG_LEVEL_INFO).
//	common/log.cpp:548-557 (common_log_get_verbosity, line 551) maps
//	GGML_LOG_LEVEL_INFO to LOG_LEVEL_TRACE, which common/log.h:25 defines as 4,
//	and common_log_default_callback (common/log.cpp:561-565) drops a message whose
//	verbosity is above the threshold. The default threshold is LOG_DEFAULT_LLAMA
//	= LOG_LEVEL_INFO = 3 (common/log.h:32, common/log.cpp:17), so the lines are hidden by default;
//	-lv 4 shows them. Level 5 (debug) is not needed and would also print
//	GGML_LOG_LEVEL_DEBUG lines (common/log.cpp:96), so 4 is exact.
//	Spellings (common/arg.cpp:3934): -lv, --verbosity, --log-verbosity;
//	env LLAMA_ARG_LOG_VERBOSITY (scrubbed from the child's environment).
const LlamaLogVerbosity = 4

// BuildArgs returns the argv for a profile placed on pl, listening on port.
// For kind: llama it follows design 7.4 exactly; for kind: command it expands
// ${PORT} in the profile's cmd and splits it (see ExpandCommand).
func BuildArgs(p core.Profile, pl core.Placement, port int, o BuildOptions) ([]string, error) {
	if p.Kind == core.KindCommand {
		return ExpandCommand(p.Cmd, port)
	}
	args, _, err := llamaArgs(p, pl, o)
	if err != nil {
		return nil, err
	}
	return append([]string{o.ServerBin, "--host", "127.0.0.1", "--port", strconv.Itoa(port)}, args...), nil
}

// llamaArgs is the part of a kind: llama command line that follows --host
// and --port: the model, the context, the host memory flags, the placement
// flags and the profile's own part (design 7.4). devices is the --device
// list as passed: placement order, except that the local device is moved
// last when LocalDeviceLast (DeviceOrder maps it back). BuildArgs and
// ProjectArgs both use it, so a projection runs with the arguments of the
// real load.
//
// The split weights are computed in placement order first (hostReserved
// weighs node 0, the host), and only then rotated with the devices: the
// reorder is the very last step and nothing else in Potluck sees it.
func llamaArgs(p core.Profile, pl core.Placement, o BuildOptions) (args, devices []string, err error) {
	if len(pl.Nodes) == 0 {
		return nil, nil, errors.New("instance: placement has no nodes")
	}
	model, err := modelpath.Join(o.ModelsDir, p.Model)
	if err != nil {
		return nil, nil, fmt.Errorf("instance: %w", err)
	}
	split, err := splitWeights(p, pl)
	if err != nil {
		return nil, nil, err
	}
	parallel := p.Parallel
	if parallel < 1 {
		parallel = 1
	}

	var rpc []string
	remotes := 0
	for _, n := range pl.Nodes {
		if n.Local {
			if o.LocalDevice == "" {
				return nil, nil, errors.New("instance: placement includes the local node but no local device is configured")
			}
			devices = append(devices, o.LocalDevice)
			continue
		}
		if n.Addr == "" {
			return nil, nil, fmt.Errorf("instance: remote node %q has no rpc address", n.ID)
		}
		rpc = append(rpc, n.Addr)
		devices = append(devices, "RPC"+strconv.Itoa(remotes))
		remotes++
	}

	args = []string{
		"--model", model,
		"--n-gpu-layers", "999",
		"--fit", "off",
		"--ctx-size", strconv.Itoa(p.Ctx * parallel),
		"--parallel", strconv.Itoa(parallel),
	}
	args = append(args, profileHead(profileHostMemory(p, o.CacheRAMMiB, o.CtxCheckpoints))...)
	args = append(args, CheckpointArgs(o.Checkpoints, p)...)
	if len(rpc) > 0 {
		args = append(args, "--rpc", strings.Join(rpc, ","))
	}
	order := DeviceOrder(p, pl, o)
	devices, split = Permute(devices, order), Permute(split, order)
	args = append(args, "--device", strings.Join(devices, ","))
	if len(devices) > 1 {
		parts := make([]string, len(split))
		for i, v := range split {
			parts[i] = strconv.Itoa(v)
		}
		args = append(args, "--tensor-split", strings.Join(parts, ","))
	}
	return append(args, profileTail(p)...), devices, nil
}

// profileHead is the part of a llama command line that follows --parallel
// and comes before the placement flags. Both launch paths use it, so the
// host process's own memory is set the same way on each (HostMemoryArgs).
func profileHead(cacheRAMMiB, ctxCheckpoints int) []string {
	args := append([]string{"--jinja"}, HostMemoryArgs(cacheRAMMiB, ctxCheckpoints)...)
	// Always raise the log verbosity, in this fixed position (after the host
	// memory flags, before the placement flags): see LlamaLogVerbosity.
	return append(args, "-lv", strconv.Itoa(LlamaLogVerbosity))
}

// profileHostMemory is the prompt cache and restore points a launch of p
// passes: the profile's own --cache-ram and --ctx-checkpoints in its
// extra_args (llamaflags) when it has them, else the cluster values of the
// path it is launched on (cacheRAMMiB, ctxCheckpoints).
func profileHostMemory(p core.Profile, cacheRAMMiB, ctxCheckpoints int) (int, int) {
	h, _ := llamaflags.Parse(p.ExtraArgs)
	if h.HasCacheRAM {
		cacheRAMMiB = h.CacheRAMMiB
	}
	if h.HasCtxCheckpoints {
		ctxCheckpoints = h.CtxCheckpoints
	}
	return cacheRAMMiB, ctxCheckpoints
}

// HostMemoryArgs is what a launch says about the host process's own memory,
// always explicit: the prompt cache (--cache-ram, MiB per loaded model) and
// the context checkpoints per slot (--ctx-checkpoints; the server's default
// is 32, which only recurrent and sliding-window models fill).
func HostMemoryArgs(cacheRAMMiB, ctxCheckpoints int) []string {
	return []string{"--cache-ram", strconv.Itoa(cacheRAMMiB), "--ctx-checkpoints", strconv.Itoa(ctxCheckpoints)}
}

// profileTail is the profile's own part, last on the command line.
func profileTail(p core.Profile) []string {
	var args []string
	if p.KVQuant != "" && p.KVQuant != "f16" {
		args = append(args, "-ctk", p.KVQuant, "-ctv", p.KVQuant)
	}
	if p.FlashAttn {
		args = append(args, "--flash-attn", "on")
	}
	// the profile's own --ctx-checkpoints and --cache-ram are passed in
	// profileHead, in place of the cluster value: never twice on one line
	return append(args, llamaflags.Strip(p.ExtraArgs)...)
}

// HostLaunchArgs is the extra_args of a host launch on a node (phase 6): the
// part of BuildArgs that does not depend on where the program runs. The
// agent adds --host, --port, the model, -c, --parallel, --rpc, --device and
// --tensor-split itself. It differs from BuildArgs only in --cache-ram (the
// setting node_host_cache_ram_mib, default 0: no prompt cache in the node's
// RAM) and in --no-mmap, which o.NoMmap adds (the setting host_no_mmap):
// weights then sit in anonymous memory, counted in MemAvailable and watched
// by the watchdog, instead of pages mapped from the share.
func HostLaunchArgs(p core.Profile, o HostOptions) []string {
	args := []string{"--n-gpu-layers", "999", "--fit", "off"}
	args = append(args, profileHead(profileHostMemory(p, o.CacheRAMMiB, o.CtxCheckpoints))...)
	args = append(args, CheckpointArgs(o.Checkpoints, p)...)
	if o.NoMmap {
		args = append(args, "--no-mmap")
	}
	return append(args, profileTail(p)...)
}

// steadySplit: every node of the placement carries a steady split weight
// (core.PlacedNode.SplitMiB, set by the placer's stable order).
func steadySplit(pl core.Placement) bool {
	for _, node := range pl.Nodes {
		if node.SplitMiB <= 0 {
			return false
		}
	}
	return len(pl.Nodes) > 1
}

// splitWeights returns the per-node tensor split weights in placement order:
// the placement's explicit split, else the profile's, else the steady split
// weights when every node has one, else the node budgets. Weights taken from
// steady weights or budgets are rounded to SplitSteps steps (QuantizeSplit),
// so the split llama.cpp projects before a load is the one the load uses,
// and a budget that moves a little keeps the projection's key.
// For a single node it returns that node's weight without validating it.
func splitWeights(p core.Profile, pl core.Placement) ([]int, error) {
	n := len(pl.Nodes)
	if n == 1 {
		return []int{1}, nil
	}
	var w []int
	switch {
	case len(pl.TensorSplit) > 0:
		w = pl.TensorSplit
	case len(p.TensorSplit) > 0:
		w = p.TensorSplit
	case steadySplit(pl):
		w = make([]int, n)
		for i, node := range pl.Nodes {
			w[i] = node.SplitMiB
		}
		hostReserved(pl, w)
		w = QuantizeSplit(w)
	default:
		w = make([]int, n)
		for i, node := range pl.Nodes {
			// Forced placement has no fit check (design 7.3), so a budget
			// can be zero or negative; weigh such a node at the minimum.
			w[i] = max(node.BudgetMiB, 1)
		}
		hostReserved(pl, w)
		w = QuantizeSplit(w)
	}
	if len(w) != n {
		return nil, fmt.Errorf("instance: tensor split has %d values for %d nodes", len(w), n)
	}
	sum := 0
	for _, v := range w {
		if v < 0 {
			return nil, errors.New("instance: tensor split has a negative value")
		}
		sum += v
	}
	if sum <= 0 {
		return nil, errors.New("instance: tensor split has no positive value")
	}
	return append([]int(nil), w...), nil
}

// SplitSteps is the number of steps a split from budgets or steady weights
// is rounded to.
const SplitSteps = 32

// QuantizeSplit rounds positive weights w to integers summing to SplitSteps
// (largest remainder, ties to the earlier node); a node rounded to 0 gets
// 1, taken from the largest. Fewer than two weights, or more than
// SplitSteps, are returned unchanged.
func QuantizeSplit(w []int) []int {
	n := len(w)
	if n < 2 || n > SplitSteps {
		return w
	}
	sum := 0
	for _, v := range w {
		sum += max(v, 0)
	}
	if sum <= 0 {
		return w
	}
	out := make([]int, n)
	rem := make([]int, n)
	given := 0
	for i, v := range w {
		num := max(v, 0) * SplitSteps
		out[i], rem[i] = num/sum, num%sum
		given += num / sum
	}
	for ; given < SplitSteps; given++ {
		best := 0
		for i := range rem {
			if rem[i] > rem[best] {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	for i := range out {
		if out[i] == 0 {
			big := 0
			for j := range out {
				if out[j] > out[big] {
					big = j
				}
			}
			out[big]--
			out[i] = 1
		}
	}
	return out
}

// hostReserved weighs the host node (Nodes[0] when pl.Host is set) at its
// weight less pl.HostReserveMiB, at least 1: what the host process takes
// there is not room for layers (core.Placement.HostReserveMiB).
func hostReserved(pl core.Placement, w []int) {
	if pl.HostReserveMiB > 0 && pl.Host != "" && len(pl.Nodes) > 1 && pl.Nodes[0].ID == pl.Host {
		w[0] = max(w[0]-pl.HostReserveMiB, 1)
	}
}

// ExpandCommand replaces ${PORT} in cmd and splits it into argv using
// shell-like rules, without invoking a shell: whitespace separates words;
// single quotes are literal; inside double quotes a backslash escapes only
// '"', '\' and '$'; outside quotes a backslash escapes the next character.
// No other expansion ($VAR, globs, ~) is performed.
func ExpandCommand(cmd string, port int) ([]string, error) {
	cmd = strings.ReplaceAll(cmd, "${PORT}", strconv.Itoa(port))
	var (
		args    []string
		cur     strings.Builder
		inWord  bool
		quote   byte // 0, '\'' or '"'
		escaped bool
	)
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case escaped:
			cur.WriteByte(c)
			escaped = false
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(cmd) && strings.IndexByte("\"\\$", cmd[i+1]) >= 0:
				i++
				cur.WriteByte(cmd[i])
			default:
				cur.WriteByte(c)
			}
		case c == '\\':
			escaped, inWord = true, true
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if escaped {
		return nil, errors.New("instance: command ends with a backslash")
	}
	if quote != 0 {
		return nil, fmt.Errorf("instance: unterminated %c quote in command", quote)
	}
	if inWord {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, errors.New("instance: empty command")
	}
	return args, nil
}

// RenderCommand renders argv as the single string shown in /running. Words
// are joined by single spaces; a word containing anything beyond
// [A-Za-z0-9_@%+=:,./-] is single-quoted, so ordinary llama arguments such as
// "--rpc a:1,b:2" and "--ctx-size 8192" appear verbatim, as the hub's
// regexes (design A.1) require.
func RenderCommand(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuote(a)
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_@%+=:,./-", c) >= 0) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ChildEnvOverrides returns the extra environment for a child (StartSpec.Env).
// A kind: llama child whose placement has no local node gets
// CUDA_VISIBLE_DEVICES="" (as the pre-flight probe does): llama.cpp
// initialises its CUDA backend whatever --device says, which costs about
// 102 MiB of the host GPU per child even when only RPC workers are used
// (design 7.4). With the local node in the placement the variable is left as
// inherited. kind: command profiles are never touched.
func ChildEnvOverrides(p core.Profile, pl core.Placement) []string {
	if p.Kind == core.KindCommand {
		return nil
	}
	for _, n := range pl.Nodes {
		if n.Local {
			return nil
		}
	}
	return []string{"CUDA_VISIBLE_DEVICES="}
}
