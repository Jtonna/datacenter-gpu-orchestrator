# Host overhead on discrete-GPU nodes (design note)

Status: implemented (see the 0.1.12 scheduler image and agent build in [releases](../releases.md)). Written against main `c5df7bc`.

Every claim about the code names its file and line. Statements marked "(not verified)" are inferences I could not check in this repository or without a live node.

## 0. Summary

A profile with `host: node` runs its model server on a node. What that process takes there besides its device buffers is the host overhead. It is charged as `host_overhead_mib` (1024 MiB by default) until a reading for that shape, node and device count is stored. On a node with one discrete NVIDIA GPU, every reading comes out a few hundred MiB below zero. It is thrown away, so the plan charges 1024 MiB for good.

The most likely cause is in the agent, not the scheduler. The agent's live free figure for a discrete NVIDIA GPU is `total - used` from nvidia-smi and leaves out the driver-reserved memory. When the GPU is idle that figure is clamped to the device total the model server lists. Under load it is not. The free figure taken before a load and the one taken after it therefore disagree by up to the reserved amount, and the reading comes out that much too low.

The design has three parts:

1. **Agent.** Subtract the reserved memory, as `internal/bench/memkind.go` already does. A discrete GPU's free figure then never reads higher than today.
2. **Scheduler, readings.** On a discrete-GPU host node, the reading taken one average window after ready is not stored. That reading is taken before any request has filled the context. Instead, the highest reading of the cycle is stored when the instance stops normally after serving at least one request.
3. **Scheduler, plans.** On a discrete-GPU node, a stored figure below `host_overhead_mib` is used only when three things hold: it came from such a normal cycle, it was measured on the current llama build, and the fill reserve is on. Otherwise the plan charges the setting and `/api/needs` says why.

Unified-memory nodes keep today's rules exactly.

## 1. What happens today

### 1.1 The reading

- `internal/scheduler/hostoverhead.go:175-201` `hostReading`:
  - `base` is the host node's free figure when the instance was created (`in.baseFree`, recorded by `reserve.go:314-331` `recordBaseFree`).
  - `free` is the node's free figure now, or its average when `avg` is set and the average is known (`:185-188`).
  - `dev` is what the instance's own load log put on the host node's devices (`reportedOn`, `memfit.go:241-252`).
  - `mib = base - free - dev` (`:194`). When the profile counts host memory, the checkpoints held now are taken off as well (`:195-199`).
- `hostoverhead.go:216-252` `measureHostOverheads` runs at every step.
  - At every step it keeps the highest live reading of the cycle in `in.hostHigh` (`:229-231`). It skips this when the base was taken just after a release on the host (`:222-228`, `reserve.go:337-353` `unsettledBase`).
  - One `free_average_window` after ready (`hostSettleAt`, `:205-210`) it takes the averaged reading once and marks the instance measured (`:240`).
  - A reading below 0 or above `needstore.MaxHostOverheadMiB` is recorded as a warning and not stored (`:242-249`). Otherwise `addHostReading` applies it (`:250`).
- `hostoverhead.go:256-289` `addHostReading` applies the keep-the-higher rule (`needstore/host.go:86-119` `HostOverhead.Add`):
  - A higher reading replaces the figure in force.
  - Three consecutive lower readings bring it down to the highest of the three.
  - A llama-build or model-file change resets it (`:266`).
- `hostoverhead.go:293-306` `endHostCycle` stores `in.hostHigh` only when a cycle ends abnormally (`normalStop`, `reserve.go:451-457`).

### 1.2 What `dev` is

`memfit.go:204-237` `loadByNode` sums, for every non-host buffer of the load log, `model + KV + compute` MiB (`instance/loadlog.go:50` `DeviceMem.TotalMiB`). A host-on-a-node's own devices (`CUDA0`, `Vulkan0`, ...) count to the host node (`memfit.go:225-229`).

Host buffers (`CPU`, `CPU_Mapped`, `*_Host`, `loadlog.go:204-206`) are not counted. These include the expert weights that are deliberately kept in system RAM. So `dev` is what llama.cpp logged that it allocated on the GPU at load: the GPU-resident weights, the whole KV cache for the configured context, and the reserved compute buffer.

