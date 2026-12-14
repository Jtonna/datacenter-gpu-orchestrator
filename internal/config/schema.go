package config

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Scopes of a Field: where its value lives in the configuration document.
const (
	ScopeSettings = "settings"
	ScopeRecovery = "recovery"
	ScopeFleet    = "fleet"
	ScopeProfile  = "profile"
	ScopeTier     = "tier"
)

// Field describes one configurable value, for validation and for generic forms.
type Field struct {
	Key             string   `json:"key"`
	Scope           string   `json:"scope"`
	Section         string   `json:"section"`
	Type            string   `json:"type"` // duration, int, float, bool, enum, string, list
	Enum            []string `json:"enum,omitempty"`
	Default         any      `json:"default"`
	Min             *float64 `json:"min,omitempty"`
	Max             *float64 `json:"max,omitempty"`
	Unit            string   `json:"unit,omitempty"`
	Description     string   `json:"description"`
	RestartRequired bool     `json:"restart_required"`
	Required        bool     `json:"required,omitempty"`
	AppliesTo       string   `json:"applies_to,omitempty"` // profile fields: llama or command
	Nullable        bool     `json:"nullable,omitempty"`   // null or absent means "use the default"

	ptr func(c *Config) any
}

func num(v float64) *float64 { return &v }

func mk(scope, section, key, typ, unit, desc string, ptr func(c *Config) any, min, max *float64) Field {
	return Field{Key: key, Scope: scope, Section: section, Type: typ, Unit: unit, Description: desc, ptr: ptr, Min: min, Max: max}
}

// notWithAgents ends the description of a recovery or fleet key that
// membership agents ignores.
const notWithAgents = " Not used with membership agents."

// settingFields is every key of the settings, recovery and fleet scopes.
var settingFields = buildSettingFields()

