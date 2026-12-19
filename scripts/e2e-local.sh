#!/usr/bin/env bash
# Run the whole browser e2e suite on this machine, a few shards at a time.
#
#   scripts/e2e-local.sh            # jobs = half the cores, less one
#   E2E_JOBS=2 scripts/e2e-local.sh
#
# Each shard is scripts/e2e-shard.sh, so its guards hold here too: a missing
# browser, an empty shard or a skipped test fails the run. The shards run at a
# low priority and leave cores free, so the machine stays usable.
#
# A test that fails here and passes alone was sensitive to load. That is a
# defect in the test or the product: this script does not retry it. It prints
# the command that runs the failed tests alone.
set -uo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off

cores="$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 2)"
jobs="${E2E_JOBS:-$(( cores / 2 - 1 ))}"
if ! [[ "$jobs" =~ ^[0-9]+$ ]] || (( jobs < 1 )); then jobs=1; fi

logs="${E2E_LOG_DIR:-$(mktemp -d)}"
mkdir -p "$logs"
echo "browser e2e: $jobs shards at once on $cores cores, logs in $logs"

# Compile once, so the shards do not each compile the same test binary.
go test -tags browser -list '^$' ./e2e/ >/dev/null || { echo "FAIL: the e2e package does not compile" >&2; exit 1; }

start=$SECONDS
pids=()
for i in $(seq 1 "$jobs"); do
  nice -n 10 scripts/e2e-shard.sh "$i" "$jobs" >"$logs/shard-$i.log" 2>&1 &
  pids+=("$!")
done
trap 'kill "${pids[@]}" 2>/dev/null' INT TERM

status=0
for i in $(seq 1 "$jobs"); do
  if wait "${pids[$((i - 1))]}"; then
    echo "shard $i/$jobs: ok    $(grep -E '^shard [0-9]+/[0-9]+: selected=' "$logs/shard-$i.log" | tail -1)"
  else
    status=1
    echo "shard $i/$jobs: FAIL  $(grep -E '^(shard [0-9]+/[0-9]+: selected=|FAIL:)' "$logs/shard-$i.log" | tail -1)"
  fi
done

failed="$(grep -hE '^--- FAIL: ' "$logs"/shard-*.log | awk '{print $3}' | sort -u | paste -sd'|' -)"
echo "browser e2e: $(( SECONDS - start )) s"
if [ -n "$failed" ]; then
  echo "failed: ${failed//|/ }"
  echo "alone:  GOWORK=off go test -tags browser -count=1 -timeout 20m -run '^($failed)$' ./e2e/"
fi
exit "$status"
