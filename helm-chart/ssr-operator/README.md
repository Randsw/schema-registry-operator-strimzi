# ssr-operator Helm chart

Deploys the **Schema Registry operator** (`strimzi-schema-registry-operator`)
for Strimzi Kafka.

## What this chart deploys — and what it does not

This chart deploys the **operator only**. The operator image is
`ghcr.io/randsw/strimzi-schema-registry-operator` (see
[`values.yaml`](values.yaml)); the chart contains **no** Confluent Schema
Registry image and creates no Schema Registry workload itself.

The Schema Registry **image is supplied by the user** through
`spec.template` of the `StrimziSchemaRegistry` custom resource, e.g.:

```yaml
apiVersion: strimziregistryoperator.randsw.code/v1beta1
kind: StrimziSchemaRegistry
metadata:
  name: confluent-schema-registry
  labels:
    strimzi.io/cluster: kafka-cluster
spec:
  template:
    spec:
      containers:
        - name: confluent-sr
          image: confluentinc/cp-schema-registry:8.4.1
```

After installing the chart, create a `StrimziSchemaRegistry` CR pointing at a
Strimzi Kafka cluster (see the
[operator README](../../README.md) for the full CR reference, examples and
supported versions).

### cert-manager (optional)

The chart does not install cert-manager. If you use `spec.certificate` on the
CR, install cert-manager separately and create an `Issuer`/`ClusterIssuer`.
The manager role already includes the `cert-manager.io/certificates` verbs the
operator needs. Remove that rule from `cluster_roles` if your platform forbids
granting it.

## What the chart installs

- The operator `Deployment` (image `ghcr.io/randsw/strimzi-schema-registry-operator`), 2 replicas by default.
- A `PodDisruptionBudget` (`maxUnavailable: 1`, enabled by default) protecting the operator replicas.
- The `StrimziSchemaRegistry` CRD.
- RBAC for the operator (see the scoping option below).
- A leader-election `Role`/`RoleBinding` in the release namespace.
- Optionally a metrics `Service` (`metrics.enabled`, default `true`).

## Resource naming

Namespaced resources (`Deployment`, `PodDisruptionBudget`, `Service`,
`ServiceAccount`, namespaced `Role`/`RoleBinding`) are named from the chart's
`fullname` template, which
derives from the Helm release name (e.g. release `ssr-operator` →
`ssr-operator`, release `registry-two` → `registry-two-ssr-operator`). Keep
`nameOverride` empty so the names vary per release.

`ClusterRole`/`ClusterRoleBinding` objects live outside any namespace, so
their names embed the release namespace (e.g.
`<namespace>-ssr-operator-manager-role`): two installs of the chart in
different namespaces — the primary use case of `rbac.namespaceScoped=true` —
never collide on cluster-scoped names. Each binding always references the
role rendered by the same release.

> Upgrading an existing release renames these resources (the old
> `strimzi-schema-registry-operator-*` names are replaced by the fullname- and
> namespace-derived ones). Helm creates the renamed resources and orphans the
> old ones; delete leftover `strimzi-schema-registry-operator-*` objects
> manually after such an upgrade.

## CRD lifecycle

The CRD lives in the chart's [`crds/`](crds/) directory, not under
`templates/`. Helm installs files from `crds/` before rendering templates and
never upgrades or deletes them: uninstalling or upgrading the release leaves
the CRD — and every `StrimziSchemaRegistry` custom resource — in place.

- **Uninstall is safe.** `helm uninstall` removes the operator Deployment,
  RBAC and Service, but the CRD and all CRs survive. Delete the CRD manually
  (`kubectl delete crd strimzischemaregistries.strimziregistryoperator.randsw.code`)
  only when you also want to remove every registry CR cluster-wide.
- **CRD schema upgrades are manual.** When a chart release ships a newer CRD
  schema, apply it yourself before upgrading the operator:

  ```console
  kubectl apply -f helm-chart/ssr-operator/crds/strimziregistryoperator.randsw.code_strimzischemaregistries.yaml
  ```

- **Migrating from chart versions that shipped the CRD under `templates/`**
  (chart ≤ 0.0.30): on those releases the CRD was a release resource, so
  `helm uninstall` deleted the CRD and all CRs. To move an existing release
  to the new chart safely:

  1. Back up every `StrimziSchemaRegistry` CR:
     `kubectl get strimzischemaregistries -A -o yaml > cr-backup.yaml`
  2. `helm uninstall <release>` (this deletes the old CRD and the CRs).
  3. Install the new chart release (it creates the CRD from `crds/`).
  4. Re-apply the CR backup: `kubectl apply -f cr-backup.yaml`. The operator
     recreates its owned Deployments, Services and secrets from the CRs.

  Alternatively, to avoid any CR downtime window, keep the old release until
  you have re-applied the CRD from the new chart with
  `kubectl apply --server-side --field-manager=<something-other-than-helm>`,
  confirmed the CRD no longer belongs to the release
  (`helm get manifest <release>` must not list it), and only then upgrade.

