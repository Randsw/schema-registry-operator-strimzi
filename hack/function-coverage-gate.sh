#!/bin/sh
# Enforce a per-function statement-coverage floor using `go tool cover -func`.
#
# Usage: hack/function-coverage-gate.sh <function-name> [coverprofile] [threshold-percent]
#   e.g. hack/function-coverage-gate.sh Reconcile cover.out 85.0
#
# The profile may already be filtered by hack/coverage-filter.sh. Fails if the
# function is missing from the profile or its coverage is below the threshold.

set -eu

function_name=${1:?usage: function-coverage-gate.sh <function-name> [coverprofile] [threshold-percent]}
profile=${2:-cover.out}
threshold=${3:-85.0}

if [ ! -f "$profile" ]; then
	echo "function-coverage-gate: profile not found: $profile" >&2
	exit 1
fi

threshold_bp=$(awk -v t="$threshold" 'BEGIN {
	if (t !~ /^[0-9]+([.][0-9]+)?$/) {
		exit 1
	}
	n = split(t, p, ".")
	whole = p[1] + 0
	frac = 0
	if (n > 1) {
		f = p[2] "00"
		frac = substr(f, 1, 2) + 0
	}
	printf "%d\n", whole * 100 + frac
}') || {
	echo "function-coverage-gate: invalid threshold: $threshold" >&2
	exit 1
}

actual_bp=$(go tool cover -func="$profile" | awk -v fn="$function_name" '
	$2 == fn {
		pct = $3
		sub(/%$/, "", pct)
		n = split(pct, p, ".")
		whole = p[1] + 0
		frac = 0
		if (n > 1) {
			f = p[2] "00"
			frac = substr(f, 1, 2) + 0
		}
		printf "%d\n", whole * 100 + frac
		found = 1
		exit
	}
	END {
		if (!found) {
			exit 1
		}
	}
') || {
	echo "function-coverage-gate: function $function_name not found in $profile" >&2
	exit 1
}

fmt_pct() {
	printf '%d.%02d' $(( $1 / 100 )) $(( $1 % 100 ))
}

if [ "$actual_bp" -ge "$threshold_bp" ]; then
	echo "function-coverage-gate: $function_name $(fmt_pct "$actual_bp")% meets the $(fmt_pct "$threshold_bp")% threshold"
	exit 0
fi

echo "function-coverage-gate: $function_name $(fmt_pct "$actual_bp")% is BELOW the $(fmt_pct "$threshold_bp")% threshold" >&2
exit 1
