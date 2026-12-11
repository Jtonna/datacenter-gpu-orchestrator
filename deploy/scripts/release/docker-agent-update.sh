#!/bin/bash
# Put a new agent binary into a Docker agent node, run from the machine that
# runs Potluck. The new image is the node's running image with only
# /usr/local/bin/potluck-agent replaced, so nothing else changes. The old
# container is kept, stopped, with restart "no".
#
#   usage: docker-agent-update.sh <ssh target> <agent binary> <image tag>
#   e.g.   docker-agent-update.sh admin@192.0.2.4 ~/potluck-build-v110-abc1234.out/potluck-agent-linux-amd64 0.1.12-abc1234
#
# The node must have ~/potluck-agent-run-<release>.sh, the `docker run` of its
# agent with the image potluck-agent:<release> (as potluck-agent-setup --docker
# runs it). Refuses when the container runs anything besides the agent and its
# exporters (a launch or a hand-started program). For a new release number set
# FROM_RELEASE to the node's current one: its ~/potluck-agent-run-<from>.sh is
# the model. Use the release as the image tag then, so the next update finds
# ~/potluck-agent-run-<release>.sh.
#
# Going back on the node: docker rm -f potluck-agent;
#   docker rename potluck-agent-pre-<image tag> potluck-agent;
#   docker update --restart unless-stopped potluck-agent; docker start potluck-agent
set -u
T=${1:?ssh target}; BIN=${2:?agent binary}; NEWTAG=${3:?image tag}
REL=$("$BIN" version | head -1); SUM=$(sha256sum "$BIN" | cut -c1-64)
REL=${FROM_RELEASE:-$REL}
SSH="ssh -o BatchMode=yes -o ConnectTimeout=10 $T"
date -u +"start %FT%TZ $T release $REL sha256 $SUM"
$SSH "test -f ~/potluck-agent-run-$REL.sh" || { echo "no ~/potluck-agent-run-$REL.sh on $T: stop"; exit 1; }
PROCS=$($SSH "docker top potluck-agent -eo pid,comm" | tail -n +2 | awk '{print $2}' | sort | uniq -c)
echo "$PROCS"
echo "$PROCS" | grep -v -E ' (potluck-agent|node_exporter|nvidia_gpu_expo|nvidia-smi|docker-init)$' | grep -q . \
  && { echo "the container runs something besides the agent: stop"; exit 1; }
$SSH "mkdir -p ~/potluck-agent-$NEWTAG" && scp -q -o BatchMode=yes "$BIN" "$T:potluck-agent-$NEWTAG/potluck-agent-linux-amd64" || exit 1
$SSH "set -eu
cd ~/potluck-agent-$NEWTAG
echo '$SUM  potluck-agent-linux-amd64' | sha256sum -c --quiet
CUR=\$(docker inspect potluck-agent --format '{{.Config.Image}}')
echo \"running image \$CUR, args \$(docker inspect potluck-agent --format '{{json .Args}}')\"
printf 'FROM %s\nCOPY potluck-agent-linux-amd64 /usr/local/bin/potluck-agent\n' \"\$CUR\" > Dockerfile
docker build -q -t potluck-agent:$NEWTAG . </dev/null
docker run --rm --entrypoint /usr/local/bin/potluck-agent potluck-agent:$NEWTAG version | head -1
docker rename potluck-agent potluck-agent-pre-$NEWTAG
docker update --restart no potluck-agent-pre-$NEWTAG >/dev/null
docker stop potluck-agent-pre-$NEWTAG >/dev/null
sed 's#potluck-agent:$REL\\([[:space:]]\\)#potluck-agent:$NEWTAG\\1#' ~/potluck-agent-run-$REL.sh > ~/potluck-agent-run-$NEWTAG.sh
grep -q 'potluck-agent:$NEWTAG' ~/potluck-agent-run-$NEWTAG.sh
sh ~/potluck-agent-run-$NEWTAG.sh </dev/null
echo \"new args \$(docker inspect potluck-agent --format '{{json .Args}}')\"
docker ps --filter name=potluck-agent --format '{{.Names}} {{.Image}} {{.Status}}'"
date -u +"done %FT%TZ"
