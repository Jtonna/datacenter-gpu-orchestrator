#!/usr/bin/env bash
# Drive the CPU+GPU split benchmarks on one idle PS5, from the OMEN.
#
#   bench/cpugpu/run-ps5.sh <ps5-ip> <dist-dir> <log-dir> [steps...]
#
# Copies the binaries to /dev/shm/cpugpu-bench on the console (root-owned,
# via sudo tee), runs each step as root and appends its output to
# <log-dir>/<step>.log on the OMEN. Before every step it checks Potluck
# (/api/status): the console must be idle with no launch, and no
# llama-server/rpc-server may run on it; otherwise it stops.
# Steps (default: all, in this order): env roundtrip bw moe cpu split tbo
set -uo pipefail
ip=${1:?ps5 ip}
dist=$(cd "${2:?dist}" && pwd)
logs=${3:?log dir}
shift 3
steps=${*:-env roundtrip bw moe cpu split tbo}
mkdir -p "$logs"
key=~/.ssh/ps5-fleet-demo
D=/dev/shm/cpugpu-bench
P() { ssh -o ConnectTimeout=5 -i "$key" "admin@$ip" "$@"; }

guard() {
  local st
  st=$(curl -s localhost:3122/api/status | jq -r --arg ip "$ip" '.agents[] | select(.addr==$ip) | "\(.role) \(.launch_id)"')
  if [ "$st" != "idle null" ]; then echo "STOP: Potluck shows $ip as '$st'"; exit 3; fi
  if P 'pgrep -x llama-server >/dev/null || pgrep -x rpc-server >/dev/null'; then
    echo "STOP: llama-server/rpc-server running on $ip"; exit 3
  fi
}

run() { # step-name command...
  local name=$1; shift
  guard
  echo "--- $(date -u +%T) $name: $*" | tee -a "$logs/$name.log"
  P "sudo sh -c 'cd $D; $*'" 2>&1 | tee -a "$logs/$name.log"
}

clock() { P 'echo "gpu governor=$(cat /sys/class/devfreq/ps5-gpufreq/governor) cur=$(cat /sys/class/devfreq/ps5-gpufreq/cur_freq) min=$(cat /sys/class/devfreq/ps5-gpufreq/min_freq); mem_avail_mib=$(awk "/MemAvailable/{print int(\$2/1024)}" /proc/meminfo); load=$(cut -d" " -f1-3 /proc/loadavg)"'; }

guard
P "sudo mkdir -p $D && sudo chown root:root $D"
for f in bin/membw bin/vk_roundtrip prod/moe_bench prod/test-backend-ops; do
  P "sudo tee $D/$(basename $f) >/dev/null && sudo chmod 755 $D/$(basename $f)" < "$dist/$f"
done
P "sudo sha256sum $D/*" | tee "$logs/sha256.txt"
(cd "$dist" && sha256sum bin/membw bin/vk_roundtrip prod/moe_bench prod/test-backend-ops) >> "$logs/sha256.txt"

