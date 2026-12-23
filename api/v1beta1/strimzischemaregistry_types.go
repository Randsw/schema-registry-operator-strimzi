/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1beta1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// StrimziSchemaRegistry manages Confluent Schema Registry deployment
// alongside Strimzi Kafka clusters, handling TLS certificates and
// keystore/truststore generation automatically.

// StrimziSchemaRegistrySpec defines the desired state of StrimziSchemaRegistry
//
// CertificateIssuerRef references the cert-manager issuer that signs the REST
// API serving certificate.
type CertificateIssuerRef struct {
	// Name of the Issuer or ClusterIssuer.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Kind of issuerRef: Issuer (namespaced) or ClusterIssuer.
	// +kubebuilder:default="Issuer"
	// +kubebuilder:validation:Enum=Issuer;ClusterIssuer
	Kind string `json:"kind,omitempty"`
}

// CertificateConfig asks the operator to manage a cert-manager Certificate for
// the Schema Registry REST API. The issued secret is converted to JKS by the
// existing PEM pipeline and pods roll on renewal.
type CertificateConfig struct {
	// IssuerRef selects the cert-manager issuer.
	IssuerRef CertificateIssuerRef `json:"issuerRef"`

	// Duration is the requested certificate lifetime (Go duration string,
	// e.g. "2160h"). cert-manager defaults apply when unset.
	// +optional
	Duration *metav1.Duration `json:"duration,omitempty"`

	// RenewBefore is how long before expiry cert-manager renews the
	// certificate (Go duration string, e.g. "720h").
	// +optional
	RenewBefore *metav1.Duration `json:"renewBefore,omitempty"`

	// DNSNames adds extra SANs to the operator's defaults (<name>,
	// <name>.<namespace>, <name>.<namespace>.svc and the cluster-local FQDN).
	// +optional
	// +kubebuilder:validation:MaxItems=32
	DNSNames []string `json:"dnsNames,omitempty"`
}