On CUDA these buffers are allocated with ordinary device allocations during the load, and the log lines are printed then (`loadlog.go:16-28`). I know of no CUDA path in which the KV buffer is committed gradually as the context fills (not verified against the llama.cpp source; it is not in this repository).

The hypothesis "the process holds less than its log says right after loading" is therefore not the likely cause on CUDA. What the log does not contain is:

- the CUDA context;
- the cuBLAS workspaces;
- the backend's temporary memory pool, which grows the first time large batches or long attention are computed.

All of these make the true overhead **positive**, and part of it appears only once requests arrive and the context grows (not verified; inferred from how the CUDA backend allocates temporaries).

### 1.3 What `free` is on each kind of node

`internal/pool/view.go:209-248` `nodeFromAgentLocked`:

- **Discrete:** `FreeMiB` is the picked device's free figure from the heartbeat (`:224`).
- **Shared memory** (the device shares system memory, or the tier says so, `:235`): `FreeMiB = min(device free, MemAvailable - watchdog floor)` (`:237-238`), with averages of the same (`:240-245`). `SystemMiB` is the machine's RAM, shown only (`:214`).

For a discrete NVIDIA GPU the device free figure is replaced at every heartbeat by `internal/agent/agent/livedev.go:19-47` `liveDevices`:

```go
free := (g.MemTotalBytes - g.MemUsedBytes) >> 20          // livedev.go:37
out[i].FreeMiB = min(max(free, 0), max(d.TotalMiB, 0))    // livedev.go:38
```

- `MemTotalBytes` and `MemUsedBytes` are nvidia-smi's `memory.total` and `memory.used` (`internal/agent/stats/normalize.go:580-592`).
- The exporter also reports `memory.reserved`, normalised into `GPUStat.MemReservedBytes` (`normalize.go:601-604`), but `liveDevices` does not use it.
- The recorded exporter sample in `internal/agent/stats/testdata/host_nvidia.prom:8-13` shows the relation: free = total - reserved - used (total 8151 MiB, reserved 444, used 2, free 7707).
- `internal/bench/memkind.go:141-144` already computes the free figure that way. The agent does not.
- `d.TotalMiB` is the total the model server lists for the device (`--list-devices`, `internal/agent/devices/devices.go:100`). CUDA's device total excludes the driver-reserved memory (not verified on every driver).

### 1.4 Why the readings are negative

Write T for nvidia-smi's total, R for reserved, u0 for used before the load and u1 for used after it.

- **Before the load:** `base = min(T - u0, T - R) = T - max(u0, R)`. On an idle GPU with no display, u0 is smaller than R, so the clamp is what decides the figure.
- **After the load** (u1 much larger than R): `free = T - u1`. The clamp does not act.
- **The drop:** `base - free = u1 - max(u0, R)`. The true drop is `u1 - u0`.
- **The bias:** the reading is low by `max(R - u0, 0)`. That is up to the whole reserved amount on a GPU that drives no display.

A true overhead smaller than that bias reads below zero. That matches the small negative readings seen on a single-GPU node that hosts a mixture-of-experts model with its experts in RAM.

**Still uncertain:**

- I have no heartbeat from such a node in this repository, so the R and `--list-devices` total of the real GPU are not confirmed.
- **Check before building:** on the idle node, compare nvidia-smi `memory.total`, `memory.reserved`, `memory.used` and `memory.free` with the total `llama-server --list-devices` prints. Then, during a hosted load, compare the agent heartbeat's `devices[].free_mib` with nvidia-smi `memory.free`. If the heartbeat figure is higher by about R, this is the cause.
- If not, part 1 is still a correct, conservative fix. Parts 2 and 3 keep the plan safe whatever the cause.

**A second, smaller bias:** with host-memory counting on, `hostReading` takes the held checkpoints off a GPU-memory drop (`hostoverhead.go:195-199`). Those checkpoints live in system RAM, so on a discrete node this subtraction is wrong, and it is in the unsafe direction. Part 2 removes it on discrete nodes.

### 1.5 What the plan charges

