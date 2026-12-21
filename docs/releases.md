# Releases

What each release of Potluck (the scheduler, `llm-scheduler`) and its node agent (`potluck-agent`) brings, newest first. The wire details are in the [agent contract](agent-contract.md), the day-to-day steps in the [runbook](runbook.md).

## 0.1.12 scheduler (v116.7) — per-profile node cap (max_nodes)

- No agent, wire, table or llama change; llama stays as served with v116.6 (bec9b8e). Built on v116.6 (390a09c, the probe bind-address fix).
- New optional profile field `max_nodes` (llama only, an int of at least 1; not set = no cap of its own, the setting `max_pool` alone). It is the most nodes one load of the profile may use, **every node of the placement counted: the node that hosts the llama-server and every RPC worker**. The scheduler's machine hosting a load is not a node and is not counted.
- Where it holds (scheduler maxnodes.go):
  - the placer's pool sizes stop at min(max_pool, max_nodes), and the fail-fast capacity check counts only that many nodes, so a need no set of that many nodes can hold is refused at once ("exceeds cluster capacity ... within the profile's max_nodes N");
  - a host added outside the placed nodes (auto host, fewest-stages rule) is not offered when it would take the set past the cap; when that leaves no host, the choice is made again without the cap and held to it, so fewer workers beside an outside host are still found;
  - a final host choice over the cap is refused, so the request waits with the reason ("max_nodes: ... allows at most N nodes (the host and every worker counted), this placement needs M") and a load never starts on more nodes.
- Validation: `max_nodes` below 1, not an int, on a `kind: command` profile, or below the number of `force_nodes` is refused.
- Shown: in the profile document (GET/PUT /api/config/profiles/<id>), the config schema, the profile editor's labels, and in plans: /api/plan and the profiles list carry `max_nodes` and `max_nodes_note`.
- A running load is not marked stale when a new cap still holds its node count; it is when the cap is below it.
- Generic: no fleet values in code. The live config sets `max_nodes: 2` on the Gemma 4 26B/31B profiles after the release.

## 0.1.12 scheduler and agent (v116.6) — the projection probe binds the node's address

