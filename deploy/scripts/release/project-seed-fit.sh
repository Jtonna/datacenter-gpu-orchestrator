#!/bin/sh
# llama-fit-params on a COPY of live (project-seed.sh). The copy's fake
# agents report workers that answer nothing, so this wrapper swaps each
# --rpc endpoint for a real rpc-server of the same node class, reached
# through the seed forwarder, then runs the image's own llama-fit-params.
# `--version` passes through untouched (the start check reads the build).
#
# The copy is told to use it with fit_params_bin: /seed/project-seed-fit.sh
# (the folder is mounted read-only). Map file: one "<fake endpoint> <seed
# endpoint>" per line. An endpoint not in the map stops the run (exit 3):
# the tool never talks to anything but the seeds.
#
# env: PROJECT_SEED_MAP (default /seed/map.txt),
#      PROJECT_SEED_TOOL (default /usr/local/bin/llama-fit-params)
MAP=${PROJECT_SEED_MAP:-/seed/map.txt}
TOOL=${PROJECT_SEED_TOOL:-/usr/local/bin/llama-fit-params}

map_list() {
  out=""
  old_ifs=$IFS; IFS=,
  for ep in $1; do
    to=$(awk -v ep="$ep" '$1 == ep { print $2; exit }' "$MAP")
    if [ -z "$to" ]; then
      echo "project-seed-fit: endpoint $ep is not in $MAP" >&2
      exit 3
    fi
    out=${out:+$out,}$to
  done
  IFS=$old_ifs
  printf '%s' "$out"
}

n=$#
next_rpc=0
for a in "$@"; do
  if [ "$next_rpc" = 1 ]; then
    a=$(map_list "$a") || exit 3
    next_rpc=0
  else
    case "$a" in
      --rpc) next_rpc=1 ;;
      --rpc=*) a="--rpc=$(map_list "${a#--rpc=}")" || exit 3 ;;
    esac
  fi
  set -- "$@" "$a"
done
shift "$n"
exec "$TOOL" "$@"
