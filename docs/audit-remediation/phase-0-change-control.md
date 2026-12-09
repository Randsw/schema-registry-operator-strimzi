# Phase 0 — Change Control and Safety Preparation

Tracking issue: [#364](https://github.com/Randsw/schema-registry-operator-strimzi/issues/364)

This runbook implements Phase 0 of [`plans/EXECUTION_PLAN.md`](../../plans/EXECUTION_PLAN.md).
It is deliberately read-only: no controller behaviour or production resource is
changed by the Phase 0 pull request. The live-cluster steps below must be run
and their outputs attached to #364 before the Phase 1 rollout.

## 1. Regression issue register

Every Critical/High finding from the audit has a dedicated issue. Implementation
pull requests must reference the relevant issue and land the regression tests
listed in it.

| Finding | Issue | Implementation phase | Primary regression coverage |
|---|---|---|---|
| C-1 — Deployment/NetworkPolicy ownership | [#354](https://github.com/Randsw/schema-registry-operator-strimzi/issues/354) | 1 | Foreign/unowned/stale-UID objects are never mutated or deleted |
| C-2 — managed Secret ownership | [#355](https://github.com/Randsw/schema-registry-operator-strimzi/issues/355) | 1 | Foreign JKS/TLS/derived Secrets keep their bytes and owners |
| H-1 — CRD replicas default | [#356](https://github.com/Randsw/schema-registry-operator-strimzi/issues/356) | 1 | Omitted replicas survive manual scaling; explicit replicas stay pinned |
| H-2 — Secret drift/corruption | [#357](https://github.com/Randsw/schema-registry-operator-strimzi/issues/357) | 1 | Corrupt managed Secret regenerates once, one rollout, then zero writes |
| H-3 — Strimzi dependency validation | [#358](https://github.com/Randsw/schema-registry-operator-strimzi/issues/358) | 2 | Empty bootstrap/listener/user mismatch surfaces without bad resources |
| H-4 — multi-replica HTTPS | [#359](https://github.com/Randsw/schema-registry-operator-strimzi/issues/359) | 3 | Forced-follower writes and leader failover |
| H-5 — PodTemplate privilege boundary | [#360](https://github.com/Randsw/schema-registry-operator-strimzi/issues/360) | 3 | Unsafe templates rejected or documented as workload-admin |
| H-6 — Service selector drift | [#361](https://github.com/Randsw/schema-registry-operator-strimzi/issues/361) | 1 | Selector converges to `app: <cr-name>` |
| H-7 — CA cert/key skew | [#362](https://github.com/Randsw/schema-registry-operator-strimzi/issues/362) | 2 | Cert-first and key-first rotation converge to a new-CA leaf |
| H-8 — PKCS12 vs managed/PEM JKS | [#363](https://github.com/Randsw/schema-registry-operator-strimzi/issues/363) | 1 | Managed/PEM material stays JKS regardless of `keystoretype` |

## 2. Installation inventory

Run the read-only inventory against every namespace that hosts
`StrimziSchemaRegistry` resources:

```bash
make phase0-inventory PHASE0_NAMESPACE=<namespace> PHASE0_OUTPUT=phase0-inventory/<namespace>
```

Or directly:

```bash
./hack/phase0/inventory.sh -n <namespace> -o phase0-inventory/<namespace>
```

The script requires `kubectl` and `jq`, uses the current kube context, and writes:

| File | Contents |
|---|---|
| `context.txt` | kube context used for the run |
| `crs.json`, `crs/*.yaml` | every CR and its status |
| `replicas.tsv` | effective replicas plus whether `spec.replicas` appears in `managedFields` |
| `inventory.tsv` | derived Deployments, Services, NetworkPolicies and managed Secrets with ownership verdicts |
| `summary.txt` | counts, conflicts, explicit-replica CRs and HPA targets |

### 2.1 Classify every CR

`spec.replicas` in `replicas.tsv` is the effective value after CRD defaulting.
The `explicit_in_managed_fields` column is the important one: `true` means a
client actually wrote `replicas`, so the CR is pinned; `false` means the value
came from the CRD default and the CR must remain manually scalable after H-1.

For each row:

- **explicit = true, replicas = 1, no HPA** — record it in #364 as a CR that
  intentionally pins one replica. Do not rewrite it during Phase 0.
- **explicit = true and an HPA owns the scale** — schedule removal of the
  `replicas` field from the CR manifest before Phase 1, otherwise the operator
  and HPA will fight.
- **explicit = false** — no action; this CR is the migration target for H-1.

### 2.2 Resolve ownership conflicts

`inventory.tsv` marks `action=conflict` when a derived object exists but is not
controlled by the matching CR UID (API group, kind, name and UID are checked).
Before upgrading:

1. Confirm with the namespace owner whether the object belongs to the CR or is
   an unrelated workload.
2. If it is unrelated, rename the CR or move the workload. Never delete a
   foreign object as part of the upgrade.
3. If it is a stale copy of an old CR with the same name, record the old UID and
   the adoption decision in #364. Phase 1's ownership guard intentionally
   refuses stale-UID adoption unless a documented migration exception is added.
4. Re-run the inventory until no `conflict` rows remain or each is explicitly
   accepted in the tracking issue.

Do not run the inventory with `-A` unless you have cluster-wide list access;
`-n` is the safe default and `-A` is explicit to avoid accidental data spills.

## 3. Storage-topic backup and rollback

The default storage topic is `registry-schemas` (`spec.kafkastoretopic`). Back
it up before any CA, HA, storage or migration exercise.

### 3.1 Record the topic shape

Use a Kafka broker pod from the same Strimzi cluster and the client properties
for the listener Schema Registry uses (TLS/SASL properties are required for
non-plaintext listeners; export `KAFKA_OPTS` or pass `--command-config`).

```bash
TOPIC=registry-schemas
BOOTSTRAP=<bootstrap address from the Kafka CR status>
KAFKA_BIN=/opt/kafka/bin

kubectl exec -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-topics.sh --bootstrap-server "$BOOTSTRAP" \
  --describe --topic "$TOPIC" \
  > "backup/$TOPIC.topic.txt"

kubectl exec -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-configs.sh --bootstrap-server "$BOOTSTRAP" \
  --entity-type topics --entity-name "$TOPIC" --describe --all \
  > "backup/$TOPIC.config.txt"

kubectl exec -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-get-offsets.sh --bootstrap-server "$BOOTSTRAP" \
  --topic "$TOPIC" \
  > "backup/$TOPIC.offsets.txt"
```

The required shape is one partition, `cleanup.policy=compact`, a replication
factor that survives broker loss, and `min.insync.replicas` consistent with the
replication factor. Record the current values; do not change them during
Phase 0.

### 3.2 Dump the records

```bash
kubectl exec -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-console-consumer.sh --bootstrap-server "$BOOTSTRAP" \
  --topic "$TOPIC" --from-beginning --timeout-ms 120000 \
  --property print.key=true --property key.separator=$'\t' \
  > "backup/$TOPIC.records.tsv"
```

Schema Registry state is a compacted key/value log. Preserve keys and values;
headers are not part of the durable schema contract. Treat the dump as
sensitive: restrict access, encrypt at rest outside the repository, and never
commit it. Verify the dump is non-empty and that its distinct-key count is
plausible against `kafka-get-offsets.sh` before considering the backup complete.

### 3.3 Rehearse the restore

Restore into a scratch topic and namespace, never in place:

```bash
RESTORE_TOPIC=registry-schemas-restore-$(date -u +%Y%m%d%H%M%S)

kubectl exec -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-topics.sh --bootstrap-server "$BOOTSTRAP" \
  --create --topic "$RESTORE_TOPIC" --partitions 1 \
  --replication-factor <rf> --config cleanup.policy=compact \
  --config min.insync.replicas=<isr>

kubectl exec -i -n <kafka-namespace> <broker-pod> -- \
  $KAFKA_BIN/kafka-console-producer.sh --bootstrap-server "$BOOTSTRAP" \
  --topic "$RESTORE_TOPIC" --property parse.key=true \
  --property key.separator=$'\t' < "backup/$TOPIC.records.tsv"
```

Point a disposable Schema Registry at the restored topic (or use the Schema
Registry API against a scratch deployment) and verify the expected subject
versions resolve. Delete the scratch topic and deployment only after the
rehearsal is recorded in #364.

### 3.4 Rollback

- Keep the CR manifests and the previous operator image tag available.
- Roll back the operator with the previous Helm revision or image tag; do not
  delete the CR or the storage topic.
- Restore topic content only into a new/scratch topic. Replacing a live compacted
  topic in place while Schema Registry is running is not a supported rollback.
- Re-run the Phase 0 baseline capture after rollback and compare it with the
  pre-change baseline.

## 4. Baseline metrics

Capture a timestamped snapshot before and after every migration exercise. The
operator counters are process-wide and have no namespace label, so record the
counter value at the start and use `rate()` only for steady-state monitoring.

```promql
sum(rate(strimzi_schema_registry_reconcile_errors_total[5m]))
sum(rate(strimzi_schema_registry_secret_rotation_total[5m]))
sum(rate(strimzi_schema_registry_deployment_update_total[5m]))
strimzi_schema_registry_instance_current_count
```

Deployment availability and rollout signals come from kube-state-metrics:

```promql
sum(kube_deployment_spec_replicas{deployment=~".+-deploy"})
sum(kube_deployment_status_replicas_available{deployment=~".+-deploy"})
sum(kube_deployment_status_replicas_unavailable{deployment=~".+-deploy"})
```

kube-state-metrics does not expose a deployment transition timestamp, so record
rollout duration with a controlled restart:

```bash
start=$(date +%s)
kubectl rollout status deployment/<cr-name>-deploy -n <namespace> --timeout=10m
echo "rollout_seconds=$(( $(date +%s) - start ))"
```

REST success rate is measured by the continuous probe introduced in Phase 5.
Until then, record successful and failed requests from the client or ingress
that fronts Schema Registry, together with the probe interval. Do not report a
success rate without its request count.

Store the snapshot beside the inventory, for example
`phase0-inventory/<namespace>/metrics-before.txt`, and attach the summary to
#364.

## 5. Rendered-spec baseline

Capture the rendered resources that must not change unexpectedly during the
upgrade:

```bash
make phase0-baseline PHASE0_NAMESPACE=<namespace> PHASE0_OUTPUT=phase0-baseline/<namespace>
```

The capture contains:

- normalized CR, Deployment, Service and NetworkPolicy JSON (status,
  resourceVersion, UID, generation and managedFields removed);
- per-key SHA-256 digests for operator-managed Secrets — payloads are never
  written to disk;
- operator image, chart and version labels;
- `manifest.sha256` and `status.tsv` for a quick integrity check.

After the upgrade, capture into a second directory and compare only the
operator-owned objects:

```bash
diff -ru phase0-baseline/<namespace> phase0-baseline/<namespace>-after
```

Expected differences are limited to the intended change (for example the
Deployment template hash or a rotated Secret digest). Any other diff is a
regression to investigate before proceeding.

## 6. Phase 0 exit checklist

Attach the completed artefacts to #364:

- [ ] `inventory.tsv` and `summary.txt` for every production namespace.
- [ ] Explicit-`replicas` and HPA decisions recorded.
- [ ] Every ownership conflict resolved or explicitly accepted with a UID.
- [ ] Storage-topic describe/config/offsets/dump files stored securely.
- [ ] Restore rehearsal result recorded; scratch resources deleted.
- [ ] Before/after metric snapshots recorded.
- [ ] Rendered-spec baseline captured and checked into the upgrade record (not
      the git repository).
- [ ] Rollback owner and previous operator image tag recorded.

No production change is made during Phase 0. Phase 1 starts only after this
checklist is complete.