- `hostnode.go:82-88` `hostOverhead` returns `hostOverheadOf(...) + hostTermOn(...)` on the host node.
- `hostoverhead.go:122-138` `hostOverheadOf` returns, in order:
  - the setting with `host_overhead_setting_only`;
  - the setting when nothing is stored;
  - the setting for a row of another model file;
  - the setting for a restored row of another llama build that is not above the setting;
  - otherwise the stored figure, `measured`.
- `reserve.go:200-307` `reservedShares` adds the overhead to the host node's share (`:266-267`) and adds the fill reserve on top (`:268`, `fillReserveMiB` `:65-71`: `fill_reserve_kib_per_token x ctx x parallel`).
- A stored per-node peak above share + fill counts whole instead (`:269-272`).
- Where each number came from is shown on three surfaces:
  - the plan's `HostOverheadSource` (`hostnode.go:194`);
  - the memory row's `HostOverheadSource` (`reserve.go:622-624`);
  - `/api/needs` (`hostoverhead.go:414-451`, `Used` at `:434`, JSON in `internal/api/needs.go:66-108`).

### 1.6 What the scheduler knows about context use

Very little. It knows:

- the configured and served context per slot (`realctx.go:144-186`);
- the number of requests admitted (`in.served`, `request.go:311`; a `POST /api/load` waiter does not count, `request.go:304-307`);
- the held context checkpoints from the log (`instance/loadlog.go:74-85`), only for models that make them.

Token counts per request exist in the proxy and the usage store (`proxy/forward.go:164-190`, `api/requests.go:76`), not in the scheduler. **The scheduler cannot tell whether a cycle filled its context.**

## 2. The two kinds of node

| | Unified memory (`core.Node.SharedMemory` true) | Discrete GPU with RAM spillover (`SharedMemory` false) |
|---|---|---|
| What `FreeMiB` is | `min(device free, MemAvailable - watchdog floor)`: one pool for weights, KV, host process and OS | GPU memory only (`view.go:224`, `livedev.go`) |
| Where a host's extra memory lands | The same pool `FreeMiB` measures | GPU part: CUDA context, workspaces, pool temporaries. RAM part: CPU-side expert weights, host buffers, checkpoints, prompt cache. Neither part is in `dev` |
| Is `base - free - dev` the host overhead charged against the node? | Yes, it is today's rule | Only for the GPU part, and only once the free figure is right (part 1). The RAM part must never be charged against GPU memory: a RAM drop there is gigabytes of weights, which is why measuring system RAM was rejected |
| When it grows | At load and with use | The GPU part grows with use: first large batches, long attention |
| Rule after this change | Exactly today's: the settled reading is stored by keep-the-higher, and an abnormal cycle's high is stored | The settled reading is not stored. A normal cycle that served a request stores its high. A figure below the setting is used only from such a cycle, on the current build, with the fill reserve on |

How the node kind is told: the scheduler's raw view of the host node (`c.raw[id].SharedMemory`), the same flag every fit rule uses (`memfit.go:488`, `reserve.go:281`). A host node missing from the view is left to today's rules: no plan can place on it, and no reading is taken there (`hostReading` needs the node, `hostoverhead.go:181-184`).

## 3. The design

### Part 1: the agent reports nvidia-smi's real free figure

`internal/agent/agent/livedev.go` `liveDevices`: when `g.MemReservedBytes` is known, `free = (MemTotalBytes - MemUsedBytes - *MemReservedBytes) >> 20`. The clamps stay as they are: never below 0, never above the listed total. Without a reserved figure, nothing changes. This copies `internal/bench/memkind.go:141-144`.

Effect: a discrete NVIDIA GPU's free figure is lower than or equal to today's, idle or loaded.

- **Idle:** lower by `min(u0, R)`, which is a few MiB on a GPU without a display.
- **Loaded:** lower by R.

Every reading, peak and budget built on it (`hostReading`, `deviceoverhead.go`, `reserve.go` `measuredUse` and `trackPeaks`) moves to the safe side or stays the same. The agent's own pre-launch check (`launch/manager.go:553`) becomes stricter by the same amount. The figure now matches what the GPU can really give.

### Part 2: on a discrete host node, store the cycle's high at a normal stop