func buildSettingFields() []Field {
	S, R, F := ScopeSettings, ScopeRecovery, ScopeFleet
	d := func(key, sec, desc string, p func(c *Config) *time.Duration, min *float64) Field {
		return mk(S, sec, key, "duration", "seconds", desc, func(c *Config) any { return p(c) }, min, nil)
	}
	i := func(key, sec, desc, unit string, p func(c *Config) *int, min, max *float64) Field {
		return mk(S, sec, key, "int", unit, desc, func(c *Config) any { return p(c) }, min, max)
	}
	f := func(key, sec, desc string, p func(c *Config) *float64, min, max *float64) Field {
		return mk(S, sec, key, "float", "", desc, func(c *Config) any { return p(c) }, min, max)
	}
	b := func(key, sec, desc string, p func(c *Config) *bool) Field {
		return mk(S, sec, key, "bool", "", desc, func(c *Config) any { return p(c) }, nil, nil)
	}
	s := func(key, sec, desc string, p func(c *Config) *string) Field {
		return mk(S, sec, key, "string", "", desc, func(c *Config) any { return p(c) }, nil, nil)
	}
	fs := []Field{
		d("ttl", "timing", "How long a model may sit idle before it is unloaded; 0 means never unload.", func(c *Config) *time.Duration { return &c.Defaults.TTL }, num(0)),
		d("min_hold", "timing", "Least time an instance is protected from being displaced by other requests.", func(c *Config) *time.Duration { return &c.Defaults.MinHold }, num(1)),
		d("max_hold", "timing", "Longest time an instance is protected from being displaced; must be at least min_hold.", func(c *Config) *time.Duration { return &c.Defaults.MaxHold }, num(1)),
		d("drain_after", "timing", "How long a busy model is left alone before a waiting request asks it to drain.", func(c *Config) *time.Duration { return &c.Defaults.DrainAfter }, num(1)),
		d("queue_timeout", "timing", "Longest a request may wait in the queue without being given a model.", func(c *Config) *time.Duration { return &c.Defaults.QueueTimeout }, num(1)),
		d("stall_timeout", "timing", "Longest gap between streamed chunks once a response has begun; 0 disables the check.", func(c *Config) *time.Duration { return &c.Defaults.StallTimeout }, num(0)),
		d("command_load_timeout", "timing", "Load timeout for profiles of kind command.", func(c *Config) *time.Duration { return &c.Defaults.CommandLoadTimeout }, num(1)),
		d("load_stall_timeout", "timing", "Fail a load whose measured upload acknowledges no new bytes for this long; 0 turns the rule off.", func(c *Config) *time.Duration { return &c.Defaults.LoadStallTimeout }, num(0)),
		d("shutdown_grace", "timing", "How long a clean shutdown waits for in-flight requests before killing children.", func(c *Config) *time.Duration { return &c.Defaults.ShutdownGrace }, num(1)),
		d("forced_node_grace", "timing", "How long a forced node may be absent or offline before requests for the profile fail at once.", func(c *Config) *time.Duration { return &c.Defaults.ForcedNodeGrace }, num(1)),
		i("max_pool", "capacity", "Most nodes a single model may be split across.", "nodes", func(c *Config) *int { return &c.Defaults.MaxPool }, num(1), nil),
		i("device_overhead_mib", "capacity", "Per-device memory cost added to estimated needs only.", "MiB", func(c *Config) *int { return &c.Defaults.DeviceOverheadMiB }, num(0), nil),
		i("placement_tolerance_mib", "capacity", "Nodes whose usable memory differs by less than this are equal for automatic placement: taken warm first (the last load there used the profile's model file), then by name, and split evenly, so an idle plan does not follow a few MiB of free-memory noise. Fit is still checked on the exact figures. 0: the smallest budget that fits, split by exact budget.", "MiB", func(c *Config) *int { return &c.Defaults.PlacementToleranceMiB }, num(0), nil),
		i("min_share_mib", "capacity", "Least memory a node must be able to hold to take part in a split.", "MiB", func(c *Config) *int { return &c.Defaults.MinShareMiB }, num(0), nil),
		i("cache_ram_mib", "capacity", "Prompt cache of a model whose host runs on the scheduler's machine (--cache-ram, per loaded model). Read with node_host_cache_ram_mib: the two launch paths pass these two values. A profile's own --cache-ram in its extra arguments is passed instead.", "MiB", func(c *Config) *int { return &c.Defaults.CacheRAMMiB }, num(0), nil),
		i("node_host_cache_ram_mib", "capacity", "Prompt cache of a model whose host runs on a node (host: node; --cache-ram, per loaded model). 0 keeps no prompt cache there. Read with cache_ram_mib, the same for a host on the scheduler's machine. A profile's own --cache-ram in its extra arguments is passed instead.", "MiB", func(c *Config) *int { return &c.Defaults.NodeHostCacheRAMMiB }, num(0), nil),
		i("ctx_checkpoints", "capacity", "Context checkpoints the model server keeps per slot (--ctx-checkpoints, on both launch paths): copies of a conversation's state in the host process's memory, kept by recurrent and sliding-window models only, so a continued conversation is not processed again. Each is one cell of the model's family (50.25 MiB for Qwen 3.5 4B). 32 is the server's own default; 0 keeps none. A profile's own --ctx-checkpoints in its extra arguments is passed instead.", "checkpoints", func(c *Config) *int { return &c.Defaults.CtxCheckpoints }, num(0), num(1024)),
		i("checkpoint_near_min_step", "capacity", "A request that appends fewer tokens than this to a cached prompt makes one context checkpoint, at its end, instead of three (--checkpoint-near-min-step, every profile, both launch paths; llama build potluck-llama-v0.4.4 and later). Each checkpoint of a recurrent model copies its state from the devices to the host, over the network for a split load. 0 leaves the flag off.", "tokens", func(c *Config) *int { return &c.Defaults.CheckpointNearMinStep }, num(0), nil),
		i("ctx_checkpoints_device", "capacity", "The newest N context checkpoints of a slot stay on the devices that hold the state instead of being copied to the host (--ctx-checkpoints-device, every profile, both launch paths; llama build potluck-llama-v0.4.4 and later). One fleet-wide value. Each device then holds N x its share of the family's cell per slot, which the placement does not count yet. 0 leaves the flag off: every checkpoint is copied to the host. A profile's own --ctx-checkpoints-device in its extra arguments wins.", "checkpoints", func(c *Config) *int { return &c.Defaults.CtxCheckpointsDevice }, num(0), nil),
		b("count_host_memory", "capacity", "Count the host process's conversation memory (restore points x the family's cell, per slot, plus the prompt cache; the profile's own flags, else these settings) against the machine that hosts it: for a host on a node, in that node's reservation; on the scheduler's machine, against its available memory minus watchdog_floor_mib, idle models hosted there unloaded first, then the load waits. Off (the default): counted only for a profile whose extra_args carry --ctx-checkpoints or --cache-ram (opt-in per profile; its own value, the cluster value for the other); every other profile's figure is shown in plans but reserves nothing. On: counted for every profile.", func(c *Config) *bool { return &c.Defaults.CountHostMemory }),
		s("server_bin", "runtime", "The llama.cpp server binary started for each model; read once at start because pre-flight probing uses it.", func(c *Config) *string { return &c.Defaults.ServerBin }),
		s("fit_params_bin", "runtime", "The llama.cpp llama-fit-params program that projects a split load's memory per device (node_memory_projection); read once at start, when its build is compared with the served llama build. A missing program or another build turns the projection off; nothing else changes.", func(c *Config) *string { return &c.Defaults.FitParamsBin }),
		s("local_device", "runtime", "The llama.cpp device name of the local GPU (for example CUDA0).", func(c *Config) *string { return &c.Defaults.LocalDevice }),
		s("local_probe_cmd", "runtime", "Command that reports the local GPU's total and used memory.", func(c *Config) *string { return &c.LocalProbeCmd }),
		s("local_node", "runtime", "The node name of the machine the scheduler runs on (no_auto_nodes, exclude_nodes and force_nodes can name it). Used with membership agents; while it is empty, fleet.local_node is used instead. With membership fleet, fleet.local_node is used.", func(c *Config) *string { return &c.LocalNode }),
		{Key: "forced_fit_check", Scope: S, Section: "safety", Type: "enum", Enum: []string{ForcedFitOff, ForcedFitWarn, ForcedFitReject},
			Description: "What a profile with force_nodes does when its memory need exceeds the forced nodes' free memory: off, warn (log and start) or reject. With agents, a forced placement that a node's agent would refuse (would_not_fit, or a node whose memory figure is unknown) is refused whatever this says; that refusal cannot be switched off, because such a machine cannot be recovered remotely when it runs out of memory.",
			ptr:         func(c *Config) any { return &c.Defaults.ForcedFitCheck }},
		{Key: "node_memory_projection", Scope: S, Section: "safety", Type: "enum", Enum: []string{ProjectionOff, ProjectionForced, ProjectionMultiNode},
			Description: "Before the first load of a model split over two or more nodes that has no per-node figures yet, ask llama.cpp (fit_params_bin) how much memory each node's device takes (model, context and compute buffers) and plan that load with those figures instead of the need times the split fraction. The nodes must be free: a short worker start runs the projection, then the real load. Figures measured by a real load still come first. off (the default) changes nothing; forced projects forced placements; multi_node also automatic placements with a steady split. A host on a node is not projected. A missing tool, a failed run or figures that do not add up to the model file keep the estimate.",
			ptr:         func(c *Config) any { return &c.Defaults.NodeMemoryProjection }},
		f("split_skew_margin", "safety", "Extra share a node of a split model may receive beyond its split fraction (0 to 1).", func(c *Config) *float64 { return &c.Defaults.SplitSkewMargin }, num(0), num(1)),
		f("estimate_margin", "safety", "Margin added to every memory need that is only an estimate (0 to 1).", func(c *Config) *float64 { return &c.Defaults.EstimateMargin }, num(0), num(1)),
		i("load_memory_floor_mib", "safety", "Cancel a load when a shared-memory node's available memory falls below this; 0 turns the watch off.", "MiB", func(c *Config) *int { return &c.Defaults.LoadMemoryFloorMiB }, num(0), nil),
		i("fill_reserve_kib_per_token", "safety", "Memory reserved on every node of a placement for the growth while the conversation fills the context: this x the profile's context. 0 turns the reserve off; 8 covers what was measured; at most 1024. While on, a stored peak above need share + reserve counts in their place.", "KiB", func(c *Config) *int { return &c.Defaults.FillReserveKiBPerToken }, num(0), num(1024)),
		b("placement_uses_reserved", "safety", "Place on the smaller of the latest and the average free memory, and count what is placed or loading on a node at the larger of its reserved figure and what the node measures as used. Off places on the measured free figure.", func(c *Config) *bool { return &c.Defaults.PlacementUsesReserved }),
		i("reserved_drift_warn_mib", "safety", "Flag a node in the node view when its measured use exceeds what is reserved on it by more than this (something else uses memory, or a need is wrong). Never an error.", "MiB", func(c *Config) *int { return &c.Defaults.ReservedDriftWarnMiB }, num(0), nil),
		i("margin_measured_mib", "safety", "Margin kept on each shared-memory node, on top of the watchdog floor, when every need on it is measured or a stored peak. 0 keeps the split skew margin.", "MiB", func(c *Config) *int { return &c.Defaults.MarginMeasuredMiB }, num(0), nil),
		i("margin_estimated_percent", "safety", "Margin kept on each shared-memory node, in percent of its share, when the need is an estimate (0 to 50). 0 keeps the split skew margin.", "percent", func(c *Config) *int { return &c.Defaults.MarginEstimatedPercent }, num(0), num(50)),
		i("margin_estimated_min_mib", "safety", "Least margin margin_estimated_percent keeps on a node.", "MiB", func(c *Config) *int { return &c.Defaults.MarginEstimatedMinMiB }, num(0), nil),
		b("margin_refuses", "safety", "Refuse a placement that does not keep the per-node margin. Off, such a placement starts as a tight fit when weights, context and fill reserve fit with the headroom kept; the margin then only makes Potluck prefer placements that meet it.", func(c *Config) *bool { return &c.Defaults.MarginRefuses }),
		d("free_average_window", "safety", "Window of a node's average free memory, from its heartbeats; placement_uses_reserved places on the smaller of the latest figure and this average.", func(c *Config) *time.Duration { return &c.Defaults.FreeAverageWindow }, num(0)),
		d("worker_silence", "workers", "How long a worker's upload progress or fleet heartbeat may stay quiet before it counts as silent.", func(c *Config) *time.Duration { return &c.Defaults.WorkerSilence }, num(1)),
		d("worker_probe_interval", "workers", "How often a TCP connect probe checks workers; 0 turns it off (leave it off for rpc-server workers).", func(c *Config) *time.Duration { return &c.Defaults.WorkerProbeInterval }, num(0)),
		b("worker_probe_during_inference", "workers", "Let the connect probe run while the instance has a request in flight.", func(c *Config) *bool { return &c.Defaults.WorkerProbeDuringInference }),
		{Key: "membership", Scope: S, Section: "agents", Type: "enum", Enum: []string{MembershipFleet, MembershipAgents},
			Description: "Where the pool's nodes come from: agents (registrations of potluck-agent) or fleet (the legacy fleet feed). Read once at start.",
			ptr:         func(c *Config) any { return &c.Defaults.Membership }},
		b("worker_model_dir", "agents", "Ask agent workers to read model files themselves (model_dir in the worker launch); off sends the weights over the worker connection.", func(c *Config) *bool { return &c.Defaults.WorkerModelDir }),
		s("default_model_source", "agents", "The model source a machine made with Create new zone is given when the dialog names none: share:<host>:/<path> (an NFS export the machine mounts), dir:/<path> (a folder on the machine) or push (the weights are sent over the worker connection). Empty (the default): there is none, and creating a zone without a model source is refused. Write it as the new machines reach it.", func(c *Config) *string { return &c.DefaultModelSource }),
		i("watchdog_floor_mib", "agents", "The agents' memory watchdog floor; a device that shares system memory counts at most the node's available memory minus this.", "MiB", func(c *Config) *int { return &c.Defaults.WatchdogFloorMiB }, num(0), nil),
		i("host_overhead_mib", "agents", "What the host process of a load hosted on a node takes there beyond llama.cpp's projection of its buffers and the node's device runtime (heap, threads, HTTP server, slots): added to that node's reservation and taken off its split weight. Always charged.", "MiB", func(c *Config) *int { return &c.Defaults.HostOverheadMiB }, num(0), num(16384)),
		b("host_overhead_setting_only", "agents", "Plan every host on a node with host_overhead_mib, ignoring the host overhead measured per node and model shape (the measurements are kept). Off: the first hosted load of a shape on a node plans with host_overhead_mib, later ones with what that load measured.", func(c *Config) *bool { return &c.Defaults.HostOverheadSettingOnly }),
		b("device_overhead_setting_only", "capacity", "Plan every estimated need with device_overhead_mib per device, ignoring the per-device overhead measured per model shape, node and device count (the measurements are kept). Off: a shape planned on an estimate uses the figure its own load measured on that node and device count, where there is one.", func(c *Config) *bool { return &c.Defaults.DeviceOverheadSettingOnly }),
		b("auto_host", "agents", "Host a load of a profile that does not say host on one of the nodes it is placed on, instead of the scheduler's machine: a node whose agent offers host_launch and keeps room for host_overhead_mib besides its share (the one with the most room). This applies to automatic placements and to profiles forced to two nodes or more (the host is then one of the forced nodes, listed first for that load). When none can, the scheduler's machine hosts and the load's history says why. host: server opts a profile out, host: node opts one in whatever this says (with force_nodes: the first forced node, no choice). A profile forced to one node is not chosen for. Off: the scheduler's machine hosts every such profile.", func(c *Config) *bool { return &c.Defaults.AutoHost }),
		i("host_lazy_resident_mib", "agents", "What a host process is charged for an input-layer tensor that llama.cpp reads on demand from the mapped model file instead of loading it (a per-layer token table over 4 GiB): the part that stays resident, on a host with its own system RAM beside a discrete device. A host on a shared-memory node is charged the tensor in full until its resident peak there is measured. Not used with host_no_mmap, or when the profile turns lazy reading or mapping off (-lzm off, -lm none): the tensor is then charged in full.", "MiB", func(c *Config) *int { return &c.Defaults.HostLazyResidentMiB }, num(0), num(16384)),
		b("host_device_first", "agents", "Name the host's own device first in a split load's --device list, the order before release 0.1.13. Off (the default): the host's device is named last, after the RPC workers, so llama.cpp puts the output layer on the host and each token's logits (n_vocab x 4 bytes) stay there instead of crossing the network from the last worker; the host then holds the output weights and the logits buffer besides its share. A profile can ask for the old order alone (host_device_first on the profile). A host on a node gets the new order only from an agent that advertises host_device_last.", func(c *Config) *bool { return &c.Defaults.HostDeviceFirst }),
		b("host_no_mmap", "agents", "Start a host on a node with --no-mmap, so its weights count in the node's available memory and the watchdog sees them. Off until measured on hardware.", func(c *Config) *bool { return &c.Defaults.HostNoMmap }),
		d("worker_start_timeout", "agents", "How long the worker launches of a load may stay starting before the load fails with worker_start_timeout.", func(c *Config) *time.Duration { return &c.Defaults.WorkerStartTimeout }, num(1)),
		i("child_log_keep", "retention", "Most child log files kept in the child log directory; the oldest are deleted.", "files", func(c *Config) *int { return &c.ChildLogKeep }, num(1), nil),
		i("history_max_file_mib", "retention", "Size at which an event history file is rotated.", "MiB", func(c *Config) *int { return &c.HistoryMaxFileMiB }, num(1), nil),
		i("history_keep_files", "retention", "Most event history files kept; the oldest are deleted.", "files", func(c *Config) *int { return &c.HistoryKeepFiles }, num(1), nil),
		i("history_memory_events", "retention", "Newest events held in memory for history queries.", "events", func(c *Config) *int { return &c.HistoryMemoryEvents }, num(1), num(MaxHistoryMemoryEvents)),
		i("usage_request_days", "retention", "Days the request log (usage.db in the data directory) keeps each request.", "days", func(c *Config) *int { return &c.UsageRequestDays }, num(1), num(MaxUsageDays)),
		i("usage_hourly_days", "retention", "Days the request log keeps its hourly totals; daily totals are kept for ever.", "days", func(c *Config) *int { return &c.UsageHourlyDays }, num(1), num(MaxUsageDays)),
		i("audit_retention_days", "retention", "Audit entries older than this many days may be pruned by an operator; the application itself never deletes entries (0 keeps everything and is the default).", "days", func(c *Config) *int { return &c.AuditRetentionDays }, num(0), nil),
		b("logs_enabled", "logs", "Central logging (CR-10). Off: no logs object is handed out and the log routes answer 404. It is also off while Potluck has no log store address (LLM_SCHEDULER_LOGS_STORE_URL) and logs_push_url is empty.", func(c *Config) *bool { return &c.Logs.Enabled }),
		i("logs_retention_days", "logs", "How long the log store keeps lines. Passed to the store when it starts.", "days", func(c *Config) *int { return &c.Logs.RetentionDays }, num(1), num(MaxLogsRetentionDays)),
		i("logs_max_disk_gib", "logs", "Most disk space the log store uses; the oldest lines go first. Passed to the store when it starts.", "GiB", func(c *Config) *int { return &c.Logs.MaxDiskGiB }, num(1), num(MaxLogsMaxDiskGiB)),
		s("logs_push_url", "logs", "Empty: senders push logs to Potluck's own route. Set (http:// or https://): senders are told this address instead.", func(c *Config) *string { return &c.Logs.PushURL }),
		b("logs_client_intake", "logs", "Let clients push log lines to POST /api/logs. Off: that route and GET /api/logs/config answer 404.", func(c *Config) *bool { return &c.Logs.ClientIntake }),
		i("ws_max_clients", "api", "Most concurrent live (WebSocket) clients.", "clients", func(c *Config) *int { return &c.WSMaxClients }, num(1), num(MaxWSMaxClients)),
		b("requests_live_timings", "api", "Ask llama-server for timings on every streamed event (\"timings_per_token\": true) for /v1 chat and completion streams that do not set it themselves, so a running request shows tokens in and the prefill rate live. Benchmark requests are left as sent. Adds a \"timings\" key to each event the client receives.", func(c *Config) *bool { return &c.RequestsLiveTimings }),
		i("loop_step_warn_ms", "health", "A step of the scheduler's core loop that takes longer than this is recorded (loopSlowStep, at most once a minute) and turns the Scheduler row of the health summary amber. Requests and status reads wait while a step runs.", "ms", func(c *Config) *int { return &c.LoopStepWarnMs }, num(10), num(MaxLoopStepWarnMs)),
		s("default_user_name", "api", "The default user: the name that signs, in the audit log and the request log, what is done without an access key and without a name of the client's own (the web UI, curl, scripts). There is no login; everyone using the site is this user. 1 to 40 characters, no control characters.", func(c *Config) *string { return &c.DefaultUserName }),
		i("models_disk_budget_gb", "health", "What the models folder may hold. 0 (the default): the health summary judges the real free space of the disks only. Set: it also judges the model files against this budget (amber at 90 %, red when over).", "GB", func(c *Config) *int { return &c.ModelsDiskBudgetGB }, num(0), nil),
		i("model_trash_days", "retention", "How long a deleted model file is kept in the trash (inside the models folder, restorable) before it may be removed for good. A file is cleared at the later of two dates: the one it was given when it was deleted, and its deletion time plus this many days. Raising it keeps every file in the trash longer, those already there too; lowering it applies only to files deleted from then on, so no file is cleared sooner than the date it was given. Files are cleared only while model_trash_purge is on.", "days", func(c *Config) *int { return &c.ModelTrashDays }, num(1), num(MaxModelTrashDays)),
		b("model_trash_purge", "retention", "Clear the models trash on its own: at start and once an hour, a file whose clearing date (model_trash_days) has passed is erased for good, a few at a time, each with a history event and an audit entry signed potluck. It cannot be undone. Off (the default): only \"Remove for good\" erases a file, and the trash only grows. Nothing is cleared while the models folder is read-only.", func(c *Config) *bool { return &c.ModelTrashPurge }),
		b("bench_enabled", "bench", "Turn the benchmark feature on or off.", func(c *Config) *bool { return &c.Bench.EnabledSetting }),
		f("bench_regress_load_pct", "bench", "A load this much slower than the baseline run's is flagged as a regression.", func(c *Config) *float64 { return &c.Bench.RegressLoadPct }, num(0.001), num(1000)),
		f("bench_regress_decode_pct", "bench", "Decode tokens per second this much lower than the baseline's is flagged as a regression.", func(c *Config) *float64 { return &c.Bench.RegressDecodePct }, num(0.001), num(100)),
		i("bench_max_run_minutes", "bench", "A benchmark run that takes longer than this is stopped and marked failed. Default 720 (12 hours): a Full pass takes 6 to 7 hours. A stored value is kept.", "minutes", func(c *Config) *int { return &c.Bench.MaxRunMinutes }, num(1), num(10080)),
		i("bench_retention_days", "bench", "Off by default (0): nothing is removed. When set, a finished, unpinned benchmark run older than this many days is trimmed: its requests and transcripts are removed, the run, its steps and its measurements stay, and the trim is logged. Checked every hour. Preview with GET /api/bench/removals/preview?days=N.", "days", func(c *Config) *int { return &c.Bench.RetentionDays }, num(0), num(MaxBenchRetentionDays)),
		{Key: "bench_not_startable", Scope: S, Section: "bench", Type: "list", Description: "Benchmark and group ids that may not be started (from the page, the API or a schedule). A run of one, or of a group that holds one at any depth, is refused whole before anything starts, and the Benchmarks pages show \"Not startable here\" instead of Run. Empty by default.", ptr: func(c *Config) any { return &c.Bench.NotStartable }},

		{Key: "enabled", Scope: R, Section: "recovery", Type: "bool", Description: "Send recovery requests for hung workers; off means nothing is ever sent." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.Enabled }},
		{Key: "actions", Scope: R, Section: "recovery", Type: "list", Enum: RecoveryActions, Description: "Recovery actions in escalation order; each may appear once, in the order restart_rpc_server, restart_docker, reboot." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.Actions }},
		{Key: "min_interval", Scope: R, Section: "recovery", Type: "duration", Unit: "seconds", Min: num(60), Description: "Least time between two recovery requests for one node." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.MinInterval }},
		{Key: "step_wait", Scope: R, Section: "recovery", Type: "duration", Unit: "seconds", Min: num(1), Description: "How long a recovery step gets to take effect before the next one is sent." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.StepWait }},
		{Key: "request_ttl", Scope: R, Section: "recovery", Type: "duration", Unit: "seconds", Min: num(1), Max: num(60), Description: "How long a recovery request stays valid at the node." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.RequestTTL }},
		{Key: "http_timeout", Scope: R, Section: "recovery", Type: "duration", Unit: "seconds", Min: num(1), Description: "Timeout of the request that hands a recovery request to the fleet manager." + notWithAgents, ptr: func(c *Config) any { return &c.Recovery.HTTPTimeout }},

		{Key: "url", Scope: F, Section: "fleet", Type: "string", Description: "Base URL of the legacy fleet feed; empty means only the local node is used. Read once when the fleet client starts." + notWithAgents, ptr: func(c *Config) any { return &c.Fleet.URL }},
		{Key: "local_node", Scope: F, Section: "fleet", Type: "string", Description: "The fleet name of the host the scheduler runs on. Read once when the fleet client starts. With membership agents it is used only while the local_node setting is empty.", ptr: func(c *Config) any { return &c.Fleet.LocalNode }},
		{Key: "stale_after", Scope: F, Section: "fleet", Type: "duration", Unit: "seconds", Min: num(1), Description: "Age of the fleet view beyond which remote nodes are not used." + notWithAgents, ptr: func(c *Config) any { return &c.Fleet.StaleAfter }},
	}
	// Restart-required: read once at startup by long-lived components.
	restart := map[string]string{"server_bin": S, "fit_params_bin": S, "child_log_keep": S, "history_max_file_mib": S, "history_keep_files": S,
		"history_memory_events": S, "usage_request_days": S, "usage_hourly_days": S, "ws_max_clients": S, "bench_enabled": S, "bench_regress_load_pct": S, "bench_regress_decode_pct": S,
		"url": F, "local_node": F, "membership": S}
	base := newBase(Bootstrap{})
	for n := range fs {
		if sc, ok := restart[fs[n].Key]; ok && sc == fs[n].Scope {
			fs[n].RestartRequired = true
		}
		fs[n].Default = normalizeValue(derefPtr(fs[n].ptr(base)))
	}
	return fs
}

