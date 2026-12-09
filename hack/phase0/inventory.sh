#!/usr/bin/env bash
#
# Read-only Phase 0 inventory for the audit remediation.
#
# It discovers every StrimziSchemaRegistry CR, records whether spec.replicas
# was explicitly set (as opposed to being supplied by the CRD default), and
# checks the operator-derived Deployment, Service, NetworkPolicy and managed
# Secrets for ownership collisions. It never mutates cluster state.
#
# See docs/audit-remediation/phase-0-change-control.md for the procedure.
set -euo pipefail

KUBECTL="${KUBECTL:-kubectl}"
CRD="strimzischemaregistries.strimziregistryoperator.randsw.code"
GROUP_VERSION="strimziregistryoperator.randsw.code/v1beta1"

namespace=""
all_namespaces=false
out_dir="phase0-inventory"

usage() {
	cat <<'EOF'
Usage: hack/phase0/inventory.sh (-n NAMESPACE | -A) [-o OUTPUT_DIR]

  -n NAMESPACE   Inspect one namespace.
  -A             Inspect all namespaces (requires cluster-wide list access).
  -o OUTPUT_DIR  Directory for the inventory artefacts (default: phase0-inventory).
  -h             Show this help.

Environment:
  KUBECTL        kubectl binary to use (default: kubectl).

The script is read-only. It fails when neither -n nor -A is supplied so an
accidental run cannot dump an entire cluster.
EOF
}

while getopts ":n:Ao:h" opt; do
	case "$opt" in
		n) namespace="$OPTARG" ;;
		A) all_namespaces=true ;;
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

if [[ -z "$namespace" && "$all_namespaces" == "false" ]]; then
	echo "error: supply -n NAMESPACE or -A" >&2
	usage >&2
	exit 2
fi
if [[ -n "$namespace" && "$all_namespaces" == "true" ]]; then
	echo "error: -n and -A are mutually exclusive" >&2
	exit 2
fi

for bin in "$KUBECTL" jq; do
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
mkdir -p "$out_dir/crs"
printf '%s\n' "$context" >"$out_dir/context.txt"

get_crs() {
	if [[ "$all_namespaces" == "true" ]]; then
		"$KUBECTL" get "$CRD" -A -o json
	else
		"$KUBECTL" get "$CRD" -n "$namespace" -o json
	fi
}

if ! get_crs >"$out_dir/crs.json"; then
	echo "error: failed to list $CRD (check kubectl context and RBAC)" >&2
	exit 1
fi

