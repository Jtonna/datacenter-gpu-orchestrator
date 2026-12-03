# Queued loads, unloading a queued model, and the manual Load button (design note)

Status: B is planned for build. A and C need a decision first. Written against `aad6a30`.

Every claim about the code names its file and line. "(not verified)" marks an inference I could not check.

## Summary

| Report | Verdict | In the build |
|---|---|---|
| A. A queued load waits for an idle model's ttl instead of evicting it | The symptom is real and seen on a running cluster. The cause is not confirmed: several rules can each hold an eviction back, and the scheduler records none of them. | No. It needs a decision (section 1.4). |
| B. Unloading a model that is only queued answers "not loaded" and leaves it queued | A real bug, reproduced in a test. | Yes: two tickets (section 2.3). |
| C. The "Load" button of the web UI is greyed out | Not a bug. Three conditions disable it, all deliberate. The missing piece is a feature: loading a model with an automatic placement from the UI. | No. It is a product decision (section 3.3). |

## 1. A: a queued load waits while an idle model stays loaded

### 1.1 What was seen

The event history and the server's log show cases like this one (names generic):

- A request for profile X found no free node. Log: "only an occupied zone can take the request", occupant profile Y, which was loaded, idle and well past its hold.
- For 2 min 11 s nothing happened. There was no "claim made" line and no `eviction` event.
- Then Y was unloaded by its ttl (`instanceUnloaded`, reason `ttl`, 15 min idle). X started 3 s later on the nodes Y left. The `occupiedOnly` event says "after 2m11s it started once the occupant had left".

An older release showed the same pattern once with a wait of 14 min 43 s. Most other queued loads in the same history evicted an idle occupant within about 3 s (`occupiedOnly` outcome `evicted`), so eviction works in general.

### 1.2 The code path

- `internal/scheduler/queue.go:58-130` `evalEntry`. An entry with no instance tries `place` (free nodes, `:133-174`), then `plan` (eviction, `:177-236`), then `checkTimeout`.
- `plan` returns false, so the request waits with nothing logged, when any of these holds:
  - `evictables` (`:286-310`) offers no instance. An instance is offered only when it is ready, past its hold (`evictable`, `:330-335`; `hold` is clamp(load time, min_hold, max_hold), `state.go:815-824`), not on a no-auto node for an automatic profile (`onNoAuto`), and on nodes that are eligible and take new loads.
  - `evictPlan` (`tight.go:150-176`) fails, or the reservation gate refuses the plan. `reserveGate` is at `reserve.go:662-683` and its eviction rule `evictMarginShort` at `reserve.go:685-698`. That rule was added on 2026-11-30 (`fa25497`). It refuses an eviction when the load would be a tight fit (spare below the margin) on a node whose free figure counts a victim's memory as freed. `evictedFree` (`reserve.go:701-711`) also caps what a victim's node is expected to give back at its free figure when the victim was created.
  - `evictWaits` (`neverfits.go:468-485`): a short hold while a node's average free figure is left out after a release. It is bounded by one `free_average_window`.
  - `hostCheck` (`hostbudget.go:422-448`) says wait. This applies only while host memory is counted.
- None of these refusals is logged or stored. The queue's wait reason (`why.go:35-66` `waitWhy`) looks only at the free nodes, never at the eviction plan.

### 1.3 Why the cause is not confirmed

- The live history keeps the outcome (`occupiedOnly`) but not the eviction plan's reason.
- The figures in the history do not obviously trigger `evictMarginShort` in the recent case. Spare on the victim's nodes was about 1,000 MiB against a margin of a few hundred, worked out from the load-start free figure, the stored peak and the headroom (not verified: the plan's own rows were not recorded).
- The older case was on a release from before `evictMarginShort` existed.
- Reproducing it on the live system means loading models, which this review does not do.

A dangerous interaction is clear from the code, though. `place` lets a load start as a tight fit on free nodes (`tight.go:11-22`), while `plan` refuses to evict for the same tight fit (`evictMarginShort`). Where that rule is the cause, the request waits for the ttl and then starts as the very tight fit the rule refused to evict for. The eviction was refused, and the victim leaves anyway, only later.

### 1.4 Options for the owner (nothing is built until one is chosen)

0. **Record the reason first (no behaviour change).** When `plan` returns false for an entry, log at Info once per entry and per distinct reason ("eviction held for X: <reason>"), and show that reason in the queue's wait reason. The next occurrence then names its cause. Small, and it touches only logging and `waitWhy`. Recommended before anything else.
1. **Let an idle victim go for a tight fit after a wait.** In `evictMarginShort`, allow the eviction when every victim is idle (`inFlight == 0`) and the entry has waited at least `drain_after`. Risk: what made the rule (a node gave back about 270 MiB less than counted, and the load was then refused). The victim is unloaded for nothing and reloads on its next request. It never cuts a running request.
2. **Keep the rule and say so.** The queue's wait reason names the idle model it is waiting for and why an eviction is not allowed, and the queue page offers to unload that model by hand.
3. **Make `place` as strict as `plan` on a just-released node.** This is consistent, but a request that only fits tightly would then never start. Not recommended.

Any change must keep these rules:
- never stop an instance with requests in flight, except the existing drain after `drain_after`;
- respect the hold, no-auto nodes, the forced-node rules and the reservation gate;
- change nothing for a request that would not fit even after the eviction.

