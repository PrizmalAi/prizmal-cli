#!/usr/bin/env bash
# Run every one-invariant configuration against Profiles.tla; print one verdict
# line each: the exit code, the invariant's name, the distinct states and the
# actions of the shortest trace. Exit 0 means it holds at that bound, exit 12
# means a reachable state breaks it. The everystate on PATH is a memory guard
# that stops a run at 4G, or at $EVERYSTATE_MEMORY.
set -u
cd "$(dirname "$0")"
for cfg in *.cfg; do
  [ -f "$cfg" ] || continue
  out=$(everystate -json -workers 2 -config "$cfg" Profiles.tla 2>&1); code=$?
  last=$(printf '%s\n' "$out" | tail -1)
  if printf '%s' "$last" | jq -e . >/dev/null 2>&1; then
    printf '%s\texit %s\t%s\n' "$cfg" "$code" "$(printf '%s' "$last" | jq -c '{status,name,distinct,trace:[.trace[]?.action]}')"
  else
    printf '%s\texit %s\t%s\n' "$cfg" "$code" "$(printf '%s\n' "$out" | tail -3 | tr '\n' ' ')"
  fi
done