func derefPtr(p any) any {
	switch v := p.(type) {
	case *time.Duration:
		return *v
	case *int:
		return *v
	case *float64:
		return *v
	case *bool:
		return *v
	case *string:
		return *v
	case *[]string:
		out := make([]any, len(*v))
		for i, s := range *v {
			out[i] = s
		}
		return out
	}
	return nil
}

// normalizeValue gives the JSON form of a typed value (durations become strings).
func normalizeValue(v any) any {
	switch x := v.(type) {
	case time.Duration:
		return x.String()
	case int:
		return float64(x)
	}
	return v
}

// SettingFields returns the fields of a scope (settings, recovery or fleet).
func SettingFields(scope string) []Field {
	var out []Field
	for _, f := range settingFields {
		if f.Scope == scope {
			out = append(out, f)
		}
	}
	return out
}

func findField(scope, key string) (*Field, bool) {
	for i := range settingFields {
		if settingFields[i].Scope == scope && settingFields[i].Key == key {
			return &settingFields[i], true
		}
	}
	return nil, false
}

// SettingValue is the current value of a field of c in JSON form.
func SettingValue(c *Config, scope, key string) any {
	f, ok := findField(scope, key)
	if !ok {
		return nil
	}
	return normalizeValue(derefPtr(f.ptr(c)))
}

