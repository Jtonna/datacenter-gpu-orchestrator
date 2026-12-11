#!/bin/bash
# Build one release candidate from a clean clone at one commit, on the machine
# that runs Potluck. Starts nothing and changes nothing live.
#
#   usage: build.sh <commit> <label> <base image>
#   e.g.   build.sh 56d1db54de9c39cf4298714b52f3660eebacff73 v110 potluck-base:llama-cd0148a-fit
#
# Makes, next to the clone ~/potluck-build-<label>-<short>:
#   - the scheduler image llm-scheduler:<label>-<short>;
#   - <clone>.out/potluck-agent-linux-amd64, the agent binary;
#   - <clone>.out/programs/<release>/, a copy of the served release folder
#     with only agent/ changed (new agent, the starter of the commit, new
#     SHA256SUMS). Every other file is checked to be unchanged.
#
# A new release number (the agent's release is not served yet): set
# FROM_RELEASE to the served release to start from. Its folder is copied as
# the new release's, with only agent/ and the "release" of release.json
# changed.
#
# env: REPO (clone URL), POTLUCK_ROOT (default /srv/potluck), FROM_RELEASE.
set -euo pipefail
S=${1:?commit}; LABEL=${2:?label}; BASE=${3:?base image}
REPO=${REPO:-https://github.com/Jtonna/datacenter-gpu-orchestrator.git}
ROOT=${POTLUCK_ROOT:-/srv/potluck}
D=$HOME/potluck-build-$LABEL-${S:0:7}; O=$D.out
rm -rf "$D" "$O"
git clone -q "$REPO" "$D" </dev/null
git -C "$D" checkout -q --detach "$S" </dev/null
s=$(git -C "$D" rev-parse --short=7 HEAD)
[ -z "$(git -C "$D" status --porcelain)" ] || { echo "dirty tree: stop"; exit 1; }
mkdir -p "$O"
date -u +"start %FT%TZ commit $(git -C "$D" rev-parse HEAD)"

IMG=llm-scheduler:$LABEL-$s
docker image inspect "$BASE" >/dev/null || { echo "no base image $BASE: stop"; exit 1; }
nice -n 19 docker build -q -f "$D/deploy/Dockerfile" --build-arg BASE_IMAGE="$BASE" \
  --build-arg VERSION="$LABEL-$s" -t "$IMG" "$D" </dev/null
docker image inspect "$IMG" --format "scheduler image $IMG {{.Id}}"

docker run --rm -v "$D":/src:ro -v "$O":/out -v potluck-gocache:/root/.cache -v potluck-gomod:/go/pkg/mod \
  -w /src -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false golang:1.25 \
  go build -ldflags '-s -w' -o /out/potluck-agent-linux-amd64 ./cmd/potluck-agent </dev/null
REL=$("$O/potluck-agent-linux-amd64" version | head -1)
echo "agent release $REL sha256 $(sha256sum "$O/potluck-agent-linux-amd64" | cut -c1-64)"

P=$ROOT/programs; N=$O/programs; FROM=${FROM_RELEASE:-$REL}
[ -d "$P/$FROM" ] || { echo "no served release folder $P/$FROM: stop"; exit 1; }
[ "$FROM" = "$REL" ] || [ ! -e "$P/$REL" ] || { echo "$P/$REL exists: stop"; exit 1; }
mkdir -p "$N" && cp -a "$P/$FROM" "$N/$REL"
if [ "$FROM" != "$REL" ]; then
  sed -i "s/\"release\": *\"$FROM\"/\"release\": \"$REL\"/" "$N/$REL/release.json"
  grep -q "\"release\": \"$REL\"" "$N/$REL/release.json" || { echo "release.json not renumbered: stop"; exit 1; }
  echo "release $FROM copied as $REL"; diff "$P/$FROM/release.json" "$N/$REL/release.json" || true
fi
cp "$O/potluck-agent-linux-amd64" "$N/$REL/agent/"
cp "$D/deploy/agent/potluck-starter.sh" "$N/$REL/agent/"
chmod 755 "$N/$REL/agent/potluck-agent-linux-amd64" "$N/$REL/agent/potluck-starter.sh"
(cd "$N/$REL/agent" && sha256sum potluck-agent-linux-amd64 potluck-starter.sh > SHA256SUMS && cat SHA256SUMS)
for d in "$N/$REL"/*/; do (cd "$d" && sha256sum -c --quiet SHA256SUMS) || { echo "BAD sums in $d: stop"; exit 1; }; done
diff <(cd "$P/$FROM" && find . -type f ! -path './agent/*' ! -path ./release.json -exec sha256sum {} + | sort -k2) \
     <(cd "$N/$REL" && find . -type f ! -path './agent/*' ! -path ./release.json -exec sha256sum {} + | sort -k2) >/dev/null \
  || { echo "non-agent files differ from the served release: stop"; exit 1; }
cmp -s "$P/$FROM/agent/potluck-starter.sh" "$N/$REL/agent/potluck-starter.sh" && echo "starter unchanged" || echo "starter CHANGED"
echo "programs staged in $N/$REL (llama and exporters identical to the served release)"
date -u +"built %FT%TZ"