In `internal/scheduler/hostoverhead.go`:

1. **`hostReading`:** take the held checkpoints off only when the host node is shared memory. On a discrete node they are in RAM.
2. **`measureHostOverheads`:** on a discrete host node, the reading at `hostSettleAt` is not stored.
   - Out-of-range readings still give today's warning.
   - The instance is still marked measured, and `in.hostHigh` is still tracked at every step.
   - A debug log line says the reading waits for the end of the cycle.
3. **`endHostCycle`:**
   - When the cycle ended normally, the host node is discrete, `in.served > 0` and `in.hostHigh > 0`, `addHostReading(min(in.hostHigh, MaxHostOverheadMiB), logHost, HostCauseCycleHigh)`. The new cause constant is `HostCauseCycleHigh = "normal_cycle_high"`.
   - Abnormal cycles keep today's branch on both kinds.

### Part 3: a lower figure on a discrete node needs that cycle, the current build and the fill reserve

In `hostoverhead.go`, a helper says why a stored figure may not lower the charge on node `id`. It returns `""` when it may. The rule applies only when the host node is discrete and the figure in force is below the setting:

- the figure in force did not come from `HostCauseCycleHigh` → "below host_overhead_mib on a discrete-GPU node: used only from a normal cycle that served requests";
- `!c.buildsAgree(e.LlamaBuild)` → "... measured on another llama build";
- `!c.reserveOn()` (fill reserve off, the default) → "... used only while fill_reserve_kib_per_token is on".

What uses the helper:

- `hostOverheadOf` returns the setting, with source `setting`, when the helper gives a reason.
- `hostOverheadRows` sets `Used` false for such a row and fills a new `HostOverheadRow.Why`.
- `/api/needs` shows it as `why` (omitted when empty).

A figure at or above the setting is used as today on both kinds of node.

### What the owner does to measure a shape that cannot be created under 1024 MiB

Host overheads are kept per shape. The shape includes ctx and the extra arguments (`needstore/needstore.go:136-149`). A profile whose plan never fits therefore never gets a reading, and the plan correctly keeps charging the setting.

To measure it, the operator runs a deliberate measurement cycle:

1. Lower `host_overhead_mib` for the run.
2. Load the profile on the node.
3. Exercise its context, for example with a context-fill bench run.
4. Stop it normally.
5. Restore the setting.

From then on the stored cycle high is used for that shape on that node, under part 3's rule. This is an operator decision taken with the risk in view. No code path lowers a charge without a measurement.

## 4. Why it is safe

The rule throughout: no path lowers what a plan charges below today unless a measurement of that shape, on that node, at that device count stands behind the lower number. A lower number taken before the context could have grown is not used on a discrete node.

- **First load of a shape on a node.** No row: the setting (`hostOverheadOf`, `:127-130`). Unchanged.
- **A cycle that never served a request** (for example a `POST /api/load` followed by an eviction). `in.served == 0`, so no reading is stored and the setting stays.
- **A cycle that served requests but never filled its context.** Its high is stored, and a plan on the same build with the fill reserve on may use it.
  - It may be lower than a full-context cycle would read. The scheduler cannot know the context use (section 1.6), so **this lower figure is not proven safe for a full context.**
  - It is used only while the fill reserve is on. The fill reserve is the per-token allowance every reservation already carries for exactly this growth (`reserve.go:14-21`, `:268`). On a discrete GPU the whole KV cache for the configured context is already inside `need` (`dev`, section 1.2), so the fill reserve covers only what grows outside the log.
  - With the fill reserve off (the default), discrete nodes keep charging the setting whenever the measurement is lower.
  - The residual risk is that the fill reserve is set too small for a context-heavy shape. That is the same assumption every other figure in the reservation already rests on, and the plan names its fill reserve on the memory row.
