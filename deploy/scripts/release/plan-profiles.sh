#!/bin/bash
# Ask a scheduler for the plan of each given profile and print one line per
# profile: action, host, host node and, when it does not start, why. Changes
# nothing (POST /api/plan only observes). Run it before and after a switch
# to see which profiles a llama change leaves waiting (their measured figures
# are not trusted on another llama build).
#
#   usage: plan-profiles.sh <profile>...
#   env:   LIVE (default http://127.0.0.1:3122)
set -u
H=${LIVE:-http://127.0.0.1:3122}
date -u +"plans %FT%TZ from $H"
for m in "$@"; do
  curl -s -X POST "$H/api/plan" -d "{\"model\":\"$m\"}" \
    | jq -r --arg m "$m" '"\($m) \(.action // "error: \(.error // "?")") host=\(.host // "") \(.host_node // "") \(if .action == "start" then "" else (.reason // "" | .[0:300]) end)"'
done
