# Release scripts

Run on the machine that runs Potluck, from a clean clone of this repository
at the release commit. Each script prints `date -u` times for the record.

| Script | What it does |
|---|---|
| `build.sh <commit> <label> <base image>` | Clean clone at the commit; scheduler image `llm-scheduler:<label>-<short>`; agent binary; the served release folder copied with only `agent/` changed. Starts nothing. |
| `stage-llama.sh <dist> <full llama commit> <out>` | A new llama build staged into a copy of the served release folder: `llama-server` and `rpc-server` of every platform, `SHA256SUMS`, `builds.llama`; agent folder and exporters checked unchanged. Copy the result to `programs/<release>.next`. |
| `readiness.sh <image> <programs root> <src>` | The candidate on a copy of live (databases, history, fake agents mirrored from `/api/nodes`), internal network, no host port; served UI check (`ui-served.sh`); removed at the end. |
| `project-accept.sh <image> <programs root> <src>` | Placement acceptance on a copy of live with real projections: live's plans (today) against the copy's after a pre-warm (`POST /api/projection`) of each production profile; `WIPE=1` deletes every learned figure in the copy first; `EXTRA_PROFILES` adds profiles. Refuses unless live is idle and no hand test runs on the seed nodes. |
| `project-seed.sh check\|start\|stop` | The real rpc-servers behind the copy's projections: per fake node, an rpc-server of its class (`SEEDS`: name glob, `sudo` or `docker:<container>`, ssh target, program path) on that class's seed node, run in place from the agent's own programs on ports from 50108, stopped by pid; a forwarder on the copy's network reaches only them. `project-seed-fit.sh` is the copy's `fit_params_bin`. |
| `docker-agent-update.sh <ssh target> <binary> <tag>` | New agent binary into a Docker agent node: its running image plus the binary; old container kept stopped. Refuses while the container runs anything besides the agent. |
| `plan-profiles.sh <profile>...` | One plan line per profile (action, host, why it waits); observes only. Run before and after a switch: a profile that starts before and waits after needs one load to measure on the new llama build. |
| `switch.sh <old image> <new image> <staged release> <tag>` | Live switch of image and release folder together; refuses while anything is loaded or queued; keeps the old image, folder, override and a copy of `data/`. |

Bare and RAM-only agents need no script: they fetch a served agent binary with
another sha256 by themselves while idle (agent contract 5.4).
