#!/usr/bin/env bash
# Combine gremlins JSON reports from every mutation shard and enforce the same
# test-efficacy gate as a single run: KILLED / (KILLED + LIVED) >= threshold.
set -euo pipefail

if [[ $# -lt 3 ]]; then
	echo "usage: $0 <expected-shards> <threshold-efficacy> <report.json>..." >&2
	exit 2
fi

expected=$1
threshold=$2
shift 2

if [[ $# -ne $expected ]]; then
	echo "expected $expected shard reports, got $#" >&2
	exit 1
fi

read -r killed lived < <(
	jq -s -r '
		[.[].files[].mutations[] | select(.status == "KILLED" or .status == "LIVED")] as $scored
		| "\($scored | map(select(.status == "KILLED")) | length) \($scored | map(select(.status == "LIVED")) | length)"
	' "$@"
)

total=$((killed + lived))
if ((total == 0)); then
	echo "no scored mutants in shard reports" >&2
	exit 1
fi

efficacy=$(awk -v k="$killed" -v t="$total" 'BEGIN { printf "%.2f", 100 * k / t }')
echo "Shard reports: $#"
echo "Killed: $killed, Lived: $lived"
echo "Test efficacy: ${efficacy}% (threshold ${threshold}%)"
if ! awk -v e="$efficacy" -v t="$threshold" 'BEGIN { exit !(e >= t) }'; then
	echo "mutation efficacy ${efficacy}% is below threshold ${threshold}%" >&2
	exit 1
fi