// CoerceSetting checks that v (a decoded JSON value) fits the field's type and returns its stored JSON form.
func CoerceSetting(scope, key string, v any) (any, error) {
	f, ok := findField(scope, key)
	if !ok {
		return nil, fmt.Errorf("unknown %s setting %q", scope, key)
	}
	switch f.Type {
	case "duration":
		d, err := ParseDurationValue(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", key, err)
		}
		return d.String(), nil
	case "int":
		x, ok := v.(float64)
		if !ok || x != math.Trunc(x) || math.Abs(x) > 1e12 {
			return nil, fmt.Errorf("%s: must be a whole number", key)
		}
		return x, nil
	case "float":
		x, ok := v.(float64)
		if !ok {
			return nil, fmt.Errorf("%s: must be a number", key)
		}
		return x, nil
	case "bool":
		x, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("%s: must be true or false", key)
		}
		return x, nil
	case "string", "enum":
		x, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s: must be a string", key)
		}
		return strings.TrimSpace(x), nil
	case "list":
		raw, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: must be a list of strings", key)
		}
		out := make([]any, len(raw))
		for i, e := range raw {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("%s: entry %d must be a string", key, i)
			}
			out[i] = strings.TrimSpace(s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%s: unsupported type %s", key, f.Type)
}

func applyValue(f *Field, c *Config, v any) {
	switch p := f.ptr(c).(type) {
	case *time.Duration:
		d, _ := ParseDurationValue(v)
		*p = d
	case *int:
		*p = int(v.(float64))
	case *float64:
		*p = v.(float64)
	case *bool:
		*p = v.(bool)
	case *string:
		*p = v.(string)
	case *[]string:
		out := []string{}
		for _, e := range v.([]any) {
			out = append(out, e.(string))
		}
		*p = out
	}
}