- **A cycle that fills its context.** Its high includes the growth, so the stored figure is the full-context overhead. The fill reserve is then extra margin.
- **A reading higher than the stored figure.** Keep-the-higher raises it at the end of that cycle (`needstore/host.go:101-103`). An abnormal end (an out-of-memory kill, a watchdog) raises it from the cycle high with the failure as cause (today's `endHostCycle`).
  - A raised figure from an abnormal end that is still below the setting is not a `HostCauseCycleHigh` figure, so the plan charges the setting: higher, so safe.
  - Three consecutive lower normal-cycle highs bring it down to the highest of them (today's rule). Each is a real measurement of that shape and node.
- **A stale row after the model file or the llama build changes.**
  - A row of another model file size is not used (`otherModelFile`, `:131-133`).
  - The next reading resets the row (`addHostReading` `:266`).
  - On a discrete node a lower figure additionally needs `buildsAgree`, so a row from another build, restored or measured earlier in this run, only ever raises the setting.
- **Rows stored before this change.**
  - On a discrete node such rows came from the biased settle reading, with cause `load`, or from an abnormal end. Neither is `HostCauseCycleHigh`, so a figure below the setting from them is not used. Above the setting it is used, as today: higher is safe.
  - On a unified node nothing changes.
- **Restart with stored rows.** Rows are restored with their cause and build (`restoreHostOverheads`, `:97-116`). Today's rule still applies: a restored row of another build is used only above the setting (`:134-136`). Part 3 adds the cause, build and fill-reserve checks on discrete nodes.
- **Defaults.**
  - `host_overhead_mib` stays 1024. `fill_reserve_kib_per_token` stays 0, and with it a discrete node can only be charged the setting or more.
  - `host_overhead_setting_only` still forces the setting everywhere.
  - Part 1 only lowers free figures.
  - **No default becomes less safe.**
- **Unified-memory nodes.** Every changed branch is guarded by "host node is discrete". Their readings, storage and plans follow today's code paths line for line. The existing `TestHostOverhead_*` tests run on shared-memory nodes and must pass unchanged.

## 5. What is deliberately not changed

- Measuring system RAM as a host overhead on a discrete node (rejected: it is model weights).
- The host-memory term (`hostTermOn`, `hostmem.go:204-215`). It is charged against the host node's reservation even on a discrete node, where checkpoints and the prompt cache live in RAM. That over-charges GPU memory, which is safe. A separate RAM budget for spillover nodes is a later design.
- Sharing a measurement across shapes, ctx values or device counts.
- The settle reading and keep-the-higher rule on unified-memory nodes.
- The plan's `HostOverheadSource` values (`setting`, `measured`). No new value, so existing readers of the plan keep working. The reason a stored figure is not used goes in `/api/needs` (`why`).
- Per-request token tracking in the scheduler (it would make "the context was exercised" knowable; it is a larger change).
- `needstore` schema: the cause is already a stored column.

## 6. Tests that must exist

Agent, `internal/agent/agent/livedev_test.go`:

- `TestLiveDeviceFigures` passes unchanged: no reserved figure, `total - used`.
- With reserved known, free = total - used - reserved.
- Reserved larger than total - used: 0.
- The result never goes above the listed `TotalMiB`.
- A device that shares system memory, a Vulkan device and a stale or absent source keep the listed figure even with reserved known.

Scheduler, a new `internal/scheduler/hostoverhead_discrete_test.go` (all named `TestHostOverhead_Discrete...`):

- Settle reading on a discrete node: not stored, no warning.
- A normal stop after a served request stores the cycle high, with cause `normal_cycle_high`.
- The cycle high is the highest live reading, not the settle one.
- A normal stop with no request served stores nothing.
- An abnormal end on a discrete node stores the high with the failure cause, as today.
- Held checkpoints are not taken off on a discrete node, and still are on a shared one.
- Plan rule:
  - a cycle row below the setting with the reserve on and the same build gives `measured`;
  - the same row with the reserve off gives `setting`, and `Used` false with a `Why`;
  - a cause `load` row below the setting gives `setting`;
  - a row of another build gives `setting`;
  - a row above the setting is used whatever its cause;
  - on a shared node, a `load` row below the setting is still used with the reserve off;
  - `host_overhead_setting_only` gives the setting;
  - the memory row's source equals the plan's.
- Every existing `TestHostOverhead_*` passes unchanged.

API, `internal/api/learnedneeds_test.go`:

- `why` is present when set and absent when empty, on host overhead rows.
- Device overhead rows carry no `why`.
