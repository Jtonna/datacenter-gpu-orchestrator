#!/bin/bash
# Real rpc-servers for llama-fit-params on a COPY of live (project-accept.sh).
# The copy runs fake agents on an internal Docker network, so its projection
# passes reach no real worker. For each fake node this starts one real
# rpc-server on the seed node of its class, each on a spare port of its own,
# and a forwarder container on the copy's network that reaches only those
# rpc-servers. The map it writes sends each fake worker endpoint to one of
# them (project-seed-fit.sh reads it inside the copy).
#
# Nothing is loaded and nothing is written on the nodes: the rpc-servers are
# the agents' own programs, run in place. They are stopped by pid.
#
#   usage: project-seed.sh check
#          project-seed.sh start <fakes.json> <copy docker network>
#          project-seed.sh stop
#
# check: live is idle (no instance, empty queue) and no rpc-server or
# llama-server runs on any seed node (a hand test). start refuses unless
# check passes. Every step prints a "RECORD <utc> ..." line for the record.
#
# SEEDS names a file of node classes, one per line ("#" starts a comment):
#
#   <fake node name glob> <mode> <ssh target> <rpc-server path> [ssh option]...
#
# mode "sudo": the program runs on the seed node through sudo -n (a backend
# that needs root); "docker:<container>": it runs in that container on the
# seed node (docker exec). A mode ending in ",tunnel" binds the rpc-server
# to 127.0.0.1 on the seed node and reaches it through an ssh -L tunnel run
# by the forwarder (for a node whose firewall admits only its agent's ports;
# the forwarder gets TUNNEL_KEY and known_hosts read-only). The first class whose glob matches a fake node's
# name is its class; a fake node of no class is not mapped (a pass on it
# fails, exit 3 of project-seed-fit.sh).
#
# env: SEEDS (required), LIVE (default http://127.0.0.1:3122),
#      SEED_PORT (first port, default 50108), SEED_DIR (default ~/project-seed),
#      TUNNEL_KEY (default ~/.ssh/id_ed25519)
set -u
LIVE=${LIVE:-http://127.0.0.1:3122}
PORT0=${SEED_PORT:-50108}; DIR=${SEED_DIR:-$HOME/project-seed}
FWD=project-seed-fwd
TKEY=${TUNNEL_KEY:-$HOME/.ssh/id_ed25519}
HERE=$(cd "$(dirname "$0")" && pwd)

rec() { echo "RECORD $(date -u +%H:%M:%S) $*"; }

# classes: parallel arrays from $SEEDS
GLOB=(); MODE=(); TARGET=(); PROG=(); OPTS=()
load_seeds() {
  [ -r "${SEEDS:-}" ] || { echo "SEEDS must name a readable file of node classes"; exit 2; }
  local g m t p o
  while read -r g m t p o; do
    case "$g" in ''|'#'*) continue ;; esac
    GLOB+=("$g"); MODE+=("$m"); TARGET+=("$t"); PROG+=("$p"); OPTS+=("$o")
  done < "$SEEDS"
  [ ${#GLOB[@]} -gt 0 ] || { echo "no node class in $SEEDS"; exit 2; }
}
# on <class index> <command>: run a shell command on the class's seed node
on() { local k=$1; shift
  # shellcheck disable=SC2086
  ssh -n -o BatchMode=yes -o ConnectTimeout=5 ${OPTS[$k]} "${TARGET[$k]}" "$@"; }
# in_prog <class index> <command>: run where the class's program runs
in_prog() { local k=$1; shift
  local m=${MODE[$k]%%,*}
  case "$m" in
    sudo) on "$k" "sudo -n $*" ;;
    docker:*) on "$k" "docker exec ${m#docker:} $*" ;;
  esac; }
tunnel() { [[ ${MODE[$1]} == *,tunnel ]]; }

check() {
  local ok=0 st k p
  st=$(curl -s "$LIVE/api/status" | jq -r '"\(.instances|length) \(.queue|length)"')
  if [ "$st" != "0 0" ]; then echo "live is not idle (instances queue: $st)"; ok=1; fi
  for k in "${!GLOB[@]}"; do
    p=$(on "$k" "pgrep -x rpc-server; pgrep -x llama-server" | tr '\n' ' ')
    if [ -n "${p// }" ]; then echo "${TARGET[$k]} runs rpc-server/llama-server: pids $p"; ok=1; fi
    # a GPU in use by anything (a hand test may run another program, or
    # outside the agent's container): device memory above GPU_BUSY_MIB
    g=$(on "$k" "command -v nvidia-smi >/dev/null && nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits" | awk '{s+=$1} END {print s+0}')
    if [ "${g:-0}" -gt "${GPU_BUSY_MIB:-256}" ]; then echo "${TARGET[$k]} GPU in use: ${g} MiB of device memory (above ${GPU_BUSY_MIB:-256})"; ok=1; fi
  done
  [ $ok = 0 ] && echo "check: live idle, no rpc-server/llama-server on ${TARGET[*]}"
  return $ok
}

