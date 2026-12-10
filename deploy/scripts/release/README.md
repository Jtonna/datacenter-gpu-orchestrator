# Release scripts

Run on the machine that runs Potluck, from a clean clone of this repository
at the release commit. Each script prints `date -u` times for the record.

| Script | What it does |
|---|---|
| `build.sh <commit> <label> <base image>` | Clean clone at the commit; scheduler image `llm-scheduler:<label>-<short>`; agent binary; the served release folder copied with only `agent/` changed. Starts nothing. |
| `readiness.sh <image> <programs root> <src>` | The candidate on a copy of live (databases, history, fake agents mirrored from `/api/nodes`), internal network, no host port; served UI check (`ui-served.sh`); removed at the end. |
| `docker-agent-update.sh <ssh target> <binary> <tag>` | New agent binary into a Docker agent node: its running image plus the binary; old container kept stopped. Refuses while the container runs anything besides the agent. |
| `switch.sh <old image> <new image> <staged release> <tag>` | Live switch of image and release folder together; refuses while anything is loaded or queued; keeps the old image, folder, override and a copy of `data/`. |

Bare and RAM-only agents need no script: they fetch a served agent binary with
another sha256 by themselves while idle (agent contract 5.4).