replicas_tsv="$out_dir/replicas.tsv"
printf 'namespace\tname\tuid\treplicas_value\ttls_secret\tkeystore_type\ttopic\texplicit_in_managed_fields\n' >"$replicas_tsv"
jq -r '
	.items[] |
	[
		.metadata.namespace,
		.metadata.name,
		.metadata.uid,
		(.spec.replicas // "-" | tostring),
		(.spec.tlssecretname // "-"),
		(.spec.keystoretype // "-"),
		(.spec.kafkastoretopic // "-"),
		(if ([.metadata.managedFields[]?.fieldsV1?."f:spec"?."f:replicas"] | map(select(. != null)) | length) > 0
			then "true" else "false" end)
	] | @tsv
' "$out_dir/crs.json" | sort >>"$replicas_tsv"

inventory="$out_dir/inventory.tsv"
printf 'kind\tnamespace\tname\tcr\tcr_uid\tpresent\towner_ok\tcontroller_kind\tcontroller_name\tcontroller_uid\tmanaged_by\taction\n' >"$inventory"

record_resource() {
	local kind="$1" resource="$2" display="$3" cr_name="$4" cr_uid="$5" cr_namespace="$6"
	local json present owner_ok controller managed_by action ctrl_kind ctrl_name ctrl_uid

	if json="$("$KUBECTL" get "$kind" "$resource" -n "$cr_namespace" -o json 2>/dev/null)"; then
		present=true
		owner_ok="$(jq -r \
			--arg name "$cr_name" --arg uid "$cr_uid" --arg gv "$GROUP_VERSION" '
			((.metadata.ownerReferences // []) |
				map(select(
					.controller == true and
					.apiVersion == $gv and
					.kind == "StrimziSchemaRegistry" and
					.name == $name and
					.uid == $uid)) |
				length) > 0
		' <<<"$json")"
		controller="$(jq -r '
			((.metadata.ownerReferences // []) | map(select(.controller == true)) | first) // {} |
			[.kind // "", .name // "", .uid // ""] | @tsv
		' <<<"$json")"
		IFS=$'\t' read -r ctrl_kind ctrl_name ctrl_uid <<<"$controller"
		managed_by="$(jq -r '.metadata.labels."app.kubernetes.io/managed-by" // ""' <<<"$json")"
		if [[ "$owner_ok" == "true" ]]; then
			action=ok
		else
			action=conflict
		fi
	else
		present=false
		owner_ok=false
		ctrl_kind=""
		ctrl_name=""
		ctrl_uid=""
		managed_by=""
		action=absent
	fi

	printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
		"$display" "$cr_namespace" "$resource" "$cr_name" "$cr_uid" "$present" \
		"$owner_ok" "$ctrl_kind" "$ctrl_name" "$ctrl_uid" "$managed_by" "$action" \
		>>"$inventory"
}

while IFS=$'\t' read -r ns name uid replicas tls_secret keystore topic explicit; do
	if [[ "$tls_secret" == "-" ]]; then
		tls_secret=""
	fi
	"$KUBECTL" get "$CRD" "$name" -n "$ns" -o yaml >"$out_dir/crs/${ns}_${name}.yaml"

	record_resource deployment "${name}-deploy" Deployment "$name" "$uid" "$ns"
	record_resource service "${name}" Service "$name" "$uid" "$ns"
	record_resource networkpolicy "${name}-network-policy" NetworkPolicy "$name" "$uid" "$ns"
	record_resource secret "${name}-jks" Secret "$name" "$uid" "$ns"
	if [[ -n "$tls_secret" ]]; then
		# The user-supplied TLS secret itself is intentionally user-owned; only
		# the conversion output must be controlled by this CR.
		record_resource secret "${name}-${tls_secret}-jks" Secret "$name" "$uid" "$ns"
	else
		record_resource secret "${name}-tls" Secret "$name" "$uid" "$ns"
	fi
done < <(tail -n +2 "$replicas_tsv")

hpa_file="$out_dir/hpas.json"
if ! "$KUBECTL" get hpa -A -o json >"$hpa_file" 2>/dev/null; then
	printf '{"items":[]}\n' >"$hpa_file"
	echo "warning: could not list HorizontalPodAutoscalers; HPA checks skipped" >&2
fi

summary="$out_dir/summary.txt"
{
	echo "kubectl context: $context"
	echo "scope: $(if [[ "$all_namespaces" == "true" ]]; then echo all-namespaces; else echo "namespace/$namespace"; fi)"
	echo "generated: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo
	echo "CRs: $(jq '.items | length' "$out_dir/crs.json")"
	echo "Owned resources: $(awk -F'\t' 'NR>1 && $12=="ok"' "$inventory" | wc -l | tr -d ' ')"
	echo "Ownership conflicts: $(awk -F'\t' 'NR>1 && $12=="conflict"' "$inventory" | wc -l | tr -d ' ')"
	echo
	echo "CRs with spec.replicas explicitly set (review before removing the CRD default):"
	awk -F'\t' 'NR>1 && $8=="true" {printf "  %s/%s replicas=%s\n", $1, $2, $4}' "$replicas_tsv"
	echo
	echo "CRs without an explicit spec.replicas (must stay unpinned after Phase 1):"
	awk -F'\t' 'NR>1 && $8!="true" {printf "  %s/%s\n", $1, $2}' "$replicas_tsv"
	echo
	echo "Ownership conflicts to resolve before upgrading:"
	if awk -F'\t' 'NR>1 && $12=="conflict"' "$inventory" | grep -q .; then
		awk -F'\t' 'NR>1 && $12=="conflict" {printf "  %s %s/%s (controller=%s/%s uid=%s)\n", $1, $2, $3, $8, $9, $10}' "$inventory"
	else
		echo "  none"
	fi
	echo
	echo "HPAs targeting a managed Deployment (manual-scale signal):"
	if jq -e '.items[] | select(.spec.scaleTargetRef.kind == "Deployment" and (.spec.scaleTargetRef.name | endswith("-deploy")))' "$hpa_file" >/dev/null 2>&1; then
		jq -r '.items[] | select(.spec.scaleTargetRef.kind == "Deployment" and (.spec.scaleTargetRef.name | endswith("-deploy"))) | "  \(.metadata.namespace)/\(.metadata.name) -> \(.spec.scaleTargetRef.name) min=\(.spec.minReplicas // 1) max=\(.spec.maxReplicas)"' "$hpa_file"
	else
		echo "  none"
	fi
} >"$summary"

cat "$summary"
echo
echo "Artefacts written to $out_dir/"