// Cross-field invariants are enforced at admission time by the CEL validation
// rules below, so invalid combinations are rejected by the API server when
// the resource is applied. The controller re-checks the same invariants as
// defense-in-depth (e.g. for CRDs served without these rules).
// +kubebuilder:validation:XValidation:rule="!has(self.clientauth) || !self.clientauth || self.securehttp",message="spec.clientauth requires spec.securehttp: client authentication (mTLS) is only supported over HTTPS",fieldPath=".clientauth"
// +kubebuilder:validation:XValidation:rule="!(has(self.replicas) && self.replicas > 16 && self.securehttp)",message="spec.replicas must be at most 16 when spec.securehttp is true",fieldPath=".replicas"
// +kubebuilder:validation:XValidation:rule="!(has(self.replicas) && self.replicas > 1 && self.securehttp && has(self.tlssecretname) && self.tlssecretname.size() > 0)",message="spec.replicas > 1 with spec.securehttp requires per-replica certificates; spec.tlssecretname provides a single shared key pair",fieldPath=".tlssecretname"
// +kubebuilder:validation:XValidation:rule="!(has(self.certificate) && has(self.tlssecretname) && self.tlssecretname.size() > 0)",message="spec.certificate and spec.tlssecretname are mutually exclusive: choose operator-managed cert-manager issuance or a user-provided TLS secret",fieldPath=".certificate"
// +kubebuilder:validation:XValidation:rule="!has(self.certificate) || self.securehttp",message="spec.certificate requires spec.securehttp: cert-manager issues the REST API serving certificate",fieldPath=".certificate"
// +kubebuilder:validation:XValidation:rule="has(self.template.spec.containers) && self.template.spec.containers.size() > 0",message="spec.template.spec.containers must contain the Schema Registry container",fieldPath=".template.spec.containers"
// +kubebuilder:validation:XValidation:rule="has(self.template.spec.containers) && self.template.spec.containers.size() > 0 && size(self.template.spec.containers[0].image) > 0",message="spec.template.spec.containers[0].image is required",fieldPath=".template.spec.containers"
// +kubebuilder:validation:XValidation:rule="!has(self.template.spec.hostNetwork) || !self.template.spec.hostNetwork",message="spec.template.spec.hostNetwork is not allowed: the Schema Registry pod must not share the host network namespace",fieldPath=".template.spec.hostNetwork"
// +kubebuilder:validation:XValidation:rule="!has(self.template.spec.containers) || self.template.spec.containers.all(c, !has(c.securityContext) || !has(c.securityContext.privileged) || !c.securityContext.privileged)",message="spec.template.spec.containers must not set securityContext.privileged=true",fieldPath=".template.spec.containers"
// +kubebuilder:validation:XValidation:rule="!has(self.template.spec.initContainers) || self.template.spec.initContainers.all(c, !has(c.securityContext) || !has(c.securityContext.privileged) || !c.securityContext.privileged)",message="spec.template.spec.initContainers must not set securityContext.privileged=true",fieldPath=".template.spec.initContainers"
// +kubebuilder:validation:XValidation:rule="!has(self.template.spec.volumes) || self.template.spec.volumes.all(v, !has(v.hostPath))",message="spec.template.spec.volumes must not use hostPath volumes",fieldPath=".template.spec.volumes"
type StrimziSchemaRegistrySpec struct {
	// Listener name for Kafka cluster (defaults to "tls")
	// +kubebuilder:default="tls"
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,253}[a-zA-Z0-9])?$"
	Listener string `json:"listener,omitempty"`

	// SecurityProtocol defines the Kafka security protocol to use.
	// +kubebuilder:default="SSL"
	// Valid values: SSL, SASL_SSL, PLAINTEXT, SASL_PLAINTEXT.
	// SSL uses mTLS with certificates from the referenced KafkaUser secret.
	// SASL_SSL and SASL_PLAINTEXT use SCRAM-SHA-512, auto-detected from the
	// referenced KafkaUser secret. PLAINTEXT requires no KafkaUser secret.
	//
	// Except for PLAINTEXT, the KafkaUser is resolved by name: it must be
	// named exactly after this StrimziSchemaRegistry and live in the same
	// namespace. A missing user is reported as a dependency-not-ready
	// condition, not an authentication mismatch.
	// +kubebuilder:validation:Enum=SSL;SASL_SSL;PLAINTEXT;SASL_PLAINTEXT
	SecurityProtocol string `json:"securityprotocol,omitempty"`

	// CompatibilityLevel defines the schema compatibility level for Schema Registry.
	// Valid values: none, backward, backward_transitive, forward, forward_transitive, full, full_transitive.
	// +kubebuilder:default="forward"
	// +kubebuilder:validation:Enum=none;backward;backward_transitive;forward;forward_transitive;full;full_transitive
	CompatibilityLevel string `json:"compatibilitylevel,omitempty"`

	SecureHTTP bool `json:"securehttp"`

	// ClientAuth enables mutual TLS (mTLS) on the Schema Registry REST API.
	// When enabled, clients must present a certificate signed by the Kafka
	// cluster CA. Only valid when SecureHTTP is true.
	// +optional
	// +kubebuilder:default=false
	ClientAuth bool `json:"clientauth,omitempty"`

	// TLSSecretName is the name of the Kubernetes secret containing the TLS
	// certificate and private key for the Schema Registry REST API. Must be a
	// valid Kubernetes resource name (DNS subdomain) or empty, and the secret
	// must live in the same namespace as this CR.
	//
	// When set (together with securehttp=true), the secret must match one of
	// the accepted shapes (see the README for the full contract):
	//
	//   - a pre-built keystore (JKS by default, or PKCS12 when keystoretype is
	//     PKCS12) plus both passwords:
	//     JKS:  tls-keystore.jks, keystore_password, key_password
	//     PKCS12: tls-keystore.p12, keystore_password, key_password
	//   - a standard kubernetes.io/tls secret (tls.crt + tls.key PEM, ca.crt
	//     optional): the operator converts it to a JKS keystore and mounts the
	//     derived <registry-name>-<tlssecretname>-jks secret instead.
	//
	// The operator validates the secret before rendering the Deployment: an
	// invalid secret sets Ready=False with reason InvalidTLSSecret (plus a
	// Warning event) and reconciliation is skipped until the secret is fixed.
	// Rotating the secret (any change that bumps its resourceVersion)
	// automatically rolls the Schema Registry pods so the JVM reloads the
	// keystore.
	//
	// When empty, the operator creates and renews a managed <name>-tls secret
	// signed by the Kafka cluster CA instead.
	// +kubebuilder:default=""
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"
	// +optional
	TLSSecretName string `json:"tlssecretname,omitempty"`

	// Certificate asks the operator to manage a cert-manager Certificate for
	// the REST API instead of the Strimzi-CA-signed <name>-tls secret or a
	// user-provided TLS secret. The certificate is named after the CR, its
	// secret is <name>-cm-tls, and the standard PEM ingestion pipeline
	// converts it to a JKS keystore and rolls pods on renewal.
	//
	// Mutually exclusive with spec.tlssecretname; requires securehttp=true.
	// cert-manager must be installed. If the Certificate is not Ready the CR
	// reports Ready=False/CertificateNotReady; if the cert-manager CRD is
	// absent it reports Ready=False/CertManagerUnavailable.
	// +optional
	Certificate *CertificateConfig `json:"certificate,omitempty"`

	// KeystoreType selects the keystore format of the user-provided TLS secret	// (spec.tlssecretname). Valid values: JKS (the default, including when
	// unset) and PKCS12. With PKCS12 the secret must carry the keystore under
	// the tls-keystore.p12 key; with JKS under tls-keystore.jks. The field has
	// no effect for standard kubernetes.io/tls (PEM) secrets, which are always
	// converted to JKS, and no effect when tlssecretname is empty (the
	// operator-managed secret is always JKS).
	// +optional
	// +kubebuilder:default="JKS"
	// +kubebuilder:validation:Enum=JKS;PKCS12
	KeystoreType string `json:"keystoretype,omitempty"`

	// HeapOpts sets the JVM heap options for Schema Registry (defaults to "-Xms512M -Xmx512M").
	// Accepted forms (CRD-validated): "-Xms<size>", "-Xmx<size>", or both in
	// the common "-Xms<size> -Xmx<size>" order, where <size> is plain digits
	// followed by a k/K, m/M or g/G unit; the two options may be separated by
	// one or more spaces. Examples: "-Xmx1g", "-Xms512m -Xmx2g".
	// +kubebuilder:validation:Pattern="^(-Xms[0-9]+[kKmMgG](\\s+-Xmx[0-9]+[kKmMgG])?|-Xmx[0-9]+[kKmMgG])?$"
	HeapOpts string `json:"heapopts,omitempty"`

	// KafkastoreTopic is the name of the Kafka topic Schema Registry uses to store
	// schemas. Defaults to "registry-schemas".
	//
	// Deleting the StrimziSchemaRegistry never deletes this topic or the
	// schemas stored in it. The topic is data, not an owned workload: the
	// operator never creates or deletes it, and recreating the CR with the
	// same kafkastoretopic resurrects the retained schemas. To wipe registry
	// state deliberately, delete the CR and then delete or reconfigure the
	// topic (for example via its KafkaTopic CR).
	// +kubebuilder:default="registry-schemas"
	KafkastoreTopic string `json:"kafkastoretopic,omitempty"`

	// KafkastoreTopicReplicationFactor is the replication factor for the Kafka
	// topic used by Schema Registry. When set it must not exceed the number of
	// Kafka brokers in the selected cluster. When unset, the operator defaults
	// to the broker count on one- and two-broker clusters (where Confluent's
	// built-in default of 3 cannot be satisfied) and otherwise preserves the
	// built-in default (3).
	// +optional
	// +kubebuilder:validation:Minimum=1
	KafkastoreTopicReplicationFactor *int32 `json:"kafkastoretopicreplicationfactor,omitempty"`

	// SchemaRegistryGroupID is the Kafka consumer group id Schema Registry uses.
	// Defaults to "schema-registry".
	// +kubebuilder:default="schema-registry"
	SchemaRegistryGroupID string `json:"schemaregistrygroupid,omitempty"`

	// MasterEligibility determines whether this Schema Registry instance is
	// eligible to be elected master. Defaults to true.
	// +optional
	// +kubebuilder:default=true
	MasterEligibility *bool `json:"mastereligibility,omitempty"`

	// Replicas is the desired number of Schema Registry replicas. Every
	// replica runs the same configuration rendered from this CR; master
	// election among the replicas is performed by Schema Registry itself
	// (instances whose master.eligibility is true compete, and
	// spec.mastereligibility applies to every replica of this CR). The
	// advertised host.name is resolved per pod through the downward API
	// (status.podIP), so each replica advertises a unique address.
	//
	// With securehttp=true and replicas > 1 the operator renders the
	// per-ordinal topology: one single-replica Deployment, headless Service and
	// per-replica TLS Secret per ordinal, with host.name set to the stable
	// <name>-<i>.<namespace>.svc identity. The maximum is 16 replicas in that
	// mode; plain HTTP replicas stay unbounded.
	//
	// When unset, the operator starts with one replica but does not pin the
	// count: manual scaling (kubectl scale, HPA) is preserved. Setting this
	// field makes the CR the source of truth and the operator enforces it.
	// +optional
	// +kubebuilder:validation:Minimum=1
	Replicas *int32 `json:"replicas,omitempty"`

	// Configuration holds arbitrary Confluent Schema Registry properties in
	// dotted form (e.g. "kafkastore.timeout.ms"). Each key is converted to a
	// SCHEMA_REGISTRY_* environment variable. Operator-managed settings cannot
	// be overridden here; see the README for the reserved-key list.
	// +optional
	Configuration map[string]string `json:"configuration,omitempty"`

	// Service configures the Kubernetes Service created for Schema Registry.
	// Annotations and labels are passed through to the managed Service so users
	// can expose custom metadata (e.g. Prometheus scraping annotations).
	// +optional
	Service *Service `json:"service,omitempty"`

	// NetworkPolicy configures the NetworkPolicy created for Schema Registry pods.
	// +optional
	NetworkPolicy *NetworkPolicy `json:"networkpolicy,omitempty"`

	Template corev1.PodTemplateSpec `json:"template"`
}