MB=./moe_bench
for s in $steps; do
  echo "=== $s $(clock)" | tee -a "$logs/$s.log"
  case $s in
  env)
    run env 'uname -a; lscpu | head -20; cat /proc/meminfo | head -5; ./vk_roundtrip 10 2>&1 | head -30' ;;
  roundtrip)
    run roundtrip './vk_roundtrip 5000'
    # the same handoff through ggml: per-layer GPU graphs with one CPU->GPU and GPU->CPU copy each
    run roundtrip "$MB --mode layers --n-gpu 8 --n-cpu 0 --seconds 8"
    run roundtrip "$MB --mode gpu --n-gpu 8 --seconds 8" ;;
  bw)
    run bw "$MB --mode matvec --backend gpu --seconds 8"
    run bw "$MB --mode gpu --n-gpu 8 --seconds 8"
    for t in 2 4 6 8; do run bw "./membw $t 6"; done
    for t in 2 4 6 8; do
      run bw "./membw $t 22 > membw.out 2>&1 & sleep 2; $MB --mode matvec --backend gpu --seconds 8; wait; cat membw.out"
      run bw "./membw $t 22 > membw.out 2>&1 & sleep 2; $MB --mode gpu --n-gpu 8 --seconds 8; wait; cat membw.out"
    done ;;
  moe)
    # GPU decode-like experts with a concurrent CPU expert job (separate process)
    for t in 2 4 6; do
      # A: CPU job long, GPU timed window inside it -> GPU-with-CPU number
      run moe "$MB --mode cpu --n-cpu 2 -t $t --seconds 24 > cpu.out 2>&1 & sleep 6; $MB --mode gpu --n-gpu 8 --seconds 8; wait; cat cpu.out"
      # B: GPU job long, CPU timed window inside it -> CPU-with-GPU number
      run moe "$MB --mode gpu --n-gpu 8 --seconds 24 > gpu.out 2>&1 & sleep 8; $MB --mode cpu --n-cpu 2 -t $t --seconds 8; wait; cat gpu.out"
    done ;;
  cpu)
    for t in 2 4 6; do
      for n in 1 2; do run cpu "$MB --mode cpu --n-cpu $n -t $t --seconds 6"; done
      run cpu "$MB --mode cpu --n-cpu 2 -t $t --seconds 6 --repack"
      run cpu "$MB --mode cpu --n-cpu 2 -t $t --seconds 6 --gu q5_K --down q5_K"
    done ;;
  split)
    run split "$MB --mode gpu --n-gpu 8 --seconds 8"
    run split "$MB --mode gpu --n-gpu 6 --seconds 8"
    run split "$MB --mode layers --n-gpu 8 --n-cpu 0 --seconds 8"
    run split "$MB --mode layers --n-gpu 6 --n-cpu 0 --seconds 8"
    for t in 2 4 6; do run split "$MB --mode layers --n-gpu 6 --n-cpu 2 -t $t --seconds 8"; done
    run split "$MB --mode layers --n-gpu 7 --n-cpu 1 -t 4 --seconds 8" ;;
  readbw)
    run readbw './vk_roundtrip 10 2048 256' ;;
  cpuclk)
    # CPU-side numbers, to repeat at both GPU clocks (the APU shares one power budget)
    for t in 4 6; do run cpuclk "$MB --mode cpu --n-cpu 2 -t $t --seconds 6"; done
    run cpuclk './membw 6 6' ;;
  hostw)
    # GPU reading expert weights from the Vulkan host (host-cached) buffer type instead of device-local
    run hostw "$MB --mode gpu --n-gpu 8 --seconds 8 --gpu-host-weights"
    run hostw "$MB --mode gpu --n-gpu 8 --seconds 8" ;;
  prefill)
    run prefill "$MB --mode gpu --n-gpu 8 --tokens 512 --layers 4 --seconds 10"
    run prefill "$MB --mode gpu --n-gpu 8 --tokens 512 --layers 4 --seconds 10 --gpu-host-weights"
    for t in 4 6 8; do run prefill "$MB --mode cpu --n-cpu 2 --tokens 512 --layers 4 -t $t --seconds 10"; done
    run prefill "$MB --mode cpu --n-cpu 2 --tokens 512 --layers 4 -t 6 --seconds 10 --repack"
    # concurrency: A = CPU long, GPU window inside; B = GPU long, CPU window inside
    run prefill "$MB --mode cpu --n-cpu 2 --tokens 512 --layers 4 -t 6 --seconds 30 > cpu.out 2>&1 & sleep 8; $MB --mode gpu --n-gpu 8 --tokens 512 --layers 4 --seconds 10; wait; cat cpu.out"
    run prefill "$MB --mode gpu --n-gpu 8 --tokens 512 --layers 4 --seconds 30 > gpu.out 2>&1 & sleep 8; $MB --mode cpu --n-cpu 2 --tokens 512 --layers 4 -t 6 --seconds 10; wait; cat gpu.out" ;;
  tbo)
    run tbo "./test-backend-ops perf -o MUL_MAT -b Vulkan0 -p type_a=q4_K 2>&1 | grep MUL_MAT | head -20" ;;
  esac
done
echo "=== done $(date -u +%T) $(clock)"
