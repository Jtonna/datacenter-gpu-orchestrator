# fakellama

A stand-in for `llama-server-rpc` (design 7.4, 11). Tests build it with
`harness.BuildFakeLlama(t)` and run it as a subprocess.

It accepts any command line. `--host`, `--port`, `--model/-m`, `--rpc`,
`--device/-dev`, `--tensor-split/-ts`, `--ctx-size/-c`, `--parallel/-np`, `-lv/--verbosity/--log-verbosity` and
`--list-devices` are understood; every other flag is tolerated, with or
without a value.

`--list-devices` prints the same text as llama.cpp's
`common_print_available_devices()`:

```
Available devices:
  RPC0: 192.0.2.2:50052 (15000 MiB, 14000 MiB free)
  CUDA0: NVIDIA GeForce RTX 5060 (8151 MiB, 7000 MiB free)
```

Otherwise it serves `/health`, `/v1/chat/completions` (JSON or SSE),
`/v1/completions`, `/v1/embeddings`, `/props`, `/slots`, `/v1/models`, `/tokenize` (a token per four characters). Until
loaded, every endpoint answers 503 `{"error":{"message":"Loading model",...}}`.
`n_ctx` per slot is `--ctx-size / --parallel`.

## Environment variables

| Variable | Effect |
|---|---|
| `FAKELLAMA_START_LOG` | File to which one JSON line is appended per start: time, pid, mode (`serve` or `list-devices`), full `argv`, and every `FAKELLAMA_*` and `LLAMA_ARG_*` env var, plus `CUDA_VISIBLE_DEVICES` when set (even empty). |
| `FAKELLAMA_LOAD_DELAY` | Duration (e.g. `500ms`) before `/health` turns 200. Default 0. |
| `FAKELLAMA_NEVER_HEALTHY` | Non-empty: stay in "loading" forever. |
| `FAKELLAMA_EXIT_CODE` | Exit with this code, after `FAKELLAMA_EXIT_AFTER` (default 0s), printing a line on stderr. Simulates a load failure. |
| `FAKELLAMA_EXIT_AFTER` | Delay for the above. |
| `FAKELLAMA_DEVICES` | `--list-devices` list as `NAME:totalMiB:freeMiB,...`, or `none`. Default: `RPC<i>` per `--rpc` endpoint plus `CUDA0`. |
| `FAKELLAMA_LIST_DEVICES_HANG` | Non-empty: `--list-devices` blocks forever, printing nothing (busy rpc-server). |
| `FAKELLAMA_LIST_DEVICES_EXIT` | Non-zero: `--list-devices` prints an error on stderr and exits with this code. |
| `FAKELLAMA_STREAM_CHUNKS` | Content chunks per reply. Default 5. |
| `FAKELLAMA_STREAM_DELAY` | Pause between streamed chunks. Default 0. |
| `FAKELLAMA_STALL_AFTER` | Streaming: after N content chunks send nothing more and hold the connection until the client leaves. Default off. |
| `FAKELLAMA_COUNT_PROMPT` | Non-empty: a chat's prompt is a quarter of its messages' characters (at least 10), and when it grows the previous prompt is reported as cached (`cache_n`), as `/tokenize` counts; a context fill then reaches its marks. Default: every prompt is 10 tokens. |
| `FAKELLAMA_TRAINED_CTX` | N: the model's trained context. `/props` reports the slot context capped at N, as llama-server caps it; an `--override-kv <arch>.context_length=int:M` on the command line lifts it to M. Default: no cap. |
| `FAKELLAMA_LOAD_LOG` | On start (before listening), and only when the command line has `-lv N` with N >= 4 (`--verbosity`, `--log-verbosity`; llama.cpp hides these INFO lines at its default 3), print llama.cpp style `model` / `KV` / `compute buffer size` lines on stderr: `auto` (one set per `--device` name, 1000/200/100 MiB) or `NAME:modelMiB:kvMiB:computeMiB,...`. RPC devices are named `RPC0[<endpoint>]` as in llama.cpp. A `CPU_Mapped` model line and unrelated lines are interleaved. Default: nothing. |
| `FAKELLAMA_IGNORE_SIGTERM` | Non-empty: log "ignoring" on stderr and keep running on SIGTERM/interrupt. |

By default SIGTERM or interrupt exits 0 at once. The SIGTERM tests are skipped
on Windows, where Go cannot deliver that signal to a child.

## Additions for the end-to-end tests

| Item | Effect |
|---|---|
| `FAKELLAMA_LIST_DEVICES_HANG_ADDR` | Comma-separated `--rpc` endpoints. `--list-devices` blocks forever only when one of its `--rpc` endpoints is listed (one busy worker among several). |
| `fakellama --nvidia-smi [totalMiB [usedMiB]]` | Prints `total, used` (default `8151, 0`) and exits: a stand-in for the `nvidia-smi` command in `local_probe_cmd`. |

## `--fit-print` (a stand-in for `llama-fit-params`)

A command line with `--fit-print` (any value) is a projection run: the start
log records mode `fit-print`, and the fake prints one
`<name> <modelMiB> <contextMiB> <computeMiB>` line per device on stdout, then a
`Host` line, and exits 0. With `--fit-print json` it prints the same figures
as one `potluck-fit/1` JSON object on one line instead (each device and the
host with `output` 0 and `self` the sum; the host's model resident unless
`FAKELLAMA_FIT_LAZY` is set; build commit `FAKELLAMA_BUILD`, default
`a01665d30`).

| Variable | Effect |
|---|---|
| `FAKELLAMA_FIT_PRINT` | Empty or `auto`: one line per `--device` name (default: `RPC<i>` per `--rpc` endpoint, then `CUDA0`) with `1000 200 100`, then `Host 0 0 0`. Otherwise `NAME:model:ctx:compute,...;Host:model:ctx:compute`, printed in that order; without the `;Host:...` part no Host line is printed. |
| `FAKELLAMA_FIT_EXIT` | Non-zero: print an error on stderr and exit with this code. |
| `FAKELLAMA_FIT_HANG` | Non-empty: block forever, printing nothing. |
| `FAKELLAMA_FIT_GARBAGE` | Printed as an extra stdout line before the device lines. |
| `FAKELLAMA_FIT_LAZY` | With `json`: that many MiB (at most the host's model) move from `model_resident` to `model_mapped_lazy`. |
| `FAKELLAMA_FIT_TEXT_ONLY` | Non-empty: refuse `--fit-print json` as a build before the JSON form does (an error on stderr, exit 1, nothing on stdout); `on` still works. |