// profileFields and tierFields describe the profile and tier documents.
var profileFields = []Field{
	{Key: "kind", Section: "identity", Type: "enum", Enum: []string{string("llama"), string("command")}, Default: "llama", Description: "How the profile is started: llama (a llama-server the scheduler places on nodes) or command (a fixed command on the local node)."},
	{Key: "model", Section: "model", Type: "string", AppliesTo: "llama", Required: true, Description: "Model file name under the models directory."},
	{Key: "ctx", Section: "model", Type: "int", AppliesTo: "llama", Required: true, Min: num(1), Unit: "tokens", Description: "Context size per slot."},
	{Key: "ctx_above_trained", Section: "model", Type: "bool", AppliesTo: "llama", Nullable: true, Description: "Run ctx above the model's trained context. Without it a ctx above the trained context is refused on a write (a stored one is planned and launched at the trained context, since the model server would cap it there anyway). With it the scheduler plans and launches at ctx and tells the server the model's context is ctx (--override-kv <arch>.context_length); answers past the trained context may be poor."},
	{Key: "parallel", Section: "model", Type: "int", AppliesTo: "llama", Default: 1.0, Min: num(1), Description: "Number of parallel slots."},
	{Key: "kv_quant", Section: "model", Type: "enum", AppliesTo: "llama", Enum: []string{"f16", "q8_0", "q4_0"}, Default: "f16", Description: "Key-value cache precision; q8_0 and q4_0 need flash_attn."},
	{Key: "flash_attn", Section: "model", Type: "bool", AppliesTo: "llama", Default: false, Description: "Turn flash attention on."},
	{Key: "needs_mib", Section: "memory", Type: "int", Default: 0.0, Min: num(0), Unit: "MiB", Description: "Measured memory need; 0 means estimate from the model file (required for kind command)."},
	{Key: "allow_tiers", Section: "placement", Type: "list", AppliesTo: "llama", Description: "Tier priorities this profile may use; empty means all."},
	{Key: "force_nodes", Section: "placement", Type: "list", AppliesTo: "llama", Description: "Node ids or hostnames, in device order, to use instead of automatic placement."},
	{Key: "host", Section: "placement", Type: "enum", AppliesTo: "llama", Enum: []string{"server", "node"}, Default: "server", Description: "Where the llama-server host process runs: server (the scheduler's machine) or node (started on a node by its agent; needs membership agents and an agent that offers host_launch). With force_nodes, node means the first forced node, and the load fails when it cannot host. Without force_nodes, node means one of the nodes the load is placed on, chosen at load time; when none can host, the scheduler's machine hosts. Not said: the setting auto_host decides (off: server; on: one of the placed nodes, or of the forced nodes when two or more are forced)."},
	{Key: "host_device_first", Section: "placement", Type: "bool", AppliesTo: "llama", Nullable: true, Description: "Name the host's own device first in this profile's split loads (--device and --tensor-split), the order before release 0.1.13, whatever the setting host_device_first says. Empty: the setting decides (default: the host's device last, so the output layer and the logits stay on the host)."},
	{Key: "max_nodes", Section: "placement", Type: "int", AppliesTo: "llama", Nullable: true, Min: num(1), Unit: "nodes", Description: "The most nodes one load of this profile may use, every node of the placement counted: the node that hosts the llama-server (when a node hosts it) and every RPC worker. The scheduler's machine hosting a load is not a node and is not counted. A placement over it is never chosen; when no placement fits within it the request waits or is refused, and the reason names max_nodes. Empty: no cap of its own (the setting max_pool alone). Not below the number of force_nodes."},
	{Key: "tensor_split", Section: "placement", Type: "list", AppliesTo: "llama", Description: "Explicit split weights, one per forced node."},
	{Key: "extra_args", Section: "model", Type: "list", AppliesTo: "llama", Description: "Extra llama-server arguments appended last; flags the scheduler manages are refused."},
	{Key: "cmd", Section: "command", Type: "string", AppliesTo: "command", Required: true, Description: "Command line containing ${PORT}."},
	{Key: "check_endpoint", Section: "command", Type: "string", AppliesTo: "command", Description: "Readiness path polled on the command's port."},
	{Key: "aliases", Section: "identity", Type: "list", Description: "Other names that resolve to this profile."},
	{Key: "description", Section: "identity", Type: "string", Description: "Free text for people: what this profile is for. One line, at most 500 characters; it changes nothing in scheduling."},
	{Key: "generated", Section: "identity", Type: "bool", Nullable: true, Description: "Marks a profile that a tool generated (a benchmark matrix, a sweep) rather than a person wrote. Lists of models keep such profiles out of the way. Empty means not said: the id decides (bench-*, b-* and m-* count as generated)."},
	{Key: "stage", Section: "identity", Type: "enum", Enum: []string{"test", "production"}, Nullable: true, Description: "Whether the profile is a test or a production profile. Empty means not said: a generated profile or one with force_nodes counts as test, any other as production. It changes nothing in scheduling."},
	{Key: "display_name", Section: "identity", Type: "string", Description: "A name for people, shown in place of the id (a test profile is shown as \"TEST - \" and the name). One line, at most 80 characters; not another profile's id, alias or display name; it changes nothing in scheduling."},
	{Key: "ttl", Section: "timing", Type: "duration", Unit: "seconds", Nullable: true, Min: num(0), Description: "Idle unload time for this profile; empty uses the default, 0 never unloads."},
	{Key: "load_timeout", Section: "timing", Type: "duration", Unit: "seconds", Default: "0s", Min: num(0), Description: "Load timeout for this profile; 0 uses the computed default."},
	{Key: "stall_timeout", Section: "timing", Type: "duration", Unit: "seconds", Nullable: true, Min: num(0), Description: "Longest gap between streamed chunks; empty uses the default, 0 disables the check."},
	{Key: "load_stall_timeout", Section: "timing", Type: "duration", Unit: "seconds", Nullable: true, Min: num(0), Description: "Fail a load with no acknowledged upload progress for this long; empty uses the default, 0 turns it off."},
}