## 2. B: unloading a model that is only queued

### 2.1 The bug

- `internal/api/api.go:762-787` `unload`. `s.sched.Unload` returns `ErrNotLoaded` (`internal/scheduler/admin.go:22-26`) when the profile has no instance. The API answers 200 `{"msg":"not loaded"}` (`api.go:780-781`) and touches nothing else. The queue entry (`c.entries[profile]`) stays, and the model loads later.
- The one exception is a benchmark run's forced unload with `X-Bench-Run`. It already withdraws its own queued loads (`dropBenchLoads`, `admin.go:95-119`; `api.go:763-775`).
- Reproduced in the API's test environment. A model loading (held) fills the node, `POST /api/load` of a second model answers 202 and queues it, then `POST /api/unload` of the second answers `200 {"model":"alpha","msg":"not loaded"}` while the queue still holds 1 waiter.
- The runbook already tells the reader "unload it first" for a queued model (`docs/runbook.md:198`), and the chosen-zones plan refuses a queued model with the same advice (`pin.go:87-99`). Today neither can be followed.

### 2.2 The change

One core step, so that nothing can start between the unload and the withdrawal:

- New `func (c *schedCore) unloadOrWithdraw(profile string, force bool) (Withdrawal, error)` in `admin.go`. It is `unloadFor` unchanged, except when that returns `ErrNotLoaded` and the profile has a queue entry:
  - without `force`: the waiters a person's `POST /api/load` put there (`synthetic` and no `benchRun`) are answered 503 `unloaded` and removed. Client requests and a benchmark run's loads stay. When nothing is left, the entry and its claim go, as `dropBenchLoads` does (a draining victim returns to ready, `dropClaim`, `queue.go:437-457`). When nothing could be withdrawn because only client requests or benchmark loads wait, the new `ErrQueued` is returned.
  - with `force`: every waiter is answered 503 `unloaded` and the entry goes (`answerEntry`, `queue.go:473-480`).
- New public `Scheduler.UnloadOrWithdraw` in `runner.go`, shaped like `Drain` (`runner.go:838-852`).
- The API's `unload`. The benchmark branch is kept exactly as it is. Otherwise the answer is 200 `{"msg":"withdrawn", withdrawn_queued_loads, cancelled_queued_requests, still_queued}`, or 409 `queued` with a sentence that says to use force. A loaded or not-queued model gets today's answers.

Risk: low. No instance is stopped that is not stopped today. Client requests are cut only with `force`, which already cuts requests in flight. The benchmark path is not changed. Callers that check only the status code (the bench runner, `internal/bench/api.go:453-475`) see 200 as before. A client that unloads, without force, a model for which only client requests wait now gets 409 instead of 200 "not loaded".

### 2.3 Tickets

1. Scheduler: `unloadOrWithdraw`, `Withdrawal`, `ErrQueued`, `UnloadOrWithdraw`, with tests.
2. API: `unload` uses it, plus the runbook paragraph, with tests.

Out of scope: a button for this on the queue page (UI, the mockups decide), the MCP tool's description, and drain of a queued model (`api/drain.go:33` still answers "not loaded").

## 3. C: the greyed-out Load button

### 3.1 Where loads are offered

The new UI loads a model by hand in one place only: the zone panel's "Load a model" (`internal/api/ui/next/views/zones.js:883-907`), which opens the "Load <model> on chosen zones" dialog (`zones.js:707-764`). The owner's decision of 24 Nov is recorded in `internal/api/ui/next/core/modelactions.js:1-15`: loads are made as the Zones mockups draw them, on chosen zones.

### 3.2 What disables it

1. The zone panel's Load button: `disabled: !cur_` (`zones.js:905`). Its title says "Choose a profile first".
2. In the dialog, `go.disabled = !(plan && planFor === sig && plan.action !== 'reject' && sig)` (`zones.js:723`). It is disabled when no zone is ticked, while the plan (`POST /api/plan` with `nodes`) is being read, when the plan could not be read, and when the plan refuses. The verdict box shows the reason; the button itself has no title.
3. The plan refuses a chosen-zones load (`scheduler/runner.go:693-712` `PlanOn`):
   - while the model is loaded, loading, stopping or queued (`pin.go:87-99`);
   - when a ticked zone is unusable (`pin.go:58-83`);
   - when the model cannot fit the ticked zones. The dialog opens with only the panel's own zone ticked, so a model that needs two or more zones is refused until more zones are ticked.

These all work as designed, and the existing test `TestUINextZonesLoad` (`internal/api/ui_zones_test.go:762`) checks them. The zone names the dialog sends resolve on the live pool (checked read-only: agent names equal the view's hostnames).

### 3.3 What is missing (owner's decision)

- **Load with an automatic placement.** The backend's `POST /api/load` without `nodes` (and `POST /api/plan` without `nodes`) places a model as a request would. The UI never offers it. A "Let Potluck choose the zones" choice in the dialog, or a Load action on the model's page, would add it. This is a new control, so the mockups decide.
- **Say why on the button.** Give the dialog's disabled Load button a title naming the reason ("Tick at least one zone", "Reading the plan", "The plan refuses this load: …"). Small, but it changes a page the owner reviews.
- **After B,** the plan's "is queued: unload it" advice can be followed through the API. The UI has no control for a queued model yet.
