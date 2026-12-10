#!/bin/bash
# Real rpc-servers for llama-fit-params on a COPY of live (project-accept.sh).
# The copy runs fake agents on an internal Docker network, so its projection
# passes reach no real worker. This starts, per node class of the fakes
# (ps5-*, desktop-llm, alienware-llm), one real rpc-server on a seed node for
# each fake node of that class, each on its own spare port, and a forwarder
# container on the copy's network that reaches only those rpc-servers. The
# map it writes sends each fake worker endpoint to one of them
# (project-seed-fit.sh reads it inside the copy).
#
# Nothing is loaded and nothing is written on the nodes: the rpc-servers are
# the agents' own programs, run in place (a PS5's are in RAM, under the
# root-owned /dev/shm/potluck, run through sudo -n since Vulkan needs root
# there; a CUDA node's in its potluck-agent container). They are stopped by
# pid.
#
#   usage: project-seed.sh check
#          project-seed.sh start <fakes.json> <copy docker network>
#          project-seed.sh stop
#
# check: live is idle (no instance, empty queue) and no rpc-server or
# llama-server runs on the seed nodes (a hand test). start refuses unless
# check passes. Every step prints a "RECORD <utc> ..." line for the record.
#
# env: LIVE (default http://127.0.0.1:3122), SEED_PS5 (default 10.0.0.114),
#      SEED_DESKTOP (10.0.0.4), SEED_ALIENWARE (10.0.0.3),
#      SEED_PORT (first port, default 50108), SEED_DIR (default ~/project-seed),
#      PS5_KEY (default ~/.ssh/ps5-fleet-demo), RELEASE (default 0.1.12)
set -u
LIVE=${LIVE:-http://127.0.0.1:3122}
PS5=${SEED_PS5:-10.0.0.114}; DESK=${SEED_DESKTOP:-10.0.0.4}; ALIEN=${SEED_ALIENWARE:-10.0.0.3}
PORT0=${SEED_PORT:-50108}; DIR=${SEED_DIR:-$HOME/project-seed}
KEY=${PS5_KEY:-$HOME/.ssh/ps5-fleet-demo}; REL=${RELEASE:-0.1.12}
PS5_RPC=/dev/shm/potluck/programs/$REL/rpc-server
CUDA_RPC=/var/lib/potluck-agent/programs/$REL/rpc-server
FWD=project-seed-fwd
HERE=$(cd "$(dirname "$0")" && pwd)
SSHO=(-o BatchMode=yes -o ConnectTimeout=5)

rec() { echo "RECORD $(date -u +%H:%M:%S) $*"; }
ps5() { ssh "${SSHO[@]}" -i "$KEY" "admin@$PS5" "$@"; }
cuda() { local ip=$1; shift; ssh "${SSHO[@]}" "admin@$ip" "$@"; }

check() {
  local ok=0 st
  st=$(curl -s "$LIVE/api/status" | jq -r '"\(.instances|length) \(.queue|length)"')
  if [ "$st" != "0 0" ]; then echo "live is not idle (instances queue: $st)"; ok=1; fi
  local p
  p=$(ps5 "pgrep -x rpc-server; pgrep -x llama-server" | tr '\n' ' ')
  if [ -n "${p// }" ]; then echo "PS5 $PS5 runs rpc-server/llama-server: pids $p"; ok=1; fi
  for ip in "$DESK" "$ALIEN"; do
    p=$(cuda "$ip" "pgrep -x rpc-server; pgrep -x llama-server" | tr '\n' ' ')
    if [ -n "${p// }" ]; then echo "$ip runs rpc-server/llama-server: pids $p"; ok=1; fi
  done
  [ $ok = 0 ] && echo "check: live idle, no rpc-server/llama-server on $PS5 $DESK $ALIEN"
  return $ok
}

start() {
  local fakes=${1:?fakes.json} net=${2:?copy network}
  check || { echo "refused: see above"; exit 1; }
  [ -e "$DIR/state" ] && { echo "refused: $DIR/state exists (run stop first)"; exit 1; }
  mkdir -p "$DIR/seed"; : > "$DIR/state"; : > "$DIR/ports"; : > "$DIR/seed/map.txt"
  cp "$HERE/project-seed-fit.sh" "$DIR/seed/project-seed-fit.sh"; chmod 755 "$DIR/seed/project-seed-fit.sh"
  # fake node -> class, in fakes.json order
  mapfile -t rows < <(jq -r '.nodes[] | "\(.name) \(.addr)"' "$fakes")
  local i=0 nps5=0 fwdargs="" name addr ip port pid cpid
  for r in "${rows[@]}"; do
    name=${r% *}; addr=${r#* }
    case "$name" in
      ps5-*) ip=$PS5; port=$((PORT0 + nps5)); nps5=$((nps5 + 1))
        # Vulkan needs root on a console: through sudo -n, as Potluck's agent runs it
        pid=$(ps5 "sudo -n nohup $PS5_RPC -H 0.0.0.0 -p $port </dev/null >/dev/null 2>&1 & echo \$!")
        echo "ps5 $ip $pid $port" >> "$DIR/state"
        rec "rpc-server $PS5_RPC on $ip:$port pid $pid (for fake $name $addr)" ;;
      desktop-llm|alienware-llm) ip=$DESK; [ "$name" = alienware-llm ] && ip=$ALIEN; port=$PORT0
        cuda "$ip" "docker exec -d potluck-agent $CUDA_RPC -H 0.0.0.0 -p $port"
        sleep 1
        cpid=$(cuda "$ip" "docker exec potluck-agent pgrep -f '^$CUDA_RPC -H 0.0.0.0 -p $port\$'" | head -1)
        echo "cuda $ip $cpid $port" >> "$DIR/state"
        rec "rpc-server $CUDA_RPC in potluck-agent on $ip:$port container pid $cpid (for fake $name $addr)" ;;
      *) rec "fake node $name ($addr) has no seed class: not mapped (a pass on it fails)"; continue ;;
    esac
    echo "$addr:50052 $((6000 + i))" >> "$DIR/ports"
    fwdargs="$fwdargs socat TCP-LISTEN:$((6000 + i)),fork,reuseaddr TCP:$ip:$port &"
    i=$((i + 1))
  done
  sleep 2
  local bad=0
  while read -r kind ip id port; do
    if timeout 3 bash -c "</dev/tcp/$ip/$port" 2>/dev/null; then rec "reachable $ip:$port"
    else echo "not reachable from here: $ip:$port"; bad=1; fi
  done < "$DIR/state"
  [ $bad = 0 ] || { echo "an rpc-server is not reachable (firewall?); stopping"; stop; exit 1; }
  docker rm -f "$FWD" >/dev/null 2>&1
  docker run -d --name "$FWD" --network bridge --restart no alpine:3 sh -c "apk add -q --no-cache socat && $fwdargs wait" </dev/null >/dev/null
  docker network connect "$net" "$FWD"
  sleep 5
  # the copy's tool reaches the forwarder by its address on the copy's network
  local fip
  fip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$FWD")
  [ -n "$fip" ] || { echo "forwarder has no address on $net; stopping"; stop; exit 1; }
  awk -v ip="$fip" '{ print $1, ip ":" $2 }' "$DIR/ports" > "$DIR/seed/map.txt"
  rec "forwarder $FWD on bridge + $net, $i ports 6000-$((6000 + i - 1)); map $DIR/seed/map.txt ($i fake endpoints)"
}

