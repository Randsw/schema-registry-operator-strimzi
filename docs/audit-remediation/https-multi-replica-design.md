# Per-pod identities for multi-replica HTTPS (design)

Status: proposed, not implemented. Multi-replica `securehttp: true` remains
rejected by admission and by the operator until the work below lands.

## Problem

With `securehttp: true`, the Schema Registry serves HTTPS on the REST listener
(8085) and uses that same listener for inter-instance forwarding. Today the
operator renders one Deployment and sets `SCHEMA_REGISTRY_HOST_NAME` from
`status.podIP`, while the serving certificate SANs cover only DNS names
(`<name>`, `<name>.<namespace>`, `<name>.<namespace>.svc`, and
`<name>.<namespace>.svc.cluster.local`).

A second replica receiving a forwarded request dials the leader's advertised
`host.name`, which is an ephemeral pod IP. The peer certificate has no IP SAN
and the peer's identity changes every rollout, so a self-contained, verifying
peer trust model is impossible with a single shared certificate and raw pod
IPs. The operator therefore rejects `replicas > 1` with `securehttp: true`
(`ReplicasRequireUserTLSSecret`).

## Requirements

1. Every replica presents a certificate whose DNS SAN matches a stable address
   that peers can resolve and verify (no skip-verify or endpoint-identification
   relaxation).
2. Each replica has a distinct private key and certificate; compromising one
   pod must not allow it to impersonate another replica.
3. Certificate renewal or secret rotation rolls only the affected replica and
   never drops all ready replicas.
4. Clients keep using the existing `<name>` ClusterIP Service; no client-side
   topology or port change is required.
5. `clientauth: true` keeps rejecting peer/client certificates unless they are
   signed by the configured trust anchor (currently the Strimzi cluster CA).
6. The design must work with kind e2e: forced follower, leader failover and
   per-pod certificate renewal.

## Considered options

| Option | Why not the primary design |
|---|---|
| Wildcard certificate `*.<name>-headless.<ns>.svc.cluster.local` | One key/certificate shared by all pods violates requirement 2; wildcard scope leaks across the namespace and complicates cert-manager issuance. |
| Add pod IPs as IP SANs to the shared certificate | Pod IPs are ephemeral and unknown until scheduling; renewing on every pod replacement causes rollout churn and a race between IP assignment and certificate issuance. |
| StatefulSet with one shared pod template and per-pod Secret mounts | A StatefulSet pod template cannot reference a different Secret name per ordinal; mounting all per-pod keys together would expose every pod's private key to every pod. |
| StatefulSet plus an init container fetching its own secret via API | Requires granting the workload service account Secret read access and introduces a bootstrap credential inside the registry pod. |

## Recommended design

Use **one single-replica Deployment per ordinal** plus a headless Service and a
per-ordinal TLS Secret. This gives each replica a static DNS name and its own
key material while keeping the existing Deployment-based reconcile, PDB and
rollout primitives.

For `securehttp: true` with `replicas: N` (N > 1 after validation is lifted):

- **Replica workloads:** `<name>-0` … `<name>-<N-1>`, each a Deployment with
  `replicas: 1`, the common Schema Registry labels, and an extra
  `strimziregistryoperator.randsw.code/replica-index: "<i>"` selector label.
  Each Deployment keeps its own revision history and rolling-update policy.
- **Per-replica stable DNS:** a headless Service `<name>-<i>` (`clusterIP:
  None`) selects `app: <name>` and the replica-index label. The pod advertises
  `SCHEMA_REGISTRY_HOST_NAME=<name>-<i>.<namespace>.svc`, which resolves
  directly to that replica's pod IP via the headless Service.
- **Per-replica certificates:** each ordinal owns a Secret `<name>-tls-<i>`
  (and its derived `<name>-tls-<i>-jks` when PEM/cert-manager is used). The
  certificate SANs include `<name>-<i>`, `<name>-<i>.<namespace>`,
  `<name>-<i>.<namespace>.svc` and the cluster-local FQDN. The operator can
  sign these with the Strimzi cluster CA (same renewal path as the existing
  managed secret) or use one cert-manager `Certificate` per ordinal when
  `spec.certificate` is set; cert-manager `dnsNames` are added to each
  per-replica certificate.
- **Client Service:** the existing `<name>` ClusterIP Service continues to
  select `app: <name>` and load-balance across all replica Deployments. Clients
  are unchanged and verify the Service DNS SANs (present on the per-replica
  certificates as shared SANs).
- **Trust:** peers verify each other against the same cluster CA (or the
  configured user CA). `clientauth` remains cluster-CA based; isolating REST
  client authentication from the Kafka trust domain is a separate change.
- **Lifecycle:** scaling up creates `<name>-<N>` resources; scaling down first
  scales the highest ordinal Deployment to zero and waits for it to terminate
  before deleting its headless Service and owned TLS Secrets. Certificate or
  secret rotation patches only the owning Deployment's pod-template marker, so
  only that replica rolls. A PodDisruptionBudget selecting `app: <name>` with
  `maxUnavailable: 1` still protects the logical registry as a whole.
- **Status:** Ready requires all ordinal Deployments to be ready on the current
  generation and `Serving` (REST check) remains satisfied; per-replica
  readiness is surfaced in the Ready condition message until richer status
  fields are added.

### Rollout and compatibility notes

- Single-replica HTTPS and all plain-HTTP multi-replica CRs keep the existing
  single-Deployment shape; the ordinal topology only applies when
  `securehttp: true` and `replicas > 1`.
- The admission rule and controller validation that currently reject the
  combination stay in place until the ordinal reconciler, per-replica
  certificate lifecycle and e2e coverage are implemented together. The
  documented rejection and `ReplicasRequireUserTLSSecret` reason remain the
  compatibility contract until then.
- Validation should cap `replicas` at a documented maximum for HTTPS (for
  example 16) to bound object count and rollout time; plain HTTP keeps the
  current unbounded `replicas` behavior.

## Test plan when implemented

1. Unit/envtest: ordinal Deployment/Service/Secret creation, scale up/down
   cleanup, per-replica certificate SANs and uniqueness, rotation touching one
   Deployment, and validation cap.
2. E2E: secure HTTP multi-replica cluster with forced follower and leader
   failover; verify forwarded requests verify peer certificates; rotate one
   replica's certificate/secret and assert only its pod rolls; verify clients
   still reach the registry through the shared Service.
3. Compatibility: run the multi-replica HTTPS scenario on both supported
   Strimzi e2e versions and with `clientauth: true`.
