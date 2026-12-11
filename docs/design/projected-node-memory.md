# Projected per-node memory (design spec)

Status: proposal, not implemented. Branch `feat/projected-shares`, written against main `e6bdc69` (release 0.1.12).

Every claim about the code names its file and function. Statements marked "(not verified)" are inferences I could not check in this repository or without a live system.

## 0. Summary

Today a split model's figure on each node is "the whole need x the node's split fraction" until a real load on the same node set and split has measured it. llama.cpp's `--tensor-split` counts layers *as run*. A model whose stored layers run more than once (`inkling2_loop`: 24 stored, 48 run) does not put its memory where the fraction says. The fix asks llama.cpp. Before the first load of a placement that has no per-node figures of its own, Potluck runs `llama-fit-params` with the host's real arguments plus `--fit off --fit-print on`. The output is one line per device: model, context and compute MiB. That projection becomes a new per-node basis, `projected`. It ranks below every figure measured by a real load and above the fraction estimate. Potluck still picks the nodes and the split, and keeps every safety rule. When the tool is missing, off, failing or implausible, the code goes back to today's estimate and the plan says so.

The v1 scope I recommend (section 5): agents membership only, host on the scheduler's machine only, only placements with a fixed split, opt-in setting. Nothing in the agent, the agent contract or the programs release has to change. It ships as a scheduler image whose base image also carries `llama-fit-params` from the same llama commit.

## 1. The current model, precisely

### 1.1 Where a per-node figure comes from the split fraction

The fraction is `instance.SplitFractions` (`internal/instance/timeout.go`): the node's `--tensor-split` weight over the sum. The weights come from `splitWeights` (`internal/instance/command.go`): the placement's split, else the profile's `tensor_split`, else the steady split weights (`PlacedNode.SplitMiB`), else the node budgets. A single node gets `[1]`.

| # | File, function | What it computes | What it feeds | Fraction or stored? | Change? |
|---|---|---|---|---|---|
| 1 | `scheduler/reserve.go` `reservedShares` | `share = ceil(need x frac) + deviceCostOn` when no learned per-node figure exists; `Weights = min(ceil(fileMiB x frac), share)`, `Context = share - Weights`; split skew margin `ceil(need x frac x (1+skew)) + dev - share` | `memoryRows` (plan memory section, `reserveGate`, `gateNeverFits`, `shortEvenFreed`, `shortNodes` and the `gatedPlace` retries, `tightRows`), `reservedOn` (node view `nodeReservation`, `unmeasuredReserve` -> `reservedBudget`/`liveBudget` of other loads, `heldOn` -> `emptyFree`), `reservedShortfalls`, `expectShares` (new rules), `recordBaseFree` (`in.planned`, the peak-cycle report) | fraction; uses `learnedShares` when present | **Yes**: the central change |
| 2 | `scheduler/memfit.go` `sharedShortfalls` (legacy branch, all reservation settings off) | `ceil(need x frac x (1+skew)) + dev` on every shared-memory node | `forcedFitCheckOn` -> `forcedFitCheck` (fleet pre-flight `fitAndLaunch`, `agentForcedGate`), `forcedRefusalBeforeEvict`, `forcedNeverFits` | fraction; `learnedShares` when present | **Yes** |
| 3 | `scheduler/forcedfit.go` `expectShares` (legacy branch) | `ceil(need x frac (x (1+skew) on shared nodes)) + dev + hostOverhead` | `launchExpect` (`tight.go`) -> `expect_mib` and `min_mem_available_mib` of every worker launch and the host launch (`agents.go` `launchWorkers`), `agentForcedFitOn`, `heldOn` (legacy), `reloadPlan` | fraction; `learnedShares` when present | **Yes** |
| 4 | `placer/placer.go` `sharesFit` (via `fitsSet`, `FitsNodes`; `CheckCapacity` adds the margins up) | each candidate set: `need x weight/sum` (+skew or configured margin, + per-device cost, + fill reserve) against the node's budget | `placer.Place`/`Plan` choice of nodes (automatic placements), `fitAndLaunch` re-check | fraction of *budgets* (the split an automatic placement gets) | **No in v1** (see 5.4). Forced requests skip it (`FitsNodes`, `chooseForced`) |
| 5 | `scheduler/deviceoverhead.go` `deviceReadings` | per-device overhead reading `D = baseFree - avgFree - frac x estimatorNeed - compute` | stored per-device overheads (`needs_device_overhead`), then `deviceCostOn` of every later estimate | fraction | **Yes** when a projection exists: otherwise a looped model's reading is biased (inflated on the node that holds more than its fraction, deflated, down to the log floor, on the other) |
| 6 | `scheduler/loadprogress.go` `initLoadProgress` | `workerEst = file x frac` per worker; `remoteBytes = file x sum(remote fracs)` | load progress lines, stall rule | fraction | Optional (display and stall bound); total unchanged when every node is remote |
| 7 | `instance/timeout.go` `RemoteShares`, `LoadTimeoutFor` | `file x frac / link` per remote node | load timeout | fraction | Optional. With equal links the sum does not change |
| 8 | `scheduler/reloadcache.go` `reloadPlan` | `FileMiB = file x frac` (what a reload reads); `ModelMiB = expectShares` | cache prediction | fraction + `expectShares` | `ModelMiB` changes through #3/#1; `FileMiB` optional |
| 9 | `scheduler/zonefacts.go` `memberRoles`, `scheduler/hostnode.go` `leaseNodesOf` | displayed `share` = layer fraction | status, request log | fraction | No: it is the layer share and is correct as such |
| 10 | `scheduler/hostnode.go` `hostSpec` | the host launch's `tensor_split` (fractions) | the real launch | the split itself | No |

### 1.2 Places that already use stored per-node figures