var tierFields = []Field{
	{Key: "match.hostname", Section: "match", Type: "string", Description: "Case-insensitive hostname glob a node must match."},
	{Key: "match.role", Section: "match", Type: "string", Description: "Fleet role a node must have."},
	{Key: "match.source", Section: "match", Type: "string", Description: "Fleet source a node must have."},
	{Key: "match.local", Section: "match", Type: "bool", Nullable: true, Description: "True matches only the local host, false only remote nodes."},
	{Key: "match.platform", Section: "match", Type: "string", Description: "Platform an agent node must have been given at registration, exact (for example linux-amd64-vulkan). Never matches a node from the fleet feed."},
	{Key: "match.device", Section: "match", Type: "string", Description: "Case-insensitive glob one of the device names an agent node reports must match: a GPU model of its registration or a device of its heartbeat. Never matches a node from the fleet feed."},
	{Key: "priority", Section: "tier", Type: "int", Required: true, Min: num(1), Description: "Tier priority; lower is preferred."},
	{Key: "headroom_mib", Section: "tier", Type: "int", Default: 0.0, Min: num(0), Unit: "MiB", Description: "Memory kept free on a node of this tier."},
	{Key: "shared_memory", Section: "tier", Type: "bool", Default: false, Description: "The node's GPU memory is system RAM."},
	{Key: "link_mb_s", Section: "tier", Type: "float", Default: 0.0, Min: num(0), Unit: "MB/s", Description: "Link speed used to size load timeouts."},
	{Key: "settle", Section: "tier", Type: "duration", Unit: "seconds", Default: "0s", Min: num(0), Description: "How long a node is unusable after an instance releases it."},
}

// Schema returns every field: settings, recovery, fleet, profile and tier.
func Schema() []Field {
	out := append([]Field(nil), settingFields...)
	for _, f := range profileFields {
		f.Scope = ScopeProfile
		out = append(out, f)
	}
	for _, f := range tierFields {
		f.Scope = ScopeTier
		out = append(out, f)
	}
	return out
}

// SettingFieldByKey looks up a field of the settings, recovery or fleet scope.
func SettingFieldByKey(scope, key string) (Field, bool) {
	f, ok := findField(scope, key)
	if !ok {
		return Field{}, false
	}
	return *f, true
}
