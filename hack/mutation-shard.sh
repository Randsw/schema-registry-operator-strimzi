#!/usr/bin/env bash
# Run mutation testing for one disjoint shard of internal/controller's source
# files. Files are balanced across shards by size (greedy largest-first), so
# the two largest controller files never land in the same shard. A shard is
# selected by excluding every file assigned to another shard. With one shard
# (the local default) no file is excluded.
set -euo pipefail

if [[ $# -lt 3 || $# -gt 4 ]]; then
	echo "usage: $0 <shard-index> <shard-total> <threshold-efficacy> [report.json]" >&2
	exit 2
fi

shard_index=$1
shard_total=$2
threshold=$3
report=${4:-}

if ! [[ $shard_total =~ ^[1-9][0-9]*$ ]] || ! [[ $shard_index =~ ^[0-9]+$ ]] || ((shard_index >= shard_total)); then
	echo "invalid shard $shard_index/$shard_total" >&2
	exit 2
fi

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd "$script_dir/.." && pwd)
gremlins=${GREMLINS:-$repo_root/bin/gremlins}

mapfile -t files < <(
	cd "$repo_root"
	find internal/controller -maxdepth 1 -type f -name '*.go' ! -name '*_test.go' -printf '%f\n' | LC_ALL=C sort
)
if ((${#files[@]} == 0)); then
	echo "no controller source files found" >&2
	exit 1
fi

sized=()
for file in "${files[@]}"; do
	size=$(wc -c <"$repo_root/internal/controller/$file")
	sized+=("$size"$'\t'"$file")
done
mapfile -t by_size < <(printf '%s\n' "${sized[@]}" | sort -t $'\t' -k1,1nr -k2,2)

loads=()
for ((s = 0; s < shard_total; s++)); do
	loads[s]=0
done
declare -A assigned=()
for entry in "${by_size[@]}"; do
	size=${entry%%$'\t'*}
	file=${entry#*$'\t'}
	best=0
	for ((s = 1; s < shard_total; s++)); do
		if ((loads[s] < loads[best])); then
			best=$s
		fi
	done
	loads[best]=$((loads[best] + size))
	assigned["$file"]=$best
done

exclude_args=()
selected=()
for file in "${files[@]}"; do
	if ((assigned["$file"] == shard_index)); then
		selected+=("$file")
		continue
	fi
	# Escape regex metacharacters so the rule matches exactly this filename.
	escaped=$(printf '%s\n' "$file" | sed 's/[.[\*^$()+?{|]/\\&/g')
	exclude_args+=(--exclude-files "^${escaped}$")
done

if ((${#selected[@]} == 0)); then
	echo "shard $shard_index/$shard_total has no source files" >&2
	exit 1
fi

echo "Mutation shard $shard_index/$shard_total: ${selected[*]}"
args=(
	unleash
	--test-selection
	--workers 4
	--timeout-coefficient 2
	--timeout-min 30s
	--timeout-max 1m
	--threshold-efficacy "$threshold"
)
if [[ -n $report ]]; then
	args+=(--output "$report")
fi
args+=("${exclude_args[@]}" ./internal/controller)

cd "$repo_root"
exec "$gremlins" "${args[@]}"
