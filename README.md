<h1 align="center" style="border-bottom: none;">SSR Operator</h1>
<h3 align="center">Confluent Schema Registry for Strimzi Kafka operator(SSR operator)</h3>
</p>
<p align="center">
<a href="" alt="GoVersion">
        <img src="https://img.shields.io/github/go-mod/go-version/randsw/schema-registry-operator-strimzi" /></a>
<a href="" alt="Release">
        <img src="https://img.shields.io/github/v/release/randsw/schema-registry-operator-strimzi" /></a>
<a href="" alt="LastTag">
        <img src="https://img.shields.io/github/v/tag/randsw/schema-registry-operator-strimzi" /></a>
<a href="" alt="LastCommit">
        <img src="https://img.shields.io/github/last-commit/randsw/schema-registry-operator-strimzi" /></a>
<a href="" alt="Build">
        <img src="https://img.shields.io/github/actions/workflow/status/randsw/schema-registry-operator-strimzi/build.yaml" /></a>
<a href="" alt="Build">
        <img src="https://img.shields.io/github/actions/workflow/status/randsw/schema-registry-operator-strimzi/test-release.yaml?label=tests" /></a>
<a href="" alt="Build">
        <img src="https://img.shields.io/github/actions/workflow/status/randsw/schema-registry-operator-strimzi/helm-chart.yaml?label=helm-chart-test" /></a></p>

## 1. Motivation

