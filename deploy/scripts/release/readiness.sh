#!/bin/bash
# Readiness of a candidate scheduler image on a COPY of live, on the machine
# that runs Potluck. Live is read only: its databases are copied with the
# sqlite backup API, its history is copied, its nodes are mirrored as fake
# agents from GET /api/nodes. The copy runs on an internal Docker network with
# no host port and is removed at the end.
#
#   usage: readiness.sh <image> <staged programs root (holds <release>/)> <src tree at the same commit>
#
# env: POTLUCK_ROOT (default /srv/potluck), LIVE (default http://127.0.0.1:3122),
#      PLAN_MODELS (space-separated models to ask POST /api/plan for on the copy),
#      COPY_SETTINGS (JSON PATCHed to the copy's settings before those plans, to try a change),
#      COPY_PROFILES (POST /api/config/profiles bodies, one JSON per line, created on the copy
#      only before those plans, to try a profile that live does not have),
#      PLAN_TEXT_MAX (characters of a plan's reason and host_choice printed, default 900).
set -u
IMG=${1:?image}; PROG=${2:?programs root}; SRC=${3:?src tree}
ROOT=${POTLUCK_ROOT:-/srv/potluck}; LIVE=${LIVE:-http://127.0.0.1:3122}
TAG=$(echo "$IMG" | tr -c 'a-zA-Z0-9\n' '-')
W=$HOME/potluck-copy-$TAG; NAME=potluck-copy-$TAG; FK=$NAME-fakes; NET=$NAME-net
HERE=$(cd "$(dirname "$0")" && pwd)
docker rm -f "$NAME" "$FK" >/dev/null 2>&1
docker run --rm -v "$(dirname "$W")":/w alpine rm -rf "/w/$(basename "$W")"
mkdir -p "$W/data" "$W/history" "$W/child-logs" "$W/fakes"
python3 - "$ROOT/data" "$W/data" <<'PY'
import sqlite3, sys
src, dst = sys.argv[1], sys.argv[2]
for f in ("scheduler.db", "usage.db"):
    try:
        s = sqlite3.connect("file:%s/%s?mode=ro" % (src, f), uri=True); d = sqlite3.connect("%s/%s" % (dst, f)); s.backup(d); d.close(); s.close()
    except Exception as e: print("copy", f, e)
PY
cp -a "$ROOT/history/." "$W/history/"
docker run --rm -v "$SRC":/src:ro -v "$W/fakes":/out -v potluck-gocache:/root/.cache -v potluck-gomod:/go/pkg/mod -w /src \
  -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.25 go build -o /out/potluck-fake-agents ./cmd/potluck-fake-agents </dev/null 2>&1 | tail -3
"$W/fakes/potluck-fake-agents" --from-status "$LIVE/api/nodes" --print > "$W/fakes/fakes.json" 2>/dev/null
echo "fake nodes: $(python3 -c "import json,sys;d=json.load(open(sys.argv[1]));print(len(d if isinstance(d,list) else d.get('nodes',d)))" "$W/fakes/fakes.json")"
docker network inspect "$NET" >/dev/null 2>&1 || docker network create --internal "$NET" >/dev/null
docker run -d --name "$NAME" --network "$NET" --init --restart no --gpus all -e LLM_SCHEDULER_PROGRAMS_DIR=/var/lib/llm-scheduler/programs \
  -v potluck-models:/models:ro -v "$PROG":/var/lib/llm-scheduler/programs:ro -v "$W/data":/var/lib/llm-scheduler/data \
  -v "$W/history":/var/lib/llm-scheduler/history -v "$W/child-logs":/var/log/llm-children "$IMG" </dev/null >/dev/null
sleep 8
docker run -d --name "$FK" --network "container:$NAME" -v "$W/fakes":/w:ro node:22-slim /w/potluck-fake-agents \
  --scheduler http://127.0.0.1:8080 --nodes /w/fakes.json </dev/null >/dev/null
sleep 45
IP=$(docker inspect -f "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}" "$NAME")
echo "-- /api/system"; curl -s "http://$IP:8080/api/system" | jq -c "{version, programs}"
echo "-- /api/nodes"; curl -s "http://$IP:8080/api/nodes" | jq -r '.nodes[] | "\(.name) \(.state) \(.release) \(.programs_ready) \(.programs_error // "")"'
echo "-- profiles: $(curl -s "http://$IP:8080/api/profiles" | jq '.profiles|length')"
echo "-- setting host_device_first: $(curl -s "http://$IP:8080/api/config/settings" | jq -c '.settings.host_device_first')"
[ -n "${COPY_SETTINGS:-}" ] && { echo "-- copy settings $COPY_SETTINGS"; curl -s -X PATCH "http://$IP:8080/api/config/settings" -d "$COPY_SETTINGS" | jq -c '{revision, changes}'; }
[ -n "${COPY_PROFILES:-}" ] && printf '%s\n' "$COPY_PROFILES" | while IFS= read -r body; do
  [ -n "$body" ] || continue
  echo "-- copy profile $(echo "$body" | jq -r .id)"; curl -s -X POST "http://$IP:8080/api/config/profiles" -d "$body" | jq -c '{revision, id, error}'
done
[ -n "${COPY_PROFILES:-}" ] && sleep 5
for m in ${PLAN_MODELS:-}; do
  echo "-- plan $m"; curl -s -X POST "http://$IP:8080/api/plan" -d "{\"model\":\"$m\"}" | jq -c --argjson n "${PLAN_TEXT_MAX:-900}" '{action, host, host_node, need_basis, need_mib, host_overhead_mib, host_overhead_source, reason: (.reason // "" | .[0:$n]), host_choice: (.host_choice // "" | .[0:$n]), placement: [.placement[]? | {id, budget_mib}]}'
done
echo "-- /ui/ $(curl -s -o /dev/null -w %{http_code} "http://$IP:8080/ui/")"
echo "-- served UI"; NODE_DOCKER_NET=$NET UI_EXEC=$SRC/scripts/ui-exec.mjs "$HERE/ui-served.sh" "http://$IP:8080" 2>&1 | tail -15
echo "-- ERROR lines: $(docker logs "$NAME" 2>&1 | grep -c "level=ERROR")"; docker logs "$NAME" 2>&1 | grep -E "level=(ERROR|WARN)" | cut -c1-260 | head -15
docker rm -f "$FK" "$NAME" >/dev/null; docker network rm "$NET" >/dev/null 2>&1
docker run --rm -v "$(dirname "$W")":/w alpine rm -rf "/w/$(basename "$W")"
docker inspect potluck --format "LIVE restarts={{.RestartCount}} image={{.Config.Image}}"; date -u +%FT%TZ