- No wire, table or llama change; llama stays potluck-llama-v0.4.7 (bec9b8e0e). Only `agent/` of the release folder changes: agent sha256 `58237324…` (was `ba0a1ef5…`), starter unchanged.
- Fix: the agent runs two launch managers, one for launches and one for projection probes (6.16). `ResolveIdentity` gave the node's address to the launch manager only, so every probe started as `rpc-server --host  --port 50053` (empty host) and exited `start_failed`. This was the "Known" probe item of v116.2.
- It stayed hidden while placements had cached projections. On 2026-12-14 a console memory rollback and a forget of learned needs dropped them, and every new shape queued on "no node can host: waiting for llama.cpp's projection of the placement hosted on a node".
- Now the probe manager gets the address too. A new test checks that a probe's command carries `--host <node address>`; it fails on v116.5 with the empty host.
- Released with the manager repo's Dokploy release.sh; readiness on a copy passed (SERVED UI PASS, 0 ERROR). The bare-metal agents fetched the new agent by themselves; the two Docker agents got `potluck-agent:0.1.12-390a09c` with `docker-agent-update.sh`.
- Known: a probe needs the probe port (50053) open to Potluck on every node. Where it is filtered the probe fails "probe not reachable" and the node gets the 10-minute probe cooldown; the pass then waits for a free node of its kind, as before.
- Live: image llm-scheduler:v116.6-390a09c since 2026-12-14 03:42:06 UTC. Going back: llm-scheduler:v116.5-2c2c798 with programs/0.1.12-pre-v116.6 (and the Docker agents' `potluck-agent-pre-0.1.12-390a09c` containers).

## 0.1.12 scheduler and programs (v116.5) — llama potluck-llama-v0.4.7

- llama potluck-llama-v0.4.7 (bec9b8e0e): speculative drafts roll back in place within the ngram window (change 24); MTP-only profiles keep window 1. Pin commit 2c2c798 changes only `deploy/rpc-build.Dockerfile`.
- Live from 2026-12-14 01:29:25 UTC. Regression check on qwen4-35b (MTP n1): same tokens and speed as v0.4.6 on the same split. Going back: llm-scheduler:v116.4-74964d6 with programs/0.1.12-pre-v116.5.

## 0.1.12 scheduler (v116.4) — load-log compute counted per scheduler reservation

- No agent, wire, table or llama change; llama stays potluck-llama-v0.4.6.
- Fix: internal/instance/loadlog.go summed every "compute buffer size" line. llama.cpp prints a full set on every scheduler re-reservation, and with MTP there are two contexts (target and draft). Desktop CUDA0 compute was counted as 2932 MiB instead of 1466.
- The projection self-check then marked the MTP key and re-planned qwen4 MTP onto desktop-llm + three consoles, where the MTP gain vanished.
- Now compute is grouped into reserve rounds: per scheduler the max, summed over schedulers. Mid-load reads are correct. Known limit: on a single-device load where target and draft share a buffer set, it can undercount by the target's growth between rounds (tens of KiB).
- After the switch, POST /api/needs/forget dropped all six draft-mtp shapes so they re-learn.
- Live settings changed with this release (config, not code):
  - PS5 tier (platform linux-amd64-vulkan) headroom_mib 1024 -> 768. Measured: workers kept at least 3029 MiB MemAvailable during a cold 27.6k MTP request, against a pass line of 1500.
  - qwen4-35b extra_args gain `--spec-type draft-mtp --spec-draft-n-max 1 -ctkd q8_0 -ctvd q8_0`.
- MTP gate, qwen4-35b, production sampling (temp 1.0, top_k 20, top_p 0.95), 4+4 loads, all on desktop-llm + two consoles:
  - decode 63.9-65.6 vs 57.8-57.9 tok/s on 1.1k prompts (+12.6%);
  - tool 70.5-72.4 vs 58.5-59.7 (+20%);
  - 27.6k 58.9-59.8 vs 50.8-52.2 (+15.6%);
  - prefill 338 vs 358 (-6%); time to first token at 27.6k 82 vs 77 s.
  - QA 20/20 questions and 10/10 tool calls. A factory coding A/B (todo app, 14 tests) passed first attempt with and without MTP.
- qwen4-35b-thinking with MTP was measured only, about +13% decode, and stays off.
- Live: image llm-scheduler:v116.4-74964d6 since 2026-12-12 01:48:53 UTC. Going back: llm-scheduler:v116.3-2fb5963 (and remove the 6 MTP args from qwen4-35b and set the tier headroom back to 1024).

## 0.1.12 scheduler and programs (v116.3) — settling wait, llama potluck-llama-v0.4.6

- llama potluck-llama-v0.4.6 (5d6c4406): q8_0 B-reuse 2 rows per workgroup and fused n<=2 chains. The fewest-stages rule waits for a discrete host that is settling after its unload, instead of taking alienware-llm + two consoles.
- Released with the manager repo's Dokploy release.sh; readiness on a copy passed (SERVED UI PASS, 0 ERROR).
- Gate, qwen4-35b, 4 loads, temp 0: all on desktop-llm + two consoles. Decode 55.2-58.8 / 50.6-52.1 at 27.6k, prefill 360-378 / 358-359, time to first token at 27.6k 77 s, tools 4/4.
- Back-test (decode short / 27.6k): qwen3.6-35b:128k-q8 73.8/59.5, qwen3.8-27b:32k-3n 18.2/15.5, qwen3-coder-next:64k 58.3/50.4, qwen3.5-122b:32k 35.1/30.3, gemma-4-12b 38.7/35.9. No regressions.
- Live from 2026-12-11 21:46:31 UTC to 2026-12-12 01:48:53. Going back: llm-scheduler:v116.2-052c3bb with programs/0.1.12-pre-v116.3.

## 0.1.12 scheduler, agent and programs (v116.2) — the placer on llama.cpp's projection, llama potluck-llama-v0.4.5

The release stays 0.1.12, and no table or migration changes. The scheduler, the node agent (sha256 `ba0a1ef5…`) and the llama programs (`0796ad66b4eb4f7b7558b79d0ad931e46def153b`, potluck-llama-v0.4.5, with `llama-fit-params` in the image) move together.

- **What it is for.** Qwen 4 on fewer, better stages. Each node's share is now decided on `llama-fit-params`' projection of the layout itself (model, context, compute, output and host buffers per device), not on an estimate spread over the split. With that:
  - a discrete-GPU host beside fewer workers is tried before more shared-memory nodes (the fewest-stages rule);
  - among the hosts that fit, the set with fewer shared-memory nodes wins, at a smaller stage count and at the same count;
  - a hosted layout's split is balanced for equal room after all charges, at layer granularity;
  - qwen4-35b runs on desktop-llm + two consoles instead of desktop-llm + three.
- **Prodbench through Potluck, qwen4-35b, 4 loads** (v115 in brackets). On desktop-llm + two consoles: decode 55.3-57.4 tok/s on 1.1k prompts (50.8) and 50.2-52.0 at 27.6k (45.1); prefill 363-378 (286) and 358 at 27.6k (264); time to first token at 27.6k 77-80 s (105). Tool calls parse on all four.
  - A load that arrives while desktop-llm is still settling from the previous unload takes alienware-llm + two consoles instead: 51.3 and 44.1 tok/s decode, 346 and 341 prefill.
- **Back-test** (v115 in brackets):
  - qwen3.6-35b:128k-q8: decode 72.1 / 57.7 (70.8 / 57.3), prefill 521 / 447 (521 / 433).
  - qwen3.8-27b:32k-3n: unchanged, 18.2 / 15.6.
  - qwen3-coder-next:64k: 58.1 / 50.3 (56.4 / 49.7), prefill 240 / 299 (225 / 284).
  - qwen3.5-122b:32k now starts and serves on six consoles: 35.1 / 30.3, prefill 153 / 133. On v115 it could only queue.
  - gemma-4-12b now runs on one console instead of desktop-llm + one console. Decode 38.7 / 35.9 (37.9 / 35.3), but prefill 353 / 260 (422 / 311, about -16 %). This is the decode-first trade, and it is kept.
- **Plans.** With the fleet's learned figures wiped, the 36 production profiles go from 23 start / 12 queue / 1 rejected to 35 start / 1 queue. The one that still queues is qwen3.8-27b:64k-2n: its forced two-node set allows no extra host.
- **Settings.**
  - `device_overhead_mib` is set to 128 on live; unset it is 600. It is now only the fixed part per device beside the projected buffers.
  - New: `host_lazy_resident_mib` (default 1280). It is what a host with system RAM beside a discrete GPU is charged for the per-layer token table llama.cpp reads lazily (qwen4's is 10,987 MiB).
  - A host on a shared-memory node is charged that table in full. The fork's `-lm auto` becomes load mode none on a console's Vulkan iGPU (no mmap support), so the table is read into RAM there. A console host is therefore not offered for qwen4.
- **v116 and v116.1 did not hold.**
  - v116 (14:49 UTC) planned qwen4 on four consoles: a need learned on v115's four-node load stopped the fewest-stages check. Fixed in v116.1.
  - v116.1 (15:04): its canary's first load was cancelled at 761 MiB on a console host, because the lazy table was under-charged. Gate load 4 then stopped the scheduler: `node … placed for qwen4-35b while settling`, an extra host offered while still settling. Potluck restarted on its own in 2 s. It was switched back to v115 at 15:36.
  - v116.2 fixes both, and also weighs the discrete host at the same stage count.
- **Known.**
  - The agent's projection probe (`rpc-server` on :50053, new in this agent) never starts: the probe is not given the node's address. Passes wait for a free node as before. Turning the probe on needs :50053 open to Potluck, a firewall decision that is pending.
  - The placer still sizes its first set on the learned need, which holds the fixed costs of the device count it was measured on (a follow-up).
- **Live.** Image `llm-scheduler:v116.2-052c3bb` (base `potluck-base:llama-0796ad6-fit`) with the staged `programs/0.1.12`, live since 2026-12-11 17:42 UTC, on the fleet after kho=off. The desktop-llm and alienware-llm Docker agents run `potluck-agent:0.1.12-052c3bb`.
- **Going back.** `llm-scheduler:v115-1f5932c` together with `programs/0.1.12-pre-v116.2`, `data.bak-pre-v116.2` (it holds `device_overhead_mib` unset), and the Docker agents' kept `potluck-agent-pre-0.1.12-052c3bb` containers.

## 0.1.12 scheduler image and programs refresh (v115) — llama potluck-llama-v0.4.4, context checkpoints kept on the devices

The release stays 0.1.12: no agent, wire, table or migration change. The llama programs and the scheduler image's own `llama-server` move together to `db83191c464620aed2b464bf838f928da4ecfa02` (the potluck-llama-v0.4.4 candidate). The scheduler gains two settings and passes two new flags.

- **What it is for.** Time to first token on a conversation that continues. For a recurrent model the server copied the conversation's state from the devices to the host three times per short request, about half a second each over the network on a 35B model. Now it makes one copy per request and keeps the newest two on the devices that hold the state. The fork's A/B on a 15.7k-token cached conversation: a short follow-up answers in 0.60 s instead of 2.25 s on qwen4-35b (three consoles and desktop-llm), and in 0.39 s instead of 1.78 s on qwen3.6 hosted on a console. Text identical.
- **New settings**, capacity section, fleet-wide, passed for every profile on both launch paths: `checkpoint_near_min_step` (2048, `--checkpoint-near-min-step`) and `ctx_checkpoints_device` (2, `--ctx-checkpoints-device`). 0 leaves a flag off the command line. A profile's own flag in its `extra_args` is passed instead of the setting, and does not change the key of its measurements.
- **Memory the placement does not count yet.** Each device holds `ctx_checkpoints_device` x its share of the model's checkpoint per slot, allocated at the first checkpoint and kept until unload. Measured per checkpoint: 19 MiB on a console for qwen4-35b, 23 to 25 MiB for qwen3.6, 53 MiB for qwen3.8-27b on three consoles, and the whole window for a sliding-window model (320 MiB for gemma-4-12b at 16k). Before the switch every profile that plans a start was checked against the room its plan leaves on each node (33 of 38 have room). Five do not, or keep under 100 MiB, all on desktop-llm's GPU: inkling2-mini-thinking, inkling2-mini:64k-desktop, inkling2-mini-iq3:160k-desktop, qwen3-coder-next:64k and qwen3-coder-next:128k-desktop carry `--ctx-checkpoints-device 0` in their `extra_args` until the placement counts the term. A profile that starts for the first time later needs the same check.
- **Also in the llama build.** Fork changes 14 to 17: run-time scratch reported per backend and estimated by `llama-fit-params` (not used by this scheduler yet), a second round of fused Vulkan ops for Qwen4 decode (18.34 to 18.13 ms per token in the fork's A/B), and the two checkpoint changes. No RPC protocol change: workers of v0.4.3 already serve the device copies.
- **Known, unchanged.** A worker process keeps about 65 MB after its first load and unload, with or without this release.
- **Hand canary of the programs before the switch.** `build 13246 (db83191c4)` on four layouts, no fallback and no error: qwen4-35b (desktop-llm host, three consoles) through three loads and unloads with the workers kept up, a short follow-up in 0.58 to 0.67 s each time, decode 18.1 to 18.3 ms per token on short prompts; qwen3.8-27b on three consoles 0.74 s, one checkpoint 83 ms on the devices against 1,615 ms to the host; qwen3.6 hosted on a console 0.39 s; gemma-4-12b on one console 0.36 s.
- **Live.** Image `llm-scheduler:v115-1f5932c` (base `potluck-base:llama-db83191-fit`) with the staged `programs/0.1.12`, live since 2026-12-11 01:51 UTC; every node had the new programs within 40 s. Fork tag `potluck-llama-v0.4.4`. The five profile exceptions were written right after the switch (an older llama-server refuses the flag, so they must be removed before going back).
- **Prodbench through Potluck** (v114 in brackets; qwen3.8 against v112). qwen4-35b: decode 50.8 tok/s on 1.1k prompts (50.8) and 45.1 at 27.6k (44.5); prefill 286 tok/s on 1.1k prompts (188) and 264 at 27.6k (262). qwen3.6-35b:128k-q8: decode 70.8 (69.8) and 57.3 at 27.6k (56.5); prefill 521 (373) and 433 at 27.6k (430). qwen3.8-27b:32k-3n: decode 18.2 (18.0), prefill 142 (114). The short-prompt prefill figure rises because the server's prompt time no longer holds three state copies to the host; raw prefill on a long prompt is unchanged. Tool calls parse on all three.
- **Measured figures after the llama change.** As on v114, qwen4-35b and qwen4-35b-thinking had no host room until measured on the new build: one window of 4 minutes with `host_overhead_mib` 500, each served and unloaded (166 and 164 MiB measured; 47 s between the unload and the next load), then back to 1024. The 36 production profiles then plan as before the switch: 23 start, 12 queue, 1 rejected.
- **Going back.** `llm-scheduler:v114-d731af2` together with `programs/0.1.12-pre-v115`. The older scheduler does not pass the new flags.

## 0.1.12 programs refresh (v114) — llama potluck-llama-v0.4.3, fused Vulkan ops for Qwen4 decode

The release stays 0.1.12: no agent, wire, setting, table or migration change. The llama programs and the scheduler image's own `llama-server` move together to `a335cea85e9c8ca24b07a5b8cc321db6f5c201a3` (the potluck-llama-v0.4.3 candidate). The scheduler code is v113's.

- **What the llama build brings.** v0.4.2 plus two fork changes, neither of which changes the RPC protocol. Change 13: five more fused Vulkan ops for Qwen4 decode on the consoles (the fork's A/B: 19.05 to 18.31 ms per token on short prompts, -3.9 %; one console stage 4.28 to 4.00 ms of GPU time). Change 12: `llama-fit-params --fit-print json`, not used by this scheduler yet.
- **Output.** Greedy text from Vulkan workers differs from v0.4.2 from the first tokens on (rounding order only). A check on a cached 26.7k-token document gave 20 of 20 answers and 10 of 10 tool calls, against 20 of 20 and 9 of 10 on v0.4.2. Setting `GGML_VK_DISABLE_FUSION_MAT_VEC_POST`, `_MAT_VEC_GLU`, `_MAT_VEC_GATE_ADD`, `_MOE_SUM` and `_RMS_NORM_SCALE` on a worker gives v0.4.2's output from the new program.
- **Hand canary of the programs before the switch.** qwen4-35b layout (desktop-llm host, three consoles): `build 13222 (a335cea85)`, decode 18.3 ms per token on short prompts, 20.1 ms at 27.6k, 21.0 ms at 51.9k. qwen3.6 layout hosted on a console: 13.9 ms per token.
- **Live.** Image `llm-scheduler:v114-d731af2` (base `potluck-base:llama-a335cea-fit`) with the staged `programs/0.1.12`, live since 2026-12-10 20:49 UTC; every node had the new programs within 35 s. Fork tag `potluck-llama-v0.4.3`.
- **Canaries and prodbench through Potluck.** qwen4-35b hosted on desktop-llm over three consoles: `build 13222 (a335cea85)`, 50.8 tok/s on 1.1k prompts (48.0 on v112), 44.5 tok/s at 27.6k (43.8), 41.2 tok/s at 51.9k (39.7), prefill unchanged (262 and 239 tok/s), the tool call parses. qwen3.6-35b:128k-q8 hosted on a console: 69.8 tok/s short (68.9), 56.5 tok/s at 27.6k (55.9), 46.8 tok/s at 51.9k.
- **Measured figures after the llama change.** qwen4-35b had no host room until measured on the new build: one window of 3 minutes with `host_overhead_mib` 500, one request each for qwen4-35b (measured 146 MiB) and qwen4-35b-thinking, then back to 1024. qwen4-35b-thinking has started since then for the first time since 12-05; no host figure was stored for it. qwen3.8-27b:64k-3n, which started with 10 MiB to spare before, now waits (its console host is short by about 30 MiB; the Vulkan programs are 14 MB larger).
- **Going back.** `llm-scheduler:v113-bc5ca09` together with `programs/0.1.12-pre-v114`.

## Scheduler v113 — observability records and transaction ids

The release stays 0.1.12: scheduler only. The agent, the programs, the wire, the settings and the tables do not change (the agent rebuilt bit-identical, bb67eb56).

- **What it adds.** With central logging on, Potluck writes structured records to the existing `potluck-logs` VictoriaLogs through its own relay: `source=event` (every history event, plus the new `placementChosen`), `source=request` (every finished request, no text) and `source=stats` (each machine every 10 s, with phase and thermal figures). They carry `request_id`, `instance_key`, `session_id` and `cause_request_id`, so one request can be followed to its load and the machines' figures while it ran. Every record has the standard base fields (`internal/logschema`): `host`, `service`, `role`, `level`, `level_from`; the stream is `host,service,source`. Runbook: "Observability records and transaction ids".
- **Relay.** Journal and agent lines get the node's launch stamped only when the batch is fresh (2 min quiet after a start or a refused push, bodies under 16 KiB, launch seen for 10 s). `GET /api/status` `logs.records` has the record writer's queued, sent, dropped and failed figures.
- **Live.** Image `llm-scheduler:v113-bc5ca09` (base `potluck-base:llama-c961d0e-fit`), live since 2026-12-10 19:40 UTC.
- **Canaries.** qwen4-35b on desktop-llm over three consoles, 46.8 tok/s; qwen3.6-35b:128k-q8 hosted on a console, 69.7 tok/s. Both left a full trace in the store: request, `placementChosen` and `loadStarted` with the request as cause, `loadFinished`, stats in phase `serving` on every machine of the load, `instanceUnloaded`, under one `instance_key`. No record dropped.
- **Going back.** `llm-scheduler:v112-defed1b` together with `programs/0.1.12-pre-v113` (identical programs). The records already stored stay and age out with the store's retention.

## 0.1.12 programs refresh (v112) — llama potluck-llama-v0.4.2, RPC delta upload

The release stays 0.1.12: no agent, wire, setting, table or migration change. The llama programs and the scheduler image's own `llama-server` move together to `c961d0e7d83c49a67e703e292d26fc4fc8a0713b` (potluck-llama-v0.4.2).

- **What the llama build brings.** v0.4.1 plus the RPC delta upload: a new command 26, used only when both ends set its HELLO bit, so it is byte-identical in output. The fork's A/B measured decode 13 % faster at 27.6k context and 20 % at 52k.
- **Live.** Image `llm-scheduler:v112-defed1b` (base `potluck-base:llama-c961d0e-fit`) with the staged `programs/0.1.12`, live since 2026-12-10 15:41 UTC; every node had the new programs within 8 s.
- **Canaries.** qwen4-35b hosted on desktop-llm over three consoles: `build 13208 (c961d0e7d)`, host last, 47.7 tok/s on a short prompt, 42.0 tok/s at 26.9k prompt tokens, 40.8 tok/s at 56.7k. qwen3.6-35b:128k-q8 hosted on a console: 69.2 tok/s on a short prompt.
- **Measured figures after the llama change.** As at v111, qwen4-35b had no host room until measured on the new build: one load with `host_overhead_mib` 500 (measured 154 MiB), then back to 1024. No other production profile needed it. See `deploy/scripts/release/plan-profiles.sh`.
- **Going back.** `llm-scheduler:v111-620e64f` together with `programs/0.1.12-pre-v112`.

## 0.1.12 programs refresh (v111) — llama potluck-llama-v0.4.1

The release stays 0.1.12: no agent, wire, setting, table or migration change. The llama programs of the release and the scheduler image's own `llama-server` move together to the fork commit `128216897284863bbf1e89d9f80f6e426332a3de` (potluck-llama-v0.4.1).

- **What the llama build brings.** The fork's changes 8 to 10 on top of v0.4.0: the Vulkan q8_0 sparse flash-attention gate at 2x (was 16x; `GGML_VK_FA_SPARSE_MIN_RATIO_Q8` overrides it), the qwen4exp hop, and a batched SUPPORTS_OP. The RPC protocol stays 11.0.0 with 101 operations.
- **Live.** Image `llm-scheduler:v111-620e64f` (base `potluck-base:llama-1282168-fit`) with the staged `programs/0.1.12` (llama-server and rpc-server for Vulkan and CUDA; agent and exporters unchanged), live since 2026-12-10 11:50 UTC. Built and checked with `deploy/scripts/release/` (`stage-llama.sh`, `build.sh`, `readiness.sh`, `switch.sh`) from clean clones. Every node had the new programs within 10 s.
- **Canaries.** qwen4-35b hosted on desktop-llm over three consoles: `build 13202 (128216897)`, `--device RPC0,RPC1,RPC2,CUDA0`, 46.7 tok/s on a short prompt (40.9 the hour before on v0.4.0). qwen3.6-35b:128k-q8 hosted on a console over two consoles: `--device RPC0,RPC1,Vulkan0`, output layer on the host, 69.1 tok/s.
- **Measured figures after a llama change.** Host overheads and device figures measured on another llama build are not trusted, so a host on a node plans with `host_overhead_mib` until a load measures again. qwen4-35b then had no room on any node (desktop-llm short by 175 MiB) and would have waited with nothing to measure it. It was placed once with `host_overhead_mib` 500 (measured on the new build: 146 MiB), then the setting went back to 1024. The other production profiles planned as before.
- **Going back.** The previous image `llm-scheduler:v110-620f2d2` together with `programs/0.1.12-pre-v111` (host and workers must match).

## 0.1.12 scheduler image and agent build (v110) — the host's device named last, so the logits stay on the host

Scheduler image and agent build. One new setting and one new profile field, both off by default (off = the new order); one new optional wire field and capability word; one new optional field in the learned-need rows (no table or migration).

- **Why.** llama.cpp puts the output layer on the LAST device of `--device`. Potluck named the host's own device first (`CUDA0,RPC0,...` or `Vulkan0,RPC0,...`), so the output layer sat on the last worker and every decoded token's logits (n_vocab x 4 bytes: about 1 MB for qwen4's 248k vocabulary) came back over 1 GbE: about 8.5 ms of a 31.7 ms token on qwen4 across three consoles. `--backend-sampling` showed the cost (31.7 to 22.7 ms) but is off for any grammar, so tool calls never gained. Upstream llama.cpp itself puts RPC devices first by default for this reason.
- **What changes.** A split load names the host's device last: `--device RPC0,...,RPCn,<host device>`, with its `--tensor-split` weight moved to the end. Scheduler-hosted loads (`internal/instance` `llamaArgs`, and the `llama-fit-params` projection, which shares it) move the local device last. Node-hosted loads send `host_device_last: true` (agent contract 6.15) to an agent that advertises `host_device_last`; the agent builds the order. Potluck's own model is unchanged: the host stays placement node 0, the split is computed in placement order (host reserve included), and only the argv is reordered at the end. The load log is matched by device name and endpoint, so per-node figures map to the right nodes in either order.
- **Only where the output lands on the host.** llama.cpp gives the output layer one of the n_layer+1 split slots; named last, the host takes it only when its split share is above 1/(n_layer+1) (n_layer = the model's `block_count`). A host with a smaller share (a weight of 0, or a weight clamped to 1 against budgets in the thousands) keeps the old order, and the load is recorded and charged as the old order. When the model's header or tensor list cannot be read, the old order is kept too.
- **Memory.** The host's device now holds the output weights (about 420 MiB for qwen4-35b) and the logits of the prompt graph in its compute buffer (n_ubatch x n_vocab x 4 bytes: about 485 MiB for qwen4 at the default ubatch of 512); the last worker no longer does. An estimated share on the host's device (no measurement, no projection) is raised by both: the output weights from the model's GGUF tensor list (`output*` tensors, or `token_embd.weight` for tied embeddings), the vocabulary from that tensor's second dimension, and the ubatch from the profile's `-ub`/`--ubatch-size` (default 512, at most `-b`). The figure is in the host's `expect_mib`, so the agent's would_not_fit check and the shared-memory floor see it; with a split from the budgets the host's weight is reduced by it too. Per-node figures are stored with the device order they were measured in (`device_order` in the learned-need row; a `host_last` row keeps them under `nodes_host_last`, not `nodes`) and are used only for a load in the same order, so the first load in the new order is planned on the estimate (or a projection: its key holds the argv, so old projections are not reused) and measures its own. The total need does not depend on the order and is kept.
- **Turning it off.** The setting `host_device_first: true` (Settings, Agents group) gives every load the order before at once (no restart; loaded models keep their order until reloaded). A profile can ask for it alone with `host_device_first: true` (a loaded model of that profile is then stale and reloads at its next load).
- **How nodes get it.** Scheduler-hosted loads change with the scheduler image. Node-hosted loads (consoles, the PC hosts) change only after their agents run this agent build: bare and RAM-only agents fetch the served agent binary from `programs/<release>/agent/` when it differs (agent contract 5.4); a Docker node needs its image rebuilt with the new binary. Until then those loads keep the old order, and Potluck knows it (no capability word, no field sent, figures stored as the old order).
- **Check.** `/running` shows `--device RPC0,...,CUDA0` for a server-hosted split load; the host launch's command in the agent's status shows `--device RPC0,...,Vulkan0`; the host node's load-log figure rises by about the output layer and the last worker's falls by as much; decode ms/token falls.
- **Live.** Image `llm-scheduler:v110-620f2d2` (commit 620f2d2, built from a clean clone with `deploy/scripts/release/build.sh`; readiness on a copy of live passed), live since 2026-12-10 10:28 UTC; the release folder 0.1.12 keeps its llama build (cd0148a) and exporters, only `agent/` changed (agent sha256 bb67eb56...faca6). The two Docker CUDA agents got image `potluck-agent:0.1.12-620f2d2` (their running image plus the new binary, `docker-agent-update.sh`) before the switch; the six console agents fetched the new binary by themselves within 15 s of the switch. Canary (qwen4-35b hosted on desktop-llm over three consoles): `--device RPC0,RPC1,RPC2,CUDA0`, `sched copies = 4`, the output layer on CUDA0 (host model buffer 2838 MiB against 4128 MiB in the old order, the host's split weight lowered by the output), measured 26743 MiB in all (the old order: about the same); decode 24.4 ms a token (40.9 tok/s) on a short prompt, against about 30 tok/s before; a tool-call request answered correctly at 39.7 tok/s. Not exercised live: a server-hosted split with the OMEN's own device (the OMEN is switched off for hosting) and a console host (no profile places one today); both are covered by the tests.
- **Going back.** The previous scheduler image (and agent build). A row measured in the new order keeps its per-node figures under `nodes_host_last`, which an older image does not read: it sees the total only and plans those profiles by split fraction until a load measures again. Nothing needs forgetting. The setting and profile field `host_device_first` are dropped by an older image's tolerant read of the stored configuration.

## 0.1.12 scheduler image — a PC can host, a switched-off machine takes no load, a load with no host waits

Scheduler image only: no agent, program, wire, setting, table or migration change.

- **Two earlier builds of this change were stopped at the release gate** (a PC host had no memory budget; a PC did not report its free RAM and the second file of a split model was not read) and fixed before this release.
- **Switched-off machines take no load.** An excluded (`exclude_nodes`) or paused node is not a worker and is not a candidate host: it takes no new loads and does not host a model's `llama-server`. When the scheduler's own machine is excluded or paused, a `host: server` profile or a `host: node` profile whose placement includes the scheduler's machine no longer fails with an error; the request waits in the queue (`heldHostWaits`, "no node can host"). The request stays queued until a node can host, the machine is brought back online, or the request times out (`queue_timeout`). A load that times out while waiting for a host is answered 503.
- **PC hosts.** When no placed node of a server-hosted placement can host (`autoHost`), the scheduler looks at all online idle nodes outside the placement (`extraHosts`, `hostauto.go`). A node is excluded from extra-host consideration when it is not online, paused, excluded, agent-held, busy with another instance, or cannot host for memory/reason. If the profile has no forced `tensor_split`, the scheduler adds the best candidate as an RPC worker (a PC node) and runs the host launch on it. The PC host is charged system RAM for its input layer (`hostInputMiB`, read from the model's GGUF tensor list) plus 4096 MiB reserve (`hostReserveMiB`, for checkpoints and the prompt cache); discrete-GPU nodes use this RAM room as the primary sort key (GPU room is the tie-break). Shared-memory nodes are ranked by GPU room. The scheduler's machine hosts only when no extra host fits and it is not switched off. If the server is switched off and no host fits anywhere, the request waits.
- **Scheduler machine exclusion in membership fleet only.** When `membership` is `fleet` (legacy), the scheduler's machine is the only possible host and `exclude_nodes` only keeps layers off it (the rule before agents). The new "no load" behavior for the server's own machine applies only when `membership` is `agents` (the default since build-92).
- **Known limits.** An extra host is not offered when the profile has a forced `tensor_split` (the split weight is fixed and does not account for the added node). A profile that forces the scheduler's machine and a node (two nodes, one is the local node) is not auto-hosted. A placement is not re-made when the chosen host fails after launch: the load fails with the agent's reason.
- **Going back:** the previous scheduler image.

## 0.1.12 scheduler image — forced profiles hosted on a console, the host's input layer counted

Scheduler image only, after v106: no agent, program, wire, setting, table or migration change. Rides the next release; `auto_host` stays off until its canary passes.

- **Forced profiles.** With `auto_host` on, a profile forced to two nodes or more that says nothing about its host (qwen3.5-122b:*, qwen3-coder-next:*-q8, qwen3.8-27b:*-2n/-3n, qwen3.6-35b:*-q8, the p-*/bench-* split profiles) is hosted on one of its forced nodes by the same rule as an automatic placement, instead of a host on the scheduler's machine that holds no layers. The chosen node is first in the force list and in the split for that load; its `tensor_split` weight moves with it. `host: node` with `force_nodes` keeps the first forced node with no fallback; `host: server` keeps the scheduler's machine; a profile forced to one node is unchanged (machine-pinned profiles such as `*-desktop`, `*-alienware` already say `host: node`). Chosen-zones loads (`nodes`) follow the same rule. Put `host: server` on a benchmark profile whose figures must stay comparable with OMEN-hosted runs.
- **The host's input layer (from the v106 canary C2).** llama.cpp keeps a model's input layer (the tensors outside the blocks and the output layer) in the host process. qwen4-35b's is 11.3 GB (`per_layer_token_embd` 10,987 MiB + `token_embd` 273 MiB); the C2 console host allocated it beside its 7.2 GB share and ran out at 37 % of the load, 2.8 GB below a plan that charged 1,024 MiB. A host on a shared-memory node is now charged `host_overhead_mib` plus the input layer, read from the model's GGUF tensor list (all shards), until that shape and device count is measured there (`host_overhead_source: setting_plus_input_layer`). Discrete-GPU nodes keep the setting (the input layer, like `-ncmoe` expert layers, is in system RAM there, which no node figure counts). This applies to every console host, `host: node` profiles included.
- **The host's share is reduced.** With a split taken from the nodes' budgets (no `tensor_split`), the chosen host weighs its budget less that charge, so it takes fewer layers and the workers more. A node hosts only when its row and every worker's row keep `remains_mib >= 0`. qwen4-35b on three consoles now falls back to the scheduler's machine with the reason in `host_choice`; an explicit `tensor_split` is kept as written.
- **Known limits.** The host's CPU compute buffer and output are still covered by `host_overhead_mib` (180 MiB logged for qwen4-35b at 128k on 3 devices). Expert layers a console profile offloads to the CPU are not in the estimate (the first reading covers them). A placement is not re-made for the host: when no node of the server-hosted placement can host, the scheduler's machine does.
- **A host reads Hosting, not Switched off (the owner, 5 Dec).** The dashboard showed the scheduler's machine as "Switched off" while it hosted qwen3.6-35b and qwen4-35b (llama-server there with `--rpc` to the consoles, qwen4-35b's 11.3 GB input layer in its RAM): exclude_nodes keeps it from being a worker, not from hosting. A zone that hosts a loaded or loading model (the scheduler's machine for `host: server`, a console for `host: node`) now reads **Hosting** on the Zones page, its zone panel, the Overview's zones and the Placement preview's zone picker, with the models, the host memory their load logs showed (`instances[].host_memory`), the checkpoints and prompt cache note (`server_host_memory` / `node_host_memory`) on hover, its worker share if any, and "not a worker (exclude_nodes)" or "not accepting models". It is counted in use (loading while every hosted model loads) in `zone_state`, the counts of `GET /api/nodes` and `/api/health`, MCP `list_zones` and the availability hours, so its uptime now counts. `GET /api/nodes` and `/api/status` agents carry `hosting` (profile, state, `host_memory_mib`) and `hosting_note`. "Switched off" stays for a zone that neither works nor hosts.
- **Going back:** the v106 image reads the same configuration.

## 0.1.12 scheduler image — a console host chosen at load time

Scheduler image only: no agent, program or wire change (a chosen host gets the same host launch as a forced one, agent contract 6.15). One new setting, one profile rule relaxed, no table or migration.

- **What changes.** Any zone can now be a load's host or one of its RPC workers. A profile without `force_nodes` that says `host: node` (before: refused, "host: node requires force_nodes"), or that says nothing about its host while the new setting `auto_host` is on, is placed as before; when the load starts, the scheduler picks its host among the placed zones. A zone can host when its agent offers `host_launch` and its memory row keeps `remains_mib >= 0` with the host process added (`host_overhead_mib`, or the overhead measured there) and the margin met; the one with the most room left hosts and becomes the first device. When none can, the scheduler's machine hosts, as before. A placement that uses the scheduler's own machine is always hosted there.
- **The rest is the forced rule.** The load runs as a `host: node` copy of the profile: `expect_mib` with the host overhead, the need shape `host=node` (its own learned needs, borrowing the server-hosted measurement until it has one), host overhead readings, the load timeout over every node, the per-launch key, the leases. The configured profile is unchanged and not reported stale; its next load chooses again.
- **`host: server`** keeps a profile on the scheduler's machine whatever `auto_host` says. **A forced profile** keeps its rule: `host: node` with `force_nodes` hosts on the first forced node with no fallback; without `host: node` it is server-hosted. A chosen-zones load (`nodes`) of a `host: node` profile is hosted by the first chosen zone, as `force_nodes` would.
- **`auto_host`** (default off). Off, nothing changes for a profile that does not say `host`.
- **Where it shows.** `GET /api/profiles` and `POST /api/plan`: `host_auto: true` and `host_choice` (which zone and why, or why the scheduler's machine), with `host`, `host_node` and the memory rows of that choice. The `loadStarted` event has `host_choice` (`on_node`, `host`, `why`); the log has "host chosen".
- **Fixed on the way.** The split skew margin on a host node no longer subtracts the host overhead: before, on a multi-node `host: node` placement planned with `split_skew_margin` (no `margin_measured_mib` / `margin_estimated_percent`), the margin came out negative by the overhead and `remains_mib` did not count the host process. Installs with the margin settings set (as the live one) are not affected.
- **Known limits.** The placer still picks the zones for the server-hosted need and splits by their budgets; the host's tensor-split weight is not reduced by its overhead, so a set with no room for the host on any zone is hosted on the scheduler's machine rather than re-placed. A node-hosted load has no stall rule (only its load timeout), and is stopped at a scheduler restart (0.1.9 known limits). A chosen host whose agent refuses the launch fails that load (no retry on the server); the next request plans again. `node_memory_projection` does not project a node-hosted load.
- **Before turning it on.** Port 50061 open on every console to the scheduler's address, and 50052 between consoles (the host connects to its workers). `load_timeout` on large split profiles.
- **Going back:** the previous scheduler image. A configuration that has `auto_host` or a `host: node` profile without `force_nodes` is refused by it: first set `auto_host` to false (a false value is not written, so the key is gone) and give each `host: node` profile without `force_nodes` its zones or drop its `host`. Learned needs stored under the `host=node` shape stay and are used again by a later image.

## 0.1.12 scheduler image and programs refresh — load with automatic placement, comparing two benchmark runs, Settings groups in the side menu, Qwen4 llama build

The release stays 0.1.12: no agent, wire, setting, table or migration change. A new scheduler image, and the llama programs of the release rebuilt from a newer fork commit that adds the Qwen4 model architecture.

- **A newer llama build** (`de949da2fc655e7956411c4c28a27d7bf8952c7e`): the fork's `potluck` line with two upstream commits for Qwen4 models (fork change 6). The llama RPC protocol stays 11.0.0 and the operation count stays 101, so the consoles keep running `rpc-server` as workers; host and workers of a load must still come from this one build. `builds.llama` in `programs/0.1.12/release.json` and the scheduler's own `llama-server` (its base image, `deploy/rpc-build.Dockerfile`) move to it together. Figures stored from the previous build count as another llama build's (for example a restored host or device overhead may then only raise its setting).
- **Load a model with automatic placement.** The Zones page's Load dialog gets a "Where" choice: "Any zone" plans and loads with no zones named, so the scheduler places the model as it does for a request; "Only these zones" loads on the ticked zones as before. A "Load a model" button on the Zones page opens the dialog on "Any zone" with a profile picker. Every load still needs the dialog's comment.
- **Zones list at every width.** The headings stay over their columns: below about 1005 px the 24-hour strip is left out, below about 586 px Temp and Uptime too, so the list never scrolls sideways.
- **Settings groups in the side menu.** The groups (Timing, Capacity, Safety, Agents, Workers, Runtime, API, Health, Retention, Central logging, Benchmarks, Recovery, Fleet) are entries under Settings in the side menu while the Settings page is open, with the same marks as the page's former list (the "differs from the default" dot, unsaved-edits badge, the count of settings or search hits). The page shows one group full width at a time; on a phone they are in the menu drawer.
- **Benchmarks settings.** The Benchmarks group under Settings shows what the retention days would trim now and what was trimmed, and Not startable is a list of names with checkboxes; no new route, nothing stored differently.
- **Compare two benchmark runs side by side.** A page `#/benchmarks/runs/compare/<a>/<b>` (A and B are run ids or numbers), opened from the Overview's Compare column or from Compare and Compare two, which open a picker of runs. It shows the two runs' environments (same or differs), then one card per benchmark use with each figure in run A, run B, the difference and the percentage, and the uses measured in only one run. Plain numbers, no judgement. API: `GET /api/bench/compare?a=<run>&b=<run>` (a run by id or number) answers the same comparison. Computed on each request from the recorded runs; nothing stored.
- **How nodes get the programs.** Replace `llama-server` and `rpc-server` in each platform folder of `programs/0.1.12/`, write each folder's new `SHA256SUMS`, set `builds.llama` in `release.json`, and start the new scheduler image. Every agent registers again; a node whose held programs differ from the new sha256 downloads them while idle (agent contract 5.3); no agent update and no new Docker agent image.
- **Check:** `curl -s $H/api/system | jq .programs` (served, no error), every node `programs_ready: true` in `/api/nodes`, and a model split across consoles loads and answers.
- **Going back:** the previous scheduler image and the previous programs folder together (the host and the workers must match); nothing stored changes.

## 0.1.12 scheduler image — the client of each request in the request log

Scheduler image only: no agent, program or wire change. One new column in the request log. Design: [the client of each request](design/request-client-label.md).

- **What changes.** Each request row names the program that sent it, from what a standard OpenAI-compatible request already carries: the body's `user` field when it is 1 to 64 characters of letters, digits, `.`, `-`, `_`, `:` or `/`; else the first product of the `User-Agent` header, lowercased, with a word version joined (`OpenAI/Python 3.63.0` is `openai-python`, `curl/8.17.0` is `curl`); else nothing. Nothing is added to or removed from what goes to the model server: the body and headers are passed on as before. The name never changes how a request is handled, queued, placed or allowed.
- **API.** `GET /api/requests` and `GET /api/requests/{id}` carry `"client"` (left out when empty). `GET /api/requests?client=<prefix>` lists the rows whose client starts with the prefix; a prefix that is not a valid name is a 400.
- **Requests page.** A "Client" column after "Sent by". The name is a link that narrows the page to that client (`#/requests?client=<prefix>`); a name over 16 characters is cut at its end, whole on hover.
- **Data.** The request log (`usage.db`) gets the column `client` through migration step 2 of its own ledger (`request_client`).
- **Going back:** the previous scheduler image. It knows only step 1 of that ledger, so it treats the file as written by a newer scheduler and keeps its request log off: nothing is lost, the file is kept as it is, and request history pauses until a build that knows step 2 runs again. Everything else works as before.

## 0.1.12 scheduler image — a node's last ready model file kept across a scheduler restart

Scheduler image only: no agent, program, wire, setting or API field change. One new table with its own migration ledger. Design: [the file-cache view after a scheduler restart](design/file-cache-after-restart.md).

- **What changes.** The scheduler stores, per node, the model file of the last load that became ready there, with the node's kernel boot id at that time (table `needs_last_file`, ledger `needs_lastfile_migrations`, in the learned-needs store). After a restart a stored file is used only while the node reports the same non-empty boot id; a load that becomes ready in the new run replaces it.
- **What it is used for.** Only what the in-memory fact was used for before: ordering nodes that already fit inside a class of equal nodes (a warm node first), and the reload-from-cache line of a plan (`/api/profiles` `reload_from_cache[]`, the model pages). No fit, accept, queue or refuse decision reads it. Before, every node showed "nothing loaded on this node since the scheduler started" after each restart.
- **Data.** `needs_last_file` (node, file, boot id, time), one row per node; rows of nodes that left are kept.
- **Going back:** the previous scheduler image. It never looks at the new table or its ledger, and opens the store as before (covered by the store tests); the rows stay for the next start of this image.

## 0.1.12 scheduler image — unloading a queued model, why a queued load evicts nothing, pages at phone width

Scheduler image only: no agent, program, wire, setting, table or migration change. Design: [queued loads and the manual load](design/queued-loads-and-manual-load.md).

- **Unload of a queued model.** `POST /api/unload` on a model that is not loaded but waits in the queue withdraws the loads a person queued with `POST /api/load` and answers 200 `{"msg":"withdrawn", ...}` with the counts; a model that is neither loaded nor queued still answers "not loaded". Requests waiting for the model and a benchmark run's own loads are not withdrawn; when only such entries wait, the answer is 409 `queued`; with `force` every waiting entry is answered 503 and withdrawn.
- **Why a queued load evicts nothing.** When the planner finds an idle model it could unload but holds the eviction back (the model's hold, requests in flight before `drain_after`, a no-auto zone, the tight-fit rule, the reservation gate, a zone just released, the host's conversation memory), the queue entry's `wait_reason` in `GET /api/status` ends with "; eviction held back: ..." and the log has one Info line per queued load and reason. Diagnostics only: no placement or eviction decision changes.
- **Pages.** Settings has no page heading; the Benchmarks menu no longer lists Settings; the Runs page drops the empty Coding view and shows its views as pills. At phone width the Report, Zones, Tiers and Runs pages no longer scroll sideways: wide tables scroll in their own box, and the Runs table keeps all its columns.
- **Going back:** the previous scheduler image; nothing stored changes.

## 0.1.12 scheduler image and agent build — host overhead on discrete-GPU host nodes

Same release (0.1.12), same llama build, same agent contract and wire; no new setting, table or migration. Design: [host overhead on discrete-GPU nodes](design/host-overhead-on-discrete-gpu-nodes.md).

- **Agent.** A discrete NVIDIA GPU's live `free_mib` leaves out the driver-reserved memory (nvidia-smi `memory.reserved`), so it now equals nvidia-smi's own free figure; before it was total less used. Idle and loaded it is lower than or equal to before.
- **Scheduler, readings.** On a host node with a discrete GPU, the host-overhead reading taken one averaging window after ready is no longer stored. Instead the highest reading of the cycle is stored, with cause `normal_cycle_high`, when the instance stops normally after serving at least one request. Held checkpoints are no longer taken off a GPU drop on such a node. Unified-memory nodes keep the earlier rules.
- **Scheduler, plans.** On a discrete-GPU node a stored figure below `host_overhead_mib` is used only when it came from such a cycle, on the current llama build, and while `fill_reserve_kib_per_token` is on; otherwise the plan charges the setting. A figure at or above the setting is used as before.
- **API.** `GET /api/needs` host-overhead rows carry `why` when a stored figure is not used.
- **How nodes get it.** Restart the scheduler with the new image. Bare and RAM-only agents fetch the served agent binary when it differs (agent contract 5.4) only if `programs/0.1.12/agent/` is replaced; the change matters only on NVIDIA nodes. A Docker node runs the binary in its image: build the image again with the new agent binary and start the container from it.
- **Going back:** the previous scheduler image and, on a Docker node, the previous agent image. An earlier image treats a row stored with cause `normal_cycle_high` like any other stored figure, so a figure below the setting would then lower the charge on that node without the fill-reserve condition; set `host_overhead_setting_only` when going back if that matters.

## 0.1.12 programs refresh — CUDA programs also for compute capability 7.5

No scheduler image, no agent, no wire, configuration or database change; the release stays 0.1.12 and its llama build stays `81fc5e87f32de8ab7dc3b0eb85d161c889e73db3`.

- **What changes.** The `linux-amd64-cuda` folder of `programs/0.1.12/` gets the `llama-server` and `rpc-server` of fork release `potluck-llama-v0.3.3`: the same source commit as `potluck-llama-v0.3.0`, built with a recipe that compiles GPU code for compute capability 7.5 as well (RTX 20 series; before: 8.6, 8.9 and 12.0 only, so on a 7.5 card `llama-server` stopped at the first kernel with "no kernel image is available for execution on the device"). Their `--version` names the same commit and build number, so the same-build rule, the host program and every stored need are unaffected. The fork's manifest records the recipe commit beside the llama build.
- **The Vulkan folder is unchanged.** Keep its files as they are: they come from the same source commit.
- **How nodes get it.** A release is loaded when the scheduler starts, so restart the scheduler (same image) after replacing the files and writing the folder's new `SHA256SUMS`. Every agent registers again; a CUDA node whose held files differ from the new sha256 downloads them while idle (agent contract 5.3); other nodes download nothing. A Docker node needs no new image: its programs live in its data volume, not in the image.
- **Check:** `curl -s $H/api/system | jq .programs` (served, no error) and, per CUDA node, `programs_ready: true` in `/api/nodes`.

## Unreleased — Scheduler image: per-node memory projected by llama.cpp (opt-in)

No agent change, no new port, no agent contract change. One new setting, off by default; two new tables; one new history event type. With the setting off nothing in the decisions, the plans, the API output or the stored data changes.

- **What it fixes.** A split model's figure on each node is the whole need x the node's split fraction until a real load on the same node set and split has measured it. For a model whose memory does not follow its layer split (for example one whose stored layers run more than once), that figure can be far off on every node: a load that fits is refused, or one that does not fit is sent.
- **`node_memory_projection`** (`off` | `forced` | `multi_node`, default `off`): before the first load of a split placement with no per-node figures of its own, the scheduler runs `llama-fit-params` (`fit_params_bin`, default `llama-fit-params`, the same llama build as `server_bin`) with the host's real arguments plus `--fit off --fit-print on`, against worker launches it starts on the nodes for that purpose without `expect_mib` and stops right after. Its per-device model, context and compute figures, plus the device runtime (`device_overhead_mib` until a residual is measured on that node), become the node's share: in the reservation rule, the forced fit checks and `expect_mib`. `forced` projects profiles with `force_nodes` and `tensor_split`; `multi_node` also automatic placements with a fixed split. A host on a node (`host: node`) is not projected.
- **Ranks.** Figures measured by a real load on the same node set and split come first, then a projection, then the split fraction. A projected share takes `margin_measured_mib` and no split skew margin.
- **Never less safe.** A pass runs only while every node of the placement is free; it never unloads anything for that. A missing tool, a tool of another llama build, a failed launch, a non-zero exit, a timeout (60 s), unreadable output, a wrong device count or device name, model sizes that do not add up to the model file (within 2% or 128 MiB), or a profile whose `extra_args` name a second model file or a `--fit*` flag: the projection is not used, the plan says why, and the load is planned on the estimate as before. A failed run is not repeated for the same node set, split, model file and llama build until the scheduler restarts.
- **Measured afterwards.** A load planned with a projection gives no per-device overhead reading; it gives the node's device runtime residual (what the node gave up less what was projected there), kept per node and llama build, which replaces `device_overhead_mib` in that node's projected shares.
- **Where to see it.** `POST /api/plan`: `memory.projection` (`state`: used, none, not_run, running, failed, untrusted; `reason`) and, on a projected row, `basis: projected`, `projected_model_mib`, `projected_context_mib`, `projected_compute_mib`, `runtime_mib`, `runtime_source`. `GET /api/needs`: `projection` (the kept projections and residuals). `GET /api/system`: `programs.fit_params` (`bin`, `available`, `build`, `error`). History: `nodeMemoryProjection` events; the residual is a `learnedNeed` event. Only present with the setting on.
- **Image.** `deploy/rpc-build.Dockerfile` also builds `llama-fit-params` from the same llama.cpp commit and installs it in `/usr/local/bin`; a commit without that program still builds, and the tool is then reported missing.
- **Data.** `needs_projection` and `needs_projection_residual` (ledger `needs_projection_migrations` v1). Forgetting a shape forgets its projections. Earlier images never look at them.
- **Going back:** set `node_memory_projection: off` (plans are today's at once), or run the image before (it ignores the two tables and the two settings keys).

## build-92 — Scheduler image: walk-through page fixes, and a generic product

No agent change, no new port, no table, no new setting key, no API field renamed, no migration. One default changes (the node source, below). Two parts.

### Pages: the walk-through fixes

- **The gear opens Settings** (W4). Its menu: Settings, Profiles, Test profiles, Tiers and zones, Placement preview, Audit, About, with Logs last.
- **Benchmarks Overview** (W3): Recent runs comes before Latest result for each model. Run again is offered on a direct run (only a recipe's run is greyed); a cancelled run is marked grey; memory under 1 GB is said in MB.
- **One rule for font weights** (W3): every weight in the style sheet is one of seven named weights (body, label, strong, number, button, heading, title); figures in the mono face are regular, not bold.
- **The model panel is calmer** (W1): host memory in one sentence, the per-profile figure in the Restore points column, the logged file name on hover; "Make standard profiles" opens from the model's page.
- **Test profiles** (W2): a plain Promote that asks twice (Review, then "Promote <name>?"), a row opens the same profile panel as on Profiles, and "Compare with" sets two profiles side by side, flag by flag, with both plans. No new route.

### A generic product: nothing names one owner's machines

- **The install script** (`GET /install.sh?zone=<id>`, the command of Create new zone) refuses only for properties of the machine: a machine set up by the Potluck starter (`/etc/potluck/starter.env` exists: "use the starter (potluck-starter.sh), not this script"), a machine whose root file system is in memory (tmpfs or ramfs: "an install would not survive a restart"), and the machine that runs the scheduler (as before). It no longer refuses for a host name, a GPU name, a payload file or a unit name: a machine with any of those now installs. Nothing was changed on a refused machine, as before.
- **`--not-a-console`** is accepted and ignored for this one release (no error, not passed on to `potluck-agent-setup`), so a command copied from an older runbook still runs. It will be removed in a later release.
- **The default node source is `agents`.** A configuration that does not set `membership` now reads nodes from potluck-agent registrations. A stored `membership: fleet` still reads the legacy fleet feed, and a stored `agents` is unchanged. An install whose stored configuration has no `membership` key and relies on a fleet url must set `membership: fleet` before it runs this image. The start-up log says where the nodes come from ("membership is agents: nodes come from potluck-agent registrations").
- **Docker: the base image is a required build argument.** `deploy/Dockerfile` and both `deploy/rpc-build.Dockerfile*` take `--build-arg BASE_IMAGE=<image>` with no default; a build without it stops at once with "BASE_IMAGE is required: pass --build-arg BASE_IMAGE=<image>, ...". The image tag a deployment used before keeps working when it is passed.
- **Compose: the models folder is a variable.** The models volume binds `${POTLUCK_MODELS_DIR:-/srv/potluck/models}`. An existing deployment sets `POTLUCK_MODELS_DIR` in its `.env` to the folder it uses today before the next `docker compose up`.
- **Words.** The pages count machines as zones whatever their host names; the restart action says "Not available: Potluck cannot restart a machine yet."; the start-up sentence, the Settings and Tiers texts, the benchmark placement refusals ("any 3 zones: only 2 can take a load now", "is not a placeable zone"), the MCP tool texts and the log lines say zone, machine or "the legacy fleet feed". A benchmark run stored before keeps its old reason and is still shown in short as "Not a placeable zone". The seed and example configurations use neutral names (node-1, laptop-1, node-test*).
- **A guard.** `go test ./internal/genericguard/` fails on a brand word or "console" as a machine word in the web UI, in Go product strings, in `deploy/` and in `configs/`; the few true exceptions are listed in `internal/genericguard/allow.txt`.
- **Going back:** the image before serves the old install script (it is made per request; nothing is stored) and reads `membership` as before (a configuration without the key is fleet there). A stored configuration is not rewritten by this image.

## build-91 — Scheduler image: equal consoles with stored figures first; the gate programs and fake agents with a platform each

No agent change, no new port, no schema change, no new setting. Two parts.

### Placement: equal consoles with stored figures first

- **The order among equal consoles** (stable placement, `placement_tolerance_mib` above 0) is now: warm first; then, for a `host: node` profile, the console with a measured host overhead of the shape (it hosts, so the host row is measured instead of `host_overhead_mib`); then consoles a stored measurement of the shape has per-node figures for; then by name. A multi-console load takes the set with more of them in that order.
- **Why.** The measured need follows the shape and device count on any consoles, but per-node peaks and learned shares apply only to the set they were measured on. Taking that set again makes them apply.
- **What it never changes.** Fit is still decided on the exact figures, and every action (start, queue, reject) is what it was. Forced profiles, chosen zones and tolerance 0 are untouched.

### Test tools: the release gate programs, and fake agents keep each zone's platform

The scheduler and agent code do not change in this part.

- **Gate programs.** `potluck-gate` (`cmd/potluck-gate`: `crash`, `plans`, `tests`) and `scripts/gate/pages.mjs` (every page drawn, with the overlap measure) now live in the repository, so a gate runs again from a clean clone at a commit. README.md, "How a release is judged", gives the commands.
- **A platform per fake.** A node in `--nodes` may give `platform` (`<os>-<arch>-<backend>`, default `linux-amd64-vulkan`). `linux-amd64-cuda` registers with the cuda backend and an NVIDIA GPU, so the scheduler gives it the cuda platform and the tier that matches it. Its default device is a `CUDA0` with memory of its own.
- **Mirrored.** `--from-status` copies each zone's `platform` from `GET /api/status` or `GET /api/nodes`, so a copy of a fleet with a cuda laptop shows it in its own tier.
- **Checked.** A platform that does not read, or devices of another backend than the platform's, stop the tool at start with the node named.

## build-90 — Scheduler image: a profile's own --ctx-checkpoints and --cache-ram, counted for that profile (opt-in)

No agent change, no new port, no table, no new setting key, no migration, no default change (`count_host_memory` stays off).

Off, the default: only a profile whose extra arguments carry `--ctx-checkpoints` or `--cache-ram` is counted against its hosting machine, with its own values. On: every profile is counted, with the cluster values where it sets none.

Learned memory needs are now keyed without those two flags. A need that an older image stored under a key that carries one of them is skipped at start with one warning ("some stored learned needs were ignored"); it is not merged, rewritten or deleted, and the previous image still reads it.

- **A profile's own flags are read and passed.** `--ctx-checkpoints N` (also `-ctxcp`, `--swa-checkpoints`, `--ctx_checkpoints`, `--swa_checkpoints`) and `--cache-ram N` (also `-cram`, `--cache_ram`) in a profile's `extra_args` are accepted on write and passed at launch in place of the setting (`ctx_checkpoints`; `cache_ram_mib`, or `node_host_cache_ram_mib` for a host on a node), once each, on both launch paths. This reverses the v81 rule: before, a write was refused and a stored one was dropped at launch with a WARN and a `launch_note`; both are gone. A write is still refused, with a sentence, for the `--flag=value` form (the model server does not read it), a missing, non-numeric or negative value, more than 1,024 restore points, or a flag given twice. A stored profile in such a form, unchanged, still loads (one WARN at start) and its launch uses the setting. The two flags are not part of a profile's shape: adding them keeps its measured need.
- **Behaviour change, opt-in per profile: a profile that carries one of the flags is counted.** With `count_host_memory` off (the default), only a profile whose `extra_args` carry `--ctx-checkpoints` or `--cache-ram` in an accepted form has its conversation memory (restore points x the family's cell x slots, plus the prompt cache; its own values, and the setting for the flag it does not set) counted against the machine that hosts it. On a console it joins that console's reservation. On the scheduler's machine it must fit in MemAvailable minus `watchdog_floor_mib` minus the tier's `headroom_mib`, together with what the opted-in models loaded there may still take: idle ones are unloaded first, else the load waits; one that can never fit there (over MemTotal minus the same margin) is refused with `does not fit`. Plans and reasons say the figures and the `--ctx-checkpoints N --cache-ram 0` that would make it fit. An unknown reading checks nothing. A profile without either flag is not counted and a loaded one holds nothing: with no profile carrying a flag, every plan's action and memory figures are those of build-89. Example: a console-hosted Qwen 3.5 4B with `--ctx-checkpoints 3`, one slot, adds 151 MiB on its console.
- **`count_host_memory: true` counts every profile**, flags or not (the cluster values where a profile sets none): plans change for every recurrent or windowed profile (each Qwen 3.5 4B hosted on a console +1,608 MiB; a Gemma 4 12B on the scheduler's machine may hold up to 12,288 MiB there).
- **What the plan shows differently from build-89 even when nothing is counted:** `host_memory` has three new fields, `per_slot`, `checkpoints_from` and `prompt_cache_from`; `host_memory_note` on the scheduler's machine ends with where the figures come from ("; restore points and prompt cache the cluster default"); an instance's status no longer has `launch_note` (it was only set for a dropped flag).
- **Going back:** to stop counting a profile, remove its flags (its launch then uses the settings). To the image before (build-89): clean. It reads a stored `count_host_memory: false` as plain off (nothing counted), loads every profile that carries the flags, and drops the flags at launch, so the settings apply (one WARN per flag at start; the launch WARN and `launch_note` name the setting used). A new write of such a flag is refused there. An image older than the tolerate-stored-host-flags fix (185906d; v86 and older): remove `--cache-ram` / `-cram` from every profile first (the runbook's jq filter lists them), or that image starts with no profiles.

## Benchmark and group editors

No agent change, no new port, no table, no setting, no migration.

Every save or delete of a benchmark or group now needs a comment, from the page, the API and the MCP tools alike: body `comment` or the X-Comment header.

- **Behaviour change: every save of a benchmark or a group needs a comment** (`POST`/`PUT /api/bench/benchmarks`, `/api/bench/groups`, `/api/bench/suites`): the body's `comment` (taken out before the definition is read; it is not stored with the definition) or the `X-Comment` header. Without one: 400 "a comment is required (body {"comment": "..."} or the X-Comment header)", nothing written. The audit entry of the save carries it. `DELETE` of a benchmark, suite or group needs one too (the body `{"comment": "..."}` or `X-Comment`), with the same 400. MCP: `create_benchmark`, `update_benchmark`, `delete_benchmark`, `create_suite`, `update_suite`, `delete_suite`, `create_bench_group`, `update_bench_group` and `delete_bench_group` require `comment`. Scripts that write definitions without one must add it.
- **A refused save names its parts**: the 422 answer keeps the sentences in `error.message` (as before) and adds `problems`, each sentence with the part it is about (`path`: `phases[2]`, `expect.outcome`, `benchmarks[0]`; empty when it names none).
- **A run says what changed since it ran**: `GET /api/bench/runs/{id}` carries `definitions_changed`, the benchmarks it ran whose stored definition is different now (`changed`) or gone (`gone`), by id and name; empty when none; absent for an older run that does not keep its definitions. A recipe's entries are not compared. The run itself is unchanged: it keeps what it ran.
- **Going back:** the image before takes saves without a comment again and leaves out `problems` and `definitions_changed`; nothing stored changes.

## Run and Cancel from the Benchmarks pages

No agent change, no new port, no table, no migration. One new setting: `bench_not_startable`.

- **Every run passes one start gate** (the page, REST, MCP and a schedule), decided on the expanded run before anything is queued. A run is refused whole, naming every entry and machine at fault, when it (or a group it holds, or an entry) is listed in `bench_not_startable`, when a load would go to a zone that is excluded or to the scheduler's own machine, when a profile's model file is in deleted models, or when 20 runs are queued already.
- **A dry read**: `POST /api/bench/benchmarks/<id>/run?dry_run=1` (and `groups/<id>/run`, `suites/<id>/run`) with the start's body answers the steps, per load the profile, the machines by name, what it takes there and whether it fits now, what is loaded now and who uses it, what the run would unload now and why, the refusals and, for `again_of` (Run again), the definitions changed since that run (a warning, not a refusal). Nothing starts.
- **A start needs a comment** (`comment` in the body or `X-Comment`), and when the run would unload other people's models, the list it was shown (`evict`): a different list is refused (409 `evict_set_changed`) with the new one. With `evict_others` a run waits for a model of someone else it was not shown, instead of unloading it. The run keeps who started it and why (`started_by`, `start_comment`). Group runs take `only_when_idle` and `idle_wait_s` for the run too.
- **A cancel needs a comment**; the outcome says where and who: `cancelled at step 7 of 30 by ann: "wrong zones"`. A cancel while a run's load still waits in the scheduler's queue withdraws that load (it no longer starts later for nobody, and its claim and the drain of other models end).
- MCP: `run_suite`, `run_bench_group`, `run_benchmark` and `cancel_run` require `comment`; the run tools take `evict` and `dry_run`.
- **Lists and progress.** The benchmarks and groups lists carry `not_startable`, the reason an entry is not startable here ("listed in bench_not_startable (Settings)", or the group or entry it holds that is). The progress document's `current` carries `profile_name`, the profile in flight as people see it ("TEST - ..." for a test profile).
- **Web UI: Run and Cancel** (board bench-run/run-cancel). Run on each benchmark and group row, Run group in a group's panel, Run again in a run's panel and report, "Run a benchmark" on the Overview (which first asks what to run). The run dialog reads the dry read: what runs, the loads it makes (the profile, the machines, what it takes there, whether it fits now), what is loaded now, what it would unload, the queue; "Wait until idle" and "Unload other people's idle models" read it again; a note and a required comment; "Review and start" asks "Start this run?" before anything starts. A refusal is shown in the server's own sentence with Close only; a changed unload list shows the new list. Cancel in the Overview's running line, in each queued or running row of the Runs page and in a run's panel, with a required comment. A running run's panel says "Step N of M · loading X on a and b" with a bar; a run waiting until idle says why. Queued runs say their place ("Queued · 2nd"); the running line says how many more are queued; a cancelled run says where and by whom. An entry listed in `bench_not_startable` says "Not startable here: <reason>" instead of Run. A recipe's Run stays greyed: a recipe asks for its inputs, and that dialog has no board yet.
- **Going back:** the image before ignores `bench_not_startable` (listed as an unknown field; configuration writes then need force, as for any newer key) and reads the runs this one stored; its run routes take no comment.
## Web UI: the Models list's Needs cell holds the figure alone; Requests at 1280

No server change.

- **Models list.** The Needs cell holds the figure alone ("~5.3 GB"), right-aligned like the range rows. That a need is written by hand, and why no configuration can be placed, are on the line under the model's name: "A program on this machine · need set by hand · runs only on host-1, which is excluded" (one line inside the name column, ending in "…" with the whole line on hover). Before, "~5.3 GB, set by hand" with the reason under it was wider than its column and was painted over Profiles and Last used; a file with one written need ran into "1 profile".
- **Requests.** Zones is one line of at most 18 characters ending in "…", the whole list on hover, and Model keeps at least the room for a profile's shown name ("TEST - p4-qwen4b-107" whole) at 1280 px with the menu open.
- **Profiles on a phone.** The Zones column goes below 460 px (it is in the panel), so the profile's name is not squeezed to a few letters.
- **A layout test in a real browser.** `scripts/ui-layout.mjs` opens pages in headless Chrome and fails when the text of two cells of a table row overlaps or comes within 4 px on a line, when text runs past its row or (from 720 px) past its card, or when the page scrolls sideways. `TestUILayoutNoOverlap` runs it on the Models list and panel, Profiles and Requests (fixture `--models written --long-names`) at 1536, 1280 and 390 px; it skips without Chrome (`UI_BROWSER`) and with `-short`.

## Web UI: a request's Model cell never widens its table

No server change.

- The Model cell of a request row (Overview, Requests, Activity) is one line that takes the room the other columns leave, up to 40 characters in the Overview card and 48 on the Requests page: the profile's shown name stays whole as long as the column allows, the model's short name gives way first, each ends in "…", and the whole text (with the profile id and the model file) is on hover. Before, a long test profile ("TEST - bench-…-2304 · tinyllama-1.1b-chat-v1.0") widened the Overview's card past the window at 1280 px and cut its last columns. On the Requests page the cell no longer wraps.
- On a phone the Requests table scrolls inside its card, the Model filter is no wider than its bar, and the Overview's Requests card no longer lets a hidden column label widen the page.

## Restore keeps stored profiles

No agent change, no new port, no table, no setting, no schema change (one new value of model_trash.state: held_back).

- A model restored from the trash gets its profiles back exactly as they were stored, also those a new write would refuse (since v79: a ctx above the model's trained context). Before, such a restore was refused with `config_refused` and the file stayed in the trash. The same holds for a delete that puts its profiles back (`loaded_again`, `move_failed`, `read_only`), the start's repair of a cut delete or restore, and a configuration rollback to a revision that holds such profiles. The answer (and the page's sentence after a restore) carries them as `warnings`, never as a refusal. A new profile with any of them is refused as before.
- A restore never leaves the file in the trash because of a profile. A name taken meanwhile still refuses it by default, now naming both ways out: `rename_taken: true`, or the new `hold_back_refused: true`, which brings the file and its other profiles back and keeps the taken ones in Deleted models as a `held_back` item (new record state, no schema change) to add later by restoring it again. A profile any rule refuses even as stored is held back the same way, without an option. The answer lists `held_back` ([{id, reason}]) and `state` (restored or held_back); the page says it after a restore and shows the held-back item with an "Add the held-back profiles" button.
- The delete's dry run answers `restore_note`: every profile comes back as it is, naming those a new write would refuse (a note); the delete dialog shows it.

## Scheduler image: the process's memory in one read; the wheel stays over overlays

No agent change, no new port, no new route, no table, no setting. New fields only: `GET /api/system` gains `runtime`; profile entries gain `needs_written`; a rejected plan carries its need.

- **`GET /api/system` `runtime`**: the scheduler process's own memory, so a memory question is one read: `heap_inuse_bytes`, `heap_alloc_bytes`, `heap_objects`, `sys_bytes`, `goroutines`, `gc_cycles`, `last_gc_at` (unix ms, 0 before the first collection) and `read_at` (unix ms). Read with `runtime.ReadMemStats` at most once every 5 s and served from that copy in between.
- The mouse wheel over an overlay that does not scroll (the System health popup at a desktop width, a popover, a context menu, the Ask Potluck drawer, a side panel's head and foot, the shade behind a panel, the drawer or a dialog) no longer scrolls the page behind; a list inside an overlay that can still scroll takes the wheel as before (`core/wheel.js`).
- **A request row names its profile.** The Model column of the Requests page, the Overview's runs and Activity's recent requests prints the profile's shown name ("TEST - p4-qwen4b-107" for a test profile) with the model's short name beside it ("· qwen3.5-4b"), instead of the model's short name and context ("qwen3.5-4b:2k"), which read like a production profile id that does not exist. A run-scoped profile is named by its production profile with "@<scope>". A request whose profile the configuration no longer has prints its stored id with "profile no longer exists". The Requests page's Model filter lists the shown names. Activity now reads the catalog for the names (names only, no live plans), as Requests and the Overview do.
- **A need written in the profile is shown whatever the plan says.** A plan that rejects or backs off before placing (a forced or local-only profile on an excluded or paused machine, a gone forced node, a back-off) now carries the profile's need: `POST /api/plan` `need_mib` and `need_basis`, the profile entries of `GET /api/profiles` and `GET /api/models` `needs_mib`. The entries gain `needs_written` (true when the need is `needs_mib` written by hand). The Models list says "~5.3 GB, set by hand" with the reason under it ("Runs only on host-1, which is excluded"); the panel says the same. The placement page and a zone's plan show the need beside the refusal. A dash stays for a need nobody knows.
- A tab left open on the Models page no longer doubles the plan rounds after a scheduler restart (the restart fix of the previous section, now in an image): one page open by another browser costs one round of plans, and that round is the standing tab's catalog too.

## build-86 — Scheduler image: test profiles apart, Promote and Demote, and a model's standard profiles (profiles slice B2)

No agent change, no new port, no table, no setting, no migration. New routes: `GET /api/profiles/test`, `GET` and `POST /api/models/{file}/standard-set`, `POST /api/config/profiles/{id}/promote` and `/demote`.

- **`stage` and `display_name` are written.** Profile create and update take them; an update that leaves both out keeps the stored ones (before, a write that set them was refused). Generated profiles are written with stage `test`. A stored stage, display name and description are kept when a profile is ensured again.
- **Promote and Demote.** `POST /api/config/profiles/{id}/promote` and `/demote` (permission **settings**) set the stage with a required comment and an audit entry (`promote`, `demote`); a profile that already has that stage is not written.
- **Test profiles.** `GET /api/profiles/test` (permission **observe**): one row per test profile with its shown name, id, model, the context it really runs at (the trained context when the written one is above it), why it is test (marked, generated, forced zones), the benchmarks and groups that name it, and its last load, unload or benchmark step in the history kept; counts by model and by reason.
- **A model's standard set.** `GET /api/models/{file}/standard-set` (permission **observe**, `?short=` for the name): candidate contexts from 16k to 256k, capped at the trained context (16k and 32k when none is known), each planned read only on an idle pool (every loaded instance offered as a victim, the machines' limits kept); a row is kept when it fits there, and the plan of now is said beside it. Each row: id, context, kept or not with the plan's own reason, zones, the need and its source (measured for this shape, derived, estimate, unknown), the host memory in plain words, and whether it exists. The name is the file's production family, else the file's name, and is checked against the id rules and other files' profiles and aliases. `POST` (permission **settings**, required comment, `ids`): writes only the chosen kept rows that do not exist yet, in one revision, as automatic production profiles described "standard set"; it never edits a profile.
- **Web UI.** Every profile is shown by its shown name ("TEST - <name>" for a test profile), in the Profiles, Models, Zones and Placement pages. Settings gains Test profiles (filters by model and reason, a search, pages of 25, Promote on each row). A profile's panel has Promote or Demote; after a promote its title and stage follow without a reload. A model's panel has "Make standard profiles": the read first, a name field, one tick box per row, the notes under each row, a required comment, "Write N profiles".
- **Going back:** the image before reads every stored field this one writes. It refuses a profile write that changes `stage` or `display_name`, and has none of the new routes.

## Web UI: benchmark pages, second round; one round of plans per page open; a calmer status loop

No agent change, no new port, no table, no setting. One new query on an existing route: `GET /api/models?only=disk`.

- A group's entries show the board's "Smallest that fits" placement greyed, with its reason on hover (benchmarks slice 7, B6): no group can ask for it yet.
- A benchmark report's subtitle and the run panel's sub-headings name the recipe ("Cold load, response and repeat"), not the runner's generated name with its bracket ("(model.gguf, 8k, nodes:...)"); the model, the placement and the context are already said in words beside it.
- `GET /api/models/<key>/icon` looks the model's family up in the catalog the server holds; it no longer asks for a fresh catalog, which computed every profile's plan again when the status had moved since the last `GET /api/models` (one round per page of avatars). `GET /api/models` itself still computes fresh plans when the status moved.
- The live channel reads the status every 2 s while nothing is starting, stopping, draining or queued, instead of every 250 ms; a real change wakes it at once (a scheduler event: an instance's state, a load, a request; a history event: a node lost, joined or excluded; a write through the API), and it keeps the 250 ms pace for 3 s after a wake and while anything moves. A memory change alone shows within 2 s. The catalog's status signature is computed only while a client holds the `models` topic. New option `WSIdlePace` (default 2 s).
- The Models list writes a file under 0.1 GB in MB ("52 MB", "under 1 MB"), as the trash page.
- **`GET /api/models?only=disk`** (permission as `GET /api/models`): the disk block alone, `{"disk": {...}}`, the same fields as the catalog's; it computes no plans. The Models page reads its disk figures again (at most every 30 s) with it instead of the whole catalog, which computed every profile's plan each time. Any other value of `only` is refused (400).
- One open of a page costs at most one round of plans. The Models page reads the catalog once (it read it twice: the catalog and the disk figures), and subscribes the live channel to `models` once that REST answer is in (a subscribe first, with plans older than 60 s, computed them for the channel and the REST read again). With the icon reads above, the Overview and the benchmark pages cost the one `GET /api/models` round.
- **A tab open across a restart no longer costs a round of every plan per catalog change.** The catalog's version counted from 1 in each process; a tab that stayed open across a restart (or an image switch) kept the old server's higher version, ignored the new server's catalog as "older", and read every change as not fitting its copy, so it read the whole catalog again over REST (every profile's plan) after each change: one more round on every page open anywhere, and on every `GET /api/models` (live v84, the owner's tab open since the switch). The first catalog of a process is now numbered by the time it is built (unix ms), so versions keep rising across restarts, and the page takes a new server's catalog whatever its version (its hello's `started_at` changed). The `X-Catalog-Version` header and the `version` fields are therefore large numbers now.
- **Agents' heartbeats no longer wake the live channel's status loop.** A heartbeat (`POST /api/pool/nodes/<id>/heartbeat`) and a log upload (`.../logs`) are writes, and every write woke the loop and held it at 250 ms for 3 s: seven agents every 2 s held it there for good, so the 2 s idle pace above never applied on a fleet with agents (measured on a test scheduler with seven fake agents and 315 profiles, one tab on the Overview: 8.0 loop steps a second on v83 and v84, 4.1 now; with no tab 3.5, the heartbeats themselves). Their memory figures reach a page at the idle pace; an agent joining or leaving is recorded in the history, which wakes the loop. Any other write now wakes it when it arrives as well as when it ends, so a request that waits in the queue shows within 250 ms.
- The health topic judges the status the status loop (or `GET /api/status`) read within the last 3 s instead of asking the scheduler's loop again every 2 s.
- A side panel, the drawer, a dialog and the health popup keep the mouse wheel at the end of their scroll: the page behind no longer moves (`overscroll-behavior: contain`).
- The Runs page reads its list once per filter set (it asked again on every draw while the answer was on its way: 8 reads on live v83); the benchmark pages read the Overview's recent runs and results per model only on the Overview.

## Scheduler image: the need estimate leaves out the MTP block's KV

No agent change, no new port, no new route, no table, no setting.

- **The KV part of an estimated need** counts only the trunk's attention layers, as the model server allocates its cache: an MTP (`nextn_predict_layers`) block at the end of the file keeps no KV cache (pinned llama.cpp: the caches take `il < n_layer()`, `n_layer() = block_count - nextn_predict_layers`).
- **Who changes:** only profiles whose need is estimated (not measured, not written), on a file with an MTP block that the rule before counted as an attention layer: a plain (all-attention) architecture with `nextn_predict_layers`, or a hybrid whose MTP block falls on its full-attention interval. Qwen 3.5 4B (33 blocks) and Qwen 3.8 27B (65 blocks), interval 4, do not: their MTP block was never counted. Their estimates are unchanged.
- **Going back:** the image before counts the block again; nothing stored changes.

## Web UI: the benchmark pages and "Remove for good" in the trash

No schema change, no setting. One new read route and one new field:

- **`GET /api/bench/results/models`** (`?ctx=`, `?run=` a run id or number, permission **observe**; the answer also lists `contexts`, the contexts the record holds figures at): per model file, each figure from the newest finished step that measured it (`cold_load_s` with `cold` and `cold_verified`, `reload_s`, `decode_tps`, `ttft_ms`, `memory_mib`, `lowest_available_mib`: the lowest available system memory of the machines the step used, with `lowest_available_node`), the newest step per zone count (`by_nodes`) and `smallest_fit` (the fewest zones a load of the file completed on, in any run). Read from the steps and the measurement record; nothing stored. A figure the step did not measure is left out. Each figure's step is in `from` (`run_id`, `run_number`, `step`, `at`, `node_count`) and `mixed` says a cell's figures come from more than one run; the page marks such a row "several runs". `file_gone` marks a model file no longer in the models folder (with `trash_id` when it is in Deleted models); such rows come last. The Overview's "Latest result for each model" and the Runs page's views Load times, Generation speed, First token and Memory draw it.
- **Steps: `reason_short`**, a refusal in a few words ("Does not fit on 1 zone") beside the scheduler's sentence in `reason`; computed when read, nothing stored.
- **Groups list: `task_count`**, the coding tasks a run of the group sends (its tasks phases' stored or inline task sets), when it has any.

- **Benchmarks.** The new pages of the boards: the Overview, the groups and benchmarks (a group's panel beside the list), the runs (views, filters, pages of 12), a run's panel and a benchmark's report. The report's four headline figures come from the step's phases. What the server does not serve yet is drawn greyed with the missing thing and its slice on hover (the Coding figures, "smallest that fits", the group option "cold loads", Compare, drop-out notes, one-click PDF, the editors, run control). The menu: Overview, Benchmarks, Runs, Settings.
- **Classic benchmark pages dropped.** Their routes and data stay; these lose their page: `GET /api/bench/trends`, `GET /api/bench/aggregates` (still read by the Models pass rates), `/api/bench/external*`, `GET /api/bench/benchmarks/{id}/results`, `GET /api/bench/runs/{id}/export`, `GET /api/bench/schema`, `GET /api/bench/profiles`, the benchmark and suite writes (`POST`/`PUT`/`DELETE /api/bench/benchmarks*`, `/api/bench/suites*`), `POST /api/bench/suites/{id}/run`, `POST /api/bench/benchmarks/{id}/run`, `POST /api/bench/runs/{id}/cancel`. A group can still be duplicated and a run pinned from the pages.
- **Trash.** Each deleted model says "Kept until <date>"; while purge is off the page says nothing is removed automatically. "Remove for good" in an item's panel: the dry run first and the server's own sentence, the file name typed exactly and a comment, then the remove; every refusal (read-only, not a plain file, ...) in the server's words. "Removed for good" under the trash lists the files removed (when, by whom, why).

## Scheduler image: benchmark run facts and run numbers (benchmarks slice 2)

No agent change, no new port, no schema change, no new route, no new setting. Every new field is computed when it is read; nothing is stored.

- **Run rows.** `GET /api/bench/runs` takes `offset` and `result` (running, queued, waiting, passed, with_issues, failed, refused, cancelled, skipped; has_failed, has_refused, clean) and answers `total` and `offset`. Each run (also `last_run` on the groups list and `GET /api/bench/runs/{id}`) carries `number`, `result`, `counts` {steps, done, to_go, completed, passed, with_issues, failed, refused, cancelled, skipped}, `cold` {loads, cold, verified, state} and, for a direct run, `inputs`. Passed means every step completed with no issue (a failed request, turn, concurrent request or task, a failed phase, or an expectation not met).
- **Run numbers.** A run's number is its place in queue order (`queued_at`, then id; oldest 1) over the run rows and the `run_removals` log together: a trim, a restart and new runs do not move any number, and a run whose row were removed (no code does this; a remove must log the run as a trim does) keeps its number and moves no other. `GET /api/bench/runs/{id}` takes a number for `{id}`; `?requests=0` leaves out the request rows. Each step carries `slug`, its entry address (model name and placement; the step index is added only when two entries share a slug).
- **Lists.** `GET /api/bench/benchmarks` rows carry `last_use` (by id or as a recipe); groups carry `expanded_count`. The progress document (`/ws` and `GET /api/bench/state`) carries `current.placement` and `counts`.
- **Behaviour change for keys: pinning a run takes the permission `models`** (it was `settings`), as a model pin does. A key with only `settings` is now refused 403 on `PUT`/`DELETE /api/bench/runs/{id}/pin`.
- **MCP.** `list_runs` takes `offset` and `result`; `get_run` takes a number and `requests`. Group-named aliases: `list_bench_groups`, `get_bench_group`, `create_bench_group`, `update_bench_group`, `delete_bench_group`, `run_bench_group` (the zone-group tools keep `list_groups` and the rest).
- **Going back.** The image before sends none of these fields; nothing it reads changed. Its pin routes take `settings` again.

## Scheduler image: Gemma 4's restore-point size shown as a proven bound

No agent change, no new port, no new route, no table, no setting. Plans change only where `count_host_memory` is on (default off) for a gemma4 profile hosted on a node.

- **Gemma 4 (architecture gemma4):** one context checkpoint is at most the window's cells times the window layers' K+V, from the header: Gemma 4 12B is 320.00 MiB at f16 (170.00 MiB at q8_0), within 0.01% of the server's own log line (320.013 MiB at every context from 2,048 to 131,072). The Models panel says "at most 320 MB each, up to 32 (10,240 MB)"; the plan note counts it as "up to". A gemma4 header without the window pattern, and every other window architecture, still shows "size not yet known: read at the first load".
- **The log check for a window model** compares the largest checkpoint created with the bound: smaller is normal (a conversation shorter than the window), more than 1% above is a WARN `learnedNeed` event.
- **Every machine that holds host memory:** `/api/status` `server_host_memory` and `/api/system` `host_memory` gain `scope`, "on the scheduler's machine only", and both gain `node_host_memory`: per console that hosts a loaded model, its checkpoints, prompt cache, instances and note ("at least" when a size is unknown). New fields only.
- **Wording:** the model removal sentences say "its 1 profile", not "its 1 profiles".
- **Going back:** the image before shows Gemma 4 as "size not yet known: read at the first load"; nothing stored changes.

## Agent release: children start without `LLAMA_ARG_*`

Agent only; the scheduler image below ships with or without it (the scheduler never starts a process through the agent's runners).

- **The agent's children start without any `LLAMA_ARG_*` variable**, any case, as the scheduler's own children do. Before, the child runner passed the agent's whole environment, and both runners passed the launch's own `Env`. A `LLAMA_ARG_*` there would silently override the command line the scheduler built (`--ctx-checkpoints`, `--cache-ram`). The systemd runner passes the launch's `Env` without them; systemd-run never gives a unit the agent's own environment.
- **Going back.** The agent before passes them again: check a node's environment for `LLAMA_ARG_*` before rolling back.

## Scheduler image: host memory made explicit (checkpoints and prompt cache)

No agent change needed, no new port, no new route, no table. Three new settings and no plan change by default. See the runbook, "The host process's own memory".

- **New settings** in the existing settings document: `node_host_cache_ram_mib` (0), `ctx_checkpoints` (32) and `count_host_memory` (off). `cache_ram_mib` (2048) is unchanged.
- **Explicit arguments.** Both launch paths pass `--cache-ram` and `--ctx-checkpoints`. The command lines are those of the image before, plus `--ctx-checkpoints 32` after `--cache-ram`. That is the model server's own default, so nothing it does changes.
- **A managed flag.** `--ctx-checkpoints`, `-ctxcp` and `--swa-checkpoints` in `extra_args` are refused on a write. A stored profile that already has one still loads, with a WARN at start; each launch drops it and logs one WARN line naming the profile, the flag and value dropped and the value used, and the instance's status carries it as `launch_note`.
- **The term.** Plans, profiles and the catalog show `host_memory`. `/api/status` shows `server_host_memory` and `/api/system` shows `host_memory`. A host on a node counts it only with `count_host_memory` on. A WARN `learnedNeed` event appears when the logged size is more than 1% from the formula. Only the qwen35 architecture has an exact rule (proven against the server's log); every windowed model (Gemma 4 included) and any other architecture shows "size not yet known: read at the first load", with no number and 0 in the term, until a load logs one; a plan note or status sum with such a model says "at least", with the checkpoints NOT included, never "up to". That figure holds for that file version and context only, says which, and is kept in memory until a restart.
- **Peak cycles.** A `GET /api/needs` `peak_cycles` row whose shape no profile has now is kept, with `no_profile: true` and the note "no profile has this shape now".
- **Going back.** The image before ignores the three settings and refuses no flag. Its launches pass no `--ctx-checkpoints`, which is the same 32.

## Scheduler image: the fill's stop check uses the measured growth

No agent change, no schema, no new route, no new setting.
- **Plans.** `POST /api/plan` answers `growth_history` (`kib_per_token`, `readings`, `capped_skipped`: the highest stored growth per token of the planned shape) and `fill_reserve_kib_per_token`.
- **Context fill.** Before a turn the stop check assumes the highest stored reading for the shape, 12 KiB per token with none, never less than `fill_reserve_kib_per_token` (it was a fixed 8). The fill result says which figure and why (`growth_floor_kib_per_token`, `growth_floor_basis`), as does a refusal. `reasoning_chars` and `recall_note` are always written (0 and "" when there is nothing).
- **Going back.** Nothing is stored. A fill run against the image before gets no `growth_history` and uses 12 KiB per token, saying so.

## Scheduler image: the real context

No agent change, no new port, no schema change, no new route. One new optional profile field, `ctx_above_trained`. Plan rows change for profiles whose ctx is above their model's trained context; see below.

The model server caps every slot at the model's trained context (`<arch>.context_length` in the GGUF), and says so only in its log. This is stock llama.cpp: `tools/server/server-context.cpp` `n_ctx_slot()`. A profile with ctx 8,192 on a model trained at 2,048 was planned and reserved for 8,192, but the server ran it at 2,048. A request above that was answered 400 "exceeds the available context size".

- **Planned at the trained context.** Such a profile is now planned, reserved and launched at the trained context. Its plan gains `ctx` and `ctx_note`: "ctx 8,192 is above this model's trained context of 2,048; the server runs it at 2,048". The configuration document keeps the ctx it was given.
- **Refused on a write.** A configuration write that sets a ctx above the trained context is refused, unless the profile says `ctx_above_trained: true`. A stored profile that keeps its model and ctx still loads and can be edited, the same way a missing model file is kept.
  - With `ctx_above_trained`, the profile is planned and launched at its ctx, with `--override-kv <arch>.context_length=int:<ctx>`. That lifts the server's cap. Answers past the trained context may be poor.
- **The server's own context, after every load.** The scheduler reads `/props` (`default_generation_settings.n_ctx`) once the load is ready. `/api/status` instances gain:
  - `ctx`: what was planned;
  - `ctx_served`: the server's figure;
  - `ctx_note`.

  A figure other than the planned one is a warn history event, `contextMismatch`. The instance and the plan then say "runs at 2,048, profile says 8,192". The server pads slots to 256 tokens, so a figure within that is not counted as different. The request log's `ctx` is the instance's real figure. When `/props` cannot be read, the load still succeeds and the instance says "context not confirmed: ...".
- **Context fill.** Before its first turn, a `context_fill` phase reads `ctx_served`. If it is below the plan's ctx, the phase refuses before any request is sent. The result gains `ctx_served` and `ctx_note`. A machine with no sample time now says `no_sample_time` ("no sample time" in the report), not `stale`.
- **Test tools.** fakellama gains `FAKELLAMA_TRAINED_CTX`, which caps `/props` like the real server; `--override-kv` lifts the cap.
- **Going back.** An older image keeps the plan at the configured ctx. If a stored profile sets `ctx_above_trained`, the older image reads the stored configuration with that field ignored: it is listed as unknown (`internal/cfgsvc/service.go`), and configuration writes are refused unless forced. Remove the field before going back if writes must work.

## build-78 — Scheduler image: the live model list computes plans on a change, not on every heartbeat

No agent change, no new port, no table, no setting, no migration. REST (`GET /api/models`, `GET /api/profiles`, `POST /api/plan`) is unchanged.

- **Why.** With one page open, the live channel's model list computed every profile's plan every 2 seconds, because memory figures move with each heartbeat: about 150 scheduler loop steps a second with 300 profiles.
- **Plans are kept and computed again only on a change:** the configuration, a plan fact (nodes, instances, learned needs, backoffs, quarantines), a node's free memory moving by 1 GiB, or after 60 seconds of drift.
- **Only for those who read it.** The list is rebuilt only for clients of the `models` topic, and the pages subscribe to it only on screens that draw the list live.
- **Runbook:** loop steps per second with one page open, as a readiness figure.

## Scheduler image: a run-scoped instance counts only for itself

No agent change, no new port, no schema change, no new route, no new setting.

- **Status.** A run-scoped instance carries `production` and `scope`; any other instance has neither.
- **Catalog and Models page.** `GET /api/models` lists a scoped instance among its model's `instances` with `scope` and `production`; the model's `state` is production's own (a test run alone leaves it `not_loaded`). The row says "test run e2 on ps5-03" apart from "in use on"; the panel's Loaded now marks it "Test run e2"; the Loaded filter still shows the model.
- **Needs.** A measurement made by a scoped load stays under its own shape's key and is never the source of a derived need or a model's own line (before, a production profile with no measurement of its own could derive its plan from it). `/api/needs` learned rows and `peak_cycles` rows gain `scopes`. The learnedNeed sentence says "run-scoped load e2 of <id>".
- **Going back.** Nothing is stored new. The image before ignores the new fields and counts a scoped instance in its model's state again.

## Scheduler image: the TEST / PRODUCTION marking, read only (profiles slice B1)

No agent change, no new port, no schema change, no new route, no new setting. No plan changes.

- **Two optional profile fields are read.** `stage` (`test` or `production`) and `display_name` (one line, at most 80 characters, not starting with "TEST - ", not another profile's id, alias or display name). Both are in the configuration schema. Neither changes scheduling: a loaded instance is not stale when only they change.
- **The effective stage.** `/api/profiles` and the configurations of `/api/models` carry `stage` (the effective one), `stage_set` (false: the rule decided) and `shown_name`, plus `display_name` when set. Absent, the rule decides: a generated profile (the `generated` field, else a `bench-`, `b-` or `m-` id) or one with `force_nodes` is test, any other production. An explicit stage always wins. The shown name is the display name or the id, with "TEST - " before it for a test profile.
- **Read only in this image.** A profile write (`POST`/`PUT /api/config/profiles`, the MCP profile tools) that leaves both fields out keeps the stored ones. One that sets them to other values is refused 400. A whole-document import keeps them as written.
- **`@` is refused in profile ids and aliases.** It is kept for run-scoped names (`<id>@<scope>`). A configuration that already holds one does not load: check before deploying.
- **Going back.** This image writes neither field. A document a later image marked is read by the image before leniently: it refuses configuration writes until forced, and a forced write drops the marks. The rule gives the same split without them.

## Scheduler image: run-scoped profiles (profiles slice A)

No agent change, no new port, no schema change, no new route, no new setting. No plan changes while no scoped profile is held.

- **A production profile with a run's settings, under its own name.** `POST /api/load` and `POST /api/plan` take `scope` and the run's settings (`ctx`, `parallel`, `kv_quant`, `flash_attn`, `host`, `thinking`) beside `nodes`: the load runs as `<production id>@<scope>`, held in memory only, never written to the configuration. It has its own instance, queue entry and back-off, so it runs beside production traffic and neither is admitted to the other's instance. It lives while its entry or instance does. See the runbook, "A run-scoped load".
- **What is recorded.** History events and request log rows name the production id; events carry `data.scope`, rows keep the scoped name as `requested`.
- **Going back.** Nothing is stored. The image before answers a scoped name 404 `model_not_found` and ignores `scope` in a load body (it loads the production profile): a caller checks for `scope` in the answer.

## Scheduler image: context fill reads fresh samples and holds for the settle use

No agent change, no new port, no schema change, no new route, no new setting. No plan row changes.

- **Fresh samples.** A `context_fill` mark's "after" reading is now a memory report certainly read after the turn ended. A report's time in the status is when the scheduler received it; the agent read the figure a moment before, when it built the heartbeat. An agent sends its next heartbeat only after the scheduler answered the last one, so a report counts only when the report before it was also received after the turn's end (less a GPU figure's exporter age). The phase waits up to three report intervals (heartbeats, 2 s each) for one. Before, a short turn could read the same report as "before", and growth showed 0. Each machine's reading at a mark gains:
  - `after_sampled_at` and `before_sampled_at`: when the scheduler received the report;
  - `after_read_after` and `before_read_after`: the figure was certainly read after this time;
  - `after_wait_ms`: how long the mark waited after the turn's end;
  - `samples_during_turn`: how many reports were read inside the turn;
  - `stale` and `stale_reason`: no fresh report came in time, so growth and KiB per token are not given and no row is written.

  `lowest_mib` counts only reports taken inside the turn, and is absent when there were none. Each mark gains `turn_started_at` and `turn_ended_at`.
- **The settle hold.** After the load, a `context_fill` phase waits one `free_average_window` (new option `settle_s` overrides it; 0: none) before the first turn. The cycle then has a settle use, and `growth_readings` can be worked out for it. The result gains `settle_hold_ms` and `settle_held_ms`. A run takes about 30 s longer, plus up to three report intervals per mark.
- **Status.** The benchmark runner reads each agent's `last_seen_ago_s` from `GET /api/status` to know when a report was received (the status's `time` less that age).
- **Test tools.** In potluck-fake-agents' `--mem-file`, a key `silent:<id or name>` with N withholds that agent's reports for N s (at most 8); the file is read every 100 ms, the silence is checked before every send, and the agent reports at once when it ends.
- **Going back.** The image before reads benchmark definitions strictly (unknown fields refused), so a benchmark that sets `settle_s` must drop it before going back; benchmarks without it are unchanged. Results stored by this image keep their new fields; the image before leaves them unread.

## Scheduler image: remove a deleted model for good, and the timed clearing (models slice 4)

No agent change, no new port. **Schema: one new table, `model_trash_removed` (tombstones), as step 3 of the `model_migrations` ledger; `model_trash` gains the state value `removing`.** `cfg_migrations` does not move. **The first code that erases a model file.** It acts only on a models folder mounted read-write (live's scheduler mount is read-write since 25 Nov 2026, with the owner's approval); on a read-only folder every removal answers "the models folder is read-only here" and the clearing does nothing.

- **Remove for good.** `POST /api/models/trash/{id}/remove` {comment, dry_run} (permission **models**): erases `<models>/.trash/<id>/<file>`, only for an item in the trash whose file is the plain file of the recorded size; `dry_run` answers the size freed, the profiles, how many days early, `cannot_undo`, `read_only`. Interrupted items, items under way, missing, changed or non-regular files are refused with nothing changed.
- **The only file removal.** `internal/modelfiles` `RemoveTrashed` builds the path from a checked id and name, checks `.trash` and `.trash/<id>` are plain directories and the file a regular file of the recorded size, checks the folder is writable with access(2) (writing nothing), and on Linux unlinks by descriptor (directories opened without following links, the file re-checked by inode). No other file is ever removed; there is no RemoveAll.
- **A profile that still names the trashed file.** A profile stored before the model path rule may name `.trash/<id>/...`, or a link may resolve to the trashed file: the removal and the clearing refuse with 409 `in_use_by_profile`, naming the profiles. Slice 3's delete also counts a profile that reaches the file by a link or another path as using it.
- **Tombstones.** `GET /api/models/trash` lists them apart in `removed`. The saved profile specs are dropped (the configuration history has them); the ids are kept.
- **Timed clearing.** Setting `model_trash_purge` (default **false**, section retention): at start and hourly, up to 3 due files a pass; history `modelRemoved`, audit signed `potluck`. `purge_on` and `trash_purge_on` follow the setting. A file's clearing date is the later of the date it was given and its deletion plus `model_trash_days` now: lowering the setting never clears a file sooner.
- **Crash safety.** Record `removing` and tombstone first, then the unlink, then the record goes; the next start completes or undoes a cut removal and never erases a file itself.
- **MCP.** `remove_deleted_model` (destructive, owner-asked wording); `list_deleted_models` shows tombstones in `removed`.
- **Going back.** The image before (af916f4) opens the same database and leaves step 3 alone. Its trash list reads `model_trash` only, so a removed file never shows there again; an item whose removal was cut by a kill shows as `removing`, which it does not restore or remove; it settles with this image. If `model_trash_purge` was set, the image before reads it as an unknown setting: configuration writes there need `force` until that key is dropped (as with `model_trash_days` for the image before slice 3).

## Scheduler image: the context_fill benchmark phase; growth per token, collected only

No agent change, no new port, no schema change, no new route, no new setting. No plan row changes: nothing reads the new figures for a plan.

- **New phase type `context_fill`** (benchmarks). Fills the loaded model's context to `fill_pct` (default 90 %) in one turn per mark (`marks_pct`, default 25, 50, 75, then `fill_pct`) with seeded filler counted by the model's own tokenizer (`POST /upstream/<profile>/tokenize`), reads every machine's available memory before the first turn and after each, and asks back `recall` planted facts (default 8) at the end. Options `seed`, `max_tokens` (the last answer, default 128), `stop_available_mib` (default 2,000) and `refuse_shared_shape` (default true). The phase result has `fill` (per mark: tokens held, prefill, per machine before, after, lowest, growth and KiB per token; recall; why it stopped); new metrics `fill_tokens`, `fill_growth_mib`, `fill_kib_per_token`, `recall_correct`; the Markdown report has a table per mark and machine; the transcript keeps the filler as its seed, size and sha256. Template `context-fill-recipe`.
- **The stop line.** Before a turn, a machine that would fall below `stop_available_mib` with the turn's expected growth stops the step; during a turn, a sample below it cuts the turn off. The step fails with the reason and the model is unloaded; the run goes on unless `stop_on_failure`.
- **The shape check.** `POST /api/plan` now also answers `ctx`, `parallel` and `shape_shared_with` (the other profiles of the same shape, each with `generated`). `POST /api/plan` also answers `generated` for the profile itself. A `context_fill` step is refused before anything loads when a profile a person wrote shares its shape, or when the scheduler does not say, because its memory peak becomes that shape's stored peak. It is always refused (whatever `refuse_shared_shape` says) when its own profile is a written one, as a fixed `profile` can be, or when the plan does not say `generated`; the reason says to use the recipe `context-fill-recipe`.
- **Settle use on every unload event.** Each `cycle_peaks` entry gains `settle_use_mib`: what the node gave up one `free_average_window` after ready, taken once, null with `no_settle` when the cycle ended before, the free figure was moving (128 MiB) or there was no reading. The event also carries `profile_kind`, `profile_ctx`, `profile_parallel`.
- **Growth readings.** `GET /api/needs` `peak_cycles` rows gain `growth_readings` (the latest 16 cycles, newest first): per node `growth_mib` (peak less settle use), `kib_per_token` over the most tokens one request of the cycle's load session held (its whole prompt, reused tokens included, plus its answer: `tokens_in + tokens_out`; read once from the request log, 10 s after the unload), `tokens`, `ctx_share`, `capped` (over 1,024 KiB per token). Only for llama profiles with tokens at least a quarter of ctx × parallel; parallel > 1 is "not computed" in this first cut; a trimmed log says "tokens unknown"; an unload event from before the profile's kind was stored says "not computed: recorded before the profile's kind was stored" (it is not counted as a non-llama profile).
- **Test tools.** fakellama answers `/tokenize`, and with `FAKELLAMA_COUNT_PROMPT` counts chat prompts by characters; `potluck-fake-agents --mem-file FILE` lets a node report a scripted MemAvailable.
- **Going back.** The image before ignores the new event fields and a stored benchmark with a `context_fill` phase fails validation there (unknown phase type); runs already stored keep their `fill` result as plain JSON.

## Scheduler image: a request cut by a forced unload is told why

No agent change, no new port, no schema change, no new route, no new setting.

- **503 unloaded, not 502.** A request in flight whose model is force unloaded used to get 502 "upstream request failed: EOF". The cases are POST /api/unload with force, the models page's force unload, a zone's or node's force unload, and a model delete with interrupt. It now gets 503 with reason `unloaded`, `Retry-After`, and the message "unloaded: <profile> was unloaded". A delete with interrupt adds ": its model file is being deleted"; a node's force unload adds ": force unload of node <id>". This is the shape a loading or queued caller already gets. The scheduler marks the instance before it kills it, and the proxy reads that mark when the model server's connection breaks; it never guesses from the error text.
- **A stream already under way** keeps its 200. It ends with a final SSE event, `event: error`, whose data is `{"error":{"message","type","code":503,"reason":"unloaded"}}`, then closes cleanly. This is the same form as the stall timeout's error event. A body that is not an event stream and was cut after its first byte is cut as before.
- **A model server that fails on its own** still answers 502 "upstream request failed", as before.
- The request log's reason for such a request is `unloaded`, "it was unloaded while it ran (a forced unload)".

## Scheduler image and agent: one rule for a profile's model path

No new port, no schema change, no new route, no new setting. No live profile is touched: every live profile names a plain file (checked 25 Nov 2026).

- **The rule.** A kind: llama profile's `model` is a path relative to `models_dir`, with forward slashes, and no part that starts with a dot. Refused: `.trash/...`, `.incoming/...`, `.potluck-uploads/...` or any other dot-part, an absolute path, a `..` part, a backslash, a drive (`C:`), a NUL byte, an empty part. A plain sub-folder (`sub/a.gguf`) stays allowed. The refusal is a configuration validation error on field `model`, whether or not a file is at that path.
- **One function, used everywhere a model path is joined to the models folder** (`internal/modelpath`): the configuration check, the scheduler's need and header reads, the llama-server command, the catalog's list of named files (a refused path is listed as not there and never read; the folder scan also skips dot-names), the file-cache evict (also refuses a link that resolves into a dot-folder; `sub/../m.gguf` is now refused) and the agent's host launch (400 `invalid_request`).
- **A stored profile that already names such a path** is treated as a profile whose file went missing: the scheduler starts with the stored configuration (one WARN), the profile stays, an edit that keeps its path passes, its load is refused at plan time; a write that adds a profile for such a path or points one at it is refused. Older revisions are still shown.
- **Going back.** The image before accepts these paths again; nothing is stored differently.

## Scheduler image: newer benchmark tables switch off only the benchmarks; run limit 720 minutes

No agent change, no new port, no schema change, no new route, no new setting.

- **A newer image's bench migration no longer takes the scheduler down.** When the database's bench `migrations` ledger is ahead of this image (and only then), the scheduler starts as usual and only the benchmarks are off: every `/api/bench/...` route, the report pages and the MCP bench tools answer `503` with "benchmarks are off: this database's benchmark tables are at version N, this version knows up to M; start a version that knows N or newer" (body also `enabled: false`, `reason`), `GET /api/health` has a Benchmarks row in attention, `GET /api/system` has `bench.enabled: false` and `bench.off_reason`, one WARN at start. Nothing is written to the bench tables in that state. The configuration ledger ahead, a damaged file or any other failure to open: unhealthy as before.
- **The run limit defaults to 720 minutes** (`bench_max_run_minutes`, was 240): a Full pass takes 6 to 7 hours. A stored setting is kept.
- **Going back.** The image before still serves the whole scheduler unhealthy on a newer bench ledger; this image adds no bench migration.

## Scheduler image: every cycle's peak, collected only

No agent change, no new port, no schema change, no new route, no new setting. No plan changes.

- **The unload event carries the cycle's peaks.** Every `instanceUnloaded` event (unload, ttl, eviction, shutdown, failure) carries `shape`, `ended_normally` and `cycle_peaks`: per node of the placement `node_id`, `node`, `peak_mib` (null, with `no_peak` saying why, when the node had no free-memory reading in the cycle), and the plan's `share_mib`, `reserved_mib` and `basis` for that node when the load started. Peaks are tracked with the fill reserve off too; they are still stored and used only with it on.
- **How many profiles have enough peaks.** `GET /api/needs` carries `peak_cycles`: a row per shape and node set with `cycles` (a peak on every node), `normal_cycles`, `cycles_without_peak`, `total` and per-node `nodes` (`low_mib`, `high_mib`, `latest_mib`), `first_at`, `last_at`, `profiles`; and `totals` (`rows`, `at_least_1`, `at_least_3`, `at_least_5`). A tally kept in memory: rebuilt from the history store at start, then counted as unload events are recorded; `/api/needs` never reads the history files.
- **Going back.** The image before reads the same history files: the new fields are plain event data it shows and ignores.

## Scheduler image: delete a model to the trash, and restore it (models slice 3)

No agent change, no new port. **Schema: one new table, `model_trash`, as step 2 of the `model_migrations` ledger.** `cfg_migrations` does not move. **Needs the scheduler's models mount read-write to act; not applied: until the owner agrees, it stays `:ro` and the routes refuse with "the models folder is read-only here".**

- **Delete.** `POST /api/models/delete/{file}` {comment, dry_run} (permission **models**): renames the file into `<models>/.trash/<id>/` and takes every profile that names it out of the configuration in one revision; refused while it is loaded, loading or queued, while a benchmark run touches it, for a link, and on a read-only folder.
- **Delete with interrupt.** `"interrupt": true` force unloads the file's instances (the existing forced unload), answers its queued requests 503 `unloaded` (a new scheduler step used only here), waits up to 5 s, then deletes; the answer says what it cut (`interrupted`). Without it the delete refuses as before. A benchmark run still refuses. MCP `delete_model` takes `interrupt`.
- **Trash list.** `GET /api/models/trash` (**observe**): items with `file`, `size_bytes`, `deleted_at`, `purge_at`, `state`, the saved profiles, `actor`, `comment`, `problem`; `total_bytes`, `next_purge_at`, `trash_days`, `purge_on` (false: nothing removes files yet).
- **Restore.** `POST /api/models/trash/{id}/restore` {comment, rename_taken} (**models**): renames the file back and adds its profiles in one revision.
- **Catalog.** `disk` gains `trash_bytes`, `trash_count`, `next_purge_at`, `trash_purge_on`. Trashed files are not listed.
- **Setting** `model_trash_days` (1 to 365, default 30; settings section retention).
- **Configuration.** A write or rollback that adds a profile on a trashed file is refused with "it is in the trash since ...".
- **Crash safety.** A kill between any two steps is repaired or reported at the next start.
- **MCP.** `delete_model`, `list_deleted_models`, `restore_model`.
- **Going back.** The image before (b162acd) opens the same database and ignores `model_trash`. It never lists a file in `.trash/` (its catalog reads only the top of the models folder) and never removes one. Profiles taken out by a delete stay out there; restore them with this image. If `model_trash_days` was set, the image before reads it as an unknown setting: configuration writes there need `force` until that key is dropped.

## Scheduler image: a plan says when an unpause is only pending

No agent change, no new port, no schema change.

- **"Starts within about 2 s".** A plan (and a queued entry's reason) that waits only because a node it needs was unpaused and its agent has not heard it yet says "unpause pending: it was unpaused and its agent is told with its next heartbeat, so the load starts within about 2 s", naming the node. The action stays `queue`; placement is unchanged.

## Scheduler image: pinned models (models slice 2)

No agent change, no new port. **Schema: one new table, `model_pins`, under a new ledger `model_migrations` (version 1).** `cfg_migrations` does not move.

- **Pin a model.** `PUT /api/models/pin/{key}` pins a model by its catalog key (the file name, or `command:<profile id>`); `DELETE /api/models/pin/{key}` takes the pin off (404 when it was not pinned). Both need the permission **models**, a comment (body `{"comment": "..."}` or `X-Comment`), and write an audit entry in section models (target `pin:<key>`). Pinning a pinned model changes nothing and writes no entry (`changed: false`). A pin changes nothing in scheduling; pins are global.
- **The catalog says so.** Every entry of `GET /api/models` carries `pinned` (true or false) and `pinned_at` (unix ms, or null).
- **MCP.** `pin_model` and `unpin_model` (`file`, `comment`).
- **Going back.** The image before opens the same database: it never reads `model_migrations` or `model_pins`, so it shows no pins. They are there again when this image comes back.

## Scheduler image: models page read additions (models slice 1)

Read-only fields; no agent change, no new port, no schema change, no new route.

- **Unload when idle.** Each profile in `GET /api/profiles` and each profile row of `GET /api/models` carries `ttl_s`: the effective idle unload (the profile's `ttl`, else `defaults.ttl`) in seconds; 0 means never.
- **Added.** Each model file in `GET /api/models` carries `added_at` (unix ms): the file's modification time on the models folder; null for a missing file or a command profile.
- **Which machine the disk is.** The `disk` block of `GET /api/models` carries `host`: the scheduler's node name (`local_node`).
- **Benchmarks of a model.** `GET /api/bench/runs?model=<file>` lists the runs with a step on that model file (a step recorded before steps carried their file matches by the profiles of that file now). The catalog entry's `bench.reports` counts that model's completed runs. MCP `list_runs` takes `model`.

## Scheduler image: per-device readings only from a cold load

No agent change, no new port, no schema change.

- **A per-device overhead reading is taken only from a cold load** on that node: measured bytes sent there of at least half of what the log puts on its devices. A cached reload (the worker already held the tensors) gives no reading.
- **Rows read from cached loads are dropped once at start**, decided from the event history, with a history line, also when the reading's profile is a generated benchmark profile no longer in the configuration. Each start writes a count line and a `learnedNeed` event with `device_rows_checked` and `device_rows_dropped`, also when none are dropped.
- **No host or per-device reading from an unsettled base**: when an instance that ran left the node less than one `free_average_window` before the new one was created, the base free figure may still show it; that load gives no reading.

## Scheduler image: stable placement among equal consoles

No agent change, no new port, no schema change.

- **An idle plan no longer follows free-memory noise.** New setting `placement_tolerance_mib` (128): consoles within it are equal, taken warm first (the last ready load there used the profile's model file), then by name; a split over them is even. The figure a console is ordered by moves only after its usable memory moves by more than twice the tolerance. Fit is still checked on the exact figures, so every profile's action is unchanged; forced profiles and chosen-zones loads are byte-identical to before. `0` restores the old order. Runbook: "Stable placement among equal consoles".

## Scheduler image: each zone's tier

No agent change, no new port, no schema change.

- **Each zone says its tier.** `/api/nodes` and `/api/status` `agents` carry `tier` (index, priority, rule as stored, headroom, shared memory, link speed, settle) as the scheduler matched it, or `tier_reason: "no tier matches"`; `GET /api/config/tiers` adds `tier_zones` (each tier's zones now, and `never_reached` below an empty match). Runbook: "Which tier a zone is in".

## Scheduler image: the per-device overhead measured per shape, machine and device count

No agent change, no new port. Schema: one new table, `needs_device_overhead` (shape, node, devices, the figure in force with its date, the log's part, the last three readings with their dates), under its own ledger `needs_device_migrations` (v1). No existing table or ledger changes, so the previous image opens the file as before.

- **The per-device overhead is measured** on every worker node of a ready load, per shape, machine and device count, never used across counts, by the keep-the-higher rule. Until then, and with `device_overhead_setting_only`, `device_overhead_mib` (600) is used.
- **Where it applies:** an estimated need of that shape on that machine and device count. The load that measures it also stores the shape's own measured need, which plans without any per-device overhead, so on its own the figure changes no plan; `GET /api/needs` lists `device_overheads` with `used`.
- **The plan's memory rows** of an estimated need show `device_overhead_mib`, `device_overhead_source` and `device_overhead_measured_at`.
- **A host overhead row lists only the profiles that use it**: a forced profile on its first forced node and its device count; one without forced nodes on any row of its shape.

## Scheduler image: zone actions take names

No agent change, no new port, no schema change.

- **Zone actions take names.** `POST /api/zone-actions/{pause|unpause|force-unload|drain}` (dry run and real call) and the MCP tools `pause_zones`, `unpause_zones`, `drain_zones`, `force_unload_zones` take zone names as well as ids, resolved as `/api/load` does; a name two zones share is refused with a sentence naming them; an unknown one is still 400.

## Scheduler image: host overhead, keep the higher and by device count

No agent change, no new port. Schema: one new table, `needs_host_by_count` (shape, node, devices, the figure in force with its date, the last three readings with their dates), under its own ledger `needs_host_count_migrations` (v1). `needs_host_overhead` and its ledger stay at version 1 and receive the one-device figure in force, so the previous image opens the file and plans as it did.

- **Keep the higher.** A reading replaces the figure in force only when higher; it comes down only after a llama build or model file change, or after three consecutive lower readings (to the highest of the three). `GET /api/needs` shows the last three readings; the plan's `host_overhead_measured_at` is the date of the figure in force.
- **By device count.** A host overhead is kept per shape, machine and device count and never used across counts. Existing rows become the one-device figure; a split host plans with the setting until its own load measures it.
- **The copied rows are corrected once at start** from the event history: the figure in force becomes the highest reading for that shape, machine and one device, with a history line saying so.

## Scheduler image: the host overhead measured per machine and model

No agent change, no new port. Schema: one new table, `needs_host_overhead`, under its own ledger `needs_host_migrations` (v1) in the scheduler database; no existing table or ledger changes, so the previous image opens the file and plans as before.

- **Host overhead measured.** For a profile with `host: node`, the first hosted load of a shape on a machine plans with `host_overhead_mib`; after it, plans of that shape hosted on that machine use what the load measured there (the machine's measured use less the load log's device memory on it), with the margin rules as they are. Every other machine and shape keeps the setting. Before any measurement exists, every plan is the one the previous image gives.
- **The plan says which.** `host_overhead_source` (`setting` or `measured`) and `host_overhead_measured_at` in the plan and `GET /api/profiles`, and on the host row of the plan's `memory` section.
- **Listed and forgotten with the needs.** `GET /api/needs` has `host_overheads`; forgetting a shape forgets them. A load that ends abnormally can only raise a figure.
- **Setting `host_overhead_setting_only`** (default false): true plans every host with `host_overhead_mib` again; the figures are kept.

## Scheduler image: short names without a publisher prefix

No agent change, no new port, no schema change.

- **Short names drop a publisher prefix.** A leading word of letters (no digit, no hyphen) followed by an underscore is dropped from `short_name`: `moonshotai_kimi-dev-72b` is now `kimi-dev-72b`, `thudm_glm-4-32b-0414` is `glm-4-32b-0414`, `google_gemma-3-4b-it` is `gemma-3-4b`. When two catalog files would then share a name, both keep their prefix. It applies to `/api/models` and to request rows (worked out on read, so older rows follow). The full file name is still in `model_file` and `file`.

## Scheduler image: Zones backend, third slice (phase 4)

No agent change. No new listening port. No schema change (the SSH user per group is not in this image).

- **Setting `ui_model_actions` removed.** It existed in v47 and v48 (default true, a page switch for Load, Unload and Force unload) and is gone: those actions are simply part of the page. A database where it was stored still opens: the stored value is dropped without an error and does not count as an unknown field (configuration writes need no force); the next revision is stored without it. `PATCH /api/config/settings {"ui_model_actions": ...}` now answers 400 `invalid_config` ("unknown settings setting"), as any key the schema does not know. In a YAML file it is read and ignored. v47 and v48 on data this image wrote start as before (the key is absent: their default, true).
- **Default model source for new machines.** Setting `default_model_source` (section agents, empty by default): `share:<host>:/<path>`, `dir:/<path>` or `push`. Create new zone uses it when the request gives no `model_source`; with neither it refuses 400 "no model source: set the default model source for new machines or give one for this zone". `GET /api/zones/pending` gives `default_model_source`.
- **Create new zone.** `POST /api/zones/pending {name, group?, model_source?, mode?}` gives a command; `GET /install.sh?zone=<id>` serves the install script (Potluck's address, name and model source filled in; `potluck-agent-setup` served at `/install/potluck-agent-setup`); the name must be new (409 when an active, lost or removed zone or another waiting pending zone has it); the first agent new to Potluck registering with that name joins it and is put in the group, and gets nothing else from the name. In memory only (a restart forgets it: the script then answers 404 "this zone was not found: create it again in Potluck"), expires within the hour (`ttl_min` 5 to 60, default 60); counted nowhere while waiting (`state_text` "Waiting for the machine to check in"). The script refuses on a console (any one of the fleet console's markers, or a host name starting `ps5-` unless run with the runbook's override) and on the scheduler's machine and prints what it will do first (`--dry-run` only prints). MCP `create_pending_zone`, `list_pending_zones`, `cancel_pending_zone`.
- **Actions on a selection of zones.** `POST /api/zone-actions/{pause|unpause|force-unload|drain}` with `nodes` and `comment`; `dry_run` answers what would happen (per zone effect, models that unload and every zone they leave, runs cut) for the confirm dialog. Pause and unpause need Switch zones, force-unload and drain Load and unload models. MCP `pause_zones`, `unpause_zones`, `drain_zones`, `force_unload_zones`. A drain's plan and answer say `next_load`: the next load may start on another zone. A selection action without a comment (no body `comment`, no `X-Comment` header) is 400 unless `dry_run`.

## Scheduler image: Zones backend, second slice (phase 4)

No agent change. No new listening port.

- **Drain then unload.** `POST /api/models/drain/{model}` (and `undrain`): the model admits nothing new and unloads once its runs finish, nothing cut; the answer and the status give an ETA (`eta_s`, `drain_eta_s`) from the profile's average run length. Requests arriving meanwhile queue. MCP `drain_model`, `undrain_model`.
- **Setting `ui_model_actions`** (default true, no restart): false and the web UI offers no Load a model, Unload or Force unload. A page switch only: REST and MCP are unchanged by it. The page reads it as `settings.ui_model_actions` of `GET /api/config/settings`.
- **Uptime leaves removed machines out.** `GET /api/nodes/uptime`: a removed machine is not in `zones` and its seconds count in no group and not in the fleet.
- **History by zone group or list.** `GET /api/history?group=<name>` and `node=a,b,c` (ids or names); MCP `query_history` takes `group`.
- **Load on chosen zones.** `POST /api/load` and `/api/plan` take `nodes`: this load is placed there as `force_nodes` would, the profile unchanged; `pinned_nodes` on the instance; 409 while the model is loaded or queued, or when a chosen zone is lost, excluded, paused, set aside or outside the pool. MCP `load_model`, `plan_load` take `nodes`.
- **Last cold load per zone.** `last_load_link` {mb_s, bytes, load_s, at, model, kind} from the newest ready load that really moved the model to the zone (measured bytes, at least 256 MiB to that zone, at least 2 s; history `loadFinished`); warm, short and unmeasured loads keep the previous figure. `kind: "lower_bound"`: over the whole load time, not a link test.

- **Chip name.** `chip` per zone from its stats' GPU name (absent on a PS5, which reports none); `chip` per group (common name; `mixed` when two names differ; absent when a member reports none).
- **Needs attention first, defined by the server.** Each zone in `/api/nodes` (and `/api/status` agents) has `attention_rank`; `GET /api/nodes?sort=attention|name`; MCP `list_zones`. A group's `needs_attention` lists lost before set aside.

## Scheduler image: usage per key and model short names (phase 3, slice 2)

No agent change, no new port.
- **`scheduler.db`: a new table `agent_usage` as version 2 of `access_migrations`; `cfg_migrations` stays at 3.**
- **`usage.db`: a new column `client_requests.ctx` under a new ledger `usage_ext_migrations` (version 1); `usage_migrations` stays at 4.**

- **Usage per key.** Each key's requests per UTC day, with the ones denied by its permissions and the ones refused because a permission is Ask me, over REST and MCP. `GET /api/agents` gives each key `usage` for the last 7 days (sums and `by_day`). Kept 90 days.
- **Model short names.** `/api/models` entries and request rows carry `short_name` (`qwen3.5-4b`, `gemma-4-27b`): the page's rule, and a trailing `-it` or `-instruct` dropped unless two catalog files would then share the name (those keep it). One rule for both; a row's name is worked out on read, against the catalog as it is then; request rows keep `ctx`, the profile's ctx when the request came in, so a run reads `qwen3.5-4b:8k` after its profile is deleted.
- **Fix: a scheduled benchmark run could be missed.** A schedule check reads the suite list before it takes the manager lock; one whose list was older than a newer check could throw away that check's schedule state, which was then made again from the current time, so an `at` time that had just passed moved to the next day. A check now leaves alone the states made after it read its list. Rare on live (it needs two checks around a suite being saved); it made `TestScheduleQueuesADueSuiteOnce` fail about 2 % of the time.
- **Going back to v44:** it opens both files and loses nothing. It ignores `agent_usage` (its access ledger check lets a newer ledger be): keys resolve, `request_count` and last use go on, the days it runs are not counted per day. It keeps its request log on with the newer `usage.db` (its ledger is still at 4; it never names `ctx`); its rows have no `ctx` and show without one when this image returns.

## Scheduler image: MCP access keys (phase 3)

No agent change, no new port. **`scheduler.db`: a new table `agent_access` with its own ledger `access_migrations` (version 1); `cfg_migrations` stays at 3**, so the previous image still opens the database (it ignores the two tables). See the runbook, "Access keys".

- **Access keys with expiry and permissions.** New keys start with `ptl_` and show as `ptl_••••7c2e`; each has an expiry (default 30 days, or never) and four permissions: Observe (allow, off), Switch zones, Load and unload models, Change settings (allow, ask, off). A new key may observe only unless set otherwise. Status: active, expiring (within 7 days), expired, revoked. Create and Manage take name, description, `expires_at` and `permissions`; the create and rotate answers carry the settings to paste into an MCP client (`mcp_settings`, URL from the `Host` header).
- **Enforced for requests that carry a key, on REST and MCP.** One route table (`internal/api/scopes.go`) decides what each route needs; beyond its permissions a keyed request gets 403 with a sentence naming the permission; over MCP the tools a key has Off are not listed. Ask me is refused until approvals exist. Unknown, expired and revoked keys get 401. A request without a key is the default user with full access, as before.
- **Existing keys keep working unchanged**: every key made before (`lls_...`) has every permission and no expiry until its permissions or expiry are set in Manage.
- **Expiry warnings.** History events `agentKeyExpiring` (once at 7 days, once at 1 day left) and `agentKeyExpired` (once), checked hourly, kept with the key so a restart does not repeat them. The health summary's MCP row says "· N expire soon" and needs attention while a key expires within 7 days.
- **Client credentials stay with the client.** A credential that is not a Potluck key (`Authorization: Bearer sk-...`, Basic, anything not beginning `ptl_` or `lls_`) is ignored and written nowhere (log, audit, events, request log). The header fix of v40 (below) keeps every client credential header away from the model servers.
- **Setting `default_user_name`** (`anonymous` unless set, no restart): the name of the default user in the audit log and the request log.
- **Going back to the previous image:** it starts on the migrated database and loses nothing. There, `lls_` keys work as before; `ptl_` keys work as identity when sent as `X-Agent-Key`, while a `ptl_` Bearer token is not read as a key (the request runs as the default user); expiry and permissions are not enforced; revoked keys stay revoked. A key rotated there keeps its permissions and expiry when this image returns, with the stored start as its hint.

## Scheduler image: client credentials stay with the client

Fix on top of v36. No agent change, no schema change, no new port.

- **No client credential header is passed on to a model server**, on every proxied route (`/v1/...`, `/upstream/...`), streamed or not, for a llama-server on the scheduler's machine and one hosted on a console alike. Dropped: `Authorization`, `Proxy-Authorization`, `X-Api-Key`, `Api-Key`, `X-Goog-Api-Key`, `X-Auth-Token`, `Cookie`, `X-Agent-Key` (one list, `proxy.ClientCredentialHeaders`). Before, a llama-server on the scheduler's machine received the client's `Authorization` header (often another provider's real key, sent by habit), and every model server received the client's other credential headers. A console-hosted server still gets exactly Potluck's own launch key (`Authorization: Bearer <launch key>`), never the client's value instead of it or beside it. The log store proxy (`/logs/`) drops the same list.
- A `command` profile whose own server checks a key from the client's header would now be refused by that server; none is known (llama-server launches never take the client's key).
- **What a model server still sees** (unchanged by this fix; see the runbook, "What a model server sees"): the client's other headers as sent, among them `User-Agent`, `Origin`, `Referer`, `X-Real-Ip`, `Via`, `X-Client-Ip`, `True-Client-Ip`, `Cf-Connecting-Ip`, `X-Request-Id`, `Accept-Language` and any custom header; and `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` set by the scheduler itself (the connection's address, which behind a published Docker port is the bridge gateway, the host name the client used, and the scheme). The client's own `Forwarded` and `X-Forwarded-*` are not passed on.
- **Potluck's own headers stay with Potluck.** `X-Actor`, `X-Comment` and `X-Source` (who made a change, why, from where) are no longer passed on to a model server; Potluck still reads them for its audit and request log.

## Scheduler image: Zones backend (phase 4)

No agent change. No new listening port.

- **One event per start for the known machines.** The start writes one `knownMachines` event for the fleet (data `machines`: id, name, last_seen) in place of one `nodeMembership` event per carried machine, which filled each machine's recent events at every start. The per-machine warning stays, written only for a machine that ends up listed as lost. The events of v39 to v41 are still read.
- **Zone groups.** A zone is in one group or none. `GET/POST /api/groups`, `PATCH/DELETE /api/groups/{name}`, `POST/DELETE /api/groups/{name}/members`, `POST /api/groups/{name}/pause|unpause` (each member paused or unpaused, one audit entry each), MCP tools to match, `/ws` topic `groups` (sent only on change), `group` on each zone in `/api/nodes` and `/api/status` agents. New tables `zone_groups` and `zone_group_members` in `scheduler.db` with their own ledger `group_migrations`; an older image ignores them (runbook D, "Zone groups").
- **Uptime over days.** `GET /api/nodes/uptime?days=7` (MCP `get_uptime`): per zone, group, ungrouped and fleet, up (free, in use, loading) over counted (up, lost, set aside); switched-off time left out and given as `off_s`; `window.complete` false while the history is younger than the window. `GET /api/groups` carries `uptime_7d` per group. `/api/nodes/availability?group=` now filters to a group's zones (was 501). No schema change (reads `node_hours`).
- **One set of zone counts.** `GET /api/nodes` answers `counts` (total, reachable, up, down, lost, set_aside, off, in_use, free, loading) and each zone its `zone_state`; the Zones row of `/api/health` takes the same count and gains `up`, `in_use`, `free` and `loading` in its facts (its other facts and its text keep their meaning).

## Scheduler image: known machines across a restart (phase 4)

No agent change, no `scheduler.db` or `usage.db` schema change, no new port.

- **A machine that is off across a restart is listed.** It was not listed at all when its agent did not register again. The machines the previous run listed when it ended (active or lost, not removed or left) are read back from the event history; a machine an older image had already dropped stays unlisted. One that has not registered 65 s after the start is `lost` in `/api/nodes` and `/api/status` `agents`, with the new fields `absent_since_start` and `last_seen_at`, counts as down in `/api/health`, and its hours are lost in the availability series. Placement and plans do not see it. A removed machine stays removed, now under its name. It stays listed until its agent registers or the owner removes it: each start writes an info `nodeMembership` event for every machine it carries. `last_seen_at` is also set on any node that is lost or left, and lost `nodeMembership` events carry `last_seen`. See the runbook, "A machine that is off across a restart".
- **A lost machine is down, even when paused or excluded.** The Zones row of `/api/health` and the availability hours counted a lost machine that was also paused or excluded as switched off (and reachable in the row), while `/api/nodes` called it lost. Membership lost or left now wins: it is down; removed stays off.

## Scheduler image: system health (phase 2)

Ships after slice 1b. No agent change, no `scheduler.db` or `usage.db` schema change, no new port.

- **One judged health summary.** `GET /api/health` (MCP `get_system_health`, `/ws` topic `health` asked for by name, sent again only when a row's state, text, count or link, the heart or the recent lines change; evaluated every 2 s while subscribed, not at all without a subscriber) answers the System health popup's rows (Zones, Runs, Scheduler, MCP server, Storage, Queue, Alerts), each with a state, its sentence, a count and a link, the warnings of the last 2 hours in short sentences, and the heart's state, colour and issue count; it answers while the core loop is stalled. See the runbook, "System health".
- **Disk capacity and free space.** One reader runs `statfs` on the data, history, child log and models folders every 30 s with a 5 s timeout per read (a hung network share keeps its last figures and is marked `timeout`); `/api/system` `storage.folders` and `GET /api/models` `disk` read its cache.
- **Core-loop health in production** (B9): `/api/system` `loop` has the step in progress (`busy_now_ms`) and the longest step in the last minute, 10 minutes, hour and since the start; a step over the new setting `loop_step_warn_ms` (1000) is a `loopSlowStep` history event, at most one a minute.
- **Setting `models_disk_budget_gb`** (0, off): the Storage row also judges the model files against it.
- **`nodeQuarantined` events** add `reason` and `until` to their data.

## Scheduler image: live requests (slice 1b)

Ships with or after slice 1a. No agent change, no `scheduler.db` or `usage.db` schema change, no new port.

- **Fix after v32: a client that leaves mid-stream is cancelled.** It was `failed`, reason `aborted`, with every token null. Now it is `cancelled`, reason `client_left`, on `/v1/chat/completions`, `/v1/completions` and `/upstream` inference alike, and keeps what the stream said so far: `tokens_out` (counted from the stream; the message says "tokens_out counted from the stream"), `decode_tps`, `duration_ms`, and `tokens_in`, `tokens_reused`, `prefill_tps` when the request had asked for them (`timings_per_token`, `return_progress`). It counts as cancelled in the hourly and daily totals, with its tokens. `failed` stays for the model server or the scheduler failing; a model server that drops the stream is still `failed` (`aborted`), and now keeps the tokens counted so far as well. A non-streamed request whose client leaves is `cancelled` with its tokens null. Also fixed: a client that left before the answer began (non-streamed) was recorded `failed` (`upstream_error`); and a row's `stream` flag learnt at the end was not stored. Rows stored before the fix are left as they are (one such failed row is on live, 18:33 UTC on 23 Nov 2026).

- **Live rows on `/ws`.** A `requests` topic, asked for by name: a snapshot when a client subscribes, then each request as it is queued, starts and ends, and once a second the running rows with live figures. The snapshot always comes before the changes made after the subscription. With no subscriber nothing is built and the tick loop sleeps; nothing runs in the core loop.
- **Prompt figures while a request runs**, when the request asked llama-server for them (`return_progress` or `timings_per_token`): tokens in, reused tokens, prefill rate and `prefill_processed`. Progress events are not counted as output tokens, nor as the first token. A plain stream still reports the prompt only at its end.
- **Setting `requests_live_timings`** (off by default, no restart): adds `"timings_per_token": true` after the opening brace of streamed `/v1/chat/completions` and `/v1/completions` bodies that do not set the key themselves; the rest of the body is unchanged byte for byte and Content-Length follows. Never `return_progress`. Benchmark requests (`X-Bench-Run`) are left as sent. The client then sees a `timings` key on each event; first-token time and the events themselves are otherwise unchanged (to be measured on a console before it is turned on).
- **Machines for `/upstream` rows.** A passthrough row names the instance, load session and machines (with roles) that served the model, taken from the scheduler's snapshot without a lease.
- **Just-finished rows from memory.** The last 64 finished requests are kept in memory: `/api/requests` and `/api/requests/<id>` show a request the moment it ends (before the writer stores it), and with `usage.db` off. `history_begins_at` is `null` (not a negative number) when `usage.db` is off.
- **Token counting checked against the pinned llama-server** (`a01665d30de2`): `usage.prompt_tokens` counts every prompt token, reused ones included, and `prompt_tokens_details.cached_tokens` the reused ones; `timings.prompt_n` counts only the tokens read. Tests on the response shapes of that build.

## Scheduler image: usage store (slice 1a)

Ships after the own-slope image. No agent change, no `scheduler.db` migration: everything new is kept in `usage.db`, a second file in the data folder that an older image ignores.

- **Request log in its own file.** Every `/v1` and `/upstream` request is a row in `usage.db`, beside `scheduler.db` in the data folder (not in `scheduler.db`: no migration there, and an older image starts on the same folder and ignores the file). Status `queued`, `running`, `done`, `failed` (reason `stall`, `cut`, `upstream_error`, `upstream_status`, `aborted`, `scheduler_restart`), `refused` (the scheduler's reason) or `cancelled` (`client_left`, `client_left_queued`: a client that leaves while queued is now recorded); times (queued, started, first token, ended); profile and model; tokens in (reused ones counted, and also stored apart), out, prefill and decode rates; the machines with their role (host or helper); the caller (agent key name, else the default user) and source address; the benchmark run and the load session. Writes never run on the request path or in the core loop: one supervised writer drains a bounded queue in batches; a full queue drops non-final updates first and counts them.
- **Request routes and MCP tools.** `GET /api/requests` (paged, newest first, queued and running ones first with live token counts; filters `status`, `profile`, `node`, `from`, `to`, `bench`, `caller`; MCP `list_requests`), `GET /api/requests/<id>` (`get_request`), `GET /api/requests/summary?from&to&step=hour|day&profile` (totals, series, live counts, `oldest_ts`, `history_begins_at`; `get_request_summary`). With `usage.db` off, `history_begins_at` is `null` in both. `/api/system` shows the file under `storage.usage`.
- **Hourly and daily totals** of the request log, kept 13 months and for ever. Settings `usage_request_days` (90) and `usage_hourly_days` (396), restart required.
- **A full disk** never stops the scheduler or a request: the writes fail and are counted (`failed`, `last_error`, one WARN a minute at most), the store stays on and writes again once there is space. Each write runs in its own savepoint, so a failed one is undone alone; when SQLite drops the whole transaction (as it does on a full disk) the batch is abandoned and counted, never half written. About 0.5 KB on disk per request and 0.13 KB per machine-hour; the WAL is cut back to 8 MiB at most after a checkpoint.
- **A damaged `usage.db`** is moved aside as `usage.db.damaged-<UTC time>` with one WARN, and the history begins again; it never makes the scheduler unhealthy. `GET /api/metrics/activity` (the last 200 requests, in memory) is unchanged.
- **Availability, hour by hour.** A sampler notes each machine's state every 10 s (free, in use with how busy, loading, down, switched off) from what Potluck already holds, and keeps seconds per state per UTC hour in `usage.db`; hours it did not see read unknown. With `usage.db` off no sampler runs (no read of the core loop's state) and the route answers an empty series with `recording` false. `GET /api/nodes/availability` (MCP `get_availability`) answers hour or day cells with uptime and `history_begins_at`. See the runbook, "Availability, hour by hour".
- **Fix after the first day live: inference only, host first.** The first image recorded every `/upstream` call, monitoring polls included (`/slots` about once a second while a model is loaded). Now only a POST to one of the pinned llama-server's inference routes is a row, for `/v1` and `/upstream` alike; anything else passes through with no recorder work. The allow-list (one table, used by `/v1`, `/upstream` and the clean-up) also holds the routes a command profile serves: audio transcription, translation and speech, image generation. Usage migration 4 deletes the stored rows whose path is not on it, then rebuilds the hourly totals of each hour and the daily totals of each UTC day that held one from the rows that remain, in one transaction, with one INFO line: rows before, deleted, after, hours and days rebuilt. A row's `nodes` now list the host first: for a model hosted on the scheduler's machine, that machine (the local node) is the host, then the consoles as helpers; each machine has its `share`, absent for a host with no layers. `/api/nodes/availability` leaves out a removed machine for a range it was only off in, and sends seconds and `uptime` with 3 decimals at most.
- **Role and share per machine.** Each member of an instance has `role` (host or helper) and `share` of the model in `/api/status` and as `member` in `/api/nodes`; instances gain `host`, `host_node` and `parallel`.
- **Why a zone is set aside or off.** Quarantines say their `reason`, `message`, load and `since`; `/api/nodes` adds `set_aside`, and `paused_at`/`paused_actor`, `excluded_at`/`excluded_actor` from the audit log.
- **Free in N s.** A claimed or settling node has `free_at`, `free_in_s`, `free_basis` and `next` in `/api/nodes` (`free_at`, `free_basis` in `view.nodes`). Each of these facts is left out (not sent as `""`, `0` or `null`) where it does not apply, so an idle fleet's `/api/status` and `/api/nodes` read as before.
- **One writer per file, and a gate figure.** A second `usage.db` store in the same process is refused (off, one WARN). `/api/system` `storage.usage` reports `queued`, `queue_high_water`, `queue_size`, `dropped`, `dropped_terminal`, `failed`, `last_error`, `written` and `size_bytes` (the file and its WAL): after a day of recording, `dropped` and `dropped_terminal` at 0 and `queue_high_water` well under `queue_size` mean nothing was lost.

## Scheduler image after Phase 0: own slope

- **The model's own slope.** Where a model has measurements of one placement shape (same model file, slots, cache type, flash attention, extra arguments, host kind and device count) at two or more contexts, a profile of that shape at another context takes the straight line through the two rows nearest its context, in both directions, instead of the formula's step. A third row on the line within 128 MiB confirms it, and so does the formula's step when it predicts one of two rows from the other within 128 MiB: the figure then counts as a measurement; otherwise, with two rows only, it gets the estimate margin (+5%). A row off the line by more than 128 MiB, or a falling line, means no line on that count. A sliding-window model (the header's sliding window) is concave in the context: its rows below the window are not used, nothing is derived below the window, and between two rows its line is used only when confirmed. Lines never join rows of two device counts, and a line decides only for a placement on its own device count: it is never raised, lowered or kept for another count (a profile placed on a count without a line takes what it took before: its shape's measurements under the count rule, else the formula step). Order of sources for a placement on k devices: a measurement of the shape on k; the server-hosted twin (host: node); a confirmed line on k, which joins the shape's measurements on other counts (one on more devices, moved down by the per-device cost, still counts where it is higher); a measurement of the shape on another count, under the count rule; a two-point line on k; the formula-step derivation; the estimate. The basis reads "own slope of this model on N devices: S MiB per 1k context, from ctx A and B (latest DATE); confirmed by ctx C within 128 MiB"; `/api/profiles` adds `derived_slope_mib_per_1k_ctx` and `derived_slope_from_ctx`, a plan adds `derived_slope` (devices, `mib_per1k_ctx`, `from_ctx`, `confirmed_by`, `confirmed`). The formula step's pair check, as before, only pairs rows on the same device count. Validated on the live store: 294 leave-one-out predictions over seven models, worst error 0 MiB.
- **Model headers read in the background at start** (not in v26): the headers of every model the profiles and the stored measurements name are read by a background task (scheduler.header_reads), never in the scheduler's loop, so the first `GET /api/needs` after a start no longer waits on them (about 220 ms on live with v26); until the read is done a profile keeps its estimate and `derivation_check` lists no pair.

## Next scheduler image (after v26; no agent change)

- **History `node` filter takes an id or a name.** `GET /api/history?node=` (and MCP `query_history`) matches events that name the node by its id or its hostname, so the zone panel's "Recent events" (which asks by id) lists the zone's events.
- **A missing model file no longer blocks every configuration write.** A write is refused for a missing file only when it adds a profile or points one at a new file; profiles that already pointed at the missing file stay, other writes (settings, other profiles, deleting those profiles) go through. Loading such a profile is refused at plan time: "memory need unknown: model file "x.gguf" is missing from models_dir …".
- **`bench_max_run_minutes` applies without a restart.** The benchmark manager reads it when each run starts (it was read once at start, so a raised limit kept cutting runs at the old one until a restart). Its range is still 1 to 10080 minutes (720 allowed); the default stays 240: set 720 for a 6 to 7 hour Full pass.
- **`GET /unload` is deprecated; `POST /unload` added.** `POST /unload` unloads everything idle and answers `OK` like the GET. `GET /unload` still works but answers with `Deprecation: true` and a `Warning` header naming `POST /unload` and `POST /api/models/unload`, and logs one WARN per call with the caller's address (runbook, "Unload everything idle"). Nothing in this repository calls the GET.

## Next scheduler image (after v25; agent stays 0.1.9)

- **Derived needs.** A profile with no measurement of its own shape takes its need from the same model measured at another context (same slots, cache type, flash attention, extra arguments and host kind; the nearest context): the measured total with the part that grows with the window (KV cache, and the compute buffer on each device) recomputed by the estimate's formula. The direction matters: a model that uses less than the formula (sliding-window or MLA caches) is over-predicted going up and under-predicted going down. When the model has pairs of measurements at two contexts, each predicted from the other, and all are within 512 MiB, it derives in both directions as measured ("derived from the measurement at ctx N (date); …"). When its pairs disagree, or the source is more than 512 MiB below its own window's estimate, it derives upward only, with the estimate margin (+5%), and only where the figure is below the estimate path ("derived upward from ctx N (conservative: this model uses less than the formula)"). With one measurement and no pair: upward only, +5%. Downward otherwise, or when an upward pair under-predicts by more than 512 MiB (a model above the formula), the estimate stays. A derived figure is never below both the truth and the estimate without margin less 512 MiB; going up, never below the truth for a model at or below the formula. The basis says which; `/api/profiles` and `/api/models` add `derived_from_ctx`, and `GET /api/needs` adds `derivation_check` (the tolerance and every pair with its error). The first load records the shape's own measurement, which replaces it. The derivation's estimates and pair checks are computed once per state of the measurement store (a model's pairs again only when its own rows change), never on a configuration write, and a model's GGUF header is read once per version of the file, not again after each configuration write. At start the headers of every model the profiles and the stored measurements name are read in the background, never in the scheduler's loop; until that read is done a profile keeps its estimate (and `derivation_check` lists no pair). Order of sources: own measurement, then (host: node) the server-hosted one, then derived, then the estimate.

Shipped already in v25 (picked onto it), listed here for the record:

- **Plan rows say what they are built from.** Per node of a plan's `memory`, additive: `mem_available_mib`, `mem_available_avg_mib`, `mem_available_reading`, `watchdog_floor_mib`, `placeable_mib`, `placeable_adjust_mib`/`placeable_adjust_why` and `predicted_lowest_available_mib` (shared-memory nodes; `placeable_mib` on every node). `free_now_mib` (after the floor) and `available_mib` (after floor and headroom) are unchanged. The Placement preview prints "available A − floor F − headroom H = placeable P; after this load about L left". See the runbook's memory section.
- **`gpu_util_percent`** in `/api/nodes`: the busiest GPU's utilisation from the agent's stats.

## Next release: benchmark data model

The heading takes the release number when it ships.

### What is new

- **One benchmark on its own.** `POST /api/bench/benchmarks/<id>/run` (MCP `run_benchmark`) runs a benchmark without a suite. The run has `kind: "benchmark"` and `benchmark_id`; every other run has `kind: "suite"`. `GET /api/bench/runs` filters by `kind` and `benchmark`. See the benchmark guide, section 4.
- **The measurement record.** Every number a step measures is also a row of one shape: metric, value (of), unit, where it came from, what it describes, and its conditions (cold verified, first or steady generation, thinking, memory kind, scorer). `GET /api/bench/runs/<id>/measurements` (MCP `get_run_measurements`), the history across runs at `GET /api/bench/measurements` (MCP `query_measurements`), the metric list at `GET /api/bench/metrics`. See the benchmark guide, section 5.

- **Recipes and groups.** A benchmark with `inputs` (model, ctx, placement, thinking) instead of a profile is a recipe; the profile is made from the inputs before each step (`generated: true`, never over a profile a person wrote). Placements offer consoles only: `auto`, `all`, `any:N`, `nodes:a,b`; one that cannot be met is a refused step. Suites are also groups (`/api/bench/groups`): entries can use a recipe with inputs, a matrix of models, placements, contexts and thinking, or another group. `GET /api/bench/groups/<id>/expand` (MCP `expand_group`) previews the steps; `run_benchmark` takes `inputs`. A recipe's measurements are under the recipe with `variant`, `ctx`, `placement` and the condition `thinking_input`, and `query_measurements` filters by them. See the benchmark guide, sections "Recipes" and "Groups".
- **Editor and schema.** `GET /api/bench/schema` gains `input_options`, `entry_options`, `placement_forms`, the new limits and two templates: "Tasks" (an inline task set) and "Cold load recipe". The benchmark editor can make a benchmark a recipe and edits a tasks phase's inline set.

- **Transcripts.** Every step that sends prompts saves its full exchange (messages sent, answers, reasoning, timings) as `<data_dir>/bench-runs/<run id>/step-NNN.json`. `GET /api/bench/runs/<id>/transcripts`, `.../steps/<n>/transcript` (`?format=md`); MCP `list_run_transcripts`, `get_step_transcript`.
- **Reports, generated when opened.** `GET /api/bench/runs/<id>/report` (MCP `get_run_report`): the summary of a group run (headline counts, issues first, a table per metric, an index), the benchmark report of a step (`?step=`), one section (`&phase=`). Formats json, md and html (a print layout with Markdown and PDF downloads). Issues are facts only; nothing is judged.
- **Retention, off by default.** Setting `bench_retention_days` (default 0: off, nothing is removed). Set to N, it trims finished runs older than N days: requests and transcripts go, the run, its steps and its measurements stay. `GET /api/bench/removals/preview?days=N` lists what N would trim without changing anything; pinned runs (`PUT`/`DELETE /api/bench/runs/<id>/pin`, MCP `pin_run`, `unpin_run`) stay; every trim is logged (`GET /api/bench/removals`, MCP `list_run_removals`).
- **Task figures in exports and trends.** The markdown and phases CSV exports carry task counts and scorer totals, `detail=tasks` gives one CSV row per task with each scorer's points, and the trends gain `tasks_answered`, `task_decode_tps`, `task_points` and `task_points_pct` (`&scorer=`).

### What changes without any setting

- Nothing is removed: retention is off until `bench_retention_days` is set.
- Migration 8 adds `runs.pinned`, `runs.trimmed_at` and the table `run_removals`. Steps that send prompts write files under `<data_dir>/bench-runs/`.
- Migration 7 adds `measurements.variant`, `ctx` and `placement`; the measurements are mapped again once at the first start. Old suites run exactly as before.
- The database gains the columns `runs.kind` and `runs.target_id` and the tables `measurements` and `bench_meta` (migration 6). At the first start every stored run is mapped into measurements once; old runs read as before, as kind `suite`.
- The suite aggregates leave direct benchmark runs out; the benchmark aggregates and the history count them.
- Profiles made by recipes never set `host`: they run on the scheduler's machine (`host: server`, the default).
- Going back after this release has migrated the database (schema 8): an image with the unhealthy mode (the next scheduler image below and later) answers 503 on `/health` and every route with "database is newer than this version: 8 > 5" and changes nothing; 0.1.9 and older start with no profiles and no runs. Either way the data is untouched: start this release again, or restore the copy of `scheduler.db` taken before the upgrade.

## Next scheduler image (agent stays 0.1.9)

- **A `host: node` profile is planned from the server-hosted measurement** of the same shape (model, context, slots, cache, arguments) until a load hosted on a node measured its own; the host overhead is still added on the host node, and the basis says "hosted on the scheduler's machine (no measurement hosted on a node yet), plus N MiB host overhead". Stored peaks stay per shape.
- **The host node's own device share** (its `Vulkan0`, ... rows) shows under that node in an instance's `nodes`, like a worker's row; it used to be listed as unmatched. Host-side buffers stay in `host_memory`.
- **Profile `description`**: optional free text, one line, at most 500 characters. Shown in `/api/config`, `/api/profiles`, `/api/models` and both UIs' profile lists. Changing only the description does not make a loaded model stale.

## 0.1.12

A programs release on a newer llama build (`potluck-llama-v0.3.0`, `81fc5e87f32de8ab7dc3b0eb85d161c889e73db3`, llama RPC protocol 11.0.0): correct output for `inkling2_loop` models split across Vulkan workers. No agent, wire, or configuration changes.

### What is new

- **A newer llama build** (`potluck-llama-v0.3.0`, commit `81fc5e87f32de8ab7dc3b0eb85d161c889e73db3`, llama RPC protocol 11.0.0): the fork release `potluck-llama-v0.3.0` moves the fork's changes onto a newer upstream llama.cpp (`9a278b02b`), plus two upstream pull requests carried by the fork until merged upstream (`rpc : add SUPPORTS_OP command` and `vulkan: add fp8 and scaled matmul support`). Together they make `inkling2_loop` models give correct output when split across Vulkan workers (with 0.1.11 they loaded but their output was wrong). Potluck's `builds.json` now names this fork for both `llama` and `rpc-server`.

### What does not change

- **No agent release**: the agent binary and its behavior are unchanged. Agents that serve 0.1.11 continue to work (once the scheduler accepts them as 0.1.12).
- **No wire changes**: the registration, heartbeat, and launch contracts are identical to 0.1.11.
- **No configuration changes**: all settings remain the same.
- **No database changes**: no schema migration is needed.

### What changes without any setting

- Every agent must be 0.1.12: 0.1.11 agents are refused with `agent_too_old` and update themselves; a Docker agent exits (75) and needs the image `potluck-agent:0.1.12`.
- A 0.1.12 scheduler serves the 0.1.11 agent (same binary), so it refuses older agents and accepts its own 0.1.12 agent. Agents never downgrade.
- The scheduler's llama-server and rpc-server now use `81fc5e87f` (`potluck-llama-v0.3.0`), llama RPC protocol 11.0.0, which gives correct output for `inkling2_loop` models on Vulkan workers.

### What to do at the roll-out

- Make `programs/0.1.12/` on the scheduler's host:
  - `release.json`: `"release": "0.1.12"`, with `builds.llama` set to `81fc5e87f32de8ab7dc3b0eb85d161c889e73db3` (the full commit as written for potluck-llama-v0.3.0).
  - `agent/`: the 0.1.12 `potluck-agent-linux-amd64` (same binary as 0.1.11, copy it), `potluck-starter.sh` (unchanged, copy it), and `SHA256SUMS` over both.
  - The platform folders (`linux-amd64-vulkan`, `linux-amd64-cuda`, ...) with the new `llama-server` and `rpc-server` binaries from the `potluck-llama-v0.3.0` fork, each with its updated `SHA256SUMS`.
- Keep `programs/0.1.11/release.json` in place: stored needs without a recorded build are matched through the served release's `release.json`.
- Build `potluck-agent:0.1.12` for the Docker laptop (deploy/agent/Dockerfile with the served binary) before the switch.
- Start the 0.1.12 scheduler. The consoles are refused with `agent_too_old`, download 0.1.12 from the scheduler and come back; on the Docker node run `potluck-agent-setup --docker ...` again (or start the new image).
- Check: `curl -s $H/api/nodes | jq '.nodes[] | {name, state, release}'` shows 0.1.12 everywhere, and `GET /api/needs` shows the same trusted count as before.

## 0.1.11

A programs release on a newer llama build (`potluck-llama-v0.2.0`, `ad6c1ede63013c58e321cd95322fa06d5eefc635`): the `inkling2_loop` model architecture is supported. No agent, wire, or configuration changes.

### What is new

- **A newer llama build** (`potluck-llama-v0.2.0`, commit `ad6c1ede63013c58e321cd95322fa06d5eefc635`): the `inkling2_loop` model architecture is supported. Potluck's `builds.json` now names this fork for both `llama` and `rpc-server`.

### What does not change

- **No agent release**: the agent binary and its behavior are unchanged. Agents that serve 0.1.10 continue to work (once the scheduler accepts them as 0.1.11).
- **No wire changes**: the registration, heartbeat, and launch contracts are identical to 0.1.10.
- **No configuration changes**: all settings remain the same.
- **No database changes**: no schema migration is needed.

### What changes without any setting

- Every agent must be 0.1.11: 0.1.10 agents are refused with `agent_too_old` and update themselves; a Docker agent exits (75) and needs the image `potluck-agent:0.1.11`.
- A 0.1.11 scheduler serves the 0.1.10 agent (same binary), so it refuses older agents and accepts its own 0.1.11 agent. Agents never downgrade.
- The scheduler's llama-server and rpc-server now use `ad6c1ede` (`potluck-llama-v0.2.0`), which supports `inkling2_loop`.

### What to do at the roll-out

- Make `programs/0.1.11/` on the scheduler's host:
  - `release.json`: `"release": "0.1.11"`, with `builds.llama` set to `ad6c1ede63013c58e321cd95322fa06d5eefc635` (the full commit as written for potluck-llama-v0.2.0).
  - `agent/`: the 0.1.11 `potluck-agent-linux-amd64` (same binary as 0.1.10, copy it), `potluck-starter.sh` (unchanged, copy it), and `SHA256SUMS` over both.
  - The platform folders (`linux-amd64-vulkan`, `linux-amd64-cuda`, ...) with the new `llama-server` and `rpc-server` binaries from the `potluck-llama-v0.2.0` fork, each with its updated `SHA256SUMS`.
- Keep `programs/0.1.10/release.json` in place: stored needs without a recorded build are matched through the served release's `release.json`.
- Build `potluck-agent:0.1.11` for the Docker laptop (deploy/agent/Dockerfile with the served binary) before the switch.
- Start the 0.1.11 scheduler. The consoles are refused with `agent_too_old`, download 0.1.11 from the scheduler and come back; on the Docker node run `potluck-agent-setup --docker ...` again (or start the new image).
- Check: `curl -s $H/api/nodes | jq '.nodes[] | {name, state, release}'` shows 0.1.11 everywhere, and `GET /api/needs` shows the same trusted count as before.

## 0.1.10

An agent release on the same llama build as 0.1.9 (`03c9c28`): the scheduler code changes only to serve it, name its sha256 and refuse older agents.

### What is new

- **A discrete Nvidia GPU's `free_mib` follows the GPU**: taken from the Nvidia exporter at every heartbeat while that source is ok, instead of the `--list-devices` read from before the last launch (the Docker laptop showed 7,679 MiB free throughout).
- **The setup script opens 50061** (host launches) from Potluck's address with 50060 and 50052; a setup run again keeps an existing 50061 rule.
- **Same-release re-fetch**: the registration answer names the served agent's `agent_sha256`; a bare or RAM-only agent of the right release with another build fetches it once per (release, sha256) while it has no launch. A Docker agent ignores it (its binary is the image's). So a rebuilt agent of the same release reaches the consoles without a release bump.
- **Who calls the agent**: `--log-level debug` (default `info`) names the source address of each allowed API call, once per source per minute. Behind Docker Desktop every caller appears as the gateway.

### What changes without any setting

- Every agent must be 0.1.10: 0.1.9 agents are refused with `agent_too_old` and update themselves; a Docker agent exits (75) and needs the image `potluck-agent:0.1.10`.
- A 0.1.10 agent that meets a 0.1.9 scheduler is refused with `potluck_too_old` and waits, asking again, until the scheduler serves 0.1.10. Agents never downgrade.
- Stored memory needs stay trusted: a need is trusted when the llama build it was measured on is the host program's and the served release's build, and 0.1.10 names the same build as 0.1.9.

### What to do at the roll-out

- Make `programs/0.1.10/` on the scheduler's host:
  - `release.json`: `"release": "0.1.10"`, `builds` and `platforms` exactly as in `programs/0.1.9/release.json` (`builds.llama` stays `03c9c28...`, the full commit as written there).
  - `agent/`: the 0.1.10 `potluck-agent-linux-amd64`, `potluck-starter.sh` (unchanged, copy it), and `SHA256SUMS` over both.
  - The platform folders (`linux-amd64-vulkan`, `linux-amd64-cuda`, ...) copied unchanged from `programs/0.1.9/`, each with its `SHA256SUMS` (copied too: the files did not change).
- Keep `programs/0.1.9/release.json` (and the older ones) in place: only stored needs without a recorded build are matched through their release's `release.json`.
- Build `potluck-agent:0.1.10` for the Docker laptop (deploy/agent/Dockerfile with the served binary) before the switch.
- Start the 0.1.10 scheduler. The consoles are refused with `agent_too_old`, download 0.1.10 from the scheduler and come back; on the Docker node run `potluck-agent-setup --docker ...` again (or start the new image).
- Check: `curl -s $H/api/nodes | jq '.nodes[] | {name, state, release}'` shows 0.1.10 everywhere, and `GET /api/needs` shows the same trusted count as before.

## 0.1.9

### What is new

- **A console as host.** A profile with `host: node` runs its `llama-server` on the first of its `force_nodes`, started by that node's agent (agent contract 6.15), instead of on the scheduler's machine. Potluck never picks a console host by itself: only a profile asks for it, and it must force its nodes. The other forced nodes are its workers, as before. Requests go to the host node's port 50061 with a key made for that launch; the port is open only while the launch exists, and every route but `/health` refuses a request without the key.
- **The host's memory is counted.** The host node's reservation carries `host_overhead_mib` (default 1024) on top of its device share, and learned needs of node-hosted loads are kept under a shape of their own, never mixed with loads hosted on the scheduler's machine.
- **The plan says where it runs.** `POST /api/plan` and `GET /api/profiles` have `host` (`server` or `node`); for a node, `host_node`, `host_overhead_mib` and, when it cannot host now, `host_problem`. The host node's row in the plan's memory section has `host_overhead_mib`.
- **`host_no_mmap`** (default off): the host reads the model with `--no-mmap`, so its read progress counts. Leave it off until measured.
- **Agent: `--advertise-addr`** for a Docker agent behind NAT, and a WARN for an `--allow-from` that covers every address.
- **Agent: an Nvidia GPU under WSL2 or Docker Desktop** (`/dev/dxg`) is found and reported as `linux-amd64-cuda`.

### What changes without any setting

- Nothing for profiles without `host: node`: they run on the scheduler's machine as before.
- Every agent must be 0.1.9: 0.1.6 agents are refused with `agent_too_old` and update themselves.

### Fixed before release

- **A host launch asked the node for its whole budget.** `min_mem_available_mib` of a launch on a shared-memory node was the watchdog floor plus the node's whole budget (plus the host overhead on a host node), not this load's share; the agent then refused a console-hosted load that fit (`low_memory`, found on the canary). It is now the floor plus the node's `expect_mib`, for host and worker launches alike. Scheduler only: the 0.1.9 agent is unchanged.

### Known limits

- **No stall detection for a node-hosted load.** The stall rule needs Potluck's own byte count of an upload, and a host on a node is not Potluck's process, so a stuck node-hosted load ends only at its load timeout: the profile's `load_timeout`, else 120 s + 2 x (file size x share / link speed) over every node, the host node included. Set `load_timeout` on a `host: node` profile to bound it.
- **A console-hosted model is stopped at a scheduler restart**, not kept.
- **The tensor split is not reduced by the overhead** on the host node; give the host node a smaller split by hand if it is tight.

### What to do at the roll-out

- Make `programs/0.1.9/` on the scheduler's host: `release.json` with `"release": "0.1.9"`, the same `builds` (`llama` must be a fork build whose `llama-server` takes `--api-key-file`) and `platforms` as 0.1.6; `agent/` with the 0.1.9 `potluck-agent-linux-amd64` and its `SHA256SUMS`; the platform folders copied from `programs/0.1.6/` when the llama build did not change (each with its `SHA256SUMS`).
- Keep `programs/0.1.6/release.json` in place: stored needs measured under it stay trusted only through it.
- Start the 0.1.9 scheduler. The consoles are refused with `agent_too_old`, download the 0.1.9 agent from the scheduler and come back; a Docker node needs the image `potluck-agent:0.1.9`.
- Before the first `host: node` load, open the host node's port 50061 to the scheduler's address only; open 50052 between consoles only for a node-hosted load that also uses other consoles as workers.

## 0.1.8

### What is new

- **Tasks phase.** A benchmark phase `tasks` sends each task of a fixed task set once, in order, to the loaded profile (temperature 0, the set's seed, streamed; thinking follows the profile) and keeps every answer and reasoning text with its finish reason, prompt and completion tokens, time to first token, tok/s, wall time and error. A failed or timed-out task is recorded and the phase goes on; the phase has its own `timeout_s`, and what it did not send is recorded as `not_sent`. Potluck never runs an answer and never scores one. See the benchmark guide, section "Tasks".
- **Task sets** (format `potluck-tasks/1`) are stored through `POST /api/bench/task-sets` (MCP `create_task_set`), fixed per id and version, and identified by a content hash; a phase can also carry a set inline. A benchmark that names a set that is not stored is refused (422).
- **Scores.** `PUT /api/bench/runs/<id>/scores/<scorer>` (MCP `put_task_scores`) attaches a scorer's points to a run's tasks, replacing that scorer's earlier post; the run shows the total per scorer. `GET /api/bench/runs/<id>/tasks` (MCP `get_run_tasks`) and `.../tasks/<result_id>` (MCP `get_task_answer`) read the answers. External result sets stay for results measured outside Potluck.
- **Run page.** A tasks phase shows the set, tasks sent, answered, failed and not sent, the median decode speed, each scorer's total, and a row per task with a link to its answer.
- **Kit script.** `scripts/bench-tasks.py` builds a task set from a kit folder, pulls a run's answers in the kit's layout, and posts the kit's test scores or a ready scores file.
- **Background tasks are isolated.** A failure (an internal error) in one of the scheduler's background tasks no longer takes the scheduler down. The task restarts alone, rebuilding its state where it needs to (the event stream reconnects browsers to a fresh snapshot, the history writer continues in a fresh file, the benchmark manager fails the run in hand and unloads its models), or the work it was doing fails with an error. Architecture, "What restarts when", lists every task.
- **Failures are visible.** Each one is logged at error level with its stack, recorded as an `internalFailure` event, and counted. `GET /api/system` lists the tasks (`tasks`: restarts, failures in the last minute, last failure time and message) and `internal_failures_total`. The About page has a "Background tasks" card and warns after a failure in the last hour.
- **Bounded stop with exit code 3.** Three places still stop Potluck, because their state cannot be rebuilt in place: the scheduler loop, the pool's lost-node check and applying a configuration change. The same task failing three times within 60 s stops it too. The stop logs the reason, records it, kills every model process Potluck started, and exits with code 3 within 5 s; Docker starts it again.
- **No lock is left held.** A failure inside a section that holds the lock of shared state (the pool, the scheduler, the learned needs, the history, the model processes, the configuration, the benchmarks) releases the lock and stops Potluck the bounded way, whatever the task: the state may be half-written, and a restart rebuilds it from the database. A failure outside such a section follows the task's own policy.
- **One bad input counts once.** The members of one fan-out (the probes of one pre-flight, the launches or stops of one load, the members of a benchmark group, the nodes of one cache eviction) count as one failure toward the three-in-a-minute stop.

### What changes without any setting

- The database gains the tables `task_sets`, `task_results` and `task_scores` at the first start (migration 5); older runs read as before. The run JSON gains `phases[].tasks` only on tasks phases.
- The benchmark client keeps `finish_reason`, `usage` and the reasoning text of an answer, and the partial answer of a stream that was cut off.
- A configuration change whose apply fails answers 500 ("the change is saved ... Potluck restarts now to apply it"), then Potluck restarts and applies it from the database.
- An HTTP handler panic is answered by net/http as before, and is now also logged with its stack and counted. Goroutines a request starts (a cache eviction, a prefetch) are isolated too: their failure becomes the request's error.
- A failure while Potluck is already stopping (a signal) does not cut the shutdown's grace short: the shutdown goes on and exits with code 3.

### What to do at the roll-out

- Nothing beyond the usual update (runbook, F). Check that the container's restart policy is `unless-stopped` (the standing layout has it), so an exit with code 3 starts Potluck again.

## 0.1.7

### What is new

- **Excluding a machine that profiles force.** Setting `exclude_nodes` while saved profiles force an excluded machine is accepted. The profiles stay as they are; the answer lists each one in `warnings` (`profile "<id>": force_nodes: node "<node>" is excluded by exclude_nodes entry "<entry>"; the profile is kept and is refused until the exclusion is lifted`) and in `blocked_by_exclusion` (`profile`, `node`, `entry`). The same holds the other way round, for a profile written to force an excluded machine, for `import-config` (one note per profile) and for the seed. `GET /api/profiles` marks such a profile with `blocked_by_exclusion: <entry>`. At run time it is refused as before, now naming the entry, and the plan says the same. Lifting the exclusion makes it work again without touching it.
- **A model still running on a machine being excluded.** Excluding a machine stops new placements only: a model placed there before keeps running and serving until it is unloaded (no automatic drain). Every configuration write lists such models in `loaded_on_excluded_nodes` (`profile`, `state`, `nodes`, `entries`, `loaded_since`) and in `warnings`. `GET /api/nodes` and the agents of `GET /api/status` give such a machine `running_while_excluded` (`profile`, `state`, `since`) next to `excluded`; the Nodes page says "Excluded, busy" and names the model.
- **Benchmark steps refused by an exclusion.** Only a profile that FORCES an excluded machine is refused this way. Such a step ends with the outcome `refused_by_exclusion` and the scheduler's reason, and is not judged: its result is `not_judged` (`expect.not_judged: true`), it does not stop a `stop_on_failure` suite, it is not a regression, and it stays out of the benchmark and suite pass rates and the trends. Exports say "not judged", the history event is `info` with `result: not_judged` and no `pass`, and the pages say "Not judged (excluded node)". The run summary has `ran` and `refused_by_exclusion` next to `passed` and `failed`; a run whose every step was refused this way has the result `not_judged`. The aggregates (`GET /api/bench/aggregates`) give each benchmark and suite `judged` (the steps or runs the rate is over) and a `pass_rate` of `null` when nothing was judged; the pages then say "not judged" instead of a percentage. The `benchRunFinished` event has `refused_by_exclusion` and its text counts the not-judged steps. An automatic profile that finds no room because machines are excluded gets the ordinary refusal (`cluster busy` after the queue wait, or `does not fit`), counted as a failure as before; its message names the excluded machines and how many there are. An automatic profile whose `allow_tiers` only excluded machines satisfy is refused at once (`does not fit`, no Retry-After), and the message says "allow_tiers [...] admits only nodes excluded by config: ...".
- **Naming.** The outcome `refused` stays what it was: an ordinary refusal, judged against the expectation. `refused_by_exclusion` is the outcome described above. `not_judged` is a step or run result (next to `pass`, `fail`, `partial`), never an outcome.
- **The plan names the entry.** `POST /api/plan` has `excluded_by` (the exclude_nodes entry) when it refuses a profile that forces an excluded machine; `GET /api/profiles` takes `blocked_by_exclusion` from it.
- **Capability words per machine.** `GET /api/nodes`, the agents of `GET /api/status` and the MCP status view show `capabilities` for every machine (an empty list when there are none); the Nodes page says it in words.

### Fixed

- The Nodes page used an undefined name when it read the entry that excludes a machine (release 0.1.6).

## 0.1.6

### What is new

- **Memory reservation rule.** Before a load, Potluck can work out what each machine will take once the conversation has filled the context, and keep that much free. It is controlled by `fill_reserve_kib_per_token`, `placement_uses_reserved`, `margin_measured_mib`, `margin_estimated_percent` with `margin_estimated_min_mib`, and `reserved_drift_warn_mib`; all are off by default, so placement stays as before until you turn them on (runbook, "Tightening or loosening the reservation").
- **Per-machine memory breakdown.** `POST /api/plan` has a memory section that shows for each machine what the load will take, what the machine has and what remains. The Nodes page shows what is reserved on each machine against what it measures.
- **Cold-load benchmarks.** A load phase with the `cold` option first drops the model file from the file cache of every machine involved, then loads. The result says "verified" when every machine really ended with the file out of its cache, and "not guaranteed" with the reason otherwise. A new template, "Cold, reload, loaded", is a ready starting point. A benchmark that does not end ready now always unloads its model before the next one starts, and with the suite option `evict_others` a run no longer waits for other models that are loaded but idle: its loads may push them out like any load.
- **Stored measurements you can see and clear.** `GET /api/needs` lists every stored memory measurement with its shape, device count, llama build and whether it is trusted. `POST /api/needs/forget` forgets one.
- **File cache eviction on the agent and through Potluck.** Agents that can do it say so with the capability word `file_cache_evict` and accept a request to drop one model file from their file cache. `POST /api/cache/evict` asks the named machines, and Potluck's own, to do so; the cold-load benchmark uses it.
- **The busy file.** On a bare Linux install the agent keeps `/run/potluck/busy` in place while a model is starting, loaded or stopping, so other software on the machine (maintenance scripts, updaters) can tell not to disturb it. The agent's local status page shows the same as `busy`, `launches` and `busy_since`.
- **Start-up time from the real start.** When the start-up marks file carries `boot_origin`, the start-up figure counts from it, so a soft restart now includes its shutdown. Each record says where its figure counts from. With the console's `boot_ready` mark as well, the figure ends at the later of `boot_ready` and the moment Potluck found the machine placeable, so it is the same figure the console shows (`placeable_s` and `headline_end` keep Potluck's own point and say which ended it).

### What changes without any setting

- **Measured needs are kept by the shape of a load and the number of devices.** A measurement belongs to the model file and its memory-relevant settings, not to the profile name, so profiles of the same shape share it and deleting or renaming a profile keeps it.
- **Measurements are trusted only for the llama build they were made with.** A measurement from another build only ever raises a need until a load measures it again.
- **The need per device count applies even with every reservation setting off.** A load spread over more devices than were measured is counted with the extra per-device cost, so it can now wait in the queue where it used to start.
- **Command profiles are no longer shut out by `no_auto_nodes`.** A command profile runs on the local machine alone, so listing that machine in `no_auto_nodes` no longer stops it; excluding the machine still does.
- **Excluded machines are shown as excluded.** A machine named in `exclude_nodes` says "excluded" on the status and node pages, with the entry that excludes it, instead of looking like a normal idle machine.
- **Clean shutdown.** Stopping Potluck now stops every part that uses the database (the pool, the catalog build, the audit queue) before the database is closed, so no write is lost on the way out.
- **Fixed data race.** A scheduler query whose caller gave up could still write the caller's result; it no longer does.

### What to do at the roll-out

- Put the 0.1.6 programs in `programs/0.1.6/` and start the 0.1.6 scheduler. Agents in the field run 0.1.4: they are refused as too old and update themselves; a Docker machine needs the image `potluck-agent:0.1.6`.
- Keep the previous release's `release.json` (`programs/0.1.4/release.json`) in the programs folder. Measurements stored before 0.1.6 stay trusted only through it; without it they count only above the estimate until each profile loads again.
- Leave the reservation settings off at first. Turn them on one at a time and check the plan's memory section before and after.
- Expect some loads over several devices to queue where they started before (see the device-count rule above).

## 0.1.5

A scheduler image only: it still served and required release 0.1.4 of the agent.

- The profile listing reads one consistent configuration, and a lease of a profile deleted since it was granted no longer crashes the scheduler.
- Lock fixes: start-up records, history and configuration callbacks are written after the locks are released, and cancelling a benchmark no longer waits on itself.
- The memory estimate counts each device's compute buffers and no longer estimates a KV cache for the recurrent layers of hybrid models.
- The load event says, per machine, whether the model came from the file cache.
- The Benchmarks page shows external results: result sets measured outside the benchmark runner.

## 0.1.4

The refusal at arrival of a forced profile that can never fit; the unpause delivered to the agent before the node takes load; lowest available memory by kind and the file cache figures; the node feed and start-up records; the `local_node` setting and the "pool" wording; learned memory needs kept across a Potluck restart; no remount of a share that is mounted but not answering; stale start-up marks ignored after a soft restart.

## 0.1.3

The forced-fit check before any eviction; paused and unplaced nodes never evicted and a pause winning after a claim; the benchmark step facts; planned and blocked suites; the agent's file cache figure.

## 0.1.2

The rest of central logging: the agent's log shipper, Potluck's own lines, the read side.

## 0.1.1

The memory check before a launch with its review, and the first part of central logging.
