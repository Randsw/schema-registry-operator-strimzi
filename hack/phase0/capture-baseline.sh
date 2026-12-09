#!/usr/bin/env bash
#
# Read-only Phase 0 baseline capture for upgrade comparison.
#
# Records the rendered Deployment, Service, NetworkPolicy and managed Secret
# state for every StrimziSchemaRegistry CR. Secret payloads are never written
# to disk; only per-key SHA-256 digests are recorded so an upgrade can be
# checked for unintended Secret changes.
#
# See docs/audit-remediation/phase-0-change-control.md for the procedure.
set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
CRD="strimzischemaregistries.strimziregistryoperator.randsw.code"

namespace=""
out_dir="phase0-baseline"

usage() {
	cat <<'EOF'
Usage: hack/phase0/capture-baseline.sh -n NAMESPACE [-o OUTPUT_DIR]

  -n NAMESPACE   Namespace containing the StrimziSchemaRegistry CRs.
  -o OUTPUT_DIR  Directory for the baseline artefacts (default: phase0-baseline).
  -h             Show this help.

Environment:
  KUBECTL        kubectl binary to use (default: kubectl).

The script is read-only. Secret data is hashed, never stored.
EOF
}

while getopts ":n:o:h" opt; do
	case "$opt" in
		n) namespace="$OPTARG" ;;
		o) out_dir="$OPTARG" ;;
		h)
			usage
			exit 0
			;;
		*)
			usage >&2
			exit 2
			;;
	esac
done

if [[ -z "$namespace" ]]; then
	echo "error: supply -n NAMESPACE" >&2
	usage >&2
	exit 2
fi

for bin in "$KUBECTL" jq sha256sum base64; do
	if ! command -v "$bin" >/dev/null 2>&1; then
		echo "error: required binary not found: $bin" >&2
		exit 1
	fi
done

if ! "$KUBECTL" version --client >/dev/null 2>&1; then
	echo "error: $KUBECTL is not usable" >&2
	exit 1
fi

context="$("$KUBECTL" config current-context 2>/dev/null || echo unknown)"
mkdir -p "$out_dir"/{crs,deployments,services,networkpolicies,secrets}

status="$out_dir/status.tsv"
printf 'kind\tname\tpresent\n' >"$status"

normalize='del(.status, .metadata.managedFields, .metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.generation)'

capture_object() {
	local kind="$1" name="$2" directory="$3"
	local json
	if json="$("$KUBECTL" get "$kind" "$name" -n "$namespace" -o json 2>/dev/null)"; then
		jq -S "$normalize" <<<"$json" >"$out_dir/$directory/$name.json"
		printf '%s\t%s\tpresent\n' "$kind" "$name" >>"$status"
	else
		printf '%s\t%s\tabsent\n' "$kind" "$name" >>"$status"
	fi
}

capture_secret() {
	local name="$1"
	local json key b64 digest
	if ! json="$("$KUBECTL" get secret "$name" -n "$namespace" -o json 2>/dev/null)"; then
		printf 'Secret\t%s\tabsent\n' "$name" >>"$status"
		return
	fi
	{
		echo "# Secret data digests only; no payload is written to disk."
		echo "name: $name"
		echo "type: $(jq -r '.type // ""' <<<"$json")"
		jq -r '(.metadata.ownerReferences // []) | .[] | "owner: \(.apiVersion) \(.kind) \(.name) uid=\(.uid) controller=\(.controller // false)"' <<<"$json"
		jq -r '(.metadata.labels // {}) | to_entries | sort_by(.key) | .[] | "label: \(.key)=\(.value)"' <<<"$json"
		while IFS= read -r key; do
			b64="$(jq -r --arg key "$key" '.data[$key]' <<<"$json")"
			digest="$(printf '%s' "$b64" | base64 -d | sha256sum | cut -d' ' -f1)"
			printf 'data\t%s\tsha256:%s\n' "$key" "$digest"
		done < <(jq -r '(.data // {}) | keys[]' <<<"$json")
	} >"$out_dir/secrets/$name.sha256"
	printf 'Secret\t%s\tpresent\n' "$name" >>"$status"
}

"$KUBECTL" get "$CRD" -n "$namespace" -o json >"$out_dir/crs.json"
jq -r '.items[] | [.metadata.name, (.spec.tlssecretname // "-")] | @tsv' "$out_dir/crs.json" |
while IFS=$'\t' read -r name tls_secret; do
	if [[ "$tls_secret" == "-" ]]; then
		tls_secret=""
	fi
	"$KUBECTL" get "$CRD" "$name" -n "$namespace" -o json |
		jq -S 'del(.status, .metadata.managedFields, .metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.generation)' \
			>"$out_dir/crs/$name.json"

	capture_object deployment "${name}-deploy" deployments
	capture_object service "$name" services
	capture_object networkpolicy "${name}-network-policy" networkpolicies
	capture_secret "${name}-jks"
	if [[ -n "$tls_secret" ]]; then
		capture_secret "${name}-${tls_secret}-jks"
	else
		capture_secret "${name}-tls"
	fi
done

"$KUBECTL" get deployment -n "$namespace" -o json |
	jq -r '.items[] |
		[
			.metadata.namespace,
			.metadata.name,
			([.spec.template.spec.containers[]?.image] | join(",")),
			(.metadata.labels."helm.sh/chart" // ""),
			(.metadata.labels."app.kubernetes.io/version" // "")
		] | @tsv' \
		>"$out_dir/operator-images.tsv"

(
	cd "$out_dir"
	find crs deployments services networkpolicies -type f -name '*.json' -print0 |
		sort -z | xargs -0 -r sha256sum
	find secrets -type f -name '*.sha256' -print0 |
		sort -z | xargs -0 -r sha256sum
) >"$out_dir/manifest.sha256"

{
	echo "kubectl context: $context"
	echo "namespace: $namespace"
	echo "generated: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "CRs: $(jq '.items | length' "$out_dir/crs.json")"
	echo "present objects: $(awk -F'\t' 'NR>1 && $3=="present"' "$status" | wc -l | tr -d ' ')"
	echo "absent objects: $(awk -F'\t' 'NR>1 && $3=="absent"' "$status" | wc -l | tr -d ' ')"
	echo
	echo "Operator images:"
	cat "$out_dir/operator-images.tsv" | sed 's/^/  /'
	echo
	echo "Compare an upgraded namespace with:"
	echo "  diff -ru $out_dir <post-upgrade-dir>"
} >"$out_dir/summary.txt"

cat "$out_dir/summary.txt"
echo
echo "Baseline written to $out_dir/ (secret payloads hashed only)."