stop() {
  [ -e "$DIR/state" ] || { echo "nothing started"; docker rm -f "$FWD" >/dev/null 2>&1; return 0; }
  docker rm -f "$FWD" >/dev/null 2>&1 && rec "forwarder $FWD removed"
  while read -r kind ip id port; do
    [ -n "$id" ] || { echo "$kind $ip:$port: no pid recorded; check by hand"; continue; }
    case "$kind" in
      ps5) if ps5 "tr '\\0' ' ' </proc/$id/cmdline 2>/dev/null | grep -q -- '-p $port'"; then
             ps5 "sudo -n kill $id" && rec "stopped rpc-server (sudo) pid $id on $ip:$port"
           else rec "rpc-server pid $id on $ip:$port already gone"; fi ;;
      cuda) if cuda "$ip" "docker exec potluck-agent sh -c \"tr '\\\\0' ' ' </proc/$id/cmdline\" 2>/dev/null" | grep -q -- "-p $port"; then
              cuda "$ip" "docker exec potluck-agent kill $id" && rec "stopped rpc-server container pid $id on $ip:$port"
            else rec "rpc-server container pid $id on $ip:$port already gone"; fi ;;
    esac
  done < "$DIR/state"
  sleep 1
  local left
  left=$(ps5 "pgrep -x rpc-server" | tr '\n' ' ')
  for ip in "$DESK" "$ALIEN"; do left="$left$(cuda "$ip" "pgrep -x rpc-server" | tr '\n' ' ')"; done
  rec "after stop: rpc-server pids left on $PS5 $DESK $ALIEN: '${left// /}'"
  rm -rf "$DIR"
}

case "${1:-}" in
  check) check ;;
  start) shift; start "$@" ;;
  stop) stop ;;
  *) echo "usage: project-seed.sh check | start <fakes.json> <network> | stop"; exit 2 ;;
esac