***
[Strimzi](https://strimzi.io/) is one of the best and easiest way to deploy [Kafka](https://kafka.apache.org/) cluster on Kubernetes. It provides a simple way of managing users, topics, security, etc.

[Confluent Schema Registry](https://docs.confluent.io/platform/current/schema-registry/index.html) provides a serving layer for your metadata. It provides a RESTful interface for storing and retrieving your Avro®, JSON Schema, and Protobuf schemas.

It is an application that resides outside your Kafka cluster and handles the distribution of schemas to producers and consumers by storing a copy of the schema in its storage.

Confluent Schema Registry well integrated with Confluent Platform and Confluent Cloud. But not with Strimzi.

One of the instruments that integrates Confluent Schema Registry with a Strimzi Kafka cluster is [strimzi-registry-operator](https://github.com/lsst-sqre/strimzi-registry-operator). ~~However, unfortunately, it is no longer maintained (the last commit was on Dec 21, 2022) and has several issues, like broken Kubernetes RBAC and only HTTP access to the Schema Registry REST API endpoint.~~ (Work continued in 2025). Therefore I decided to rewrite it, focusing on using the Operator SDK in Golang and add some missing functionality.

## 2. Overview

***

- Once you deploy a `StrimziSchemaRegistry` resource, the operator creates a Kubernetes deployment of the Confluent Schema Registry, along with an associated Kubernetes service and secret.
- Works with Strimzi's TLS authentication and authorization by converting the TLS certificate associated with a KafkaUser into a JKS-formatted keystore and truststore that's used by Confluent Schema Registry.
- When Strimzi updates either the Kafka cluster's CA certificate or the KafkaUser's client certificates, the operator automatically recreates the JKS truststore/keystore secrets and triggers a rolling restart of the Schema Registry pods.
- Changes to the Strimzi `Kafka` CR (e.g. listener or bootstrap address changes) and to the `KafkaUser` CR (e.g. authentication type changes) are watched and trigger reconciliation automatically.
- You can add TLS support to the Schema Registry REST API endpoint by providing your own certificate or letting the operator create one for you, signed by the Kafka Cluster CA certificate. Operator-generated REST API certificates are renewed automatically before they expire (see [`tlssecretName`](#tlsecretname)).

### Supported versions

The operator deploys the Confluent Schema Registry image you specify in `spec.template` of the `StrimziSchemaRegistry` CR — it does not pin or override the image itself.

| Tested Schema Registry image (`confluentinc/cp-schema-registry`) | Notes |
|---|---|
| 7.6.x | Legacy Confluent Platform 7.x line |
| 8.4.x | Current recommended line (samples and tests use `8.4.1`) |

> **Caveat for CP 8.x:** Schema Registry 8.x requires Kafka broker protocol compatibility (Kafka 3.x+). Recent Strimzi versions are fine; if your Strimzi Kafka cluster runs an older broker, upgrade it (or stay on a 7.6.x Schema Registry image) before moving the Schema Registry to 8.x.

The operator targets Kubernetes 1.32–1.37 (with Strimzi 1.4.0). CI runs the
envtest suite against the default 1.37 binaries and a dedicated `Envtest 1.32
floor` lane (`make test-k8s-floor`) to keep the 1.32 support floor verified.

## 3. Deploy operator

***

### With Helm

A Helm chart is available for strimzi-registry-operator on GitHub at [randsw/schema-registry-operator-strimzi](https://github.com/Randsw/schema-registry-operator-strimzi/tree/main/helm-chart/ssr-operator)

```bash
helm repo add ssr-operator https://randsw.github.io/schema-registry-operator-strimzi/
helm repo update
helm install ssr ssr-operator/ssr-operator --namespace <desired_namespace> --create-namespace
```

:information_source: The chart deploys the **operator only** (image
`ghcr.io/randsw/strimzi-schema-registry-operator`). The Confluent Schema
Registry image is **not** part of the chart — it is supplied by you through
`spec.template` of the `StrimziSchemaRegistry` CR (see the example below and
the [chart README](helm-chart/ssr-operator/README.md)).

By default the operator runs cluster-scoped (it watches every namespace). Set
`--set rbac.namespaceScoped=true` to run it namespace-scoped: the manager RBAC
is rendered as a namespaced `Role`/`RoleBinding` in the release namespace and
the operator watches only that namespace (see the
[chart README](helm-chart/ssr-operator/README.md) for details and caveats).
Cluster-scoped mode grants Secret read/write across all namespaces because the
manager cache and reconcile loop cover every namespace; prefer namespace-scoped
mode (or a dedicated per-namespace operator installation) whenever the
operator does not need to manage CRs across namespaces. Cert-manager
Certificate write access is only needed when using `spec.certificate`.

The operator is deployed with **2 replicas** by default (both Helm and
Kustomize), a `PodDisruptionBudget` (`maxUnavailable: 1`) and soft
hostname-based spreading/anti-affinity. Replicas coordinate with a
`coordination.k8s.io/Lease` leader lock (`94c1580d.randsw.code`); the standby
serves `/healthz`, `/readyz` and metrics while only the leader reconciles.
Lease timings use the controller-runtime defaults (`LeaseDuration=15s`,
`RenewDeadline=10s`, `RetryPeriod=2s`), so a crashed leader is replaced within
about 15 seconds; voluntary shutdown releases the lease immediately. In
cluster-scoped mode each replica caches all Secrets cluster-wide, so very
large clusters should raise the operator memory limit or enable
`rbac.namespaceScoped=true`.

## 4. Deploy a Schema Registry

***

### Step 1. Deploy a KafkaTopic

:warning: Don't forget specify namespace

:warning: Pay attention to the label `strimzi.io/cluster`. It should match the Kafka cluster name (the name of the `Kafka` CR).

Deploy a `KafkaTopic` that the Schema Registry will use as its primary storage.

```yaml
apiVersion: kafka.strimzi.io/v1
kind: KafkaTopic
metadata:
  name: registry-schemas
  labels:
    strimzi.io/cluster: kafka-cluster
spec:
  partitions: 1
  replicas: 3
  config:
    # http://kafka.apache.org/documentation/#topicconfigs
    cleanup.policy: compact
```

> **Note**
> The default topic name is `registry-schemas`. It can now be overridden with `spec.kafkastoretopic`.
> The name `_schemas` (Confluent's own default) isn't used because it isn't convenient to create with `KafkaTopic` resources.
> For auto-creation, the replication factor follows `spec.kafkastoretopicreplicationfactor`. An explicit value must not exceed the number of Kafka brokers. When unset, the operator defaults it to the broker count on one- and two-broker clusters and otherwise preserves Confluent's built-in default (`3`).

### Step 2. Deploy a KafkaUser

Deploy a `KafkaUser` for the Schema Registry that gives the Schema Registry sufficient permissions:

```yaml
apiVersion: kafka.strimzi.io/v1
kind: KafkaUser
metadata:
  name: confluent-schema-registry
  labels:
    strimzi.io/cluster: kafka-cluster
spec:
  authentication:
    type: tls
  authorization:
    # Official docs on authorizations required for the Schema Registry:
    # https://docs.confluent.io/current/schema-registry/security/index.html#authorizing-access-to-the-schemas-topic
    type: simple
    acls:
      # Allow all operations on the registry-schemas topic
      # Read, Write, and DescribeConfigs are known to be required
      - resource:
          type: topic
          name: registry-schemas
          patternType: literal
        operations:
          - All
        type: allow
        host: "*"
      # Allow all operations on the schema-registry* group
      - resource:
          type: group
          name: schema-registry
          patternType: prefix
        operations:
          - All
        type: allow
        host: "*"
      # Allow Describe on the __consumer_offsets topic
      - resource:
          type: topic
          name: __consumer_offsets
          patternType: literal
        operations:
          - Describe
        type: allow
        host: "*"
```

Strimzi writes the TLS `KafkaUser` secret with the PEM keys `ca.crt`, `user.crt` and `user.key`; Strimzi 1.4.0
deprecates the legacy PKCS12 keys `user.p12` and `user.password`. The operator prefers the PEM keys and supports
PEM-only secrets (no `user.p12` or `user.password`). A legacy secret containing `user.p12` still works when it
also carries the `user.password` that unlocks the PKCS12 store.

### Step 3. Deploy the StrimziSchemaRegistry

Now that there is a topic and a user, you can deploy the Schema Registry itself.
The strimzi-schema-registry operator deploys the Schema Registry given a `StrimziSchemaRegistry` resource:

```yaml
apiVersion: strimziregistryoperator.randsw.code/v1beta1
kind: StrimziSchemaRegistry
metadata:
  name: confluent-schema-registry
  labels:
    strimzi.io/cluster: kafka-cluster
spec:
  securehttp:         true
  listener:           "tls"
  compatibilitylevel: "forward"
  securityprotocol:   "SSL"
  template:
    spec:
      containers:
        - name: confluent-sr
          image: confluentinc/cp-schema-registry:8.4.1
          imagePullPolicy: IfNotPresent
      restartPolicy: Always
```

## 5. Access to StrimziSchemaRegistry

Schema Registry can be accessed using service in namespace where StrimziSchemaRegistry deployed. The name of the service matches the name of the CR.

### CR editor privilege boundary

> **`StrimziSchemaRegistry` write access is workload-administrator access.**
> `spec.template` is a full PodTemplateSpec: an editor can choose arbitrary
> images, sidecars, service accounts, Secret volumes and security contexts,
> which the operator creates with its own privileges (H-5). CRD admission
> rejects a template with no containers, a missing first-container image,
> privileged containers or init containers, `hostNetwork` and `hostPath`
> volumes, but the template is still not a sandbox for untrusted tenants. Do
> not grant the `strimzischemaregistry-editor-role` (or equivalent CR write
> access) to tenants who are not allowed to create workloads in that namespace.
> For a weaker tenant boundary, use a separate namespace per tenant and
> restrict who may edit the CR; admission policies limiting arbitrary service
> accounts and unexpected Secret mounts are still recommended.

## 6. StrimziSchemaRegistry configuration properties

These configurations can be set as fields of the StrimziSchemaRegistry's spec field:

```yaml
apiVersion: strimziregistryoperator.randsw.code/v1beta1
kind: StrimziSchemaRegistry
metadata:
  name: confluent-schema-registry
  labels:
    strimzi.io/cluster: kafka-cluster
spec:
  securehttp:         true
  clientauth:         false
  listener:           "tls"
  compatibilitylevel: "forward"
  securityprotocol:   "SSL"
  tlssecretName:      ""
  kafkastoretopic: "registry-schemas"
  kafkastoretopicreplicationfactor: 1
  schemaregistrygroupid: "schema-registry"
  mastereligibility: true
  replicas: 1
  template:
    spec:
      containers:
        - name: confluent-sr
          image: confluentinc/cp-schema-registry:8.4.1
          imagePullPolicy: IfNotPresent
      restartPolicy: Always
```

### Schema Registry-related configurations

- `listener` is the **name** of the Kafka listener that the Schema Registry should use.
  You should set this value based on your `Kafka` resource.
  The ["In-detail: listener configuration"](#in-detail-listener-configuration) section, below, explains this in more detail.
  See also: Schema Registry [listeners](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#listeners) docs.

- `securityprotocol` is the security protocol for the Schema Registry to communicate with Kafka. Default is `SSL`. The authentication method is auto-detected from the referenced `KafkaUser` (`spec.authentication.type`). Supported values:
  
  - `SSL` — TLS transport with mTLS (client certificates). Requires a `KafkaUser` with `authentication.type: tls`. The operator builds a keystore and truststore from the KafkaUser secret.
  - `SASL_SSL` — TLS transport with SCRAM-SHA-512 authentication. Requires a `KafkaUser` with `authentication.type: scram-sha-512`. The operator builds only a truststore and reads the SCRAM credentials directly from the KafkaUser secret.
  - `SASL_PLAINTEXT` — plaintext transport with SCRAM-SHA-512 authentication. Requires a `KafkaUser` with `authentication.type: scram-sha-512`. No certificates or keystore are required.
  - `PLAINTEXT` — plaintext transport with no authentication. No `KafkaUser` secret or certificates are required.

  Except for `PLAINTEXT`, the `KafkaUser` is resolved **by name**: it must be named exactly after the
  `StrimziSchemaRegistry` (same namespace), which is also the convention the operator documents in its
  status. If the user does not exist yet, the CR reports a dependency-not-ready message telling you to
  create it or wait for Strimzi; it does not claim an authentication-type mismatch.

  See also: Schema Registry [kafkastore.security.protocol](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#kafkastore-security-protocol) docs.

  > **Note**
  > The generated keystore/truststore passwords are used in-memory only: the
  > operator encodes the JKS keystores in pure Go and spawns no child
  > processes, so the passwords never appear in command lines, logs, or error
  > messages (pinned by `certProcessor/password_test.go`).

- `compatibilityLevel` is the default schema compatibility level. Possible values:

  - `none`
  - `backward`
  - `backward_transitive`
  - `forward`
  - `forward_transitive`
  - `full`
  - `full_transitive`

  > **Note**
  > The operator deliberately defaults `compatibilitylevel` to `forward`. This
  > diverges from Confluent's own default of `backward`; set `compatibilitylevel`
  > explicitly if you need Confluent's default behavior.

  See also: Schema Registry [schema.compatibility.level](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#schema-compatibility-level) docs.

- `securehttp` enable TLS on Schema Registry REST API endpoint.
  If `securehttp` is disabled the associated service points to `8081` port in Schema Registry pod. If enabled - to `8085` port.
- `clientauth` enables mutual TLS (mTLS) on the Schema Registry REST API endpoint. Default is `false`.
  It is only valid when `securehttp` is `true`: setting it without `securehttp` marks the CR
  `Ready=False` with reason `ClientAuthRequiresSecureHTTP` (status `InvalidSpec`) and skips reconciliation
  entirely, announced by `ClientAuthRequiresSecureHTTP` and `ReconciliationSkipped` Warning events.
  **Note:** while the combination is invalid, a previously created Deployment keeps running with its current
  configuration and is no longer reconciled — fix the spec to resume reconciliation. When enabled, clients must
  present a certificate signed by the Kafka cluster CA. The operator
  reuses the cluster-CA truststore and sets `SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION=REQUIRED` (the
  non-deprecated `ssl.client.authentication` property) together with
  `SCHEMA_REGISTRY_SSL_TRUSTSTORE_LOCATION` and `SCHEMA_REGISTRY_SSL_TRUSTSTORE_PASSWORD`. For
  `PLAINTEXT`/`SASL_PLAINTEXT` security protocols (which do not otherwise need a truststore), the operator
  builds a truststore-only secret from the cluster CA certificate for this purpose.
- `tlssecretName` is name of secret that contains the TLS certificate and private key pair for the Schema Registry
  REST API. Must be in the same namespace as the `StrimziSchemaRegistry` CR.
  If this field is omitted or an empty string, the SSR operator automatically creates a TLS certificate and private key pair in JKS format, signs them with the Strimzi Kafka cluster CA(stored in the `<kafka-clustername>-cluster-ca` and `<kafka-clustername>-cluster-ca-cert` secrets)
  and mounts the secret to the Schema Registry pod.
  The operator supports the cluster CA key algorithms it can parse: RSA (PKCS#1 or PKCS#8) and
  ECDSA (SEC1 or PKCS#8). Ed25519 is rejected consistently at validation and conversion time. Strimzi's
  default RSA cluster CA works unchanged; a user-replaced RSA or ECDSA CA is supported.
  Operator-generated certificates are valid for one year and are renewed automatically when fewer than 30 days remain
  before expiry: the secret is updated in place, a `TLSCertificateRenewed` event is emitted and the Schema Registry
  pods are rolled so the new keystore is loaded. Certificates you provide yourself via `tlssecretName` are never
  touched by the operator.

  **Trust coupling and cluster-CA limitations:** the operator-generated REST API certificate is signed with the
  Strimzi cluster CA private key. With `clientauth` enabled, the REST API verifies client certificates against
  the same cluster CA, so any KafkaUser certificate signed by that CA is a valid REST API client certificate;
  serving trust and client-auth trust are not isolated. For a separate serving CA use `spec.certificate`
  (cert-manager), while noting that `clientauth` clients are still verified against the Strimzi cluster CA.
  The operator reads the Strimzi-generated cluster CA secrets named `<kafka-cluster-name>-cluster-ca-cert`
  (`ca.crt`) and `<kafka-cluster-name>-cluster-ca` (`ca.key`); a Kafka CR using a user-supplied
  `spec.clusterCa.certificateAndKey.secretName` (for example a cert-manager-managed CA) is not discovered by the
  operator and leaves managed keystores/truststores waiting for the default-named secrets. Use the
  Strimzi-generated cluster CA or provide the expected secrets under those names.
  If the operator-generated `<name>-tls` secret or the operator-managed `<name>-jks` secret is deleted manually,
  the operator recreates it automatically on the next reconciliation and rolls the Schema Registry pods, so a
  deleted secret no longer breaks the next pod restart.

  The secret must match one of the following three shapes (all keys with non-empty values):

  1. **JKS keystore** (the default contract, used when `keystoretype` is `JKS` or unset):

     |Key               |Value                                            |
     |------------------|-------------------------------------------------|
     |tls-keystore.jks  |JKS keystore with the certificate and private key|
     |keystore_password |Keystore password                                |
     |key_password      |Private key password                             |

  2. **PKCS12 keystore** (when `keystoretype` is `PKCS12`):

     |Key               |Value                                            |
     |------------------|-------------------------------------------------|
     |tls-keystore.p12  |PKCS12 keystore with the certificate and key     |
     |keystore_password |Keystore password                                |
     |key_password      |Private key password                             |

  3. **Standard `kubernetes.io/tls` secret** (PEM, as issued by cert-manager):

     |Key    |Value                                                        |
     |-------|-------------------------------------------------------------|
     |tls.crt|PEM-encoded certificate (required)                           |
     |tls.key|PEM-encoded private key (required)                           |
     |ca.crt |PEM-encoded issuing CA (optional)                            |

  The operator validates the secret before rendering the Deployment. A missing secret, a shape mismatch, or
  missing/empty keys set `Ready=False` with reason `InvalidTLSSecret` on the CR status and emit a `Warning` event;
  no Deployment is created until the secret is fixed, and reconciliation resumes automatically once the secret is
  valid. Rotating the secret (any update that changes its `resourceVersion`) is detected by the operator and the
  Schema Registry pods are rolled automatically so the JVM reloads the keystore.

  Create a JKS-keystore secret with `kubectl`:

  ```bash
  kubectl create secret generic schema-registry-tls \
    --from-file=tls-keystore.jks=/path/to/tls-keystore.jks \
    --from-literal=keystore_password='<keystore-password>' \
    --from-literal=key_password='<key-password>'
  ```

  **cert-manager note:** a plain `kubernetes.io/tls` secret (shape 3) now works without re-packing. The operator
  converts the PEM certificate and key into a JKS keystore itself and stores the result in an operator-managed
  **derived secret** named `<registry-name>-<tlssecretname>-jks`, which is what the Schema Registry pod mounts. The
  derived secret is scoped to the owning registry, so two registries referencing the same PEM secret each get
  their own conversion output and deleting one registry never garbage-collects the other's TLS material. The
  derived secret is regenerated automatically whenever the user secret changes (tracked via the user secret's
  `resourceVersion`), and the pod rollout keeps following the *user* secret's `resourceVersion`, so a cert-manager
  renewal rolls the pods exactly once. The combined name must fit the Kubernetes 253-character object-name limit;
  otherwise validation fails with
  `InvalidTLSSecret`. If you prefer to manage the keystore yourself, re-pack cert-manager's output into the JKS
  contract instead:

  ```bash
  kubectl get secret <cert-manager-secret> -o jsonpath='{.data.tls\.crt}' | base64 -d > /tmp/tls.crt
  kubectl get secret <cert-manager-secret> -o jsonpath='{.data.tls\.key}' | base64 -d > /tmp/tls.key
  openssl pkcs12 -export -in /tmp/tls.crt -inkey /tmp/tls.key -name schema-registry \
    -passout pass:<keystore-password> -out /tmp/keystore.p12
  keytool -importkeystore -srckeystore /tmp/keystore.p12 -srcstoretype PKCS12 -srcstorepass <keystore-password> \
    -destkeystore /tmp/tls-keystore.jks -deststoretype JKS -deststorepass <keystore-password> -noprompt
  kubectl create secret generic schema-registry-tls \
    --from-file=tls-keystore.jks=/tmp/tls-keystore.jks \
    --from-literal=keystore_password='<keystore-password>' \
    --from-literal=key_password='<keystore-password>'
  ```

  [Java Generate Keys Tutorial](https://docs.oracle.com/javase/tutorial/security/toolsign/step3.html)

- `keystoretype` selects the keystore format of the user-provided TLS secret (`tlssecretName`). Valid values:
  `JKS` (the default, including when unset) and `PKCS12`. With `PKCS12` the secret must carry the keystore under
  the `tls-keystore.p12` key (shape 2 above) and the operator sets `SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE=PKCS12` with
  `ssl.keystore.location=/var/rest-api-tls/tls-keystore.p12`; with `JKS` the current behavior is unchanged
  (`tls-keystore.jks`, Confluent's built-in default type). The field has no effect for standard
  `kubernetes.io/tls` (PEM) secrets, which are always converted to JKS, and no effect when `tlssecretName` is
  empty (the operator-managed secret is always JKS).

  See also: Schema Registry [Configuring the REST API for HTTP or HTTPS](https://docs.confluent.io/platform/current/schema-registry/security/index.html#configuring-the-rest-api-for-http-or-https)

- `certificate` asks the operator to manage a cert-manager `Certificate` for the REST API instead of the
  Strimzi-CA-signed `<name>-tls` secret or a user-provided secret. It requires `securehttp: true`, is mutually
  exclusive with `tlssecretname`, and requires cert-manager to be installed:

  ```yaml
  spec:
    securehttp: true
    certificate:
      issuerRef:
        name: my-ca-issuer
        kind: ClusterIssuer   # or Issuer (namespaced)
      duration: 2160h         # optional; cert-manager defaults apply
      renewBefore: 720h       # optional
      dnsNames: []            # optional extra SANs
  ```

  The operator creates a `Certificate` named after the CR with `secretName: <name>-cm-tls` and the default SANs
  `<name>`, `<name>.<namespace>`, `<name>.<namespace>.svc`, `<name>.<namespace>.svc.cluster.local`, plus any
  `dnsNames` entries. The issued secret flows through the existing PEM→JKS ingestion path, so renewals are picked
  up by the Secret watch, the derived JKS secret is regenerated, and the pods roll once on the content change.

  While the Certificate is not `Ready`, the CR reports `Ready=False` with reason `CertificateNotReady` and no
  Deployment is rendered; the Certificate watch re-triggers reconciliation when issuance completes. If the
  cert-manager CRD is absent, the CR reports `Ready=False` with reason `CertManagerUnavailable` and requeues every
  5 minutes instead of entering the error backoff. A same-name `Certificate` controlled by another resource is
  refused, consistent with the Deployment and Secret ownership policy.

  **Trust:** with a cert-manager-issued certificate, REST API clients must trust the cert-manager CA (not the
  Strimzi cluster CA). REST API mTLS (`clientauth`) is independent of the serving certificate: client
  certificates are still verified against the Strimzi cluster CA, so cert-manager separates the serving CA but
  does not isolate REST client authentication from the Kafka trust domain. The chart ships the RBAC for
  Certificates; cert-manager itself is not bundled and must be installed separately.

- `kafkastoretopic` is the name of the Kafka topic Schema Registry uses to store schemas. Default is `registry-schemas`.

  **Retention on CR deletion:** deleting the `StrimziSchemaRegistry` never deletes this topic or the
  schemas stored in it. The topic is data, not an owned workload; the operator never creates or deletes
  it, and recreating the CR with the same `kafkastoretopic` resurrects the retained schemas. To wipe
  registry state deliberately, delete the CR and then delete or reconfigure the topic (for example via
  its `KafkaTopic` CR).

  See also: Schema Registry [kafkastore.topic](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#kafkastore-topic) docs.

- `kafkastoretopicreplicationfactor` is the replication factor used when Schema Registry creates the storage topic.
  The value must be `>= 1` and must not exceed the number of Kafka brokers in the selected Kafka cluster
  (the operator validates it against the broker count; an impossible value is reported as
  `Ready=False/InvalidReplicationFactor` with status `InvalidSpec`). When unset, the operator defaults it to
  the broker count on one- and two-broker clusters (where Confluent's built-in default `3` cannot be satisfied)
  and otherwise preserves the built-in default (`3`).

  See also: Schema Registry [kafkastore.topic.replication.factor](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#kafkastore-topic-replication-factor) docs.

- `schemaregistrygroupid` is the Kafka consumer group id used by Schema Registry. Default is `schema-registry`.

  See also: Schema Registry [schema.registry.group.id](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#schema-registry-group-id) docs.

- `mastereligibility` controls whether this Schema Registry instance is eligible to be elected master. Default is `true`.

  See also: Schema Registry [master.eligibility](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#master-eligibility) docs.

- `template` is a standart Kubernetes template for pod. you can configure it as you want according to the [pod specification](https://dev-k8sref-io.web.app/docs/workloads/podtemplate-v1/)

  The operator **merges** your template with its own managed values instead of
  overwriting them. Custom container `env` vars, `volumeMounts`, pod `volumes`,
  pod `labels` and pod `annotations` are preserved; the operator-managed values
  always win on identity conflicts:

  | Field            | Conflict key                     | Winner                                   |
  |------------------|----------------------------------|------------------------------------------|
  | `env`            | variable name                    | operator                                 |
  | `volumes`        | volume name                      | operator                                 |
  | `volumeMounts`   | mount name or mount path         | operator                                 |
  | pod `labels`     | label key                        | operator                                 |
  | pod `annotations`| annotation key                   | operator rollout markers                 |

  User-only entries are appended after the operator's in a deterministic order.
  The `Deployment` selector continues to match only the operator's labels, so
  user labels never affect pod selection.

  By default the operator sets `automountServiceAccountToken: false` (unless
  the template explicitly sets it), applies the hardened non-root/RuntimeDefault
  pod security context, and applies the same restricted container security
  defaults to both `containers` and `initContainers`. CRD CEL rules reject a
  template without containers, an empty first-container image, privileged
  containers/init containers, `hostNetwork`, and `hostPath` volumes at admission
  time.

- `service.type` is the Kubernetes Service type. Valid values: `ClusterIP` (default), `NodePort`, `LoadBalancer`.
- `service.port` overrides the Service port. Defaults to `80` for plain HTTP and `443` for TLS REST endpoints.
- `service.nodeport` pins the node port when `service.type` is `NodePort` or `LoadBalancer`. When unset,
  Kubernetes allocates one automatically.
- `service.annotations` and `service.labels` are passed through to the managed Kubernetes Service.
  They are useful for exposing custom metadata such as Prometheus scraping annotations (`prometheus.io/scrape`),
  without editing the Service by hand. The operator always preserves its own `type` annotation and merges
  the CR labels into the Service.

  ```yaml
  spec:
    # ...
    service:
      type: LoadBalancer
      port: 8443
      annotations:
        prometheus.io/scrape: "true"
        prometheus.io/port: "8081"
      labels:
        monitoring.example.com/team: schemas
  ```

- `networkpolicy.enabled` (default `false`) creates a `NetworkPolicy` for the Schema Registry pods.
  When enabled, the policy allows ingress on the Schema Registry listener port from within the namespace
  and egress to the Kafka bootstrap service (plus DNS resolution on UDP/TCP port 53 to any destination). It supports every port
  published in the selected listener's bootstrap address list. NetworkPolicy is supported with **internal**
  Kafka listeners only; external listeners (NodePort/LoadBalancer/Route/Ingress) are rejected while the
  policy is enabled because their peer set cannot be expressed safely. Enable it to restrict pod traffic
  in namespaces that enforce a default-deny policy. The DNS egress rule allows port 53 to any peer so
  clusters running a custom DNS implementation (different namespace, pod labels, or node-local DNS) work
  without editing the generated policy.
- `networkpolicy.allowcrossnamespaceingress` (default `false`) allows ingress to the Schema Registry from
  all namespaces instead of only the namespace of the `StrimziSchemaRegistry` resource. Only meaningful
  when `networkpolicy.enabled` is `true`.
- `networkpolicy.operatorname` (optional) allows ingress from pods in one specific namespace in addition to
  the CR's own namespace. When the operator runs outside the Schema Registry namespace and REST checks are
  enabled, set this to the operator's namespace instead of allowing all namespaces, so the operator's
  `GET /mode` and `/config` checks are not blocked by the default same-namespace NetworkPolicy.

  ```yaml
  spec:
    # ...
    networkpolicy:
      enabled: true
      allowcrossnamespaceingress: true
  ```

- The operator creates a `PodDisruptionBudget` named `<name>-pdb` with
  `maxUnavailable: 1` selecting the Schema Registry pods, so node drains and
  cluster upgrades evict at most one replica at a time (a single replica can
  still be drained). The Schema Registry container (first container in
  `spec.template`) gets a default `preStop` hook (`/bin/sh -c "sleep 5"`) to
  let kube-proxy withdraw endpoints before SIGTERM; a user-provided `preStop`
  hook wins. Both are owned by the CR and garbage-collected with it.
- Managed Schema Registry pods receive secure defaults when the template leaves
  them unset: `runAsNonRoot: true`, seccomp `RuntimeDefault`, no privilege
  escalation, all Linux capabilities dropped and `fsGroup: 1000`; operator
  Secret volumes use mode `0440`. User-provided security settings win. Images
  that require a different UID/GID must set the pod security context
  explicitly.
- When the storage topic is managed by a Strimzi `KafkaTopic` CR with the same
  name, the operator validates `partitions: 1`, `cleanup.policy: compact`, the
  replication factor and `min.insync.replicas` before rendering the
  Deployment. A wrong topic configuration is terminal user error: the CR shows
  `Ready=False` with reason and `status.status` `InvalidStorageTopic`, one
  `Warning` event is emitted, and no error backoff loop starts. The operator
  watches `KafkaTopic` CRs, so repairing the topic re-triggers reconciliation
  without an operator restart. Topics without a `KafkaTopic` CR are treated as
  externally managed: the operator never creates or deletes them, and their
  settings must be verified by the cluster administrator.

### CR status

The operator reports the CR as `Ready=True` (`status.status: "Ok"`) only once the Schema Registry Deployment
has converged on its desired replica count: exactly the desired number of replicas exist and all of them are
ready. While the Deployment is starting, unavailable, or still converging (e.g. during a scale-down, while
surplus replicas terminate), the CR shows `Ready=False` with reason `NotReady`. If the Deployment is manually
paused, the CR reports `Ready=False` with reason `DeploymentPaused` and
`status.deploymentPaused: true` instead of waiting silently.

The REST readiness path adds `Serving` and `Configured` conditions. `Serving=True/READWRITE`
along with `Configured=True` means the live registry answered both checks; a failed check sets
`Ready=False/ServingNotReady` or `Ready=False/ConfiguredNotReady` with a bounded requeue. When REST
checks are unsupported (mutual TLS, or BASIC/RBAC-protected endpoints returning 401/403), the conditions
are reported as `Unknown` without gating `Ready`. When `spec.certificate` is removed, a stale
`CertificateReady` condition is cleared.

Status also records `status.observedGeneration`, the desired `status.replicas`, the observed
`status.readyReplicas`, and the managed Deployment's `status.deploymentStrategy`,
`status.revisionHistoryLimit` and `status.minReadySeconds`. `kubectl get strimzischemaregistries` prints
`STATUS`, `READY` (the Ready condition status), `REPLICAS` (ready replicas) and `AGE` columns.

`status.status` is one of:

| Value             | Meaning                                                                    |
|-------------------|----------------------------------------------------------------------------|
| `Ok`              | The Deployment is ready.                                                    |
| `NotReady`        | The Deployment is starting, unavailable or not yet converged.               |
| `InvalidSpec`     | The spec combination is invalid (e.g. `clientauth` without `securehttp`).   |
| `InvalidTLSSecret`| The user-provided TLS secret is missing or does not match the contract.     |
| `InvalidStorageTopic`| The managed storage `KafkaTopic` has an unsupported configuration; fix the topic. |
| `ReconcileError`  | The last reconciliation failed; the `Ready` condition message has the cause.|

Upgrading the operator may trigger a one-time rollout of existing Schema Registry deployments even when the
spec is unchanged: the spec hash recorded in the `strimziregistryoperator.randsw.code/specHash` annotation
was upgraded from a 32-bit to a 64-bit FNV digest, rewriting every stored value once.

### Behavior changes

- Operator-managed REST API TLS certificates (`securehttp: true` without
  `tlssecretname`) are now re-checked periodically (every 12 hours, sooner when
  the renewal window opens sooner) even when no Kubernetes event fires, so they
  renew reliably instead of expiring silently.
- `ConfigKeyOverridden` Warning events for reserved `spec.configuration` keys
  are emitted only when the Deployment spec changes, not on every reconcile.
- Custom `env`, `volumeMounts`, `volumes`, pod labels and annotations supplied
  in `spec.template` are merged into the Deployment instead of being discarded
  (see the `template` bullet above).
- Stale JKS secrets are updated in place during rotation; they are no longer
  deleted and recreated, closing the window in which restarting pods could not
  mount them.

Phase 4 features:

- `spec.replicas` is now available: the operator renders a multi-replica
  Schema Registry Deployment when it is set. When unset, the operator starts
  one replica without pinning the count. See
  [Replicas and HA](#replicas-and-ha) for the supported combinations and the
  `securehttp` caveat.
- The helm chart gained `rbac.namespaceScoped` (default `false`): when true,
  the operator's manager RBAC is rendered as namespaced `Role`/`RoleBinding`
  and the operator watches only its own namespace (`WATCH_NAMESPACE`).
- Because `spec.replicas` now exists, the manual-scale preservation above
  applies only while the CR leaves `replicas` unset: once the CR sets
  `spec.replicas`, the desired count wins on the next spec change.

Phase 3 fixes:

- Manual `kubectl scale` edits to the Deployment are preserved: a spec change
  no longer resets the replica count to 1 (the CR exposes no `replicas` field,
  so the operator never desires a specific count).
- Reconcile errors (missing KafkaUser, missing bootstrap listener, missing
  cluster CA secret, ...) are surfaced on the CR as `Ready=False` with reason
  `ReconcileError` and the error message, instead of leaving the `Ready`
  condition stale while reconciliation retries with backoff.
- The `Ready` condition now converges on the Deployment's desired replica
  count, so a scale-down in progress no longer reports `Ready` prematurely.
  `status.status` is validated against an enum (`Ok`, `NotReady`,
  `InvalidSpec`, `InvalidTLSSecret`, `ReconcileError`).
- NetworkPolicy annotations set by users are preserved on updates instead of
  being wiped.
- The bootstrap server lookup error is actionable: it names the requested
  listener, the Kafka cluster and the CR, and lists the listeners the Kafka CR
  exposes.
- Secret watch events are pre-filtered: events for operator-owned secrets
  (`<name>-jks`, `<name>-tls`, derived `<name>-<tlssecretname>-jks`) no longer
  trigger CR list calls, and cluster CA cert events skip the
  `spec.tlssecretname` lookup.
- The instance-count metric is now correctly spelled
  `strimzi_schema_registry_instance_current_count`; the old misspelled
  `strimzi_schema_register_instance_current_count` metric was **removed** —
  update dashboards and alerts (see [Operator metrics](#operator-metrics)).
- REST API certificates are back-dated by a 5 minute clock-skew margin
  (`NotBefore`), so clients with slightly fast clocks do not reject fresh
  certificates. The RSA key size for generated certificates is a
  package-level variable in the operator source (`certprocessor.rsaKeyBits`,
  default 2048 for fast renewals) instead of a hardcoded 4096.
- Generated certificates no longer carry the non-standard `<cn>.svc.cluster`
  DNS SAN.
- The Schema Registry listener port (8081/http or 8085/https) is now declared
  in the container spec.

### Operator metrics

The operator exposes the following Prometheus metrics on its metrics endpoint:

| Metric                                              | Type    | Description                                             |
|-----------------------------------------------------|---------|---------------------------------------------------------|
| `strimzi_schema_registry_instance_current_count`    | Gauge   | Current number of StrimziSchemaRegistry instances.      |
| `strimzi_schema_registry_reconcile_errors_total`    | Counter | Total number of reconciliation errors.                  |
| `strimzi_schema_registry_secret_rotation_total`     | Counter | Total number of secret rotation events.                 |
| `strimzi_schema_registry_deployment_update_total`   | Counter | Total number of deployment updates.                     |

The former misspelled instance-count metric
`strimzi_schema_register_instance_current_count` was removed in this release;
update dashboards and alerts to
`strimzi_schema_registry_instance_current_count`.

### Replicas and HA

`spec.replicas` (optional, minimum `1`) controls the number of Schema Registry
replicas the operator renders. When the field is omitted the operator starts
one replica but does **not** pin the count, so a later manual scale or HPA
change is preserved:

```yaml
spec:
  # ...
  replicas: 2
```

> **Migration note (replica defaulting):** earlier CRDs defaulted `replicas` to
> `1`, which made an omitted field indistinguishable from an explicit pin and
> reverted manual scaling. The default has been removed. CRs that explicitly
> contain `replicas: 1` remain pinned; remove the field from the manifest if
> the Deployment should stay manually scalable. CRD defaulting is applied on
> read, so CRs that never set the field are not rewritten.

- Every replica runs the same configuration rendered from the CR. Changing
  `spec.replicas` changes the Deployment spec hash, so the Deployment is
  updated (scaled) on the next reconcile.
- **leader.eligibility** (`spec.mastereligibility`, default `true`; rendered as
  `SCHEMA_REGISTRY_LEADER_ELIGIBILITY`) keeps its
  per-CR semantics: it applies to every replica of the CR, and Schema Registry
  itself performs master election among the eligible instances. Set it to
  `false` only if you want this CR's replicas to never become master.
- **host.name is per pod**: the operator resolves it through the downward API
  (`status.podIP`), so each replica advertises a unique address. The managed
  Service selects the standard `app: <name>` label, so it load-balances across
  all replicas.
- While the CR sets `spec.replicas`, a manual `kubectl scale` is reverted on
  the next spec change (the CR is the source of truth). While `replicas` is
  unset, manual scaling is preserved for plain HTTP (see [Behavior changes](#behavior-changes)).
- **HTTPS scaling requires pinned `spec.replicas`.** With `securehttp: true` and
  `spec.replicas` unset, the operator builds the single-replica HTTPS topology.
  If the live Deployment is manually scaled or HPA-scaled above one replica, the
  operator reports `Ready=False` with reason `HTTPSManualScalingUnsupported`
  (`status.status: InvalidSpec`) and an actionable event; set `spec.replicas` to
  the desired ordinal count so per-ordinal certificates and headless Services
  are rendered.
- Multi-ordinal updates (spec, credential, cluster CA, TLS renewal, cert-manager
  rotation) are serialized: one ordinal Deployment is patched per reconcile and
  the next waits until the previous ordinal has observed its current generation
  with one updated and ready replica, preserving availability during rollouts.

**Multi-replica HTTPS.** With `securehttp: true` and `replicas: N` (maximum
`16` in this mode), the operator renders the per-ordinal topology instead of
one shared Deployment:

- one single-replica Deployment named `<name>-0` … `<name>-<N-1>`, each with
  its own immutable selector and a `strimziregistryoperator.randsw.code/replica-index`
  label;
- one headless Service `<name>-<i>` (`clusterIP: None`) per ordinal, with the
  pod's `SCHEMA_REGISTRY_HOST_NAME` set to the stable
  `<name>-<i>.<namespace>.svc` identity;
- one REST API TLS Secret per ordinal. Operator-managed certificates are
  `<name>-tls-<i>` with distinct key pairs signed by the Strimzi cluster CA;
  with `spec.certificate` the operator renders one cert-manager
  `Certificate`/derived JKS pair per ordinal. Every per-ordinal certificate
  carries both its ordinal SANs and the shared client-Service SANs
  (`<name>`, `<name>.<namespace>`, `.svc` and `.svc.cluster.local`).

The existing `<name>` ClusterIP Service keeps selecting `app: <name>` and
load-balances clients across all ordinals unchanged; the PodDisruptionBudget
and NetworkPolicy cover all ordinals through the same label. Peers trust each
other and `clientauth` clients trust the cluster CA through the managed
cluster-CA truststore, so follower-to-leader forwarding verifies peer
certificates (no skip-verify). Renewing or deleting one ordinal's TLS Secret
rolls only that ordinal Deployment. Scaling up creates the new ordinal
resources; scaling down scales the highest ordinal Deployment to zero, waits
for termination, then removes its headless Service and owned Secrets.
Per-ordinal readiness is reported in `status.ordinalReplicas` and the `Ready`
condition message.

A single shared `spec.tlssecretname` cannot give each replica a distinct key
pair, so combining `spec.replicas > 1` with `securehttp: true` and
`tlssecretname` is rejected at admission and by the operator
(`Ready=False`, reason `ReplicasRequirePerReplicaTLS`, `status.status:
InvalidSpec`); counts above `16` report `ReplicasLimitExceeded`. Single-replica
HTTPS and plain-HTTP multi-replica CRs keep the single-Deployment shape (with
`host.name` from `status.podIP`).

### Multiple CRs sharing one Kafka cluster

Default values (`kafkastoretopic: registry-schemas` and
`schemaregistrygroupid: schema-registry`) make otherwise-default CRs on the same
Kafka cluster part of **one logical Schema Registry cluster**, not isolated
registries: they share schemas, master election and the storage topic. This is
valid when intentional. For isolated registries set a distinct
`spec.kafkastoretopic` and `spec.schemaregistrygroupid` on each CR (plus
distinct KafkaUser names/topics as needed); the operator deliberately does not
rewrite shared values or create separate topics.

### Arbitrary Schema Registry configuration

Use `spec.configuration` to pass arbitrary Confluent Schema Registry properties
that are not exposed as dedicated spec fields. Keys are the dotted Confluent
property names and values are strings:

```yaml
spec:
  # ...
  configuration:
    access.control.allow.origin: "*"
    authentication.realm: "Basic"
    debug: "true"
```

Each key is converted into a `SCHEMA_REGISTRY_*` environment variable with these
rules:

- The key is uppercased.
- `.` becomes `_`.
- `-` becomes `_`.
- The result is prefixed with `SCHEMA_REGISTRY_`.

Examples:

| Confluent property            | Environment variable                              |
|-------------------------------|---------------------------------------------------|
| `access.control.allow.origin` | `SCHEMA_REGISTRY_ACCESS_CONTROL_ALLOW_ORIGIN`      |
| `authentication.realm`        | `SCHEMA_REGISTRY_AUTHENTICATION_REALM`             |
| `debug`                       | `SCHEMA_REGISTRY_DEBUG`                            |
| `kafkastore.timeout.ms`       | `SCHEMA_REGISTRY_KAFKASTORE_TIMEOUT_MS`            |

The following keys are operator-managed and are **ignored** when supplied through
`spec.configuration` (their managed value wins). Each overridden key is logged,
and surfaced as a `Warning` event (`ConfigKeyOverridden`) on the CR when the key
is first applied and again whenever the Deployment spec changes — steady-state
reconciles do not repeat the events; reconciliation still succeeds.

| Reserved key                               | Operator-managed setting                                    |
|--------------------------------------------|-------------------------------------------------------------|
| `kafkastore.bootstrap.servers`             | Kafka bootstrap servers (from the Strimzi listener)         |
| `kafkastore.security.protocol`             | `spec.securityprotocol`                                     |
| `listeners`                                | REST listener (`http`/`https` based on `spec.securehttp`)   |
| `host.name`                                | Pod IP                                                      |
| `kafkastore.topic`                         | `spec.kafkastoretopic`                                      |
| `schema.registry.group.id`                 | `spec.schemaregistrygroupid`                                |
| `leader.eligibility`                       | `spec.mastereligibility` (legacy `master.eligibility` is reserved) |
| `schema.compatibility.level`               | `spec.compatibilitylevel`                                   |
| `heap.opts`                                | `spec.heapopts`                                             |
| `inter.instance.protocol`                  | Derived from `spec.securehttp` (`https` when enabled)       |
| `schema.registry.inter.instance.protocol`  | Deprecated spelling, kept reserved until a release note     |
| `ssl.client.authentication`                | `REQUIRED` when `spec.clientauth` is enabled                |
| `kafkastore.ssl.*`                         | KafkaStore TLS keystore/truststore                          |
| `kafkastore.sasl.*`                        | KafkaStore SASL (SCRAM) credentials                         |
| `ssl.keystore.*` (incl. `ssl.keystore.type`)| REST API TLS keystore (type follows `spec.keystoretype`)    |
| `ssl.truststore.*`                         | REST API TLS truststore (when `clientauth` is enabled)       |
| `ssl.key.password`                         | REST API TLS key password                                   |

`spec.heapopts` accepts `-Xms<size>`, `-Xmx<size>`, or both in the common `-Xms<size> -Xmx<size>` order, where
`<size>` is plain digits followed by a `k`/`K`, `m`/`M` or `g`/`G` unit (e.g. `-Xmx1g`, `-Xms512m -Xmx2g`); the
two options may be separated by one or more spaces. Anything else — hex-letter sizes such as `12a`, unit-less
sizes, or the reversed `-Xmx ... -Xms ...` order — is rejected by CRD validation.

### BASIC/RBAC authentication on the REST API

REST API authentication is not exposed as a dedicated spec field. Instead, combine
the `configuration` escape hatch with a JAAS configuration mounted through
`spec.template`. For example, to enable HTTP Basic authentication:

```yaml
spec:
  securehttp: true
  configuration:
    authentication.method: BASIC
    authentication.realm: SchemaRegistry-Props
    authentication.roles: admins,developers
  template:
    spec:
      containers:
        - name: confluent-sr
          image: confluentinc/cp-schema-registry:8.4.1
          env:
            - name: SCHEMA_REGISTRY_AUTHENTICATION_JAAS_CONFIG
              value: /etc/schema-registry/auth/jaas.conf
          volumeMounts:
            - name: auth-jaas
              mountPath: /etc/schema-registry/auth
              readOnly: true
      volumes:
        - name: auth-jaas
          secret:
            secretName: schema-registry-basic-auth
```

Create the `schema-registry-basic-auth` secret containing the JAAS configuration
file (for example `jaas.conf`). When BASIC/RBAC authentication is enabled, the
operator's optional unauthenticated REST checks receive 401/403 and report
`Serving`/`Configured` as `Unknown` without gating `Ready`; configure your
monitoring around the authenticated endpoint or disable the REST checks. For more details see the Confluent documentation on
[Schema Registry authentication](https://docs.confluent.io/platform/current/schema-registry/security/index.html#authentication)
and [authentication.roles](https://docs.confluent.io/platform/current/schema-registry/installation/config.html#authentication-roles).

### In detail: listener configuration

The `spec.listener` field in the `StrimziSchemaRegistry` resource specifies the Kafka broker listener that the Schema Registry uses.
These listeners are configured in the `Kafka` resource you created with Strimzi.

Consider a `Kafka` resource:

```yaml
apiVersion: kafka.strimzi.io/v1
kind: Kafka
metadata:
  name: my-cluster
spec:
  kafka:
    #...
    listeners:
      - name: plain
        port: 9092
        type: internal
        tls: false
      - name: tls
        port: 9093
        type: internal
        tls: true
        authentication:
          type: tls
      - name: external1
        port: 9094
        type: route
        tls: true
      - name: external2
        port: 9095
        type: ingress
        tls: true
        authentication:
          type: tls
        configuration:
          bootstrap:
            host: bootstrap.myingress.com
          brokers:
          - broker: 0
            host: broker-0.myingress.com
          - broker: 1
            host: broker-1.myingress.com
          - broker: 2
            host: broker-2.myingress.com
    #...
```

To use the encrypted internal listener, the `spec.listener` field in your `StrimziSchemaRegistry` resource should be `tls`:

```yaml
apiVersion: strimziregistryoperator.randsw.code/v1beta1
kind: StrimziSchemaRegistry
metadata:
  name: confluent-schema-registry
spec:
  listener: tls
```

To use the unencrypted internal listener instead, the `spec.listener` field in your `StrimziSchemaRegistry` resource should be `plain` instead:

```yaml
apiVersion: strimziregistryoperator.randsw.code/v1beta1
kind: StrimziSchemaRegistry
metadata:
  name: confluent-schema-registry
spec:
  listener: plain
```

### Readiness probe semantics

There is no probe toggle in the CRD: the operator always generates the
liveness and readiness probes on the Schema Registry Deployment from the
listener and TLS settings, so a hand-edited Deployment cannot disable them.

- With `spec.securehttp: true` (or `spec.clientauth: true`) the REST API
  serves HTTPS, so the probes use a **TCP socket** check on the listener
  port. A TCP connect succeeds as soon as the container listens, so a pod is
  marked Ready once the process has bound the port.
- With plain HTTP the readiness probe is an **HTTP GET** on `/`, which
  succeeds once the REST API answers requests.

In both cases "Ready" means *the Schema Registry process is serving its
listener*, not *the Kafka connection and the internal `registry-schemas` topic
have been verified end to end*. A pod can therefore be Ready while the store
is still catching up or while Kafka is temporarily unavailable: clients see
request failures and retry, while the operator keeps reconciling the
Deployment. This is deliberate — a Kafka round-trip on every probe would make
the Service endpoints flap on transient broker issues and can amplify load on
a recovering cluster. Use an external synthetic check against
`GET /subjects` (or a client-level health check) when you need
store-verified readiness.

**REST-based serving check (enabled by default in Helm and Kustomize).** Starting
the operator with `--enable-schema-registry-rest` (Helm:
`restChecks.enabled=true`, the chart default; default Kustomize manifests also
pass the flag) makes the reconciler query the registry after the Deployment is
ready:

- `GET /mode` drives a `Serving` condition on the CR. `Serving=True` means the
  JVM answered `READWRITE`, so "functionally serving" is observable separately
  from the replica-count-based `Ready` condition.
- `GET /config` drives a `Configured` condition and `PUT /config` converges the
  live compatibility level so a post-creation `spec.compatibilitylevel` change
  (or out-of-band drift) reaches the running registry. The
  `SCHEMA_REGISTRY_SCHEMA_COMPATIBILITY_LEVEL` env var remains the startup
  default. Successful checks are re-run periodically (~5m, jittered) so drift
  is repaired without a Kubernetes event.
- When a check fails, `Serving`/`Configured` is set to `False` and `Ready` is
  set to `False/ServingNotReady` or `False/ConfiguredNotReady`; reconciliation
  requeues about every minute until it recovers.
- REST mutual TLS (`clientauth: true`), unverifiable serving certificates, and
  BASIC/RBAC endpoints that return 401/403 are reported as explicit `Unknown`
  conditions (`ServingCheckUnsupported`/`ConfiguredCheckUnsupported` or
  `*Unauthenticated`) and do not gate `Ready`, so a healthy authenticated
  registry is not marked unready by an unsupported unauthenticated client.
  Configure REST credentials through your registry or disable the client check.

The check is best-effort: an unreachable registry records the failure status
and never returns a reconcile error. Set `restChecks.enabled=false` (or remove
the CLI flag) to disable REST checks. The kubelet probes remain TCP/HTTP and
their limitation above still applies.

**Metrics TLS.** The metrics server defaults to an in-memory self-signed
certificate. This is an accepted trade-off because `--metrics-secure=true`
(default) also enforces authn/authz via the API server. Set
`--metrics-cert-dir` (plus `--metrics-cert-name`/`--metrics-key-name`) to
serve a CA-issued certificate instead; the chart does not mount one by
default.

## 7. End-to-end tests

The operator has end-to-end tests that run in GitHub Actions on kind clusters
as part of the `test-release.yaml` workflow. They run when a pull request is
opened or updated and when a branch is merged/pushed to `main`. Each
`securityprotocol` (`SSL`, `SASL_SSL`, `PLAINTEXT`, `SASL_PLAINTEXT`) runs in
its own kind cluster with a scaled-down
Kafka (1 KRaft controller + 1 broker, replication factor 1) and only the
listener it needs. Inside each job the Schema Registry is tested first with
`clientauth: false` and then with `clientauth: true` (mutual TLS on the REST
API), plus the `clientauth`-without-`securehttp` validation path.

The verification is a REST round-trip (list subjects, register a JSON schema,
fetch it back, check the compatibility level). Because schemas are persisted
to the `registry-schemas` Kafka topic, a successful round-trip proves the
Kafka connection works with the scenario's security protocol.

In addition to the four protocol matrix jobs and the namespace-scoped install,
dedicated jobs cover: a cert-manager `spec.certificate` install (issuer gate,
issuance and renewal rollout); compatibility against a second Strimzi version;
installing the CR and operator before the Kafka cluster exists (asserting
`DependencyNotReady` and later convergence); and a namespace-wide default-deny
NetworkPolicy with a non-kube-dns cluster DNS backend. The SASL_SSL matrix job
also exercises an insufficient-ACL KafkaUser (asserting `Serving=False` and
recovery after repairing the ACLs). Phase 5 coverage adds upgrade preservation
with legacy no-op finalizer removal and unchanged Deployment/TLS Secret,
multi-ordinal continuous-traffic rollouts for image changes, cluster CA
rotation and SCRAM credential rotation, plus per-ordinal cert-manager
certificate renewal under continuous reads.

To run a single scenario locally against an existing kind cluster:

```bash
# 1. Create a kind cluster and deploy the scenario infrastructure
#    (Strimzi operator, Kafka with the scenario listener, topic, KafkaUser)
kind create cluster --name e2e --config test/e2e/kind-config.yaml
./test/e2e/scripts/setup-cluster.sh ssl   # or sasl-ssl, plaintext, sasl-plaintext

# 2. Build the operator image, load it into kind and install the helm chart
docker build -t ssr-operator:e2e .
kind load docker-image ssr-operator:e2e --name e2e
helm install --wait --timeout 10m --namespace kafka --create-namespace \
  ssr-operator ./helm-chart/ssr-operator \
  --set image.repository=ssr-operator --set image.tag=e2e \
  --set image.pullPolicy=IfNotPresent

# 3. Run the tests (E2E_SECURITY_PROTOCOL: SSL, SASL_SSL, PLAINTEXT, SASL_PLAINTEXT)
E2E_SECURITY_PROTOCOL=SSL E2E_LISTENER=tls make e2e
```

## 8. Example

You can find example of using the schema registry in my repo - `https://github.com/Randsw/strimzi-kafka-cluster`

## 9. Special thanks

I want to thank all the people who worked on  [lsst-sqre/strimzi-registry-operator](https://github.com/lsst-sqre/strimzi-registry-operator)
You create a great instrument!

## 10. Conclusion

There are many Schema Registry functionalities that not implemented in this operator because i don't need them. If you need some of that functionality create an issue and i see what i can do
