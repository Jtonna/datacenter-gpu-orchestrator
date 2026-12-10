#!/bin/bash
# ps5-telemetry.sh - read-only sampler for diagnosing a slow PS5 worker (GPU clock, NIC, CPU, TCP, RTT).
#
# Usage (as root, so the files in /dev/shm survive the ssh session):
#   sudo setsid nohup bash /dev/shm/ps5-telemetry.sh <seconds> [ping-target] </dev/null >/dev/null 2>&1 &
# Output, all CSV with an epoch-seconds column `t`, in /dev/shm/telemetry/:
#   fast.csv   10 Hz  GPU devfreq governor/cur/target/max, hwmon sclk, gpu_busy, amdgpu temp, NIC counters
#   slow.csv    1 Hz  load1, softnet drops/squeeze, TCP out/retrans segs, temps, fan pwm, throttle-message count
#   cpu.csv     1 Hz  raw /proc/stat lines per cpu (cumulative jiffies; diff them when analysing)
#   sock.csv    1 Hz  `ss -tin` for the rpc-server port (rtt, rttvar, retrans, bytes) per connection
#   ping.csv   10 Hz  busybox ping RTT to the target (default 10.0.0.4)
#   pids               pids of the sampler, its ping and its reader, for stopping by pid
# It writes nothing outside /dev/shm/telemetry and changes no setting. Stop: kill the pids in `pids`
# (or wait for <seconds>). Remove with: rm -rf /dev/shm/telemetry /dev/shm/ps5-telemetry.sh
set -u
DUR="${1:-600}"
PING_TARGET="${2:-10.0.0.4}"
RPC_PORT="${RPC_PORT:-50052}"
OUT=/dev/shm/telemetry
NIC="${NIC:-enp64s0f2}"
mkdir -p "$OUT"
DF=$(ls -d /sys/class/drm/card0/device/ps5-gpufreq/devfreq/* 2>/dev/null | head -1)
G=/sys/class/drm/card0/device
HW=$(ls -d $G/hwmon/hwmon* | head -1)
S=/sys/class/net/$NIC/statistics
FAN=""; K10=""
for h in /sys/class/hwmon/hwmon*; do
  case "$(cat $h/name)" in ps5_fan) FAN=$h ;; k10temp) K10=$h ;; esac
done
END=$(( ${EPOCHSECONDS} + DUR ))
echo "$$" > "$OUT/pids"

rd() { local v; read -r v < "$1" 2>/dev/null || v=NA; printf '%s' "$v"; }

# --- ping at 10 Hz (busybox ping has no timestamps: stamp each line as it arrives)
echo "t,seq,rtt_ms" > "$OUT/ping.csv"
pingread() {
  while IFS= read -r line; do
    case "$line" in
      *seq=*time=*) s=${line#*seq=}; s=${s%% *}; r=${line#*time=}; r=${r%% *}
                    echo "${EPOCHREALTIME},$s,$r" ;;
    esac
  done >> "$OUT/ping.csv"
}
busybox ping -i 0.1 -w "$DUR" "$PING_TARGET" > >(pingread) 2>&1 &
echo "$!" >> "$OUT/pids"

# --- slow sampler, 1 Hz
slow() {
  echo "t,load1,softnet_drop,softnet_squeeze,tcp_outsegs,tcp_retrans,tcp_inerrs,k10_c,amdgpu_c,fan_t1,fan_t2,fan_t3,fan_t4,fan_pwm1,throttle_msgs" > "$OUT/slow.csv"
  echo "t,cpu,user,nice,system,idle,iowait,irq,softirq,steal" > "$OUT/cpu.csv"
  echo "t,local,peer,rtt_ms,rttvar_ms,retrans_total,bytes_sent,bytes_received,unacked" > "$OUT/sock.csv"
  while (( EPOCHSECONDS < END )); do
    t=$EPOCHREALTIME
    read -r l1 _ < /proc/loadavg
    d=0; q=0; while read -r _ a b _; do d=$((d + 16#$a)); q=$((q + 16#$b)); done < /proc/net/softnet_stat; sn="$d,$q"
    tcp=$(awk '/^Tcp:/{n++; if(n==1){for(i=1;i<=NF;i++)h[i]=$i} else {for(i=1;i<=NF;i++)v[h[i]]=$i; print v["OutSegs"]","v["RetransSegs"]","v["InErrs"]}}' /proc/net/snmp)
    th=$(dmesg 2>/dev/null | grep -c "limiting the clock")
    echo "$t,$l1,$sn,$tcp,$(rd $K10/temp1_input),$(rd $HW/temp1_input),$(rd $FAN/temp1_input),$(rd $FAN/temp2_input),$(rd $FAN/temp3_input),$(rd $FAN/temp4_input),$(rd $FAN/pwm1),$th" >> "$OUT/slow.csv"
    awk -v t="$t" '/^cpu[0-9]/{print t","$1","$2","$3","$4","$5","$6","$7","$8","$9}' /proc/stat >> "$OUT/cpu.csv"
    ss -tinH "( sport = :$RPC_PORT )" 2>/dev/null | awk -v t="$t" '
      /^ESTAB/{loc=$4; peer=$5; next}
      { rtt="";rv="";rt="0";bs="";br="";un="0"
        for(i=1;i<=NF;i++){
          if($i ~ /^rtt:/){split(substr($i,5),a,"/"); rtt=a[1]; rv=a[2]}
          else if($i ~ /^retrans:/){split(substr($i,9),b,"/"); rt=b[2]}
          else if($i ~ /^bytes_sent:/){bs=substr($i,12)}
          else if($i ~ /^bytes_received:/){br=substr($i,16)}
          else if($i ~ /^unacked:/){un=substr($i,9)} }
        if(loc!=""){print t","loc","peer","rtt","rv","rt","bs","br","un; loc=""} }' >> "$OUT/sock.csv"
    sleep 1
  done
}
slow &
echo "$!" >> "$OUT/pids"

# --- fast sampler, 10 Hz (builtins only, no fork except sleep)
echo "t,governor,cur_hz,target_hz,max_hz,sclk_hz,gpu_busy,amdgpu_mc,rx_bytes,tx_bytes,rx_packets,tx_packets,rx_errors,tx_errors,rx_dropped,tx_dropped,rx_missed" > "$OUT/fast.csv"
while (( EPOCHSECONDS < END )); do
  echo "$EPOCHREALTIME,$(rd $DF/governor),$(rd $DF/cur_freq),$(rd $DF/target_freq),$(rd $DF/max_freq),$(rd $HW/freq1_input),$(rd $G/gpu_busy_percent),$(rd $HW/temp1_input),$(rd $S/rx_bytes),$(rd $S/tx_bytes),$(rd $S/rx_packets),$(rd $S/tx_packets),$(rd $S/rx_errors),$(rd $S/tx_errors),$(rd $S/rx_dropped),$(rd $S/tx_dropped),$(rd $S/rx_missed_errors)" >> "$OUT/fast.csv"
  sleep 0.1
done
wait