start() {
  local fakes=${1:?fakes.json} net=${2:?copy network}
  check || { echo "refused: see above"; exit 1; }
  [ -e "$DIR/state" ] && { echo "refused: $DIR/state exists (run stop first)"; exit 1; }
  mkdir -p "$DIR/seed"; : > "$DIR/state"; : > "$DIR/ports"; : > "$DIR/seed/map.txt"
  cp "$HERE/project-seed-fit.sh" "$DIR/seed/project-seed-fit.sh"; chmod 755 "$DIR/seed/project-seed-fit.sh"
  local -a next
  local k i=0 fwdargs="" name addr host port pid r bind m tunnels=0
  for k in "${!GLOB[@]}"; do next[$k]=$PORT0; done
  while read -r name addr; do
    k=""
    for r in "${!GLOB[@]}"; do
      # shellcheck disable=SC2053
      if [[ $name == ${GLOB[$r]} ]]; then k=$r; break; fi
    done
    if [ -z "$k" ]; then rec "fake node $name ($addr) has no class: not mapped (a pass on it fails)"; continue; fi
    port=${next[$k]}; next[$k]=$((port + 1)); host=${TARGET[$k]#*@}
    bind=0.0.0.0; tunnel "$k" && bind=127.0.0.1
    m=${MODE[$k]%%,*}
    case "$m" in
      sudo) pid=$(on "$k" "sudo -n nohup ${PROG[$k]} -H $bind -p $port </dev/null >/dev/null 2>&1 & echo \$!") ;;
      docker:*) on "$k" "docker exec -d ${m#docker:} ${PROG[$k]} -H $bind -p $port"; sleep 1
        pid=$(in_prog "$k" "pgrep -f '^${PROG[$k]} -H $bind -p $port\$'" | head -1) ;;
      *) echo "class ${GLOB[$k]}: unknown mode ${MODE[$k]}"; stop; exit 2 ;;
    esac
    echo "$k $host $pid $port" >> "$DIR/state"
    echo "$addr:50052 $((6000 + i))" >> "$DIR/ports"
    rec "rpc-server ${PROG[$k]} (${MODE[$k]}) on $host $bind:$port pid $pid, for fake $name $addr"
    if tunnel "$k"; then
      tunnels=1
      fwdargs="$fwdargs ssh -F /dev/null -N -o BatchMode=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/k/known_hosts -i /k/key -L 0.0.0.0:$((6000 + i)):127.0.0.1:$port ${TARGET[$k]} &"
    else
      fwdargs="$fwdargs socat TCP-LISTEN:$((6000 + i)),fork,reuseaddr TCP:$host:$port &"
    fi
    i=$((i + 1))
  done < <(jq -r '.nodes[] | "\(.name) \(.addr)"' "$fakes")
  sleep 2
  local bad=0 id
  while read -r k host id port; do
    if tunnel "$k"; then
      if on "$k" "timeout 3 bash -c '</dev/tcp/127.0.0.1/$port'" 2>/dev/null; then rec "listening $host 127.0.0.1:$port"
      else echo "not listening on $host 127.0.0.1:$port"; bad=1; fi
    elif timeout 3 bash -c "</dev/tcp/$host/$port" 2>/dev/null; then rec "reachable $host:$port"
    else echo "not reachable from here: $host:$port"; bad=1; fi
  done < "$DIR/state"
  [ $bad = 0 ] || { echo "an rpc-server is not reachable (firewall?); stopping"; stop; exit 1; }
  docker rm -f "$FWD" >/dev/null 2>&1
  local keys=()
  [ $tunnels = 1 ] && keys=(-v "$TKEY:/k/key:ro" -v "$HOME/.ssh/known_hosts:/k/known_hosts:ro")
  docker run -d --name "$FWD" --network bridge --restart no "${keys[@]}" alpine:3 \
    sh -c "apk add -q --no-cache socat openssh-client || exit 1; $fwdargs wait" </dev/null >/dev/null
  docker network connect "$net" "$FWD"
  sleep 5
  # the copy's tool reaches the forwarder by its address on the copy's network
  local fip
  fip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$FWD")
  [ -n "$fip" ] || { echo "forwarder has no address on $net; stopping"; stop; exit 1; }
  awk -v ip="$fip" '{ print $1, ip ":" $2 }' "$DIR/ports" > "$DIR/seed/map.txt"
  # every mapped endpoint answers from the copy's network, end to end
  local lp
  local try ok
  for lp in $(awk '{ print $2 }' "$DIR/ports"); do
    ok=0
    for try in 1 2 3 4 5 6; do
      docker run --rm --network "$net" alpine:3 nc -z -w 5 "$fip" "$lp" >/dev/null 2>&1 && { ok=1; break; }
      sleep 5
    done
    [ $ok = 1 ] || { echo "forwarder port $lp does not answer on $net"; bad=1; }
  done
  rec "all $i forwarder ports answer on $net"
  [ $bad = 0 ] || { docker logs "$FWD" 2>&1 | tail -5; echo "stopping"; stop; exit 1; }
  rec "forwarder $FWD on bridge + $net ($fip), ports 6000-$((6000 + i - 1)); map $DIR/seed/map.txt ($i fake endpoints)"
}

stop() {
  [ -e "$DIR/state" ] || { echo "nothing started"; docker rm -f "$FWD" >/dev/null 2>&1; return 0; }
  docker rm -f "$FWD" >/dev/null 2>&1 && rec "forwarder $FWD removed"
  local k host id port left=""
  while read -r k host id port; do
    [ -n "$id" ] || { echo "${TARGET[$k]}:$port: no pid recorded; check by hand"; continue; }
    if in_prog "$k" "cat /proc/$id/cmdline" 2>/dev/null | tr '\0' ' ' | grep -q -- "-p $port"; then
      in_prog "$k" "kill $id" && rec "stopped rpc-server pid $id on $host:$port"
    else rec "rpc-server pid $id on $host:$port already gone"; fi
  done < "$DIR/state"
  sleep 1
  for k in "${!GLOB[@]}"; do left="$left$(on "$k" "pgrep -x rpc-server" | tr '\n' ' ')"; done
  rec "after stop: rpc-server pids left on the seed nodes: '${left// /}'"
  rm -rf "$DIR"
}

load_seeds
case "${1:-}" in
  check) check ;;
  start) shift; start "$@" ;;
  stop) stop ;;
  *) echo "usage: SEEDS=<file> project-seed.sh check | start <fakes.json> <network> | stop"; exit 2 ;;
esac