// Service configures the Kubernetes Service created for Schema Registry.
//
// A node port can only be pinned on Service types that expose one; the
// Kubernetes API server rejects nodePort on a ClusterIP Service.
// +kubebuilder:validation:XValidation:rule="!has(self.nodeport) || self.type != 'ClusterIP'",message="spec.service.nodeport requires spec.service.type to be NodePort or LoadBalancer: a ClusterIP Service has no node port",fieldPath=".nodeport"
type Service struct {
	// Type is the Kubernetes Service type. Defaults to ClusterIP.
	// +optional
	// +kubebuilder:default="ClusterIP"
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer
	Type string `json:"type,omitempty"`

	// Port overrides the Service port. Defaults to 80 for plain HTTP and 443
	// for TLS REST endpoints.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port *int32 `json:"port,omitempty"`

	// NodePort pins the node port when Type is NodePort or LoadBalancer. When
	// unset, Kubernetes allocates one automatically.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	NodePort *int32 `json:"nodeport,omitempty"`

	// Annotations are added to the managed Service's metadata.annotations.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// Labels are added to the managed Service's metadata.labels.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// NetworkPolicy configures the NetworkPolicy created for Schema Registry pods.
type NetworkPolicy struct {
	// Enabled toggles creation of the NetworkPolicy for Schema Registry pods.
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`

	// AllowCrossNamespaceIngress, when true, allows ingress to the Schema
	// Registry from all namespaces instead of only the namespace of the
	// StrimziSchemaRegistry resource.
	// +optional
	// +kubebuilder:default=false
	AllowCrossNamespaceIngress bool `json:"allowcrossnamespaceingress,omitempty"`

	// OperatorNamespace, when set, allows ingress from pods in this specific
	// namespace in addition to the Schema Registry's own namespace. This is the
	// narrow option for REST readiness checks when the operator runs outside
	// the workload namespace, instead of allowing every namespace.
	// +optional
	OperatorNamespace string `json:"operatornamespace,omitempty"`
}

// OrdinalReplicaStatus reports the observed state of one ordinal Deployment
// in the multi-replica HTTPS topology. It is omitted in single-Deployment mode.
type OrdinalReplicaStatus struct {
	// Index is the ordinal replica index (0..replicas-1).
	Index int32 `json:"index"`

	// Deployment is the name of the ordinal Deployment (<name>-<index>).
	Deployment string `json:"deployment"`

	// ReadyReplicas is the number of ready replicas reported by the Deployment.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// DesiredReplicas is the desired replica count of the Deployment (1).
	// +optional
	DesiredReplicas int32 `json:"desiredReplicas,omitempty"`

	// Ready reports whether this ordinal Deployment is ready on its current
	// generation.
	// +optional
	Ready bool `json:"ready,omitempty"`

	// TLSSecret is the REST API TLS Secret mounted by this ordinal replica.
	// +optional
	TLSSecret string `json:"tlsSecret,omitempty"`
}

// StrimziSchemaRegistryStatus defines the observed state of StrimziSchemaRegistry
type StrimziSchemaRegistryStatus struct {
	//Conditions represent the observation of Schema Registry's current state
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ObservedGeneration is the latest metadata.generation observed by the
	// operator for this StrimziSchemaRegistry.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Replicas is the desired number of Schema Registry replicas.
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of ready Schema Registry replicas reported
	// by the managed Deployment(s).
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// OrdinalReplicas surfaces per-replica readiness for the multi-replica
	// HTTPS ordinal topology. It is omitted for single-Deployment mode.
	// +optional
	OrdinalReplicas []OrdinalReplicaStatus `json:"ordinalReplicas,omitempty"`

	// DeploymentStrategy is the rollout strategy observed on the managed
	// Deployment (for example RollingUpdate or Recreate).
	// +optional
	DeploymentStrategy string `json:"deploymentStrategy,omitempty"`

	// DeploymentPaused reports whether the managed Deployment is manually
	// paused. A paused Deployment surfaces Ready=False/DeploymentPaused.
	// +optional
	DeploymentPaused bool `json:"deploymentPaused,omitempty"`

	// RevisionHistoryLimit is the observed Deployment revisionHistoryLimit.
	// +optional
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`

	// MinReadySeconds is the observed Deployment minReadySeconds.
	// +optional
	MinReadySeconds int32 `json:"minReadySeconds,omitempty"`

	// Status of the Schema Registry deployment. One of Ok (the Deployment is
	// ready), NotReady (starting or not converged), InvalidSpec (the spec
	// combination is invalid, e.g. clientauth without securehttp),
	// InvalidTLSSecret (the user-provided TLS secret is missing or invalid),
	// InvalidStorageTopic (the KafkaTopic storing schemas has an unsupported
	// configuration; fix the topic, the KafkaTopic watch re-triggers
	// reconciliation) or ReconcileError (the last reconciliation failed; see
	// the Ready condition message for the cause).
	// +kubebuilder:validation:Enum=Ok;NotReady;InvalidSpec;InvalidTLSSecret;InvalidStorageTopic;ReconcileError
	Status string `json:"status"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Status",type="string",JSONPath=".status.status",description="The status of Schema Registry"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].status",description="The Ready condition status"
// +kubebuilder:printcolumn:name="Replicas",type="integer",JSONPath=".status.readyReplicas",description="Ready Schema Registry replicas"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp",description="Creation timestamp of the Schema Registry"
// StrimziSchemaRegistry is the Schema for the strimzischemaregistries API
type StrimziSchemaRegistry struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   StrimziSchemaRegistrySpec   `json:"spec,omitempty"`
	Status StrimziSchemaRegistryStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// StrimziSchemaRegistryList contains a list of StrimziSchemaRegistry
type StrimziSchemaRegistryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []StrimziSchemaRegistry `json:"items"`
}

func init() {
	SchemeBuilder.Register(addKnownTypes)
}
