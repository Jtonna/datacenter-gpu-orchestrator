#!/bin/bash
# Placement acceptance of a candidate on a COPY of live, with real
# llama-fit-params projections. Live is read only (its databases copied with
# the sqlite backup API, its nodes mirrored as fake agents, its plans asked
# with POST /api/plan, which changes nothing). The copy runs on an internal
# Docker network; project-seed.sh gives its projection passes real
# rpc-servers of each node class to project against. Nothing is loaded.
#
#   usage: project-accept.sh <image> <staged programs root (holds <release>/)> <src tree at the same commit>
#
# For each profile it prints live's plan (today) and the copy's plan after a
# pre-warm (POST /api/projection), and whether the copy starts on the same
# nodes. Ends with the seed stopped and the copy removed.
#
# env: POTLUCK_ROOT (default /srv/potluck), LIVE (default http://127.0.0.1:3122),
#      WIPE=1: delete every learned figure in the copy before it starts
#        (learned needs, peaks, runtime residuals, host overheads; projections stay),
#      PROFILES: profiles to plan (default: live's stage=production llama profiles);
#        when given, every other llama profile is removed from the copy first,
#        so the copy's own pre-warm projects only these,
#      EXTRA_PROFILES: a file holding a JSON array of profiles ({"id": ..., spec})
#        created on the copy and planned after the others,
#      COPY_SETTINGS: JSON PATCHed to the copy's settings before the plans,
#      LLAMA_BUILD_AS: a llama commit the copy's release names as its llama
#        build (release.json of a copy of the staged programs): a simulated
#        llama build change, and the way to run a fit tool of a newer build
#        whose RPC is unchanged (the seeds keep the served rpc-server).
set -u
IMG=${1:?image}; PROG=${2:?programs root}; SRC=${3:?src tree}
ROOT=${POTLUCK_ROOT:-/srv/potluck}; LIVE=${LIVE:-http://127.0.0.1:3122}
TAG=$(echo "$IMG" | tr -c 'a-zA-Z0-9\n' '-')
W=$HOME/potluck-accept-$TAG; NAME=potluck-accept-$TAG; FK=$NAME-fakes; NET=$NAME-net
HERE=$(cd "$(dirname "$0")" && pwd)
SEED_DIR=${SEED_DIR:-$HOME/project-seed}; export SEED_DIR
rec() { echo "RECORD $(date -u +%H:%M:%S) $*"; }

cleanup() {
  "$HERE/project-seed.sh" stop
  docker rm -f "$FK" "$NAME" >/dev/null 2>&1; docker network rm "$NET" >/dev/null 2>&1
  docker run --rm -v "$(dirname "$W")":/w alpine rm -rf "/w/$(basename "$W")"
  rec "copy $NAME removed"
}

"$HERE/project-seed.sh" check || { echo "refused: live or a seed node is busy"; exit 1; }
docker rm -f "$NAME" "$FK" >/dev/null 2>&1
docker run --rm -v "$(dirname "$W")":/w alpine rm -rf "/w/$(basename "$W")"
mkdir -p "$W/data" "$W/history" "$W/child-logs" "$W/fakes"
if [ -n "${LLAMA_BUILD_AS:-}" ]; then
  cp -a "$PROG/." "$W/programs/" 2>/dev/null || { mkdir -p "$W/programs" && cp -a "$PROG/." "$W/programs/"; }
  for f in "$W"/programs/*/release.json; do
    jq --arg b "$LLAMA_BUILD_AS" '.builds.llama = $b' "$f" > "$f.new" && mv "$f.new" "$f"
  done
  PROG=$W/programs
  rec "the copy's release names llama build $LLAMA_BUILD_AS (simulated build change)"
fi

# today: live's plans, before the copy exists
ONLY=${PROFILES:+1} # PROFILES given: the copy keeps only those (and EXTRA_PROFILES)
if [ -z "${PROFILES:-}" ]; then
  PROFILES=$(curl -s "$LIVE/api/config" | jq -r '.profiles | to_entries[] | select(.value.stage == "production" and (.value.command // "") == "") | .key' | tr '\n' ' ')
fi
other_profiles() { # url " kept ids " -> the copy's llama profile ids not kept
  curl -s "$1/api/config" | jq -r --arg keep "$2" '.profiles | to_entries[] | select((.value.command // "") == "") | .key | . as $id | select(($keep | index(" " + $id + " ")) == null)'
}
plan_line() { # url profile -> action|host|host_node|sorted placement ids|reason
  curl -s -X POST "$1/api/plan" -d "{\"model\":\"$2\"}" | jq -r '[.action // ("error: " + (.error.message // .error // "?" | tostring)), .host // "", .host_node // "", ([.placement[]?.id] | sort | join(",")), ((.reason // "") | gsub("[|\n]"; " ") | .[0:240]), (.memory.projection.state // "")] | join("|")'
}
declare -A TODAY
for p in $PROFILES; do TODAY[$p]=$(plan_line "$LIVE" "$p"); done
rec "live plans read for $(echo $PROFILES | wc -w) profiles"

python3 - "$ROOT/data" "$W/data" "${WIPE:-0}" <<'PY'
import sqlite3, sys
src, dst, wipe = sys.argv[1], sys.argv[2], sys.argv[3] == "1"
for f in ("scheduler.db", "usage.db"):
    try:
        s = sqlite3.connect("file:%s/%s?mode=ro" % (src, f), uri=True); d = sqlite3.connect("%s/%s" % (dst, f)); s.backup(d); d.close(); s.close()
    except Exception as e: print("copy", f, e)
if wipe:
    d = sqlite3.connect("%s/scheduler.db" % dst)
    for t in ("learned_needs", "needs_by_placement", "needs_by_shape", "needs_device_overhead",
              "needs_host_by_count", "needs_host_overhead", "needs_projection_residual"):
        try:
            n = d.execute("DELETE FROM %s" % t).rowcount; print("wiped", t, n)
        except Exception as e: print("wipe", t, e)
    d.commit(); d.close()
PY
cp -a "$ROOT/history/." "$W/history/"
docker run --rm -v "$SRC":/src:ro -v "$W/fakes":/out -v potluck-gocache:/root/.cache -v potluck-gomod:/go/pkg/mod -w /src \
  -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.25 go build -o /out/potluck-fake-agents ./cmd/potluck-fake-agents </dev/null 2>&1 | tail -3
"$W/fakes/potluck-fake-agents" --from-status "$LIVE/api/nodes" --print > "$W/fakes/fakes.json" 2>/dev/null
docker network inspect "$NET" >/dev/null 2>&1 || docker network create --internal "$NET" >/dev/null
"$HERE/project-seed.sh" start "$W/fakes/fakes.json" "$NET" || { cleanup; exit 1; }

docker run -d --name "$NAME" --network "$NET" --init --restart no --gpus all -e LLM_SCHEDULER_PROGRAMS_DIR=/var/lib/llm-scheduler/programs \
  -v potluck-models:/models:ro -v "$PROG":/var/lib/llm-scheduler/programs:ro -v "$W/data":/var/lib/llm-scheduler/data \
  -v "$W/history":/var/lib/llm-scheduler/history -v "$W/child-logs":/var/log/llm-children -v "$SEED_DIR/seed":/seed:ro "$IMG" </dev/null >/dev/null
sleep 8
IP=$(docker inspect -f "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}" "$NAME")
C=http://$IP:8080
SET='{"fit_params_bin":"/seed/project-seed-fit.sh"}'
[ -n "${COPY_SETTINGS:-}" ] && SET=$(jq -c -n --argjson a "$SET" --argjson b "$COPY_SETTINGS" '$a + $b')
echo "-- copy settings $SET"; curl -s -X PATCH "$C/api/config/settings" -d "$SET" | jq -c '{revision, changes}'
docker restart "$NAME" >/dev/null; sleep 8
IP=$(docker inspect -f "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}" "$NAME"); C=http://$IP:8080
docker run -d --name "$FK" --network "container:$NAME" -v "$W/fakes":/w:ro node:22-slim /w/potluck-fake-agents \
  --scheduler http://127.0.0.1:8080 --nodes /w/fakes.json --accept-launches </dev/null >/dev/null
sleep 45
echo "-- /api/system"; curl -s "$C/api/system" | jq -c '{version, fit: .programs.fit_params}'
echo "-- nodes active: $(curl -s "$C/api/nodes" | jq '[.nodes[] | select(.state == "active")] | length')"
rec "copy $NAME of $IMG up (WIPE=${WIPE:-0})"

# PROFILES given: every other llama profile leaves the copy, so its own
# pre-warm (every production profile) does not hold the nodes before the
# profiles asked for are projected (runs k and l waited 5-35 min for it)
if [ -n "$ONLY" ]; then
  keep=" $PROFILES "
  for id in $(other_profiles "$C" "$keep"); do
    curl -s -X DELETE -H "X-Comment: project-accept: only $PROFILES" "$C/api/config/profiles/$id?force=1" >/dev/null # force: benchmarks may name it
  done
  rec "copy keeps only:$keep(others removed: $(other_profiles "$C" "$keep" | wc -w) left)"
fi

EXTRA=""
if [ -n "${EXTRA_PROFILES:-}" ]; then
  for i in $(seq 0 $(($(jq length "$EXTRA_PROFILES") - 1))); do
    body=$(jq -c ".[$i]" "$EXTRA_PROFILES"); id=$(jq -r ".[$i].id" "$EXTRA_PROFILES")
    echo "-- extra profile $id: $(curl -s -X POST "$C/api/config/profiles" -d "$body" | jq -c '{id, revision, error}')"
    EXTRA="$EXTRA $id"
  done
fi

# pre-warm each profile: one pass at a time (they share the nodes)
prewarm() {
  local p res i
  for p in "$@"; do
    res=""; for i in $(seq 1 60); do
      res=$(curl -s -X POST "$C/api/projection" -d "{\"model\":\"$p\"}" | jq -r '.result // .error.message // .error')
      # nodes just released by the previous pass settle for up to about 30 s
      case "$res" in started|running|"no free node"*|"no placement"*) sleep 3 ;; *) break ;; esac
    done
    echo "-- projection $p: $res"
  done
  # the copy's own pre-warm (every production profile, also those PROFILES
  # leaves out) holds nodes while it runs: wait until its queue is empty
  # (up to 30 min), then for the last pass to end and its nodes to settle
  for i in $(seq 1 600); do
    [ "$(curl -s "$C/api/status" | jq '[.instances[]?] | length')" = 0 ] && [ -z "$(curl -s "$C/api/needs" | jq -r '.projection.prewarm.pending[]?')" ] && break
    sleep 3
  done
  sleep 120
}
prewarm $PROFILES $EXTRA
# a plan on the settled nodes may ask for a layout the pre-warm's placement
# did not (another host among the placed nodes): asking the plan notes it,
# and the next pre-warm projects it
for round in 1 2; do
  again=""
  for p in $PROFILES $EXTRA; do
    plan_line "$C" "$p" | grep -q "waiting for llama.cpp's projection" && again="$again $p"
  done
  [ -z "$again" ] && break
  rec "pre-warm round $((round + 1)) for:$again"
  prewarm $again
done
rec "pre-warm done"
echo "-- copy pre-warm state: $(curl -s "$C/api/needs" | jq -c '.projection.prewarm')"

echo "== profile | today (live) | copy | same nodes"
same=0; diff=0
for p in $PROFILES $EXTRA; do
  t=${TODAY[$p]:-}; c=$(plan_line "$C" "$p")
  tn=$(echo "$t" | cut -d'|' -f1,4); cn=$(echo "$c" | cut -d'|' -f1,4)
  if [ -n "$t" ]; then
    if [ "$tn" = "$cn" ]; then s=same; same=$((same + 1)); else s=DIFFERENT; diff=$((diff + 1)); fi
  else s=extra; fi
  echo "$p | $t | $c | $s"
done
echo "== same $same, different $diff"
# the copy's host choice and per-node figures: why a set was taken, and why
# a smaller one was not ("fewer stages not possible")
echo "== host choice and nodes (copy)"
for p in $PROFILES $EXTRA; do
  curl -s -X POST "$C/api/plan" -d "{\"model\":\"$p\"}" | jq -r --arg p "$p" '"-- \($p): \(.host_choice // "")", (.memory.nodes[]? | "   \(.node): takes \(.will_take_mib) of \(.available_mib) (weights \(.weights_mib), context \(.context_mib), fill \(.fill_reserve_mib), margin \(.margin_mib)), remains \(.remains_mib)", "     llama.cpp projects: model \(.projected_model_mib // "-"), context \(.projected_context_mib // "-"), compute \(.projected_compute_mib // "-"), output \(.projected_output_mib // "-"), host \(.projected_host_mib // "-"), runtime \(.runtime_mib // "-"); host overhead \(.host_overhead_mib // 0), free now \(.free_now_mib), headroom \(.headroom_mib)")'
done
echo "-- ERROR lines: $(docker logs "$NAME" 2>&1 | grep -c "level=ERROR")"; docker logs "$NAME" 2>&1 | grep -E "level=(ERROR|WARN)" | cut -c1-260 | head -15
cleanup
docker inspect potluck --format "LIVE restarts={{.RestartCount}} image={{.Config.Image}}"; date -u +%FT%TZ