## RBAC scope

By default the operator runs **cluster-scoped**: the manager RBAC is rendered
as `ClusterRole`/`ClusterRoleBinding` and the operator watches every
namespace.

Set `rbac.namespaceScoped=true` to run the operator **namespace-scoped**:

- the manager RBAC is rendered as a namespaced `Role`/`RoleBinding` in the
  release namespace, and
- the operator watches only its own namespace (the chart injects a
  `WATCH_NAMESPACE` environment variable, which the operator maps onto its
  manager cache).

The proxy role (`TokenReview`/`SubjectAccessReview`) and the metrics-reader
role (non-resource `/metrics` access) stay cluster-scoped in both modes:
those operations are not namespaced, so a namespaced `Role` could not
authorize them.

```console
helm install ssr-operator ./helm-chart/ssr-operator --set rbac.namespaceScoped=true
```

In namespace-scoped mode, `StrimziSchemaRegistry` CRs (and the Strimzi Kafka
cluster they reference) must live in the release namespace.

## High availability

By default the chart runs **2 operator replicas** with leader election (Lease
lock `94c1580d.randsw.code` in the release namespace). Only the elected leader
reconciles; the standby serves `/healthz`, `/readyz` and metrics. The default
lease timings are `LeaseDuration=15s`, `RenewDeadline=10s`, `RetryPeriod=2s`,
so a crashed leader is replaced within roughly 15 seconds. Voluntary shutdown
releases the lease immediately.

The chart also creates an operator `PodDisruptionBudget` (`maxUnavailable: 1`),
sets soft `topologySpreadConstraints` across `kubernetes.io/hostname`, and
adds a preferred pod anti-affinity. Both scheduling defaults are soft
(`ScheduleAnyway`, `preferredDuringSchedulingIgnoredDuringExecution`) so the
chart still schedules on single-node clusters, and they can be overridden
with the `topologySpreadConstraints` and `affinity` values.

Each replica caches the resources the operator watches. In the default
cluster-scoped mode this includes **all Secrets cluster-wide**; very large
clusters (tens of thousands of Secrets) should raise `image.resources` memory
or set `rbac.namespaceScoped=true`.

## Values

| Key | Default | Description |
|---|---|---|
| `replicaCount` | `2` | Operator replicas (leader election keeps one active writer). |
| `podDisruptionBudget.enabled` | `true` | Render the operator `PodDisruptionBudget`. |
| `podDisruptionBudget.maxUnavailable` | `1` | Pods that may be evicted at once by a drain. |
| `topologySpreadConstraints` | hostname, maxSkew 1, ScheduleAnyway | Soft spreading across nodes; the release selector labels are injected into each constraint's `labelSelector` unless overridden. |
| `affinity` | preferred pod anti-affinity on hostname | Scheduling affinity; override the whole block to replace the default soft anti-affinity. |
| `image.repository` | `ghcr.io/randsw/strimzi-schema-registry-operator` | Operator image. |
| `image.tag` | *(unset)* | Operator image tag. Defaults to the chart `appVersion` (the operator version the chart was released with); override only to pin a different build, and avoid mutable tags such as `latest`. |
| `metrics.enabled` | `true` | Create a `Service` for the operator metrics endpoint. |
| `metrics.secure` | `true` | Serve metrics over HTTPS with authn/authz. controller-runtime generates an in-memory self-signed serving certificate, so no cert-manager or Secret is required; scrapers must present a bearer token allowed to `get` the non-resource URL `/metrics` (bind the release's metrics-reader `ClusterRole`). Opt out with `--set metrics.secure=false` to serve plain HTTP with **no** authn/authz. |
| `metrics.port` | `8080` | Port the metrics endpoint binds to. |
| `restChecks.enabled` | `true` | Query the Schema Registry REST API after the Deployment is ready to set the `Serving` condition, make `Ready` reflect serving failures and converge the live compatibility level. Set `false` to disable. |
| `rbac.namespaceScoped` | `false` | `false`: cluster-wide `ClusterRole`/`ClusterRoleBinding`, watch all namespaces. `true`: namespaced `Role`/`RoleBinding` in the release namespace, watch only that namespace. |
| `nameOverride` / `fullnameOverride` | `""` / `""` | Keep empty so resource names derive from the release name (see [Resource naming](#resource-naming)); overrides pin a shared name across releases. |
| `serviceAccount.create` / `name` | `true` / `""` | Service account for the operator; an empty `name` falls back to the fullname template. |
| `cluster_roles` / `roles` | see `values.yaml` | Data-driven RBAC rule sets rendered by the chart. |
