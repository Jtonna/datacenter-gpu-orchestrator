#!/bin/bash
# Stage a new llama build into a copy of the served release folder, on the
# machine that runs Potluck. Changes nothing live: the result goes to <out>.
#
#   usage: stage-llama.sh <dist> <full llama commit> <out>
#   e.g.   stage-llama.sh ~/llama-build-v041/dist 128216897284863bbf1e89d9f80f6e426332a3de ~/llama-stage-v041
#
# <dist> holds one folder per platform (linux-amd64-vulkan, linux-amd64-cuda)
# with llama-server and rpc-server, as the fork's .github/potluck/build.sh
# makes them. Copies the served release folder (the release the served
# release.json names), puts in the two programs of every platform, rewrites
# each SHA256SUMS, sets builds.llama, and checks that the agent folder and the
# exporters are unchanged and that each llama-server names the commit.
# Then copy <out>/<release> to programs/<release>.next (runbook E).
#
# env: POTLUCK_ROOT (default /srv/potluck), LIVE (default http://127.0.0.1:3122).
set -euo pipefail
DIST=${1:?dist}; NEW=${2:?full llama commit}; OUT=${3:?out}
ROOT=${POTLUCK_ROOT:-/srv/potluck}; P=$ROOT/programs
[ ${#NEW} = 40 ] || { echo "give the full 40-character commit: stop"; exit 1; }
REL=$(curl -s "${LIVE:-http://127.0.0.1:3122}/api/system" | jq -r '.programs.release // empty')
[ -n "$REL" ] && [ -f "$P/$REL/release.json" ] || { echo "cannot read the served release: stop"; exit 1; }
OLD=$(jq -r .builds.llama "$P/$REL/release.json")
date -u +"start %FT%TZ release $REL llama $OLD -> $NEW"
rm -rf "$OUT"; mkdir -p "$OUT"; ST=$OUT/$REL
cp -a "$P/$REL" "$ST"
for d in "$ST"/*/; do
  p=$(basename "$d"); [ "$p" = agent ] && continue
  [ -x "$DIST/$p/llama-server" ] && [ -x "$DIST/$p/rpc-server" ] || { echo "no programs for $p in $DIST: stop"; exit 1; }
  # --version needs the platform's runtime libraries; without them the
  # binary must still carry the commit.
  v=$("$DIST/$p/llama-server" --version 2>&1 | grep -o 'commit [0-9a-f]*' | head -1 || true)
  if [ -n "$v" ]; then
    case "$NEW" in ${v#commit }*) ;; *) echo "$p llama-server says '$v', not $NEW: stop"; exit 1 ;; esac
  else
    v="--version not runnable here"
    grep -a -q "${NEW:0:9}" "$DIST/$p/llama-server" || { echo "$p llama-server does not contain ${NEW:0:9}: stop"; exit 1; }
  fi
  grep -a -q "${NEW:0:9}" "$DIST/$p/rpc-server" || { echo "$p rpc-server does not contain ${NEW:0:9}: stop"; exit 1; }
  install -m 0755 "$DIST/$p/llama-server" "$d/llama-server"
  install -m 0755 "$DIST/$p/rpc-server" "$d/rpc-server"
  (cd "$d" && names=$(awk '{print $2}' SHA256SUMS) && sha256sum $names > SHA256SUMS.new && mv SHA256SUMS.new SHA256SUMS && sha256sum -c --quiet SHA256SUMS)
  echo "== $p ($v)"; cat "$d/SHA256SUMS"
  for f in $(awk '{print $2}' "$d/SHA256SUMS"); do
    case $f in llama-server|rpc-server) ;; *) cmp -s "$P/$REL/$p/$f" "$d/$f" || { echo "$p/$f changed: stop"; exit 1; } ;; esac
  done
done
sed -i "s/\"llama\": \"$OLD\"/\"llama\": \"$NEW\"/" "$ST/release.json"
[ "$(jq -r .builds.llama "$ST/release.json")" = "$NEW" ] || { echo "builds.llama not set: stop"; exit 1; }
echo "builds.llama $(jq -r .builds.llama "$ST/release.json")"
diff -r "$P/$REL/agent" "$ST/agent" >/dev/null && echo "agent folder identical to the served one" || { echo "agent folder differs: stop"; exit 1; }
date -u +"staged %FT%TZ in $ST"
