#!/bin/bash
# Switch live Potluck to a new scheduler image and a staged release folder,
# together. Refuses to start while anything is loaded or queued. Keeps the
# way back on disk: the old image (checked to exist), the old release folder
# as <release>-pre-<tag>, the compose override as .pre-<tag> and a copy of
# data/ as data.bak-pre-<tag>.
#
#   usage: switch.sh <old image> <new image> <staged release folder> <tag>
#   e.g.   switch.sh llm-scheduler:v109.4-0c6cfe2 llm-scheduler:v110-abc1234 ~/potluck-build-v110-abc1234.out/programs/0.1.12 v110
#
# Going back (nothing loaded or queued): stop potluck, move <release> aside
# and <release>-pre-<tag> back (none when <release> is new), restore the
# .pre-<tag> override, start.
#
# env: POTLUCK_ROOT (default /srv/potluck), LIVE (default http://127.0.0.1:3122).
set -u
OLD=${1:?old image}; NEW=${2:?new image}; STAGED=${3:?staged release folder}; TAG=${4:?tag}
ROOT=${POTLUCK_ROOT:-/srv/potluck}; H=${LIVE:-http://127.0.0.1:3122}; P=$ROOT/programs
REL=$(basename "$STAGED")
date -u +"precheck %FT%TZ"
docker image inspect "$OLD" --format "way-back image ok {{.Id}}" || { echo "NO WAY-BACK IMAGE: stop"; exit 1; }
docker image inspect "$NEW" --format "new image ok {{.Id}}" || exit 1
S=$(curl -s "$H/api/status"); echo "$S" | jq -c '{loaded: [.instances[]? | {profile, state, in_flight}], queue: (.queue|length)}'
[ "$(echo "$S" | jq '(.instances // []) | length')" = 0 ] && [ "$(echo "$S" | jq '(.queue // []) | length')" = 0 ] \
  || { echo "SOMETHING LOADED OR QUEUED: stop"; exit 1; }
cd "$ROOT/compose"
grep -q "image: $OLD" docker-compose.override.yml || { echo "override does not name $OLD: stop"; exit 1; }
[ -e "$P/$REL-pre-$TAG" ] && { echo "$P/$REL-pre-$TAG exists: stop"; exit 1; }
[ -e "$ROOT/data.bak-pre-$TAG" ] && { echo "$ROOT/data.bak-pre-$TAG exists: stop"; exit 1; }
rm -rf "$P/$REL.next"; cp -a "$STAGED" "$P/$REL.next"
for d in "$P/$REL.next"/*/; do (cd "$d" && sha256sum -c --quiet SHA256SUMS) || { echo "BAD $d: stop"; rm -rf "$P/$REL.next"; exit 1; }; done
cp docker-compose.override.yml "docker-compose.override.yml.pre-$TAG"
date -u +"stop %FT%TZ"; docker compose stop potluck </dev/null
cp -a "$ROOT/data" "$ROOT/data.bak-pre-$TAG" && du -sh "$ROOT/data.bak-pre-$TAG"
if [ -e "$P/$REL" ]; then mv "$P/$REL" "$P/$REL-pre-$TAG" || exit 1; fi
mv "$P/$REL.next" "$P/$REL" || exit 1
sed -i "s#image: $OLD#image: $NEW#" docker-compose.override.yml; grep -n "image: llm-scheduler" docker-compose.override.yml
docker compose up -d potluck </dev/null
date -u +"SWITCH %FT%TZ"
for i in $(seq 1 60); do curl -fsS -m 2 "$H/health" >/dev/null 2>&1 && break; sleep 1; done; date -u +"health %FT%TZ"
curl -s "$H/api/system" | jq -c '{version, programs}'
