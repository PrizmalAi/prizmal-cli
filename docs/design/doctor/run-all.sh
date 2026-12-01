#!/usr/bin/env bash
# Run every one-invariant configuration against Doctor.tla; print one verdict
# line each: the exit code, the invariant's name, the distinct states and the
# actions of the shortest trace. A configuration's exit 0 means it holds at that
# bound, 12 means a reachable state breaks it, 13 means the property fails. The
# script itself always exits 0 and says so on its last line, because it runs
# configurations whose expected verdict is a failure.
# everystate on PATH is a memory guard that stops a run at 4G, or at
# $EVERYSTATE_MEMORY.
set -u
cd "$(dirname "$0")"
for cfg in *.cfg; do
  [ -f "$cfg" ] || continue
  out=$(everystate -json -workers 2 -config "$cfg" Doctor.tla 2>&1); code=$?
  last=$(printf '%s\n' "$out" | tail -1)
  if printf '%s' "$last" | jq -e . >/dev/null 2>&1; then
    printf '%s\texit %s\t%s\n' "$cfg" "$code" "$(printf '%s' "$last" | jq -c '{status,name,distinct,trace:[.trace[]?.action]}')"
  else
    printf '%s\texit %s\t%s\n' "$cfg" "$code" "$(printf '%s\n' "$out" | tail -3 | tr '\n' ' ')"
  fi
done
echo "Each line above is that configuration's verdict. This script reports them and does not fail the shell, so read the verdict rather than this exit status."