| File, function | Figure | Matched by |
|---|---|---|
| `memfit.go` `learnedShares` (via `planLearnedAt`, `learnedNeed.shareFor`) | per-node MiB from the load log of a ready load (`learnNeed`, `loadByNode`), scaled up to the need when they sum lower | same node IDs, each fraction within `fractionTolerance` (0.01), same device count, `trusted` (this run, or restored and `buildsAgree`) |
| `reserve.go` `peakFor` | per-node `PeakMiB` of the latest normal cycle (`endPeakCycle`) | the same `shareFor` match; reserve on |
| `reserve.go` `peakNeed` | sum of peaks less fill reserve | per device count; no fraction |
| `hostnode.go` `hostOverhead` -> `hostoverhead.go` `hostOverheadOf` | host overhead per shape, node and device count | not fraction-based |
| `deviceoverhead.go` `deviceOverheadOf` | per-device overhead per shape, node and device count | the reading is fraction-based (#5) |

So a looped model is right once it has loaded on a node set and split. It can never get there: the first load is refused on the fraction estimate. This is the reported failure. The gate refuses on free nodes, which gives the text "does not fit the nodes it is forced onto by the memory reservation rule" (`neverfits.go` `gateNeverFits`).

### 1.3 What the refusal actually compares

The displayed "weights 11,410 MiB" is `min(ceil(13000 x 43/49), share)` in `reservedShares`, a display split. The comparison itself is `Total = ceil(need x 43/49) + dev + host + fill (+ margin)`, where `need` is the whole-model need (weights + KV + ...). Both the weights and the context term follow the fraction. Fixing only the "weights" figure would therefore not be enough. The projection has to replace the per-node share as a whole.

## 2. The projection

### 2.1 What is run

The argument list has to be the host's real argument list for that placement, so it is derived from the same code that builds it:

- Refactor `instance.BuildArgs` (`internal/instance/command.go`) into a shared core `llamaArgs(p, pl, o) (argv, devices []string, err)`. The core produces the model, `--n-gpu-layers 999`, `--fit off`, `--ctx-size`, `--parallel`, `profileHead`, `--rpc`, `--device`, `--tensor-split` and `profileTail`. `BuildArgs` adds `ServerBin`, `--host` and `--port` around it, as today, so its output is byte-for-byte unchanged (pinned by the existing `command_test.go`).
- `instance.ProjectArgs(p, pl, o, bin)` returns `[bin] + llamaArgs(...)` with the flags that only the server knows taken out (`--jinja`, `--cache-ram`, `--ctx-checkpoints`, `-lv`, and from the profile's extra args every flag in a server-only list kept in `internal/llamaflags`), plus `--fit-print on`. It also returns the device list it used.
- The environment is the host child's: `instance.ChildEnvOverrides(p, pl)` (`CUDA_VISIBLE_DEVICES=""` when no local node) plus `rpcFileLoadEnv` (`scheduler/agents.go`).

Why the strip list: llama.cpp's common argument parser rejects options that are not registered for the running tool (not verified for `llama-fit-params` at the served build). An unknown flag must not be dropped silently, because it might change memory (a batch size, for example). The list is closed. If a profile carries an extra argument the tool rejects, the projection fails with the tool's message and the plan names it. It is never guessed around. A property test (section 9) checks that every flag of `BuildArgs` that is not on the strip list appears in `ProjectArgs` in the same order with the same value.

`--fit off` is already in `BuildArgs`. `--fit-print on` is added once. `--fit on` is never used (owner finding: it ignores other loads and chose a split through the looped block that runs about 20 times slower).

### 2.2 Where it runs

| Host of the load | Where the tool runs | v1? |
|---|---|---|
| Scheduler's machine (`host:` empty; `hostOf` returns "") | In the scheduler container, beside `server_bin`, with the same environment. Remote nodes are RPC devices, the local node (if placed) is `local_device` | **Yes** |
| A node (`host: node`, `hostnode.go`) | The host's device 0 is that node's own GPU (`Vulkan0`; the agent builds the argv in `agent/launch/manager.go` `Start`). The tool must run on that node, which needs an agent capability (a new launch role) and the tool in the platform folders: an agent release | **No**: estimate as today. See 11.3 |
| Fleet membership (legacy, `fleet/`) | Would fit the pre-flight phase (`lifecycle.go` `preflightDone`) | **No**: legacy until phase 7 |

### 2.3 What must be up

The workers are devices, so an `rpc-server` must be listening on every remote node of the placement. Nothing is loaded on them. `rpc-server` serves one client at a time (agent contract 6.2, "Probing a worker"), and an agent runs one launch at a time (409 `busy`). A projection therefore needs every node of the placement to be **free**: not held, not claimed, not settling, no launch.

In agents membership the workers exist only as worker launches. A projection does its own short worker launches (section 5.2, "projection pass"): a `WorkerLaunchSpec` with `ExpectMiB` 0 (agent contract: "without it the agent makes no such check") and `MinMemAvailableMiB` = the node's watchdog floor, with label `projection: <model file>`. It waits for ready (bounded by `worker_start_timeout`, `pool/workers.go`), runs the tool, and stops the launches (`WorkerLauncher.Stop`).

### 2.4 Time and timeouts

- Tool: "a few seconds" (owner's measurement), metadata only. Hard timeout 60 s (a constant, `projectToolTimeout`). On timeout the process is killed and the run fails.
- Worker launches: the existing `worker_start_timeout`.
- The whole pass is one background job, never inside a step (`memfit.go`: "Nothing here blocks"). The core emits an effect and takes the outcome as an event, as with `effLaunchWorkers`/`evWorkersLaunched`.
- Expected cost of a pass: worker start on k nodes (seconds, not verified on consoles), tool run (seconds), stop. Each key pays it once (cached, section 3).

### 2.5 Output, parsing and validation (`internal/fitparams`, new package)

Stdout only; stderr is kept (first 4 KiB) for the failure message. One run is valid only if every rule below holds. Any failure rejects the whole run; no partial use.

1. Exit status 0 and finished within the timeout.
2. Every non-empty stdout line has exactly four fields: `<name> <int> <int> <int>`, each int in `0..1<<20`. Any other line counts as garbage and fails the run.
3. Exactly one line whose name is `Host`, and it is last (not verified that it is always last. If not, accept it anywhere but exactly once).
4. The device lines match the `--device` list `ProjectArgs` returned: same count and the same names in the same order. A name of the form `RPC0[addr]` is compared on its part before `[`.
5. Plausibility against the file, not against Potluck's estimate (the estimate is the thing known to be wrong): `| sum(model over devices and Host) - fileMiB | <= max(2% of fileMiB, 128 MiB)`. Weights are stored once whatever the loop count, and the owner's run sums `2684 + 10000 + 303 = 12987` against 13,000. Not verified for other architectures. The tolerance is the owner's to choose (open question 8).
6. Context and compute are not checked against the estimate. A disagreement above 2x is logged and recorded in history, but the run is used.

Device -> node mapping: device line `i` is `--device` entry `i`, and `ProjectArgs` built entry `i` from placement node `i`. `RPC<j>` is the j-th remote node, `local_device` is the local node, as `BuildArgs` names them. The `Host` line is the scheduler machine's CPU memory. In v1 it is shown and stored but never reserved on a node: nothing is placed on the scheduler's machine (`hostmem.go` comment).

## 3. Data model

### 3.1 What is stored

One row per projection (`needstore`, new table `needs_projection`, under its own migrations ledger `needs_projection_migrations`, as `needs_device_overhead` does, so older builds never look at it):

| Column | Content |
|---|---|
| `key` (PK) | sha256 of the canonical key JSON below |
| `shape` | `needKey.shape()` of the profile (`scheduler/needs.go`) |
| `devices` | device count |
| `doc` | JSON: `schema`, `key` (as below, readable), `profile` that ran it, `argv` (as run, model path relative), `env`, `devices: [{name, node, model_mib, context_mib, compute_mib}]`, `host: {model_mib, context_mib, compute_mib}`, `llama_build`, `release`, `model_bytes`, `measured_at`, `tool_ms` |
| `measured_at`, `llama_build`, `model_bytes` | as columns, for listing and dropping |

### 3.2 Key

Anything that changes the answer belongs in the key. The most robust key is the input itself, so the key is:

- `shape` (kind, model, ctx, parallel, KV type, flash attention, extra args less `--cache-ram`/`--ctx-checkpoints`, host: as `needstore.ShapeKeyHost`);
- the node IDs in device order (not their RPC addresses; a node that changes address keeps its projection);
- the split weights exactly as passed to `--tensor-split` (integers from `splitWeights`), not fractions;
- the full `ProjectArgs` argv with the model path relative to `models_dir`, the RPC list replaced by node IDs and the binary name removed. This picks up `local_device`, `host_no_mmap`-type flags and any future flag without a code change;
- the env overrides (`CUDA_VISIBLE_DEVICES`, `LLAMA_RPC_FILE_LOAD`);
- `llama_build` of the tool (equal to the host's and the served release's, see trust) and `model_bytes`.

Not in the key: port, host address, API key, `--cache-ram`, `--ctx-checkpoints`, `-lv`. None of them changes device memory. Free memory is not in the key either: with `--fit off` the figures do not depend on it (not verified; owner's runs suggest it).

### 3.3 Trust and invalidation

- Used only when `buildsAgree(row.llama_build)` (`needcount.go`). A projection of another build is **ignored**: it neither raises nor lowers. Unlike a learned need it carries no safety information about the current build.
- Dropped with the shape: `dropLearned`, `forgetNeed`, `forgetShape` (`needs.go`, `needcount.go`) also delete the shape's projections; `checkModelBytes` drops rows of another `model_bytes`.
- A changed profile (ctx, KV, args) has another shape, so other keys. Old rows are kept like old learned rows and listed in `GET /api/needs`.
- A failed run is remembered **in memory only** per key with its reason: no retry for that key until the llama build, the model file or the config changes, or an operator forgets the shape. Otherwise a broken tool would re-run on every plan.

### 3.4 Basis name and ranking

Basis name: **`projected`** (`BasisProjected` beside `BasisMeasured`, `BasisPeak`, `BasisEstimated` in `reserve.go`). For one node of a placement, highest first:

| Rank | Source | Rule |
|---|---|---|
| 1 | Stored peak, same node set and split (`peakFor`) | only raises, as today |
| 2 | Learned per-node, same node set and split, trusted (`learnedShares`) | replaces; scaled up to the need, as today |
| 3 | **Projected**, same key, trusted build | replaces the fraction share; never below a measured total (3.5) |
| 4 | Estimated: need x fraction | today |

Shape peaks without per-node figures (`peakNeed`, "raised") keep raising the *total* as today. When `raised` is set, projected shares are scaled up to it in the same way as below.

### 3.5 Projected share of one node

```
P_i      = model_i + context_i + compute_i        (device line i)
runtime_i = projection residual of node i, if measured (3.6); else device_overhead_mib
share_i  = P_i + runtime_i + hostOverhead(p, pl, node_i)   (hostOverhead is 0 in v1: scheduler host)
if the need on k devices is measured (configured needs_mib, learned, restored-trusted, derived, own slope)
   and sum(share) < need:   share_i = ceil(share_i x need / sum(share))   (skew kept, as learnedShares)
```

An estimated need never scales the projection up or down. The projection replaces it per node, in both directions. That is the point: node 1 of the example rises above its fraction and node 2 falls below it.

### 3.6 The per-device runtime term (no double counting)

Today `deviceCostOn` (`deviceoverhead.go`) = per-device overhead + `NeedInfo.DeviceMiB` (the estimator's compute buffer), only for an estimated need. `device_overhead_mib` stands for "the fixed part of the compute buffer, the buffers the estimate leaves out, and the device runtime" (`deviceoverhead.go` header).

With a projection, the compute buffer is in `P_i`, so `DeviceMiB` is **not** added. What is left is the device runtime: the driver's own use, 188 MiB in the owner's run (11,442 real against 11,254 projected). Two sources:

- **Measured residual** (new): on a ready, cold load that had a projection (`coldLoad`, after one `free_average_window`, the same guards as `deviceReadings`): `R_i = baseFree_i - avgFree_i - P_i`, at least `(log figure on node i) - P_i`. Keyed by **(node, llama build)**, keep-the-higher (`needstore.HostOverhead.Add` semantics), table `needs_projection_residual`. Keyed per node, not per shape: the driver's share does not depend on the model (not verified), and that way an ordinary model's load teaches the figure a looped model needs.
- **Until measured:** `device_overhead_mib` (default 128 since the placer rewrite; was 600: every PS5 residual measured 0 MiB, and the worker flash-attention dequant and backend scratch are now charged apart). This over-counts by the fixed compute part, which is the safe side.

The existing per-shape device reading `D` (#5) is not taken from a load that had a projection. That load gives `R` instead, so `D` is never computed from a wrong fraction.

The `Host` line is not added on any node in v1 (scheduler host). For `host: node` later: `hostOverheadOf`'s measured figure is "node use less what the log put on the node's devices", which already contains the host's CPU buffers. The Host line would then be shown, not added.

## 4. Use in the rules

### 4.1 One function decides the per-node figure

New `projectedShares(p, pl, info) ([]projShare, bool)` in `scheduler/projection.go`. It returns the 3.5 figures and the model/context/compute split, or false. It is called in the three places that have the `learned` branch today, right after it:

| Place | Change |
|---|---|
| `reserve.go` `reservedShares` | `case learnedMiB != nil` stays first; then `case proj != nil: share = proj.share; r.Basis = BasisProjected`; then the fraction. `r.Weights = proj.model` (not `file x frac`); `r.Context = share - r.Weights`. The peak rule after it is unchanged (`peaks[i] > share + fill` -> peak) |
| `memfit.go` `sharedShortfalls` legacy branch | after `learned`: `share = proj.share + margin (4.2)`; fit text `projected by llama.cpp (build X, <date>) for this node set and split: model M + context C + compute B + runtime R MiB` |
| `forcedfit.go` `expectShares` legacy branch | after `learned`: `proj.share (+ margin on shared nodes, 4.2) + hostOverhead`; the new-rules branch takes it through `reservedShares` |

Every consumer in 1.1 rows 1 to 3 (gate, plan, forced checks, `expect_mib`, `min_mem_available_mib`, `agentForcedFit`, held/empty figures, reload plan, node view) then follows without its own change. Row 5 changes as in 3.6. Rows 6 to 8 may use `proj.model` instead of `file x frac` (optional task).

### 4.2 Margin on a projected basis (owner decision 1)

| Margin regime (as `reservedShares` switch) | Estimated | Learned/peak | **Projected (recommended)** |
|---|---|---|---|
| dedicated-memory node | none | none | none |
| `margin_measured_mib` > 0 | n/a | `margin_measured_mib` | `margin_measured_mib` |
| only `margin_estimated_percent` > 0 | percent, min | none | percent, min (no measured margin configured, so treat it as estimated) |
| neither set (legacy) | split skew margin | "measured for this node set and split: no margin" | **no skew margin**: the skew is what the projection knows. The rule text says "projected for this node set and split: no split margin" |

Rationale: the weights matched exactly, the context is the full allocation for the full context, and the remaining unknown (driver runtime) is carried by `runtime_i`. The fill reserve, the stored peaks, the headroom, the watchdog floor, `load_memory_floor_mib` and the margins of the table all stay. The alternative, the estimated rules for projected too, is the safer choice. It costs about 10% on an 11 GiB share and may refuse the reported case again (not verified: node budgets unknown here).

### 4.3 Plan output and refusal text

- `planNote` (`reserve.go`) becomes: "weights are the model buffer llama.cpp projects for the device when the basis is projected, else the model file's share by the split fraction; context is the rest of the share (KV cache, compute buffers, device runtime); will_take adds the fill reserve, or is the stored peak when that is higher".
- `PlanMemoryNode` (`types.go`) gains `ProjectedModelMiB`, `ProjectedContextMiB`, `ProjectedComputeMiB`, `RuntimeMiB`, `RuntimeSource` (`measured` | `setting`), all `view:"omitempty"`. `Basis` may be `projected`.
- `PlanMemory` gains `Projection *PlanProjection{State, Reason, MeasuredAt, LlamaBuild, HostLine, ToolMS}`. `State` is one of `used`, `none` (single node, or a scope v1 does not cover), `not_run` (eligible, not run yet; with why: nodes held, tool missing, setting off), `running`, `failed` (with reason), `untrusted` (other build).
- `shortRowText` (`neverfits.go`) and `reservedShortfalls` name the basis: "(projected by llama.cpp build X on <date>)" or "(estimated from the split fraction: <projection state and reason>)". So a refusal always says whether the projection was consulted. Example: `node b would take 11850 MiB (weights 10000 + context 1850 + fill reserve 256) + margin ... projected by llama.cpp build 81fc5e87 on 2026-12-01`.

## 5. When it runs

### 5.1 Options

| Option | Cost | Problem |
|---|---|---|
| A. On every plan | a tool run per plan; plans run on every model-list change (`releases.md` build-78) | far too often; nodes must be free |
| B. On demand from `POST /api/plan` | operator latency | plans are read-only today |
| C. **Before the first load of a key with no trusted per-node figures, cached; multi-node only; then reused** | once per key per llama build | needs free nodes (5.3) |
| D. Admin action `POST /api/needs/project {profile}` | operator action | useful addition to C, not a replacement |

**Recommendation: C, plus D as an optional small task.** Plans show a cached projection but never start one.

### 5.2 How the first load's sequence changes (agents membership)

Today (`lifecycle.go` `startInstance`): placer -> `reserveGate` -> `startInstance` -> `agentForcedGate` -> `launchWorkers` (with `expect_mib`) -> `workersLaunched` -> `launch` (host child).

With C, inside the step that plans the entry (`neverfits.go` `gatedPlaceAs`, before `reserveGate`):

1. `wanted := projectionWanted(p, pl)`. It is true when: setting on and in scope (8), agents membership, `hostOf(p, pl) == ""`, `len(pl.Nodes) >= 2`, `p.Kind == llama`, the tool is available with an agreeing build, no trusted `learnedShares` for `pl`, no trusted projection for the key, no failure remembered for the key.
2. If wanted and every node of `pl` is free: start a **projection pass**. Mark the nodes `ns.projecting = jobID` (and `isFree` returns false for them), emit `effProject{job, placement, argv, env, devices}`, and the entry waits. `waitCanHelp` returns true while a pass for the profile runs, so `gateNeverFits` does not refuse.
3. Executor (`Scheduler`, beside `execAgents`): `WorkerLauncher.Launch` with `ExpectMiB` 0 -> run the tool -> `WorkerLauncher.Stop(job)` -> post `evProjected{job, rows | err, took}`.
4. Core: store the row (`needOps`), clear `projecting`, set each node's `releasedAt = now` (so `justReleased`/`unsettledBase` treat it like any other released node), record a history event (`TProjection`, info or warn), `changed = true`. The next step plans again: `reserveGate` now sees the projected rows.
5. If it passes: the normal load. `expect_mib` is now the projected share, so the agent's `would_not_fit` check uses the right figure.

Why a separate pass instead of reusing its workers for the load: the workers of a load are launched with `expect_mib` (CR-9). Before a projection exists, that figure is the fraction estimate, and the agent would refuse the launch on the second node by itself (`would_not_fit`) even if Potluck's gate passed. A pass without `expect_mib` followed by a real launch with the projected `expect_mib` keeps the agent's check intact. The cost is one extra worker start and stop per key. Reusing the pass's workers saves those seconds but runs that load without the agent's check (owner decision 4).

Common case cost: a profile that has loaded once on its node set and split has learned per-node figures, so no pass runs (rank 2 wins). For a new forced profile, one pass per llama build. For an ordinary model the pass changes nothing but the basis label; its figures equal the fraction split within rounding (owner's even-split run: 8277/8105).

### 5.3 Nodes held by other loads

`forcedNeverFits` -> `shortEvenFreed` refuses at once on the estimate when the forced nodes are held. A pass cannot run there: the nodes are busy and `rpc-server` has one client. Recommended for v1: keep the refusal (not less safe than today). The text adds "per-node figures are estimated from the split fraction; no projection has run for this node set and split because the nodes are in use; it runs when they are free". The same holds for an eviction plan: a pass never evicts. Owner decision 2.

### 5.4 Automatic placements

The placer's own share check (#4) stays fraction-based in v1. An automatic placement of a looped model can be passed by the placer and then held by the gate to the projection: more refusals, never fewer checks. The placer cannot call the tool: it searches up to `C(n, max_pool)` sets as a pure function. The split of an automatic placement follows live budgets, so a key would rarely repeat; with stable placement on (`EqualMiB`, steady split weights) it does repeat. Recommended v1 scope: forced placements, and automatic placements only with a steady split (setting value `multi_node`, 8).

## 6. Failure and absence

| Case | Behaviour |
|---|---|
| Setting off (default) | No pass; rules exactly as today; `Projection.State = not_run`, reason "node_memory_projection is off" |
| Tool not found / `--version` fails / build differs from `builds.llama` | Checked once at start like `hostBuildCheck` (`cmd/llm-scheduler/agents.go`), shown in `/api/system`; no pass; plan reason names it |
| Worker launch of the pass fails | Pass fails with the agent's reason; no quarantine (`would_not_fit` cannot occur: no `expect_mib`); `agent_unreachable` handled as today by the pool's own reporting (not verified that `Launch` does more than report); estimate used |
| Non-zero exit, timeout, garbage, wrong device count or names, implausible model sum | Pass fails with the reason and the first 4 KiB of stderr in history; remembered per key (3.3); estimate used |
| Projection disagrees wildly with the estimate | Not a failure by itself (the estimate is the suspect). Only the file-size check (2.5 rule 5) rejects; a >2x context or compute disagreement is logged |
| Store write fails | Kept for this run only (as `applyNeedOps`) |
| Projection of another llama build after an upgrade | Ignored; a new pass runs before the next first load |

Invariant: every path that does not end with a valid, trusted projection uses exactly today's code path (`reservedShares` fraction branch and so on). A test asserts that with the setting off, or the tool absent, every existing scheduler test passes unchanged.

## 7. Release and compatibility

- **Same commit.** The tool must be built from `builds.llama`. The start-up check runs `<fit_params_bin> --version` through `release.HostBuild` and compares with `release.SameCommit`. On a mismatch the tool is unavailable; the host keeps working.
- **Scheduler base image.** `deploy/rpc-build.Dockerfile`: build `--target llama-server llama-fit-params` and `COPY .../bin/llama-fit-params /usr/local/bin/llama-fit-params`. `LLAMA_BUILD_EXAMPLES=OFF` is set; `tools/` targets build with `LLAMA_BUILD_TOOLS` (default on in a top-level build; not verified at this commit). Note: the Dockerfile pins `a01665d3...`, but release 0.1.12 serves `81fc5e87...` (`docs/releases.md`). The 0.1.12 base image must therefore be built elsewhere (not verified), and that recipe is the one to change. `deploy/Dockerfile` needs no change; its comment should list the third program.
- **llama.cpp fork release.** Add `llama-fit-params` to the artifacts the fork's release workflow builds for the scheduler's platform (`linux-amd64-cuda`). Not in this repository (not verified: owner says it builds `llama-server` and `ggml-rpc-server`).
- **Programs release (`programs/<release>/<platform>/`): no change in v1.** The tool runs only on the scheduler. Do **not** add it to the platform folders. `release.Programs` (`internal/release/release.go`) hands every file of a platform folder to every agent, and a RAM-only node keeps its programs in `/dev/shm` (agent contract 5.3), so the extra binary would cost every console RAM for nothing. `release.Load` requires only `llama-server` and `rpc-server`, so nothing breaks either way. If 11.3 (host on a node) is done later, the tool goes into the platform folders. `Programs()` must then give it `builds.llama` as its build (today only `llama-server` and `rpc-server` get it), and an agent capability must gate who downloads it: an agent release.
- **`release.json`, checksums, agent contract:** unchanged in v1. A scheduler-image-only change in `releases.md` terms ("Scheduler image: ..."), with no agent release.
- **Database:** two new tables under their own ledgers. An older build opens the file and ignores them, as with `needs_device_overhead`.
- **Cluster without the tool:** setting off by default; tool absent means unavailable; behaviour unchanged.

## 8. Settings and API

| Setting | Type, default | Scope | Notes |
|---|---|---|---|
| `node_memory_projection` | `off` \| `forced` \| `multi_node`; default `off` | `safety` group, live | The repository's rule: a new rule defaults to the release before it (`reserve.go` header). `forced`: forced placements of two or more nodes. `multi_node`: also automatic placements with a steady split |
| `fit_params_bin` | string, default `llama-fit-params` | `runtime`, restart (as `server_bin` in `config/schema.go`) | read once at start for the build check |

No per-node setting. Constants: tool timeout 60 s, stdout/stderr caps, plausibility tolerance (owner decision 8).

API:

- `POST /api/plan`: `memory.projection` and the new per-node fields (4.3).
- `GET /api/needs`: `projections` (key fields, figures, build, trusted, why not) and `projection_residuals`.
- Forgetting a need (existing) also forgets the shape's projections; residuals are per node and are forgotten by node (with `DeleteDevice`-style removal).
- `/api/system`: the tool's path, build and availability.
- Optional D: `POST /api/needs/project {"profile": name}`, which runs a pass now if the nodes are free and answers 409 otherwise.

## 9. Tests

| File (new unless noted) | Asserts |
|---|---|
| `internal/fitparams/parse_test.go` | the owner's sample parses to 2 devices + Host; rejects: non-zero exit, empty, extra line, 3 or 5 fields, negative, non-integer, missing Host, two Host lines, device count or name mismatch, `RPC0[addr]` accepted as `RPC0`, model sum outside tolerance |
| `internal/instance/projectargs_test.go` | `ProjectArgs` = `BuildArgs` less the strip list, same order and values (table + random profiles); one `--fit off`, one `--fit-print on`, never `--fit on`; same `--device` and `--tensor-split` as `BuildArgs`; `command_test.go` (existing) unchanged proves `BuildArgs` did not move |
| `internal/needstore/projection_test.go` | migration on a fresh and on a 0.1.12 database; round trip; delete by shape; an older-ledger open ignores the table |
| `internal/scheduler/projection_key_test.go` | key changes with build, model bytes, node order, split weight, ctx, KV, flash attention, extra args, env, `local_device`; does not change with port, RPC address, `--cache-ram`, `--ctx-checkpoints` |
| `internal/scheduler/projection_rank_test.go` | peak > learned > projected > estimated; projected scaled up to a measured total, never down; untrusted learned -> projected used; projection of another build ignored; `raised` scales projected |
| `internal/scheduler/rules_projection_test.go` (fakes of `fakes_test.go`, a fake projector) | **looped, split 6:43, file 13,000: refused without a projection (today's text, plus "estimated ..."), accepted with a projection `2684/150/111`, `10000/1051/203` that fits; still refused with a projection that does not fit, with basis `projected` in the text**; ordinary model: identical decisions and `will_take` within rounding with and without projection; setting off or tool absent: byte-identical plans to main; margins per the 4.2 table; `runtime` = setting until a residual exists, then the residual; no `DeviceMiB` added on a projected basis |
| same file | trigger: pass starts only on free nodes, multi-node, scheduler host, agents membership; nodes `projecting` are not offered to other entries; `waitCanHelp` true during a pass; held nodes -> estimate refusal with the "no projection" sentence; failed key not retried until build or config changes; `invariants.go` extended: a projecting node has no holder or claim, at most one pass per node |
| `internal/scheduler/projection_consumers_test.go` | `sharedShortfalls` (legacy), `expectShares` (both branches), `agentForcedFit`, `heldOn`, `reloadPlan.ModelMiB`, `nodeReservation` use the projected figure; `deviceReadings` gives no `D` but an `R` reading for a load with a projection |
| `internal/testutil/fakellama` (extend `main.go`, `README.md`, `fakellama_test.go`) | when argv has `--fit-print`: print `FAKELLAMA_FIT_PRINT` (`NAME:model:ctx:compute,...;Host:m:c:k`), or `auto`; `FAKELLAMA_FIT_EXIT`, `FAKELLAMA_FIT_HANG`, `FAKELLAMA_FIT_GARBAGE`; appends `fit-print` mode to the start log |
| `internal/testutil/fakeagent` (extend) | records `expect_mib` and label per launch so tests can tell the projection pass from the load |
| `internal/e2e/projection_test.go` | real scheduler + 2 fake agents + fakellama as tool: forced looped profile loads; launch sequence is pass launches (no `expect_mib`) -> stop -> load launches with projected `expect_mib`; second load runs no pass; restart restores the projection; tool missing -> today's refusal; tool exits 1 -> today's refusal + reason in plan |
| `cmd/llm-scheduler` (extend `agents.go` tests) | build check of `fit_params_bin`: missing, other build, same build |

## 10. Work breakdown

S = safety-critical, for a strong agent. M = mechanical, can go to a weaker model with the named checks.

| # | Task | Files | Acceptance | Kind |
|---|---|---|---|---|
| 1 | fakellama `--fit-print` mode | `testutil/fakellama/*` | its tests | M |
| 2 | Parser + validation | `internal/fitparams/` | `parse_test.go` | M |
| 3 | `llamaArgs` refactor, `ProjectArgs`, strip list | `instance/command.go`, `llamaflags` | `command_test.go` unchanged + `projectargs_test.go` | S |
| 4 | Settings `node_memory_projection`, `fit_params_bin` | `config/config.go`, `parse.go`, `schema.go`, `validate.go`, `deploy/seed-config.yaml`, `configs/example.yaml` | config tests; defaults keep behaviour | M |
| 5 | Tool build check at start, `/api/system` field | `cmd/llm-scheduler/agents.go`, `pool` view | cmd tests | M |
| 6 | Store tables (projection, residual) | `needstore/projection.go` | `projection_test.go` | M (schema reviewed by S) |
| 7 | Core cache: key, trust, restore, forget, store ops | `scheduler/projection.go`, `needs.go`, `needcount.go` | `projection_key_test.go`, forget tests | S |
| 8 | `projectedShares` + use in `reservedShares`, `sharedShortfalls`, `expectShares`; margins; runtime term | `reserve.go`, `memfit.go`, `forcedfit.go` | `projection_rank_test.go`, `rules_projection_test.go` decision cases, all existing tests | S |
| 9 | Pass: trigger, node marking, effect, executor, event, failure memory, invariants | `neverfits.go`, `state.go`, `agents.go`, `runner.go`, `invariants.go` | trigger cases in `rules_projection_test.go`, `-race` | S |
| 10 | Residual reading; no `D` on projected loads | `deviceoverhead.go` | `projection_consumers_test.go` | S |
| 11 | Plan/API fields, `planNote`, refusal texts, `GET /api/needs` | `types.go`, `reserve.go`, `neverfits.go`, `api/needs.go` | wording tests (`rules_wording_test.go` style) | M |
| 12 | E2E | `e2e/projection_test.go`, `fakeagent` | e2e passes | M |
| 13 | Base image recipe + docs (`releases.md` entry, `architecture.md` section 5, `runbook.md`) | `deploy/rpc-build.Dockerfile`, docs | `deploy/dockerfile_test.go` | M |
| 14 | Optional: progress, timeout, `reloadPlan.FileMiB` from `proj.model` | `loadprogress.go`, `instance/timeout.go`, `reloadcache.go` | their tests | M |
| 15 | Optional: `POST /api/needs/project` | `api`, scheduler | API test | M |

Order: 1, 2, 3, 4 and 6 in parallel; then 7, 8, 9, 10; then 11 to 13.

## 11. Open questions and risks

### 11.1 Things I could not verify

1. That `llama-fit-params` exists at the served build `81fc5e87` (upstream `9a278b02b`) with `--fit-print`, prints the format above on stdout, prints `version: N (commit)` for `--version`, and accepts `--parallel`, `-ctk/-ctv`, `--flash-attn` and the profiles' extra args. The owner validated by hand; I do not know with which binary.
2. That with `--fit off` the figures do not depend on free memory, and that the tool allocates nothing on the workers.
3. That the per-device compute buffer and model buffers through RPC equal those of the real load in every case. Weights matched in both owner runs; compute is from two runs.
4. That the Host line always comes last, and that the model sum matches the file within 2% for every architecture (MoE, SWA, a vision projector). Potluck has no projector field, but a profile could pass `--mmproj` in `extra_args`. That file is not the model file, so such a profile would fail rule 5. Exclude profiles whose extra args name another model file in v1, or add that file's size.
5. How the 0.1.12 scheduler base image is built: `deploy/rpc-build.Dockerfile` still pins `a01665d3`.
6. Whether an idle `rpc-server` start/stop on a console leaves memory or Vulkan state that the next load's `recordBaseFree` would see. Mitigated by setting `releasedAt` after a pass (5.2 step 4).

### 11.2 Things in the code that cut against the approach

1. **`expect_mib` must be known before the worker launches** (`agents.go` `launchWorkers`, `tight.go` `launchExpect`). With the estimate it is too high, and the agent's `would_not_fit` refuses the second node by itself, even after Potluck's gate passes. So "the workers are started anyway" does not give a free projection: either a separate pass without `expect_mib`, or the load's own workers without the agent check (decision 4).
2. **Single-client workers and one launch per agent**: a pass needs every node of the placement free. Forced profiles whose nodes are held get today's estimate refusal (5.3).
3. **The gate runs before any launch** (`checkGated` panics on a launch without a passed gate in the same step). The pass therefore sits in planning, as a wait state, not in the instance lifecycle.
4. **The placer cannot use the projection** (pure, searches many sets); automatic placements stay fraction-based in the placer (5.4).
5. **The per-shape device overhead reading is computed from the fraction** (`deviceReadings`). Looped models have been producing biased readings since 0.1.11 (not verified that any exist in the owner's store). A one-time drop of `needs_device_overhead` rows for affected shapes may be wanted.
6. **Host on a node**: the agent builds that argv (`agent/launch/manager.go`), with float fractions where the scheduler passes integer weights. A projection run on the scheduler would describe another process. Layer assignment at an exact boundary could also differ between `6,43` and `0.1224...,0.8775...` (not verified). v1 leaves `host: node` on the estimate.

### 11.3 Decisions for the owner

1. **Margin on a projected basis**: the 4.2 recommendation (measured-style; no skew margin under legacy), or the estimated rules.
2. **Held forced nodes**: refuse on the estimate as today with a clearer text (recommended), or let the plan evict for a pass, which may stop loads for nothing.
3. **Runtime term before a residual is measured**: `device_overhead_mib` (600, safe, about 400 MiB above the owner's 188 reading; may still refuse a tight case on the first load), or a new cluster-wide `projection_runtime_mib` default.
4. **Separate pass vs reuse the pass's workers for the load** (seconds saved against the agent's `would_not_fit` check on that load).
5. **Default and scope of `node_memory_projection`**: `off` (repository convention) and `forced` when turned on, or `multi_node`.
6. **`host: node` later**: agent release with a `fit_params` capability and the tool in the platform folders (RAM cost on every console), or a scheduler-side run with the host node as an RPC device (unvalidated approximation).
7. **Admin "project now" endpoint** (5.1 D): wanted or not.
8. **Plausibility tolerance** for the model sum (2% / 128 MiB proposed) and what to do for projector (`--mmproj`) profiles.
9. **Residual key**: per (node, build) as proposed, or per (shape, node, device count) like the existing device overheads (more conservative, slower to learn).

## Implementation notes

Written while implementing tasks 1 to 13 (tasks 14 and 15 not done). Where this spec and the code disagreed, the safer reading was taken; each case is listed here.

1. **Setting off: no projection section at all.** Section 6 says the plan shows `Projection.State = not_run` with the reason "node_memory_projection is off". Owner decision 5 says that with `off` nothing in the output changes. The code follows the decision: with `off`, `memory.projection`, the projected row fields, `GET /api/needs` `projection` and `/api/system` `programs.fit_params` are all absent, and no projection is read (a test compares the whole plan JSON with and without a kept row).
2. **`GET /api/needs` layout.** One object `projection` (`setting`, `tool_bin`, `tool_build`, `tool_problem`, `projections`, `residuals`) instead of two top-level keys `projections` and `projection_residuals`, so the document of the setting off is exactly today's. There is no API to forget a residual by node (the store has `DeleteResidual`); residuals of an old llama build are simply not used.
3. **`PlanProjection`.** `HostLine` became `HostModelMiB` (the host's projected model buffer). States `used`, `none`, `not_run`, `running`, `failed`, `untrusted`. `none` is also used when measured figures rank above a kept projection.
4. **Refusal texts.** Only refusals made on projected figures name the basis ("projected by llama.cpp (build X, date) ..." in the legacy forced check; "per-node figures projected by llama-fit-params ..." in the reservation gate), and a refusal on the estimate while a pass is wanted but the forced nodes are in use adds "a projection needs the nodes free" (decision 2). Refusals on the estimate do not otherwise add "(estimated from the split fraction: ...)" (4.3): the plan's `memory.projection` carries that, and existing refusal texts stay byte-identical, which the existing wording tests require.
5. **The plan note** is a second constant used only when the projection is used, instead of one combined sentence, for the same reason.
6. **A forced placement without `tensor_split` is not projected.** Its split follows the nodes' live budgets (`instance.splitWeights`), so the key would not be the load's. `projectionScope` says so in the plan.
7. **Automatic placements (`multi_node`).** The pass's placement is `placer.Place` over the free candidates at the time; the load later gets its own placement. If they differ (other nodes, other steady split), the key does not match and the load uses the estimate: the projection is spent, never misapplied.
8. **Margin with only `margin_estimated_percent` set.** A projected share takes the percent (as the 4.2 table says), not "no margin".
9. **`--fit*` flags in a profile's `extra_args`** are refused by `ProjectArgs` (no projection, the plan says why), in addition to the second-model-file rule (decision 8).
10. **Tool environment.** The tool runs with the scheduler's environment minus every `LLAMA_ARG_*` variable (they would override the command line) plus the host child's overrides (`LLAMA_RPC_FILE_LOAD`, etc.). The overrides are part of the key.
11. **The key uses the host program's llama build** (`llamaBuild`); the tool must agree with it and with the served release (`toolReady`), so that is the same commit.
12. **After a pass the nodes are marked released** (`releasedAt`, `expectStop`, as after a load with worker launches). A decision on the estimate after a failed pass therefore waits until the view has seen the pass's launches end (`justReleased`) instead of refusing on figures taken while the pass's workers ran. A successful pass is followed by the load at once, exactly as a load after an unload is today.
13. **A request that arrives while its profile's pass runs** waits in the queue: `forcedNeverFits` is not asked at arrival then (the nodes are not free and their figures include the pass's workers).
14. **Failure memory** is per key, in memory only (3.3): a restart, a new llama build, another model file size or a changed profile or split allows a new run. A successful run clears the key's failure.
15. **Plausibility** compares the sum of every device's model figure plus the Host line's model figure with the model file's size rounded to the nearest MiB; the Host line must appear exactly once (anywhere in the output); device lines must be in the `--device` order with the same names (the part before `[`), each figure an integer from 0 to 1,048,576 MiB.
16. **Pass limits.** The worker launches of a pass are given `worker_start_timeout` plus 5 s; the tool 60 s, 64 KiB of stdout and 4 KiB of stderr. A launch failure skips the tool; the launches are always stopped.
17. **Residual.** Read only from loads planned with a projection, only from cold loads, not from a node whose base was taken just after a release; never below the log's part and never below 0; readings above 4,096 MiB are not used.
18. **Projected shares are raised to a measured need** (configured `needs_mib`, learned, derived, or `raised` in `reservedShares`); the legacy forced check and `expect_mib` raise them to a measured need the same way. They are never lowered, and an estimated need never moves them.
19. **Single ledger.** Both tables are created by one ledger, `needs_projection_migrations` v1, instead of one each.
20. **The tool check at start** runs whatever the setting (it is cheap and read once); it is logged and shown only when the setting is on.
21. **Image.** `rpc-build.Dockerfile` builds the `llama-fit-params` target when the pinned llama.cpp commit has it and still builds without it (the tool is then reported missing). Whether the pinned commit has that target, and whether `LLAMA_BUILD_TOOLS` is on there, is not verified.
22. **Tests.** Names differ from section 9: `projection_pass_test.go` (trigger and pass), `projection_exec_test.go` (executor and environment), `projection_residual_test.go` (section 9's `projection_consumers_test.go` residual part), `projection_plan_test.go` (plan and needs). The fake agent already kept every launch request with its label and `expect_mib`, so it did not change. `-race` could not be run where this was implemented (no C compiler for cgo); the touched packages were run without it.
23. **The load after a pass waits for the pass's launches to end** (fix after a real-cluster run). A plain `Stop` does not wait, so the load's launches reached agents that were still stopping the pass's launch and refused them `busy: launch ... is stopping`; the load failed and the profile backed off. The pass now stops its launches with `pool.StopWait` (the same DELETE then wait for the agent to report the launch exited, up to `stopExitWait`, that a normal stop does), and `evProjected` is posted only after that. A node whose pass launch was not confirmed ended (the wait gave up, the agent did not answer, or the pass panicked) takes no new load for 25 s, past the launch's 20 s lease. If a `busy` refusal still comes within a minute of a pass on that node, it is not a failed load: no backoff, no `workerLaunchFailed`, the request stays queued and the node is held 3 s, as a `paused` refusal is. The plan's `not_run` reason now says the plan does not run the pass, the first request does, and the plan after it cannot be known until then.
24. **The first projected load gives a residual** (fix after a real-cluster run, where `projection.residuals` stayed empty). The load follows its pass on the nodes the pass just released, so `recordBaseFree` marked every node's base unsettled (`unsettledBase`: a release less than `free_average_window` ago), the residual reading skipped every node and the load was marked measured: no reading ever, for the first load of each node set and split. Now a node just released by a pass takes no new load (`noNewLoad` via `passSettling`) until the view shows the pass's launch ended with two readings since (the `justReleased` rule the refusal paths use; bounded by `free_average_window`), and a base taken after that is trusted (`unsettledBase` is false for a pass release once settled). Nothing ran a model on the node during the pass, so that base is as good as one on an idle node. The other gates on the reading are unchanged: the load log must name every node, the view fresh, the node not moving (latest and average free within 128 MiB, retried), a cold load (the weights crossed the wire: with `worker_model_dir` on no reading is ever taken, for D as well), the scheduler's llama build known, and it is read once, `free_average_window` after ready.
25. **No eviction for a tight fit on an as-if-freed figure** (fix after a real-cluster run: the plan evicted for "tight fit: 165 MiB spare, margin 300 MiB not met" counting the loaded victim's memory as freed; once the victim was stopped the node had 272 MiB less than counted and the load was refused). The as-if-freed figure is `emptyFree`: the view's free figure plus what the victim's load log reported on the node (bounded by its reservation), `heldOn`. The settled figure after the stop is the node's own reading. They differ by whatever the node does not give back as the log says, so this is a property of the reservation rule's eviction path, not of the projection; the projection only makes it likelier, because its figures sit closer to the edge than the estimate's. Two rules now apply to an eviction decision only (`reserveGate` with victims and the plan's rows for it, `memoryRowsFor(..., evict)`): a node whose figure counts a victim's memory as freed must meet the margin (`evictMarginShort`; the gate says "no eviction for a tight fit on a node a victim's memory is counted as freed on ..."), and that figure is never above the node's free figure when the victim was created, when that base was settled (`evictedFree`). The refusal check (`shortEvenFreed`) and every other use of `memoryRows` are unchanged. The request then waits as for any held node. A margin smaller than the error still lets an eviction through; the cap by the victim's base is what bounds that when the base is known. Refusal texts on projected rows now say "projected model M + context C + compute X + runtime R (source) + fill reserve F" (with ", raised to N" when the row was raised to a measured need) in place of "weights + context + fill reserve".
26. **The runtime residual no longer needs the weights to cross the wire** (`worker_model_dir: true`, the real cluster's mode). It had reused the per-device reading's cold-load test (`coldLoad`: the bytes sent to the node on the worker connection must reach half of what the load log put there), which is never met when the workers read their share from their own model directory, so no residual was ever read there. A projected load's reading now uses the projection's figures alone: R = (what the node gave up since the instance was created, on the figure that leaves the page cache out) - (projected model + context + compute), never below the load log's part beyond the projection when the log names the node; the log is no longer required. Each worker launch is a new process, so the node gives those buffers up whichever way the weights arrive. Kept gates: a settled base, a fresh view, latest and average free within 128 MiB, a known llama build, read once `free_average_window` after ready.
    - **Which figure.** On a node whose device shares system memory, `core.Node.FreeMiB` is min(device free, MemAvailable - floor), and the integrated device's `free_mib` is read only at registration and after a launch exits (agent contract 4.2), so it does not follow a load. The reading uses MemAvailable there (`baseAvail` at creation, the MemAvailable average now). The kernel counts reclaimable page cache as available, so the model file the worker read and the OS keeps cached does not count as given up; page cache cannot inflate the residual on that figure (a file kept mapped by a running process is still reclaimable clean cache). A device with memory of its own uses its free figure (the page cache is not on it; a discrete Nvidia device's figure follows the load from agent 0.1.10).
    - **A figure that did not follow the load** (given up below half the projection: a device figure read only before the launch) is no reading; only a positive log part is kept.
    - **Bound.** `needstore.MaxResidualMiB` is now 1536 MiB (was 4096): the residual is the driver's own allocations, a few hundred MiB (about 190 MiB measured by hand on the cluster, 600 the stand-in); a reading above 1536 says the figure moved for another reason. It is discarded with a warning and history entry, and the figure in force (or `device_overhead_mib`) stays. A stored row above it is not used at start.
    - **Floor.** A node that gave up less than projected (and a log part not above it) reads 0, stored with cause `load_floored` (the residual row's `cause` in `GET /api/needs` and its readings), never a negative figure. With keep-the-higher, a 0 replaces the stand-in only when no higher reading exists for that node and build.
    - The non-projected per-device reading (D) keeps its cold-load test, so with `worker_model_dir` on it is still never taken; that is unchanged here.
27. **Automatic pre-warm** (`prewarm.go`). Every production llama profile (`config.EffectiveStage`) has its planned placement projected without a load, as `POST /api/projection` does (`projectNow`): once at start when llama-fit-params is ready, when a profile is added or changed (`applyConfig`; a change to its description or display name alone does not count, a change of stage does), and when the llama build becomes known (`buildsKnown`). The profiles wanting one are a set, drained one per step after the queue, and only when live is quiet: no queue entry has a waiting request, no load is starting, no pass runs (one at a time), the view is fresh and the node set with each node's device kind has not changed for 30 s (agents register some seconds after a start; a placement over part of the fleet is not the one a request would get). A profile whose placement has no free node of each device kind stays in the set and is tried at a later quiet step; any other answer (projected already, a failed key, out of scope, the need not known) takes it out until the next trigger. No setting: a pass loads nothing and never evicts. A request that arrives while a pre-warm pass runs waits for it, as for any pass. The pass's history event says "pre-warm" and carries `prewarm: true`. `GET /api/needs` `projection.prewarm`: `pending` (profile names), `waiting` (why none runs now, absent when one may) and `last` (`profile`, `outcome`: `started` or why no pass ran, `at`).
28. **Self-check of each projected load** (`selfcheck.go`, plan item 6). When a load planned with a projection is ready, the model, KV and compute buffers its load log put on each node (`loadPartsByNode`, rounded up) are compared with what it was charged: the row's model + context + compute (a draft model's included). Each device must agree within max(1 % of the charged figure, 32 MiB). On a mismatch the key is marked: a log warning and a `nodeMemoryProjection` warning event with both figure sets per node (`self_check: failed`, `per_node`), and the row keeps the logged figures per device in its device order (`needstore.ProjectionDoc.SelfCheck`, stored with the row; a build before it ignores the field). From then on every plan of the key uses the logged figures (`projectedShares`, the projected need total), plus the projected output buffer, which the log leaves out. The key holds the llama build, so a new build projects again and starts over. A load whose log does not name every node of its placement (a CPU device's buffers are host buffers) is not checked; a later load that disagrees with the logged figures replaces them. The plan's `memory.projection` has `self_check: failed`, `self_check_at` and a reason naming the load; `GET /api/needs` projection rows have `self_check` (`state`, `at`, `profile`, `reason`, `devices` with the logged figures).
