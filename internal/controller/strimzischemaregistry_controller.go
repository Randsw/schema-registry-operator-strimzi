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

package controller

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/pavlo-v-chernykh/keystore-go/v4"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	monitoring "github.com/randsw/schema-registry-operator-strimzi/metrics"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	"golang.org/x/time/rate"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"software.sslmate.com/src/go-pkcs12"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

// StrimziSchemaRegistryReconciler reconciles a StrimziSchemaRegistry object
type StrimziSchemaRegistryReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder recorder.EventRecorder

	// SchemaRegistryClient enables live REST checks (the Serving condition and
	// live compatibility convergence). A nil value disables the feature, which
	// keeps the operator working without REST access and preserves the
	// pre-existing behavior for existing installs.
	SchemaRegistryClient SchemaRegistryClient

	// KafkaWatchMapper overrides the Kafka watch mapper installed by
	// SetupWithManager. A nil value selects the production
	// mapKafkaToRequests. It is a constructor argument of the watch
	// wiring so a test can drive the pipeline through a stub without reaching
	// into package internals.
	KafkaWatchMapper func(ctx context.Context, obj client.Object) []reconcile.Request

	// certManagerWatchRegistered reports whether SetupWithManager registered
	// the cert-manager Certificate watch. When it is absent (the CRD was not
	// served at operator start), a Certificate that is not Ready yet needs a
	// fallback requeue because no watch event will wake reconciliation.
	certManagerWatchRegistered bool
}

// finalizer and legacyFinalizer are only ever removed, never added. The
// operator used to add a no-op finalizer, but owner references already
// garbage-collect the managed resources, so it provided no cleanup while
// coupling CR deletion to operator availability. The constants are
// retained so CRs created by older releases can be migrated and deleted
// cleanly during the upgrade window.
const finalizer = "strimziregistryoperator.randsw.code/finalizer"
const legacyFinalizer = "metrics.strimziregistryoperator.randsw.code/finalizer"
const keyPrefix = "strimziregistryoperator.randsw.code"
const CAVersionKey = keyPrefix + "/caSecretVersion"
const userVersionKey = keyPrefix + "/clientSecretVersion"
const saslUserVersionKey = keyPrefix + "/saslUserSecretVersion"
const tlsVersionKey = keyPrefix + "/tlsVersion"
const jksVersionKey = keyPrefix + "/jksVersion"

// Content-hash markers complement the resourceVersion markers above. They are
// what rotation and rollout decisions use when present, so a metadata-only
// Secret update (labels, annotations, managedFields) does not restart pods;
// the resourceVersion markers are still written on real data changes for
// backward compatibility and diagnostics.
const (
	caKeyVersionKey        = keyPrefix + "/caKeyVersion"
	caInputHashKey         = keyPrefix + "/caInputHash"
	userInputHashKey       = keyPrefix + "/userInputHash"
	saslUserInputHashKey   = keyPrefix + "/saslUserInputHash"
	jksContentHashKey      = keyPrefix + "/jksContentHash"
	tlsContentHashKey      = keyPrefix + "/tlsContentHash"
	saslUserContentHashKey = keyPrefix + "/saslUserContentHash"
)

// tlsCertRenewalThreshold is how close to expiry the operator-managed REST
// API TLS certificate must be before it is renewed. It is a variable so
// tests can force renewal with normally-signed certificates.
var tlsCertRenewalThreshold = 30 * 24 * time.Hour

// tlsCertRecheckInterval is the standing requeue interval the Reconcile loop
// uses while an operator-managed REST API TLS secret is in use: without it,
// certificate expiry would only ever be checked when a watch event happens to
// fire, and a certificate could expire silently on a quiet cluster. It is a
// variable so tests can pin the expected interval. The interval is jittered by
// ±tlsCertRecheckJitterFraction so CRs whose certificates were created together
// do not re-check (and renew) on the same tick.
var tlsCertRecheckInterval = 12 * time.Hour

// tlsCertRecheckJitterFraction is the maximum relative jitter applied to the
// standing TLS certificate recheck interval (10%).
const tlsCertRecheckJitterFraction = 0.1

// recheckJitterSource returns a random value in [0,1). It is a variable so
// tests can make the jitter deterministic (0.5 means no jitter).
var recheckJitterSource = rand.Float64 //nolint:gosec // jitter only; not security-sensitive

// certManagerFallbackRecheckInterval bounds how often certificate readiness
// and issued Secrets are rechecked when the Certificate watch could not be
// registered at startup (cert-manager installed after the operator).
const certManagerFallbackRecheckInterval = 5 * time.Minute

// jitteredRecheckInterval applies ±tlsCertRecheckJitterFraction to d so CRs
// whose certificates were created together do not all recheck (and renew) on
// the same reconcile tick, which would stampede the API server and the
// certificate-generation path.
func jitteredRecheckInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	factor := 1 + tlsCertRecheckJitterFraction*(2*recheckJitterSource()-1)
	return time.Duration(float64(d) * factor)
}

// strimziClusterLabel is the label key used by Strimzi to identify the Kafka cluster name.
const strimziClusterLabel = "strimzi.io/cluster"

// getStrimziClusterName extracts the strimzi.io/cluster label value from the instance.
// Returns an error if labels are nil or the required label is missing.
func getStrimziClusterName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) (string, error) {
	labels := instance.GetLabels()
	if labels == nil {
		return "", fmt.Errorf("StrimziSchemaRegistry %s/%s has no labels; required label %q is missing",
			instance.Namespace, instance.Name, strimziClusterLabel)
	}
	clusterName, ok := labels[strimziClusterLabel]
	if !ok || clusterName == "" {
		return "", fmt.Errorf("StrimziSchemaRegistry %s/%s is missing required label %q",
			instance.Namespace, instance.Name, strimziClusterLabel)
	}
	return clusterName, nil
}

// managedConfigKeyPattern is the character set Confluent property keys and
// their SCHEMA_REGISTRY_* env names can safely contain. Characters outside it
// produce invalid environment variable names.
var managedConfigKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// clusterLabelValidationError validates the strimzi.io/cluster label the CR
// must carry to identify its Kafka cluster. A missing label is permanent user
// configuration, reported as InvalidSpec instead of a retried reconcile error.
func clusterLabelValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if _, err := getStrimziClusterName(instance); err != nil {
		return err.Error()
	}
	return ""
}

// configurationValidationError validates spec.configuration keys before they
// are rendered: empty/invalid keys and keys that normalize to the same
// environment variable (for example foo.bar and foo-bar) are rejected instead
// of silently overwriting each other.
func configurationValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	seen := make(map[string]string, len(instance.Spec.Configuration))
	for _, key := range sortedConfigurationKeys(instance.Spec.Configuration) {
		if strings.TrimSpace(key) == "" {
			return "spec.configuration contains an empty key"
		}
		if !managedConfigKeyPattern.MatchString(key) {
			return fmt.Sprintf("spec.configuration key %q contains characters outside [A-Za-z0-9._-]; it would produce an invalid environment variable name", key)
		}
		envName := confluentPropertyToEnvName(key)
		if previous, ok := seen[envName]; ok {
			return fmt.Sprintf("spec.configuration keys %q and %q both normalize to environment variable %s; remove one of them", previous, key, envName)
		}
		seen[envName] = key
	}
	return ""
}

// nameValidationError enforces the resource-name contract: the CR name is used
// as the Service name, label value and resource prefix, so it must be a DNS
// label of at most 63 characters. Dotted or longer names cannot produce valid
// Services/labels.
func nameValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if errs := validation.IsDNS1123Label(instance.Name); len(errs) > 0 {
		return fmt.Sprintf("metadata.name %q is not a valid DNS label: %s; use a lowercase RFC 1123 label of at most 63 characters", instance.Name, strings.Join(errs, "; "))
	}
	return ""
}

// clientAuthValidationError returns a non-empty message describing why the
// ClientAuth spec is invalid, or an empty string when it is valid.
func clientAuthValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if instance.Spec.ClientAuth && !instance.Spec.SecureHTTP {
		return "spec.clientauth is only valid when spec.securehttp is true"
	}
	return ""
}

// certificateValidationError is the controller-side defense-in-depth check for
// the spec.certificate block: the CEL rules already reject the combinations at
// admission time, but CRDs served without those rules must not reach rendering.
func certificateValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if instance.Spec.Certificate == nil {
		return ""
	}
	if instance.Spec.TLSSecretName != "" {
		return "spec.certificate and spec.tlssecretname are mutually exclusive: choose operator-managed cert-manager issuance or a user-provided TLS secret"
	}
	if !instance.Spec.SecureHTTP {
		return "spec.certificate requires spec.securehttp: cert-manager issues the REST API serving certificate"
	}
	if len(derivedJKSSecretNameFor(instance, certManagerTLSSecretName(instance))) > 253 {
		return fmt.Sprintf("cert-manager secret %q would be converted into a derived JKS secret whose name exceeds the Kubernetes 253-character object-name limit; choose a shorter CR name",
			certManagerTLSSecretName(instance))
	}
	return ""
}

// maxHTTPSReplicas caps the per-ordinal HTTPS topology (one Deployment,
// headless Service and TLS Secret per ordinal) so object count and rollout
// time stay bounded. Plain HTTP keeps unbounded replicas.
const maxHTTPSReplicas int32 = 16

// httpsMultiReplicaValidationError returns a non-empty message describing why
// the secure HTTP replica configuration is invalid, or an empty string when it
// is valid. Multi-replica HTTPS uses the per-ordinal topology (per-replica
// certificates and stable ordinal DNS), so it is capped at maxHTTPSReplicas
// and cannot use a single shared spec.tlssecretname key pair.
func httpsMultiReplicaValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if !instance.Spec.SecureHTTP {
		return ""
	}
	replicas := effectiveReplicas(instance)
	if replicas > maxHTTPSReplicas {
		return fmt.Sprintf("spec.replicas %d with spec.securehttp exceeds the maximum supported value of %d; reduce the replica count", replicas, maxHTTPSReplicas)
	}
	if replicas > 1 && instance.Spec.TLSSecretName != "" {
		return "spec.replicas > 1 with spec.securehttp requires per-replica certificates and cannot use the single shared certificate in spec.tlssecretname; remove spec.tlssecretname (use operator-managed or cert-manager per-ordinal certificates) or set replicas to 1"
	}
	return ""
}

// serviceValidationError returns a non-empty message describing why the
// spec.service configuration is invalid, or an empty string when it is valid.
// A node port can only be set on Service types that expose one (NodePort,
// LoadBalancer); on the default ClusterIP the API server rejects the field
// with "nodePort: Forbidden", which would deadlock reconciliation in a
// ReconcileError loop. Controller-side defense-in-depth — the CRD CEL rule
// rejects the combination at admission time.
func serviceValidationError(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if instance.Spec.Service == nil || instance.Spec.Service.NodePort == nil {
		return ""
	}
	switch instance.Spec.Service.Type {
	case "", "ClusterIP":
		return "spec.service.nodeport is only valid when spec.service.type is NodePort or LoadBalancer, not ClusterIP"
	}
	return ""
}

// userTLSSecretValidationError returns a non-empty message describing why the
// user-provided REST API TLS secret (spec.tlssecretname) cannot be used, or an
// empty string when it is valid. A nil secret means the secret does not exist.
// The secret must carry a keystore plus both passwords with non-empty values;
// the Schema Registry container references these exact keys. The required
// keystore key follows the keystore type: tls-keystore.jks for JKS (the
// default) and tls-keystore.p12 for PKCS12.
//
// The keystore material is decoded here, not just checked for presence:
// pre-built material that cannot be opened with the supplied passwords would
// otherwise surface only as a container crash loop with no status signal. A
// failure is routed to Ready=False/InvalidTLSSecret (with a Warning event) by
// the Reconcile caller, exactly like a broken PEM secret.
func userTLSSecretValidationError(secretName string, secret *v1.Secret, keystoreType string) string {
	if secret == nil {
		return fmt.Sprintf("user-provided TLS secret %q not found", secretName)
	}
	keystoreKey := "tls-keystore.jks"
	if keystoreType == keystoreTypePKCS12 {
		keystoreKey = "tls-keystore.p12"
	}
	var missing []string
	for _, key := range []string{keystoreKey, "keystore_password", "key_password"} {
		if len(secret.Data[key]) == 0 {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("user-provided TLS secret %q is missing required key(s) or has empty values: %s",
			secretName, strings.Join(missing, ", "))
	}
	return preBuiltKeystoreMaterialError(secretName, secret, keystoreType)
}

// preBuiltKeystoreMaterialError returns a non-empty message when a pre-built
// keystore cannot be decoded with the passwords carried in the same secret.
// JKS: the store integrity is verified with keystore_password and every
// private key entry must decrypt with key_password (the container would fail
// on either mismatch); at least one private key entry is required because the
// REST API is a TLS server. PKCS12: the single store password decrypts the
// key, so it is validated with keystore_password.
func preBuiltKeystoreMaterialError(secretName string, secret *v1.Secret, keystoreType string) string {
	storePassword := secret.Data["keystore_password"]
	if keystoreType == keystoreTypePKCS12 {
		key, _, _, err := pkcs12.DecodeChain(secret.Data["tls-keystore.p12"], string(storePassword))
		if err != nil {
			return fmt.Sprintf("user-provided TLS secret %q has an unparseable tls-keystore.p12 (wrong keystore_password or corrupt PKCS12): %v",
				secretName, err)
		}
		if key == nil {
			return fmt.Sprintf("user-provided TLS secret %q has no private key in tls-keystore.p12", secretName)
		}
		return ""
	}

	store := keystore.New(keystore.WithOrderedAliases())
	if err := store.Load(bytes.NewReader(secret.Data["tls-keystore.jks"]), storePassword); err != nil {
		return fmt.Sprintf("user-provided TLS secret %q has an unparseable tls-keystore.jks (wrong keystore_password or corrupt JKS): %v",
			secretName, err)
	}
	privateKeys := 0
	for _, alias := range store.Aliases() {
		if !store.IsPrivateKeyEntry(alias) {
			continue
		}
		privateKeys++
		if _, err := store.GetPrivateKeyEntry(alias, secret.Data["key_password"]); err != nil {
			return fmt.Sprintf("user-provided TLS secret %q: the private key entry in tls-keystore.jks cannot be decrypted with key_password: %v",
				secretName, err)
		}
	}
	if privateKeys == 0 {
		return fmt.Sprintf("user-provided TLS secret %q has no private key entry in tls-keystore.jks", secretName)
	}
	return ""
}

// The operator never creates, patches or deletes StrimziSchemaRegistry CRs: it
// only reads them, removes legacy finalizers via Update, and writes status.
// grant exactly those verbs so a compromised operator pod cannot delete or
// mutate every CR in the cluster.
// +kubebuilder:rbac:groups=strimziregistryoperator.randsw.code,resources=strimzischemaregistries,verbs=get;list;watch;update
// +kubebuilder:rbac:groups=strimziregistryoperator.randsw.code,resources=strimzischemaregistries/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=strimziregistryoperator.randsw.code,resources=strimzischemaregistries/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=core,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=kafka.strimzi.io,resources=kafkas,verbs=get;list;watch
// +kubebuilder:rbac:groups=kafka.strimzi.io,resources=kafkausers,verbs=get;list;watch
// +kubebuilder:rbac:groups=kafka.strimzi.io,resources=kafkatopics,verbs=get;list;watch
// +kubebuilder:rbac:groups=kafka.strimzi.io,resources=kafkanodepools,verbs=get;list;watch
// +kubebuilder:rbac:groups=cert-manager.io,resources=certificates,verbs=get;list;watch;create;update;delete

// validatedSpec carries the inputs produced by validateSpec for the workload
// convergence stage: the (possibly cert-manager-synthesized) CR copy, the
// effective instance with the resolved replication factor, and the Kafka
// cluster name.
type validatedSpec struct {
	instance                 *strimziregistryoperatorv1beta1.StrimziSchemaRegistry
	effective                *strimziregistryoperatorv1beta1.StrimziSchemaRegistry
	strimziClusterName       string
	certManagerFallbackCheck time.Duration
}

// validateSpec runs every spec, certificate, secret, cluster-label, storage
// topic and replication-factor validation before any workload resource is
// rendered. Invalid or terminal states write their status and events, run
// credential convergence so rotations are never frozen, and return done=true
// with the resulting Reconcile result. On success it returns the effective CR
// for workload rendering.
// httpsManualScalingValidationMessage reports an actionable configuration
// error when secure HTTP with an unset spec.replicas has been manually scaled
// above one replica (kubectl scale or HPA). Without spec.replicas the CR
// stays on the single-replica topology, which cannot provide valid per-pod
// HTTPS identities for multiple replicas.
func (r *StrimziSchemaRegistryReconciler) httpsManualScalingValidationMessage(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
) (string, error) {
	if !instance.Spec.SecureHTTP || instance.Spec.Replicas != nil {
		return "", nil
	}
	dep := &apps.Deployment{}
	err := r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, dep)
	if errors.IsNotFound(err) || meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	replicas := int32(1)
	if dep.Spec.Replicas != nil {
		replicas = *dep.Spec.Replicas
	}
	if replicas <= 1 {
		return "", nil
	}
	return fmt.Sprintf("spec.securehttp=true with spec.replicas unset does not support manual scaling/HPA above one replica: Deployment %s/%s has replicas=%d; set spec.replicas to the desired ordinal count (2-%d) so per-ordinal HTTPS certificates and headless Services are created",
		instance.Namespace, dep.Name, replicas, maxHTTPSReplicas), nil
}

func (r *StrimziSchemaRegistryReconciler) validateSpec(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
) (*validatedSpec, ctrl.Result, bool, error) {
	var err error
	var certManagerFallbackCheck time.Duration
	// Validate the CR name and arbitrary configuration before any resource is
	// rendered.
	for _, validation := range []struct {
		reason  string
		message string
	}{
		{reason: "InvalidName", message: nameValidationError(instance)},
		{reason: "InvalidClusterLabel", message: clusterLabelValidationError(instance)},
		{reason: "InvalidConfiguration", message: configurationValidationError(instance)},
		{reason: "InvalidCertificateConfiguration", message: certificateValidationError(instance)},
	} {
		if validation.message == "" {
			continue
		}
		logger.Info("Invalid StrimziSchemaRegistry spec; skipping reconciliation", "Reason", validation.reason)
		if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			validation.reason, validation.message, "Validate"); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
		return nil, result, true, err
	}

	// Validate that ClientAuth is only enabled when SecureHTTP is enabled.
	if msg := clientAuthValidationError(instance); msg != "" {
		logger.Info("Invalid ClientAuth configuration; skipping reconciliation")
		if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			"ClientAuthRequiresSecureHTTP",
			"spec.clientauth is set but spec.securehttp is false; mutual TLS on the REST API will not be enabled",
			"Validate",
			warningEvent{
				reason:  "ReconciliationSkipped",
				action:  "Validate",
				message: "reconciliation is skipped until the invalid spec.clientauth/spec.securehttp combination is fixed; an existing Deployment (if any) keeps running with its current configuration and is no longer reconciled",
			}); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
		return nil, result, true, err
	}

	// Validate that multiple replicas are not combined with an
	// operator-generated REST API TLS certificate: inter-instance HTTPS
	// forwarding between replicas fails TLS verification (the generated
	// certificate covers DNS names only, not the per-pod addresses).
	if msg := httpsMultiReplicaValidationError(instance); msg != "" {
		reason := "ReplicasRequirePerReplicaTLS"
		if effectiveReplicas(instance) > maxHTTPSReplicas {
			reason = "ReplicasLimitExceeded"
		}
		logger.Info("Invalid multi-replica HTTPS configuration; skipping reconciliation", "Reason", reason)
		if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			reason, msg, "Validate",
			warningEvent{
				reason:  "ReconciliationSkipped",
				action:  "Validate",
				message: "reconciliation is skipped until the invalid spec.replicas/spec.securehttp/spec.tlssecretname combination is fixed; an existing Deployment (if any) keeps running with its current configuration and is no longer reconciled",
			}); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
		return nil, result, true, err
	}

	// HTTPS manual scaling contract: when spec.replicas is unset the live
	// Deployment replica count is preserved (manual scale/HPA), but the
	// single-replica HTTPS topology advertises only shared Service DNS names
	// and cannot safely forward between pods above one replica. Surface an
	// actionable terminal status/event instead of silently rendering a broken
	// multi-replica HTTPS Deployment.
	if msg, err := r.httpsManualScalingValidationMessage(ctx, instance); err != nil {
		result, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, result, true, err
	} else if msg != "" {
		logger.Info("Unsupported HTTPS manual scaling; skipping reconciliation", "Reason", "HTTPSManualScalingUnsupported")
		if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			"HTTPSManualScalingUnsupported", msg, "Validate",
			warningEvent{
				reason:  "ReconciliationSkipped",
				action:  "Validate",
				message: "reconciliation is skipped until spec.replicas is set (or the Deployment is scaled back to one replica); an existing Deployment keeps running with its current configuration",
			}); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		return nil, ctrl.Result{}, true, nil
	}

	// Validate that spec.service.nodeport is not combined with a ClusterIP
	// service: the API server rejects nodePort on a ClusterIP Service
	// ("nodePort: Forbidden"), which would deadlock reconciliation in a
	// ReconcileError loop. Skip reconciliation entirely, mirroring the other
	// invalid-spec handling, so an existing Deployment keeps serving.
	if msg := serviceValidationError(instance); msg != "" {
		logger.Info("Invalid Service nodePort configuration; skipping reconciliation")
		if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			"NodePortRequiresNonClusterIP", msg, "Validate",
			warningEvent{
				reason:  "ReconciliationSkipped",
				action:  "Validate",
				message: "reconciliation is skipped until the invalid spec.service.nodeport/spec.service.type combination is fixed; an existing Deployment (if any) keeps running with its current configuration and is no longer reconciled",
			}); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
		return nil, result, true, err
	}

	// cert-manager integration: reconcile the operator-managed Certificate and
	// gate the Deployment on its Ready condition, then synthesize the issued
	// secret as the effective spec.tlssecretname so the existing PEM→JKS
	// pipeline, validation and rotation code paths apply unchanged.
	if instance.Spec.Certificate != nil {
		ready, certErr := r.reconcileCertificates(ctx, instance, logger)
		if certErr != nil {
			if isCertManagerUnavailable(certErr) {
				logger.Info("cert-manager is not available; skipping reconciliation", "Reason", certErr)
				r.setCertificateGatingStatus(ctx, instance, origStatus, logger, false,
					"CertManagerUnavailable", certErr.Error())
				return nil, ctrl.Result{RequeueAfter: 5 * time.Minute}, true, nil
			}
			logger.Error(certErr, "Failed to reconcile the cert-manager Certificate")
			result, err := r.reconcileFailure(ctx, instance, origStatus, logger, certErr)
			return nil, result, true, err
		}
		if !ready {
			r.setCertificateGatingStatus(ctx, instance, origStatus, logger, false,
				"CertificateNotReady", fmt.Sprintf("cert-manager Certificate %s/%s is not Ready yet; waiting for issuance", instance.Namespace, certManagerCertificateName(instance)))
			// The Certificate watch re-triggers reconciliation when issuance
			// completes. Without that watch (cert-manager CRD absent at operator
			// start) schedule a bounded fallback recheck so the instance does not
			// stall until an unrelated event arrives.
			if !r.certManagerWatchRegistered {
				return nil, ctrl.Result{RequeueAfter: jitteredRecheckInterval(time.Minute)}, true, nil
			}
			return nil, ctrl.Result{}, true, nil
		}
		r.setCertificateGatingStatus(ctx, instance, origStatus, logger, true,
			"Ready", "cert-manager Certificate is Ready")
		certManagerFallbackCheck = 0
		if !r.certManagerWatchRegistered {
			// Without the Certificate watch (cert-manager CRD absent at operator
			// start), keep a low-frequency fallback recheck even after readiness
			// so Secret issuance/renewal/deletion still converges without restart.
			certManagerFallbackCheck = jitteredRecheckInterval(certManagerFallbackRecheckInterval)
		}
		// In single-Deployment mode use the issued secret through the existing
		// user-TLS machinery. The ordinal HTTPS topology handles its per-ordinal
		// Certificate secrets in convergeOrdinalWorkload instead.
		if !isOrdinalHTTPS(instance) {
			instance = instance.DeepCopy()
			instance.Spec.TLSSecretName = certManagerTLSSecretName(instance)
		}
	}

	// Validate the user-provided REST API TLS secret before building or
	// updating the Deployment. A missing secret or missing/empty required keys
	// would render a Deployment whose pods can never start (stuck in
	// CreateContainerConfigError or a Schema Registry crash loop) with no
	// operator-visible signal. Surface the failure on the CR status and via a
	// Warning event, and skip reconciliation until the secret is fixed: the
	// Secret watch re-triggers reconciliation when the user updates it.
	if instance.Spec.SecureHTTP && instance.Spec.TLSSecretName != "" {
		userTLSSecret := &v1.Secret{}
		err = r.Get(ctx, types.NamespacedName{Name: instance.Spec.TLSSecretName, Namespace: instance.Namespace}, userTLSSecret)
		if err != nil && !errors.IsNotFound(err) {
			logger.Error(err, "Failed to get user-provided TLS secret", "Secret.Name", instance.Spec.TLSSecretName)
			result, failureErr := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, result, true, failureErr
		}
		var userTLSSecretObj *v1.Secret
		if err == nil {
			userTLSSecretObj = userTLSSecret
		}
		if msg := validateUserTLSSecret(instance, userTLSSecretObj); msg != "" {
			logger.Info("Invalid user-provided TLS secret; skipping reconciliation", "Secret.Name", instance.Spec.TLSSecretName, "Reason", msg)
			if err := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidTLSSecret",
				"InvalidTLSSecret", msg, "Validate"); err != nil {
				return nil, ctrl.Result{}, true, err
			}
			// The Secret watch re-enqueues reconciliation when the user fixes
			// the secret, so no self-requeue is needed. The former fixed 60s
			// requeue hammered the API server for permanently broken secrets.
			// Credential rotation still runs so an invalid secret does
			// not freeze CA rebuilds or REST TLS renewal.
			result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
			return nil, result, true, err
		}
		if isPEMTLSSecret(userTLSSecretObj) && r.Recorder != nil {
			servingNames := []string{
				instance.Name,
				instance.Name + "." + instance.Namespace,
				instance.Name + "." + instance.Namespace + ".svc",
			}
			for _, warning := range certprocessor.PEMCertificateWarnings(string(userTLSSecretObj.Data["tls.crt"]), servingNames...) {
				r.Recorder.Eventf(instance, nil, v1.EventTypeWarning, "TLSSecretWarning", "Validate", "%s", warning)
			}
		}
	}

	// Get the strimzi cluster name from the CR labels
	strimziClusterName, err := getStrimziClusterName(instance)
	if err != nil {
		logger.Error(err, "Failed to get strimzi cluster name from labels")
		result, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, result, true, err
	}

	// Validate the storage topic when Strimzi manages it through a KafkaTopic
	// CR, before a wrong topic shape can lose schema history. A wrong
	// topic configuration is terminal user error, not a transient failure:
	// record Ready=False/InvalidStorageTopic, emit one Warning event and do
	// not requeue. The KafkaTopic watch re-triggers reconciliation when
	// the topic is repaired.
	if err = r.validateManagedStorageTopic(ctx, instance, strimziClusterName); err != nil {
		if isStorageTopicConfigError(err) {
			logger.Info("Invalid storage topic configuration; skipping reconciliation", "Reason", err)
			if statusErr := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidStorageTopic",
				"InvalidStorageTopic", err.Error(), "Validate"); statusErr != nil {
				return nil, ctrl.Result{}, true, statusErr
			}
			result, err := r.convergeCredentials(ctx, instance, origStatus, logger)
			return nil, result, true, err
		}
		logger.Error(err, "Storage topic validation failed")
		if isDependencyNotReady(err) {
			result, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, result, true, err
		}
		monitoring.StrimziSchemaRegistryReconcileErrorsTotal.Inc()
		r.setReconcileErrorStatus(ctx, instance, origStatus, logger, err)
		if r.Recorder != nil {
			r.Recorder.Eventf(instance, nil, v1.EventTypeWarning, "StorageTopicInvalid", "Validate", "%s", err.Error())
		}
		return nil, ctrl.Result{}, true, err
	}

	// Resolve the effective storage topic replication factor from the Kafka
	// broker count: validate an explicit value against it, and default it on
	// small clusters where Confluent's built-in default of 3 cannot be met.
	// The effective copy is used only for rendering the Deployment.
	effectiveInstance, err := r.resolveTopicReplicationFactor(ctx, instance, strimziClusterName, logger)
	if err != nil {
		result, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, result, true, err
	}

	return &validatedSpec{
		instance:                 instance,
		effective:                effectiveInstance,
		strimziClusterName:       strimziClusterName,
		certManagerFallbackCheck: certManagerFallbackCheck,
	}, ctrl.Result{}, false, nil
}

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *StrimziSchemaRegistryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Reconcile watch deployment, StrimziSchemaRegistry and secret managed by Strimzi operator
	logger.Info("Reconciling StrimziSchemaRegistry")
	instance := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	err := r.Get(ctx, req.NamespacedName, instance)
	if err != nil {
		if errors.IsNotFound(err) {
			// Request object not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected. For additional cleanup logic use finalizers.
			// Return and don't requeue
			logger.Info("Resource not found. Ignoring since object must be deleted.")
			r.updateInstanceCountMetric(ctx)
			return ctrl.Result{}, nil
		}
		// Error reading the object - requeue the request.
		logger.Error(err, "Failed to get StrimziSchemaRegistry. May be it is a Secret")
		monitoring.StrimziSchemaRegistryReconcileErrorsTotal.Inc()
		return ctrl.Result{}, err
	}
	// Snapshot the original status so we only write it back when it actually
	// changes. Writing status unconditionally bumps resourceVersion, which
	// re-triggers this reconcile forever because the controller watches its
	// own CR via For().
	origStatus := instance.Status.DeepCopy()
	// Remove the cert-manager condition when the certificate block is disabled
	// so a previously Ready CR cannot retain a stale CertificateReady=False.
	if instance.Spec.Certificate == nil {
		meta.RemoveStatusCondition(&instance.Status.Conditions, "CertificateReady")
	}
	// Handle deletion first: the operator no longer adds a finalizer,
	// but CRs created by older releases may still carry one. Removing it here
	// is what lets those CRs complete deletion instead of staying stuck in
	// Terminating.
	isApplicationMarkedToBeDeleted := instance.GetDeletionTimestamp() != nil
	if isApplicationMarkedToBeDeleted {
		// Remove both the current and the legacy finalizer so CRs created
		// before the finalizer rename also delete cleanly.
		if controllerutil.ContainsFinalizer(instance, finalizer) || controllerutil.ContainsFinalizer(instance, legacyFinalizer) {
			controllerutil.RemoveFinalizer(instance, finalizer)
			controllerutil.RemoveFinalizer(instance, legacyFinalizer)
			err := r.Update(ctx, instance)
			if err != nil {
				return ctrl.Result{}, err
			}
		}
		r.updateInstanceCountMetric(ctx)
		return ctrl.Result{}, nil
	}
	// Strip the no-op finalizers from live CRs upgraded from an older release.
	// On a CR that never carried one this performs no write, so it never
	// hot-loops.
	if err = r.removeManagedFinalizers(ctx, instance, logger); err != nil {
		logger.Error(err, "Failed to remove no-op finalizers")
		return r.reconcileFailure(ctx, instance, origStatus, logger, err)
	}

	// Garbage-collect operator-owned secrets orphaned by CR deletion or
	// spec.tlssecretname transitions. Hygiene only: failures are logged and
	// never fail reconciliation, so it runs before the validation early
	// returns too. It is a labeled List, so run it only when the controller
	// has not yet observed the current generation instead of on every
	// steady-state reconcile (including the 12h TLS recheck).
	if shouldRunOrphanedSecretGC(instance) {
		r.gcOrphanedSecrets(ctx, instance, logger)
	}

	validated, validationResult, done, err := r.validateSpec(ctx, instance, origStatus, logger)
	if done {
		return validationResult, err
	}
	instance = validated.instance
	effectiveInstance := validated.effective
	strimziClusterName := validated.strimziClusterName

	var (
		tlsRecheck     time.Duration
		servingOutcome functionalStateOutcome
	)
	if isOrdinalHTTPS(instance) {
		deps, ordinalTLSRecheck, ordinalResult, done, err := r.convergeOrdinalWorkload(ctx, instance, effectiveInstance, strimziClusterName, origStatus, logger)
		if done {
			return ordinalResult, err
		}
		tlsRecheck = ordinalTLSRecheck
		servingOutcome, err = r.updateOrdinalStatus(ctx, instance, origStatus, logger, deps)
		if err != nil {
			return r.reconcileFailure(ctx, instance, origStatus, logger, err)
		}
	} else {
		updatedDep, singleTLSRecheck, result, done, err := r.convergeWorkload(ctx, instance, effectiveInstance, strimziClusterName, origStatus, logger)
		if done {
			return result, err
		}
		tlsRecheck = singleTLSRecheck
		servingOutcome, err = r.updateStatus(ctx, instance, origStatus, logger, updatedDep)
		if err != nil {
			return r.reconcileFailure(ctx, instance, origStatus, logger, err)
		}
	}
	result, done, err := r.convergeSupportingResources(ctx, instance, origStatus, logger)
	if done {
		return result, err
	}
	r.updateInstanceCountMetric(ctx)
	// Garbage-collect obsolete owned Certificates only after the workload has
	// converged to Ready, so a topology transition never deletes the old
	// serving certificate before replacements are usable.
	if instance.Status.Status == "Ok" && (instance.Spec.Certificate != nil || meta.FindStatusCondition(origStatus.Conditions, "CertificateReady") != nil) {
		r.gcObsoleteCertificates(ctx, instance, logger)
	}
	// When an operator-managed REST API TLS secret is in use, schedule a
	// periodic recheck so handleTLSCertExpiry runs even if no watch event
	// ever fires again; otherwise a certificate could expire silently. A
	// failed REST serving check schedules its own shorter jittered requeue so
	// Serving=False is re-checked even without an external event.
	requeueAfter := time.Duration(0)
	if servingOutcome.RecheckAfter > 0 {
		requeueAfter = jitteredRecheckInterval(servingOutcome.RecheckAfter)
	}
	if validated.certManagerFallbackCheck > 0 && (requeueAfter == 0 || validated.certManagerFallbackCheck < requeueAfter) {
		requeueAfter = validated.certManagerFallbackCheck
	}
	if tlsRecheck > 0 && (requeueAfter == 0 || tlsRecheck < requeueAfter) {
		requeueAfter = tlsRecheck
	}
	if requeueAfter > 0 {
		return ctrl.Result{RequeueAfter: requeueAfter}, nil
	}
	return ctrl.Result{}, nil
}

// convergeSupportingResources reconciles the Service, NetworkPolicy and
// PodDisruptionBudget after the Deployment status has been updated.
func (r *StrimziSchemaRegistryReconciler) convergeSupportingResources(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
) (ctrl.Result, bool, error) {
	var err error
	// Creating service for deployment
	foundSvc := &v1.Service{}
	err = r.Get(ctx, types.NamespacedName{Name: instance.Name, Namespace: instance.Namespace}, foundSvc)
	if err != nil && errors.IsNotFound(err) {
		svc, err := r.createService(instance, logger)
		if err != nil {
			logger.Error(err, "Failed to create service")
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return res, true, err
		}
		err = r.Create(ctx, svc)
		if err != nil {
			logger.Error(err, "Failed to create new Service", "Service.Namespace", svc.Namespace, "Service.Name", svc.Name)
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return res, true, err
		}
		// Service created successfully - return and requeue
		logger.Info("Service created successfully", "Service.Name", svc.Name, "Service.Namespace", svc.Namespace)
		// keep the gauge correct on the early-return path too.
		r.updateInstanceCountMetric(ctx)
		return ctrl.Result{RequeueAfter: time.Second}, true, nil
	} else if err != nil {
		logger.Error(err, "Failed to get Service")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return res, true, err
	}

	serviceBase := foundSvc.DeepCopy()
	// a pre-existing Service named after the CR must not be silently
	// taken over from another controller. A foreign-owned Service is a hard
	// conflict; an unowned Service is the one managed kind the operator still
	// adopts explicitly (see ownership.go), and the adoption is announced.
	serviceAdopted, err := r.ensureManagedBy(instance, foundSvc, "Service", ownershipPolicyAdoptUnowned)
	if err != nil {
		logger.Error(err, "Refusing to adopt or modify the Service")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return res, true, err
	}

	// Service exists — reconcile spec changes (e.g., SecureHTTP changed)
	desiredSvc, err := r.createService(instance, logger)
	if err != nil {
		logger.Error(err, "Failed to create desired service spec")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return res, true, err
	}

	serviceChanged := serviceSpecDrifted(foundSvc, desiredSvc)

	if serviceAdopted || serviceChanged {
		if serviceChanged {
			logger.Info("Service changed, updating service",
				"Service.Name", instance.Name, "Service.Namespace", instance.Namespace)
		}
		// Preserve API-server-allocated node ports when the desired spec does
		// not pin one and the target type still uses node ports, so updating
		// the service does not drop the allocation.
		foundSvc.Spec.Ports = mergeServicePorts(desiredSvc.Spec.Type, desiredSvc.Spec.Ports, foundSvc.Spec.Ports)
		foundSvc.Spec.Type = desiredSvc.Spec.Type
		foundSvc.Spec.Selector = desiredSvc.Spec.Selector
		foundSvc.Labels = desiredSvc.Labels
		// Merge instead of overwrite so annotations set by users or other
		// controllers (cloud LoadBalancer, ExternalDNS) survive the update;
		// operator-managed keys are added or updated in place.
		foundSvc.Annotations = mergeServiceAnnotations(foundSvc.Annotations, desiredSvc.Annotations)
		// Merge patch from the pre-mutation snapshot so concurrent foreign
		// annotation/label edits are not overwritten.
		err = r.Patch(ctx, foundSvc, client.MergeFrom(serviceBase))
		if err != nil {
			logger.Error(err, "Failed to update service after spec change")
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return res, true, err
		}
		if serviceAdopted {
			logger.Info("Service adopted and updated", "Service.Name", instance.Name, "Service.Namespace", instance.Namespace)
			if r.Recorder != nil {
				r.Recorder.Eventf(instance, nil, v1.EventTypeWarning, "ServiceAdopted", "Adopt",
					"Service %s/%s already existed without a controller owner; the operator adopted it and set its controller reference",
					instance.Namespace, instance.Name)
			}
		} else {
			logger.Info("Service updated after spec change", "Service.Name", instance.Name, "Service.Namespace", instance.Namespace)
		}
		// keep the gauge correct on the early-return path too.
		r.updateInstanceCountMetric(ctx)
		return ctrl.Result{RequeueAfter: time.Second}, true, nil
	}

	// Reconcile the optional NetworkPolicy for the Schema Registry pods.
	if err = r.reconcileNetworkPolicy(ctx, instance, logger); err != nil {
		logger.Error(err, "Failed to reconcile NetworkPolicy")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return res, true, err
	}

	// Reconcile the PodDisruptionBudget protecting the Schema Registry pod
	// replicas during voluntary disruptions such as node drains.
	if err = r.reconcilePodDisruptionBudget(ctx, instance, logger); err != nil {
		logger.Error(err, "Failed to reconcile PodDisruptionBudget")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return res, true, err
	}

	return ctrl.Result{}, false, nil
}

// convergeWorkload creates or updates the Deployment, then runs the secret,
// certificate and user-TLS rotation handlers in order. It returns the current
// Deployment and periodic tlsRecheck interval on success, or done=true with
// the resulting progress/requeue result when the workload changed or failed.
func (r *StrimziSchemaRegistryReconciler) convergeWorkload(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	effectiveInstance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	strimziClusterName string,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
) (*apps.Deployment, time.Duration, ctrl.Result, bool, error) {
	var err error
	// Transition cleanup: a CR that left the ordinal HTTPS topology (scaled to
	// one replica, switched to plain HTTP, or disabled secure HTTP) must drain
	// and remove stale ordinal workloads before reconciling the single
	// Deployment.
	if handled, result, cleanupErr := r.ordinalScaleDown(ctx, instance, 0, logger); handled || cleanupErr != nil {
		if cleanupErr != nil {
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, cleanupErr)
			return nil, 0, res, true, err
		}
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Scaling down stale Schema Registry ordinal replica")
		r.updateInstanceCountMetric(ctx)
		return nil, 0, result, true, nil
	}
	// Check if the Deployment already exists, if not create a new one
	found := &apps.Deployment{}
	err = r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, found)
	if err != nil && errors.IsNotFound(err) {
		// Define a new Deployment
		deployment, err := r.createDeployment(effectiveInstance, ctx, logger)
		if err != nil {
			logger.Error(err, "Failed to create deployment")
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		err = r.Create(ctx, deployment)
		if err != nil {
			logger.Error(err, "Failed to create new Deployment", "Deployment.Namespace", deployment.Namespace, "Deployment.Name", deployment.Name)
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		// Deployment created successfully - return and requeue
		logger.Info("Deployment created successfully", "Deployment.Namespace", deployment.Namespace, "Deployment.Name", deployment.Name)
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Schema Registry Deployment was created; waiting for the rollout to become ready")
		// update the gauge before the early return so it is correct on
		// the first reconcile instead of lagging one reconcile behind.
		r.updateInstanceCountMetric(ctx)
		return nil, 0, ctrl.Result{RequeueAfter: time.Second}, true, nil
	} else if err != nil {
		logger.Error(err, "Failed to get Deployment")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}

	// a same-name Deployment that is not controlled by this exact CR is
	// a hard conflict. Never update it, roll it, or migrate its selector.
	if _, err = r.ensureManagedBy(instance, found, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		logger.Error(err, "Refusing to modify a Deployment not owned by this StrimziSchemaRegistry")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}

	// Deployment exists — reconcile spec changes BEFORE the rotation
	// handlers. The rotation handlers patch mounts and rollout annotations on
	// the live Deployment; running them first would patch the STALE spec and
	// roll pods with a broken intermediate state (e.g. a PKCS12 keystore
	// mounted while SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION still points at the
	// JKS file) followed by a second rollout once the spec change landed. With
	// the spec reconciled first, a rotation rollout is applied on the next
	// pass against the current spec — never before it.
	deploymentBase := found.DeepCopy()
	updatedDep, specChanged, err := r.updateExistingDeployment(effectiveInstance, ctx, logger, found)
	if err != nil {
		logger.Error(err, "Failed to reconcile deployment spec changes")
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if specChanged {
		// Patch from the snapshot taken before updateExistingDeployment
		// mutated found: a merge patch carries only the drifted fields and
		// cannot overwrite concurrent edits from other controllers.
		if err = r.Patch(ctx, updatedDep, client.MergeFrom(deploymentBase)); err != nil {
			logger.Error(err, "Failed to update deployment after spec change")
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		monitoring.StrimziSchemaRegistryDeploymentUpdateTotal.Inc()
		logger.Info("Deployment updated after spec change", "Deployment.Name", instance.Name+deploySuffix, "Deployment.Namespace", instance.Namespace)
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Schema Registry spec changed; Deployment rollout is in progress")
		// keep the gauge correct on the early-return path too.
		r.updateInstanceCountMetric(ctx)
		return updatedDep, 0, ctrl.Result{RequeueAfter: time.Second}, true, nil
	}

	// Handle secret rotation if user or cluster CA secrets have changed.
	result, err := r.handleSecretRotation(ctx, instance, logger, strimziClusterName)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Kafka credential or cluster CA rotation is rolling the Deployment")
		return updatedDep, 0, result, true, nil
	}

	// Renew the operator-managed REST API TLS certificate when it is close to
	// expiry, so the Schema Registry never serves an expired certificate.
	// tlsRecheck is the periodic requeue interval that keeps the expiry check
	// running even when no watch event ever fires again.
	result, tlsRecheck, err := r.handleTLSCertExpiry(ctx, instance, logger, strimziClusterName)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "REST API TLS certificate renewal is rolling the Deployment")
		return updatedDep, tlsRecheck, result, true, nil
	}

	// Roll the Deployment when the user-provided REST API TLS secret was
	// rotated, so the Schema Registry JVM reloads the JKS keystore.
	result, err = r.handleUserTLSSecretRotation(ctx, instance, logger)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "User-provided TLS secret rotation is rolling the Deployment")
		return updatedDep, tlsRecheck, result, true, nil
	}
	return updatedDep, tlsRecheck, ctrl.Result{}, false, nil
}

// updateStatus computes the Ready and Serving conditions from the Deployment
// status, runs the REST functional check when the Deployment is ready, and
// writes the CR status with a merge patch. It returns whether a failed REST
// serving check needs a jittered requeue.
func (r *StrimziSchemaRegistryReconciler) updateStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	updatedDep *apps.Deployment,
) (functionalStateOutcome, error) {
	// The Deployment's effective desired replica count: Spec.Replicas when
	// set (e.g. by a manual kubectl scale, which  preserves), else the
	// operator default of 1. updatedDep equals found in the steady state and
	// is the freshly re-created Deployment after a selector migration,
	// whose empty status correctly reports NotReady until the rollout lands.
	desiredReplicas := int32(1)
	if updatedDep.Spec.Replicas != nil {
		desiredReplicas = *updatedDep.Spec.Replicas
	}
	instance.Status.Replicas = desiredReplicas
	instance.Status.ReadyReplicas = updatedDep.Status.ReadyReplicas
	instance.Status.OrdinalReplicas = nil
	instance.Status.DeploymentStrategy = string(updatedDep.Spec.Strategy.Type)
	instance.Status.DeploymentPaused = updatedDep.Spec.Paused
	if updatedDep.Spec.RevisionHistoryLimit != nil {
		limit := *updatedDep.Spec.RevisionHistoryLimit
		instance.Status.RevisionHistoryLimit = &limit
	} else {
		instance.Status.RevisionHistoryLimit = nil
	}
	instance.Status.MinReadySeconds = updatedDep.Spec.MinReadySeconds

	servingOutcome := functionalStateOutcome{}
	if updatedDep.Spec.Paused {
		revisionHistoryLimit := "default"
		if updatedDep.Spec.RevisionHistoryLimit != nil {
			revisionHistoryLimit = fmt.Sprintf("%d", *updatedDep.Spec.RevisionHistoryLimit)
		}
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:   "Ready",
			Status: metav1.ConditionFalse,
			Reason: "DeploymentPaused",
			Message: fmt.Sprintf("Schema Registry Deployment is manually paused; unpause it to resume rollouts (strategy=%s, revisionHistoryLimit=%s, minReadySeconds=%d)",
				updatedDep.Spec.Strategy.Type, revisionHistoryLimit, updatedDep.Spec.MinReadySeconds),
			ObservedGeneration: instance.Generation,
		})
		instance.Status.Status = "NotReady"
	} else {
		condition := readyCondition(desiredReplicas, updatedDep.Status.Replicas, updatedDep.Status.ReadyReplicas,
			updatedDep.Status.UpdatedReplicas, instance.Generation, updatedDep.Generation, updatedDep.Status.ObservedGeneration)
		meta.SetStatusCondition(&instance.Status.Conditions, condition)
		if condition.Status == metav1.ConditionTrue {
			servingOutcome = r.reconcileFunctionalState(ctx, instance, logger)
			if servingOutcome.Failed {
				// The REST check is enabled and failed: Ready must not claim
				// the registry can serve while Serving/Configured is False.
				meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
					Type:               "Ready",
					Status:             metav1.ConditionFalse,
					Reason:             servingOutcome.FailureReason,
					Message:            servingOutcome.FailureMessage,
					ObservedGeneration: instance.Generation,
				})
				instance.Status.Status = "NotReady"
			} else {
				instance.Status.Status = "Ok"
			}
		} else {
			instance.Status.Status = "NotReady"
			if r.SchemaRegistryClient != nil {
				meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
					Type:               "Serving",
					Status:             metav1.ConditionFalse,
					Reason:             "NotReady",
					Message:            "Schema Registry Deployment is not ready; REST serving not checked",
					ObservedGeneration: instance.Generation,
				})
			}
		}
	}
	if err := r.patchStatusIfChanged(ctx, instance, origStatus); err != nil {
		logger.Error(err, "Failed to update CR Status")
		return servingOutcome, err
	}
	return servingOutcome, nil
}

// reconcileFailure routes a Reconcile error according to its class:
//   - invalid-spec errors are terminal user configuration (InvalidSpec, no
//     requeue, one Warning event);
//   - dependency-not-ready errors record Ready=False/DependencyNotReady and
//     return a bounded jittered requeue instead of error backoff;
//   - everything else records the ReconcileError status and returns the error
//     for the controller's capped exponential backoff.
func (r *StrimziSchemaRegistryReconciler) reconcileFailure(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	err error,
) (ctrl.Result, error) {
	if reason, ok := invalidSpecErrorDetails(err); ok {
		logger.Info("Invalid StrimziSchemaRegistry spec; skipping reconciliation", "Reason", reason)
		if writeErr := r.failTerminalStatus(ctx, instance, origStatus, logger, "InvalidSpec",
			reason, err.Error(), "Validate"); writeErr != nil {
			return ctrl.Result{}, writeErr
		}
		return ctrl.Result{}, nil
	}
	if isDependencyNotReady(err) {
		r.setDependencyNotReadyStatus(ctx, instance, origStatus, logger, err)
		return ctrl.Result{RequeueAfter: jitteredRecheckInterval(dependencyNotReadyRecheckInterval)}, nil
	}
	monitoring.StrimziSchemaRegistryReconcileErrorsTotal.Inc()
	r.setReconcileErrorStatus(ctx, instance, origStatus, logger, err)
	return ctrl.Result{}, err
}

// setDependencyNotReadyStatus records a wait on an external dependency as
// Ready=False/DependencyNotReady and status NotReady, writing the status only
// when it changed and emitting at most one Warning event per distinct state
// so a long outage cannot flood the API server or event stream.
func (r *StrimziSchemaRegistryReconciler) setDependencyNotReadyStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	notReadyErr error,
) {
	_, _ = r.writeStatus(ctx, instance, origStatus, logger, "NotReady", []metav1.Condition{{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             "DependencyNotReady",
		Message:            notReadyErr.Error(),
		ObservedGeneration: instance.Generation,
	}}, warningEvent{reason: "DependencyNotReady", action: "Reconcile", message: notReadyErr.Error()})
}

// convergeCredentials runs the credential-rotation and REST TLS renewal
// handlers even when spec validation failed. Validation errors must not freeze
// certificate/keystore rotations against the last applied Deployment: a
// KafkaUser/CA rotation or REST certificate expiry still needs to roll the
// pods while the user fixes an unrelated invalid field.
func (r *StrimziSchemaRegistryReconciler) convergeCredentials(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
) (ctrl.Result, error) {
	strimziClusterName, err := getStrimziClusterName(instance)
	if err != nil {
		// The label itself is invalid and already reported as InvalidSpec;
		// there is no cluster identity to rotate credentials against.
		return ctrl.Result{}, nil
	}
	result, err := r.handleSecretRotation(ctx, instance, logger, strimziClusterName)
	if err != nil {
		return r.reconcileFailure(ctx, instance, origStatus, logger, err)
	}
	if result.RequeueAfter > 0 {
		return result, nil
	}
	result, tlsRecheck, err := r.handleTLSCertExpiry(ctx, instance, logger, strimziClusterName)
	if err != nil {
		return r.reconcileFailure(ctx, instance, origStatus, logger, err)
	}
	if result.RequeueAfter > 0 {
		return result, nil
	}
	if tlsRecheck > 0 {
		return ctrl.Result{RequeueAfter: tlsRecheck}, nil
	}
	return ctrl.Result{}, nil
}

// setReconcileErrorStatus marks the CR as failing reconciliation: a
// Ready=False condition with a distinct ReconcileError reason carrying the
// error message, plus status.status=ReconcileError for the printcolumn.
// Without it, terminal-ish failures (a missing KafkaUser, a missing
// bootstrap listener, a missing cluster CA secret,...) returned errors with
// backoff while the Ready condition stayed stale, leaving nothing on the CR
// to explain why nothing is happening. The write is skipped when
// nothing changed, and write failures are logged instead of returned: the
// original reconcile error is the one that matters. A later successful
// reconcile overwrites the condition via readyCondition, clearing the error
// state.
func (r *StrimziSchemaRegistryReconciler) setReconcileErrorStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	reconcileErr error,
) {
	// One event per distinct error state: writeStatus emits events only when
	// the Ready condition changes, suppressing repeated backoff retries.
	_, _ = r.writeStatus(ctx, instance, origStatus, logger, "ReconcileError", []metav1.Condition{{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             "ReconcileError",
		Message:            reconcileErr.Error(),
		ObservedGeneration: instance.Generation,
	}}, warningEvent{reason: "ReconcileError", action: "Reconcile", message: reconcileErr.Error()})
}

// shouldRunOrphanedSecretGC reports whether the orphaned-secret hygiene pass
// should run for this reconcile. The pass exists to clean up derived secrets
// left behind by a spec.tlssecretname change (a generation bump) and by CR
// creation/upgrade (no observed Ready condition yet). Secret-delete events do
// not need it: reconciliation recreates a deleted operator-owned secret
// directly, and CR deletion is handled by owner-reference garbage collection.
// Skipping it in steady state avoids a labeled List on every reconcile,
// including the periodic TLS recheck.
func shouldRunOrphanedSecretGC(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) bool {
	if ready := meta.FindStatusCondition(instance.Status.Conditions, "Ready"); ready != nil {
		return ready.ObservedGeneration < instance.Generation
	}
	return true
}

// setCertificateGatingStatus records the CertificateReady condition and, when
// the Certificate is not usable, also gates Ready. Status is written with a
// merge patch so the two condition types cannot clobber each other.
func (r *StrimziSchemaRegistryReconciler) setCertificateGatingStatus(ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger, ready bool, reason, message string) {
	conditionStatus := metav1.ConditionFalse
	if ready {
		conditionStatus = metav1.ConditionTrue
	}
	conditions := []metav1.Condition{{
		Type:               "CertificateReady",
		Status:             conditionStatus,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: instance.Generation,
	}}
	status := ""
	var warnings []warningEvent
	if !ready {
		conditions = append(conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             reason,
			Message:            message,
			ObservedGeneration: instance.Generation,
		})
		status = "NotReady"
		warnings = append(warnings, warningEvent{reason: reason, action: "Certificate", message: message})
	}
	_, _ = r.writeStatus(ctx, instance, origStatus, logger, status, conditions, warnings...)
}

// patchStatusIfChanged persists status changes with optimistic concurrency and
// condition merging. A JSON merge patch replaces the conditions array
// wholesale, so a condition added concurrently by another controller would be
// silently erased. Instead we re-fetch the latest CR, merge foreign condition
// types into our desired conditions, and update status with optimistic
// locking, retrying a bounded number of conflicts. No write happens when the
// effective status already matches the snapshot.
func (r *StrimziSchemaRegistryReconciler) patchStatusIfChanged(ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus) error {
	// Every status write records the generation the operator just observed,
	// even when the rest of the status is unchanged. Do this before the
	// equality check so an observedGeneration-only advance is not skipped.
	instance.Status.ObservedGeneration = instance.Generation
	if equality.Semantic.DeepEqual(origStatus, &instance.Status) {
		return nil
	}
	desired := *instance.Status.DeepCopy()
	for attempt := 0; attempt < 3; attempt++ {
		latest := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := r.Get(ctx, client.ObjectKeyFromObject(instance), latest); err != nil {
			return err
		}
		mergedConditions := append([]metav1.Condition(nil), desired.Conditions...)
		seen := make(map[string]struct{}, len(mergedConditions))
		for _, condition := range mergedConditions {
			seen[condition.Type] = struct{}{}
		}
		originalTypes := make(map[string]struct{}, len(origStatus.Conditions))
		for _, condition := range origStatus.Conditions {
			originalTypes[condition.Type] = struct{}{}
		}
		for _, condition := range latest.Status.Conditions {
			if _, ok := seen[condition.Type]; ok {
				continue
			}
			// Conditions that were present in our original snapshot but are
			// absent from the desired status were deliberately removed by this
			// reconcile (e.g. stale CertificateReady), not concurrently added.
			if _, removedByUs := originalTypes[condition.Type]; removedByUs {
				continue
			}
			mergedConditions = append(mergedConditions, condition)
		}
		updated := latest.DeepCopy()
		updated.Status = *desired.DeepCopy()
		updated.Status.Conditions = mergedConditions
		updated.Status.ObservedGeneration = instance.Generation
		patch := client.MergeFromWithOptions(latest.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if err := r.Status().Patch(ctx, updated, patch); err != nil {
			if errors.IsConflict(err) && attempt < 2 {
				continue
			}
			return err
		}
		instance.Status = *updated.Status.DeepCopy()
		instance.ResourceVersion = updated.ResourceVersion
		return nil
	}
	return fmt.Errorf("failed to persist StrimziSchemaRegistry status after retries")
}

// warningEvent is a Warning event emitted alongside a status transition.
type warningEvent struct {
	reason  string
	action  string
	message string
}

// writeStatus applies the given conditions and status value, persists the
// status with a merge patch only when it changed, and emits the Warning events
// when at least one condition changed. It collapses the repeated
// "set condition, patch status, emit event" pattern across terminal and
// in-progress status writes.
func (r *StrimziSchemaRegistryReconciler) writeStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	status string,
	conditions []metav1.Condition,
	warnings ...warningEvent,
) (bool, error) {
	changed := false
	for i := range conditions {
		condition := conditions[i]
		if condition.ObservedGeneration == 0 {
			condition.ObservedGeneration = instance.Generation
		}
		if meta.SetStatusCondition(&instance.Status.Conditions, condition) {
			changed = true
		}
	}
	if status != "" {
		instance.Status.Status = status
	}
	if err := r.patchStatusIfChanged(ctx, instance, origStatus); err != nil {
		logger.Error(err, "Failed to update CR status")
		return changed, err
	}
	if changed && r.Recorder != nil {
		for _, warning := range warnings {
			r.Recorder.Eventf(instance, nil, v1.EventTypeWarning,
				warning.reason, warning.action, "%s", warning.message)
		}
	}
	return changed, nil
}

// failTerminalStatus records Ready=False with the given reason and the
// terminal status value, emits the primary Warning event plus any extra events
// when the condition changed, and increments the reconcile-error metric when
// the status write itself fails.
func (r *StrimziSchemaRegistryReconciler) failTerminalStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	status, reason, message, action string,
	extra ...warningEvent,
) error {
	warnings := make([]warningEvent, 0, len(extra)+1)
	warnings = append(warnings, warningEvent{reason: reason, action: action, message: message})
	warnings = append(warnings, extra...)
	_, err := r.writeStatus(ctx, instance, origStatus, logger, status, []metav1.Condition{{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: instance.Generation,
	}}, warnings...)
	if err != nil {
		monitoring.StrimziSchemaRegistryReconcileErrorsTotal.Inc()
	}
	return err
}

// setProgressingStatus records Ready=False/Progressing on an early return that
// starts or continues a Deployment rollout (spec change, secret rotation, TLS
// renewal). Without it the CR keeps reporting the previous Ready condition
// (possibly Ok) for at least one reconcile cycle while pods are being replaced,
// so dashboards keyed on Ready see stale truth during the rollout window.
func (r *StrimziSchemaRegistryReconciler) setProgressingStatus(ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger, message string) {
	// Status lag must not fail reconciliation: the rollout itself already
	// succeeded and the next pass will retry the status write.
	_, _ = r.writeStatus(ctx, instance, origStatus, logger, "NotReady", []metav1.Condition{{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             "Progressing",
		Message:            message,
		ObservedGeneration: instance.Generation,
	}})
}

// readyCondition builds the Ready status condition for the Schema Registry
// Deployment. The Deployment is only Ready when it has converged on the
// desired replica count AND the API server has observed the current
// generation: exactly the desired number of replicas exist, all of them are
// ready, the updated count matches the desired count (a rollout still in
// progress — new pods replacing old ones — reports NotReady), and
// Status.ObservedGeneration has caught up with metadata.Generation (a spec
// change the Deployment controller has not processed yet must never read as
// Ready). Immediately after creation Replicas and ReadyReplicas are both 0,
// which must not be reported as Ready; and comparing Status.Replicas with
// ReadyReplicas alone reported Ready prematurely during scale-down windows,
// while surplus replicas from a previous scale were still terminating.
// desiredReplicas is the Deployment's Spec.Replicas (1 when unset, the
// operator default); generation is the CR generation recorded on the
// condition.
func readyCondition(desiredReplicas, replicas, readyReplicas, updatedReplicas int32,
	generation, depGeneration, depObservedGeneration int64) metav1.Condition {
	if desiredReplicas > 0 &&
		replicas == desiredReplicas &&
		readyReplicas == desiredReplicas &&
		updatedReplicas == desiredReplicas &&
		depObservedGeneration >= depGeneration {
		return metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			Message:            fmt.Sprintf("Schema Registry is ready with %d replicas", readyReplicas),
			ObservedGeneration: generation,
		}
	}
	return metav1.Condition{
		Type:   "Ready",
		Status: metav1.ConditionFalse,
		Reason: "NotReady",
		Message: fmt.Sprintf("Schema Registry deployment is not ready: %d/%d replicas ready (%d updated, %d running, %d desired; observed generation %d of %d)",
			readyReplicas, desiredReplicas, updatedReplicas, replicas, desiredReplicas, depObservedGeneration, depGeneration),
		ObservedGeneration: generation,
	}
}

// handleSecretRotation detects changes to the user secret or cluster CA secret,
// and triggers secret recreation plus deployment update when needed.
// The rotation behavior depends on the resolved Kafka auth mode:
//   - SSL (mTLS): rebuild the JKS keystore + truststore when the KafkaUser or
//     cluster CA secret changes.
//   - SASL_SSL: rebuild only the truststore when the cluster CA changes, and
//     roll the deployment when the KafkaUser (SCRAM credential) secret changes.
//   - SASL_PLAINTEXT: roll the deployment when the KafkaUser secret changes.
//   - PLAINTEXT: no secret material, so there is nothing to rotate.
func (r *StrimziSchemaRegistryReconciler) handleSecretRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
) (ctrl.Result, error) {
	// Nothing to rotate before the Deployment exists: createDeployment
	// bootstraps all dependent secrets and annotations.
	deploymentNames := workloadDeploymentNames(instance)
	deployment := &apps.Deployment{}
	err := r.Get(ctx, types.NamespacedName{Name: deploymentNames[0], Namespace: instance.Namespace}, deployment)
	if err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get deployment during secret rotation")
		return ctrl.Result{}, err
	}

	// Resolve the Kafka auth mode once so the rotation path knows which
	// secrets to track and how to react to changes.
	kafkaUser, err := r.getKafkaUser(instance, ctx)
	if err != nil {
		logger.Error(err, "Failed to get KafkaUser for secret rotation")
		return ctrl.Result{}, err
	}
	auth, err := resolveKafkaAuth(instance, kafkaUser)
	if err != nil {
		logger.Error(err, "Failed to resolve Kafka auth mode for secret rotation")
		return ctrl.Result{}, err
	}

	switch auth.Mode {
	case authPlaintext:
		if clientAuthNeedsTruststoreSecret(instance, auth) {
			return r.handleClientAuthTruststoreRotation(ctx, instance, logger, strimziClusterName)
		}
		// PLAINTEXT needs no KafkaUser secret and no JKS secret.
		return ctrl.Result{}, nil
	case authSASLPlaintext:
		if clientAuthNeedsTruststoreSecret(instance, auth) {
			if result, err := r.handleClientAuthTruststoreRotation(ctx, instance, logger, strimziClusterName); err != nil || result.RequeueAfter > 0 {
				return result, err
			}
		}
		return r.handleSASLSecretRotation(ctx, instance, logger, strimziClusterName, auth)
	case authSASLSSL:
		return r.handleSASLSecretRotation(ctx, instance, logger, strimziClusterName, auth)
	default:
		return r.handleMTLSSecretRotation(ctx, instance, logger, strimziClusterName, auth)
	}
}

// handleMTLSSecretRotation rebuilds the JKS keystore + truststore secret and
// rolls the deployment when the KafkaUser or cluster CA secret changes (SSL).
func (r *StrimziSchemaRegistryReconciler) handleMTLSSecretRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
	auth kafkaAuth,
) (ctrl.Result, error) {
	userSecretChanged := false
	clusterCASecretChanged := false

	curr_secret := &v1.Secret{}
	CAsecret := &v1.Secret{}
	userSecret := &v1.Secret{}

	err := r.Get(ctx, types.NamespacedName{Name: instance.Name + jksSecretSuffix, Namespace: instance.Namespace}, curr_secret)
	if err != nil && !errors.IsNotFound(err) {
		logger.Error(err, "Failed to get StrimziSchemaRegistry user jks secret.")
		return ctrl.Result{}, err
	} else if errors.IsNotFound(err) {
		// handleSecretRotation only dispatches here once the Deployment
		// exists, so a missing -jks secret means it was deleted manually:
		// the next pod restart would fail to mount it. Rebuild it the same
		// way a rotation does (createSecret fetches the user and cluster CA
		// secrets itself) and roll the deployment.
		logger.Info("Jks secret not found but the Deployment exists; recreating it", "Secret.Name", instance.Name+jksSecretSuffix)
		newSecret, created, err := r.createSecret(instance, ctx, logger, strimziClusterName, nil, nil, auth)
		if err != nil {
			logger.Error(err, "Failed to rebuild missing jks secret")
			return ctrl.Result{}, err
		}
		if created && newSecret != nil {
			// persistJKSSecret Updates in place when a stale secret was
			// found and Creates otherwise ( — no delete-then-recreate
			// window).
			if err := r.persistJKSSecret(ctx, newSecret); err != nil {
				logger.Error(err, "Failed to persist rebuilt jks secret")
				return ctrl.Result{}, err
			}
		}
		monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
		// The recreated secret's ResourceVersion drives the rollout
		// annotation; fetch it fresh so the version reflects the persisted
		// object.
		recreated := &v1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: instance.Name + jksSecretSuffix, Namespace: instance.Namespace}, recreated); err != nil {
			logger.Error(err, "Failed to get recreated jks secret for the rollout annotation")
			return ctrl.Result{}, err
		}
		patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(recreated), recreated.ResourceVersion, "jks secret recreation")
		if err != nil {
			logger.Error(err, "Failed to roll deployment after jks secret recreation")
			return ctrl.Result{}, err
		}
		if !patched {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if _, ownerErr := r.ensureManagedBy(instance, curr_secret, "Secret", ownershipPolicyRejectUnowned); ownerErr != nil {
		logger.Error(ownerErr, "Refusing to use a JKS secret not owned by this StrimziSchemaRegistry")
		return ctrl.Result{}, ownerErr
	}
	dataInvalid := !managedSecretDigestIntact(curr_secret) || validateManagedMTLSSecretData(curr_secret) != nil

	// Get user secret
	err = r.Get(ctx, types.NamespacedName{Name: instance.Name, Namespace: instance.Namespace}, userSecret)
	if err != nil {
		logger.Error(err, "Failed to get StrimziSchemaRegistry user secret.")
		return ctrl.Result{}, dependencyIfNotFound(err, "KafkaUser credential secret %s/%s not found; waiting for Strimzi to provision it",
			instance.Namespace, instance.Name)
	}
	if contentMarkerChanged(curr_secret.Annotations, userInputHashKey, userVersionKey,
		secretDataHash(userSecret), userSecret.ResourceVersion) {
		logger.Info("User secret data for ssr KafkaStore is changed")
		userSecretChanged = true
	}
	// Get cluster CA secret
	caCertSecretName, _ := r.resolveClusterCASecretNames(ctx, instance, strimziClusterName)
	err = r.Get(ctx, types.NamespacedName{Name: caCertSecretName,
		Namespace: instance.Namespace}, CAsecret)
	if err != nil {
		logger.Error(err, "Failed to get StrimziSchemaRegistry cluster ca secret.")
		return ctrl.Result{}, dependencyIfNotFound(err, "cluster CA secret %s/%s not found; waiting for Strimzi to create it",
			instance.Namespace, caCertSecretName)
	}
	if contentMarkerChanged(curr_secret.Annotations, caInputHashKey, CAVersionKey,
		caInputDigest(CAsecret, nil), CAsecret.ResourceVersion) {
		logger.Info("Kafka cluster CA data is changed")
		clusterCASecretChanged = true
	}

	if !userSecretChanged && !clusterCASecretChanged && !dataInvalid {
		// No secret churn — but the Deployment rollout may still be pending
		// after a failed Deployment update (e.g. a 409 Conflict): drive the
		// check from the pod-template annotation instead of the secret's
		// change markers, which already match here.
		patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(curr_secret), curr_secret.ResourceVersion, "jks secret")
		if err != nil {
			return ctrl.Result{}, err
		}
		if patched {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, nil
	}
	if dataInvalid {
		logger.Info("JKS secret content is corrupt or tampered with; regenerating it in place", "Secret.Name", instance.Name+jksSecretSuffix)
	}

	var newSecret *v1.Secret
	var newSecretCreated bool
	if dataInvalid {
		newSecret, newSecretCreated, err = r.createSecret(instance, ctx, logger, strimziClusterName,
			CAsecret, userSecret, auth)
		if err != nil {
			logger.Error(err, "Failed to rebuild corrupt jks secret")
			return ctrl.Result{}, err
		}
	} else if userSecretChanged && clusterCASecretChanged {
		newSecret, newSecretCreated, err = r.createSecret(instance, ctx, logger, strimziClusterName,
			CAsecret, userSecret, auth)
		if err != nil {
			logger.Error(err, "Failed to create jks secret after user and cluster CA secret changed")
			return ctrl.Result{}, err
		}
	} else if userSecretChanged && !clusterCASecretChanged {
		newSecret, newSecretCreated, err = r.createSecret(instance, ctx, logger, strimziClusterName,
			nil, userSecret, auth)
		if err != nil {
			logger.Error(err, "Failed to create jks secret after user secret changed")
			return ctrl.Result{}, err
		}
	} else {
		newSecret, newSecretCreated, err = r.createSecret(instance, ctx, logger, strimziClusterName,
			CAsecret, nil, auth)
		if err != nil {
			logger.Error(err, "Failed to create jks secret after cluster CA secret changed")
			return ctrl.Result{}, err
		}
	}
	// the REST API TLS certificate is NOT renewed here anymore. The
	// renewal is centralized in handleTLSCertExpiry, which detects a cluster
	// CA rotation via the CA-version annotation on the -tls secret in every
	// auth mode; it runs on the reconcile following this one (this path
	// returns a 1s requeue).
	// Only persist the secret if createSecret indicated it was newly
	// generated. A rebuilt secret carrying the stale secret's
	// ResourceVersion is Updated in place, so the -jks secret is never
	// absent for mounting pods.
	if newSecretCreated {
		err = r.persistJKSSecret(ctx, newSecret)
		if err != nil {
			logger.Error(err, "Failed to create/update jks secret after user or cluster CA secret changed")
			return ctrl.Result{}, err
		}
	}
	monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
	logger.Info("Creating new jks secret after user or cluster CA secret changed was successful")
	patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "user or cluster CA secret change")
	if err != nil {
		logger.Error(err, "Failed to roll deployment after user or cluster CA secret changed")
		return ctrl.Result{}, err
	}
	if !patched {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

// handleSASLSecretRotation handles secret rotation for SASL_SSL and
// SASL_PLAINTEXT. It never rebuilds a keystore:
//   - SASL_SSL rebuilds only the truststore when the cluster CA changes.
//   - Both modes roll the deployment (annotation-based) when the KafkaUser
//     SCRAM credential secret changes.
func (r *StrimziSchemaRegistryReconciler) handleSASLSecretRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
	auth kafkaAuth,
) (ctrl.Result, error) {
	// The KafkaUser secret (named after the instance) carries the SCRAM
	// credentials (sasl.jaas.config / password).
	userSecret := &v1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Name: instance.Name, Namespace: instance.Namespace}, userSecret); err != nil {
		logger.Error(err, "Failed to get KafkaUser secret for SASL rotation")
		return ctrl.Result{}, dependencyIfNotFound(err, "KafkaUser credential secret %s/%s not found; waiting for Strimzi to provision it",
			instance.Namespace, instance.Name)
	}

	// Detect a cluster CA change for SASL_SSL (truststore-only rebuild).
	var CAsecret *v1.Secret
	var currJKSSecret *v1.Secret
	clusterCASecretChanged := false
	if auth.NeedsTruststore {
		CAsecret = &v1.Secret{}
		caCertSecretName, _ := r.resolveClusterCASecretNames(ctx, instance, strimziClusterName)
		if err := r.Get(ctx, types.NamespacedName{Name: caCertSecretName, Namespace: instance.Namespace}, CAsecret); err != nil {
			logger.Error(err, "Failed to get cluster CA secret for SASL_SSL rotation")
			return ctrl.Result{}, dependencyIfNotFound(err, "cluster CA secret %s/%s not found; waiting for Strimzi to create it",
				instance.Namespace, caCertSecretName)
		}
		curr_secret := &v1.Secret{}
		err := r.Get(ctx, types.NamespacedName{Name: instance.Name + jksSecretSuffix, Namespace: instance.Namespace}, curr_secret)
		if err != nil && !errors.IsNotFound(err) {
			logger.Error(err, "Failed to get jks secret for SASL_SSL rotation")
			return ctrl.Result{}, err
		}
		if errors.IsNotFound(err) {
			clusterCASecretChanged = true
		} else if _, ownerErr := r.ensureManagedBy(instance, curr_secret, "Secret", ownershipPolicyRejectUnowned); ownerErr != nil {
			logger.Error(ownerErr, "Refusing to use a JKS secret not owned by this StrimziSchemaRegistry")
			return ctrl.Result{}, ownerErr
		} else if contentMarkerChanged(curr_secret.Annotations, caInputHashKey, CAVersionKey,
			caInputDigest(CAsecret, nil), CAsecret.ResourceVersion) ||
			!managedSecretDigestIntact(curr_secret) ||
			validateManagedTruststoreSecretData(curr_secret) != nil {
			clusterCASecretChanged = true
		} else {
			// Up-to-date truststore secret: kept for the annotation-driven
			// rollout check below.
			currJKSSecret = curr_secret
		}
	}

	if clusterCASecretChanged {
		newSecret, newSecretCreated, err := r.createSecret(instance, ctx, logger, strimziClusterName, CAsecret, nil, auth)
		if err != nil {
			logger.Error(err, "Failed to create truststore secret after cluster CA secret changed")
			return ctrl.Result{}, err
		}
		if newSecretCreated {
			if err := r.persistJKSSecret(ctx, newSecret); err != nil {
				logger.Error(err, "Failed to create/update truststore secret after cluster CA secret changed")
				return ctrl.Result{}, err
			}
		}
		monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
		patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "cluster CA secret change")
		if err != nil {
			logger.Error(err, "Failed to roll deployment after cluster CA secret changed")
			return ctrl.Result{}, err
		}
		if !patched {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// No cluster CA churn — but the truststore rollout may still be pending
	// after a failed Deployment update: drive the check from the pod-template
	// annotation instead of the secret's change markers, which already match.
	if currJKSSecret != nil {
		patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(currJKSSecret), currJKSSecret.ResourceVersion, "jks secret")
		if err != nil {
			return ctrl.Result{}, err
		}
		if patched {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
	}

	// Roll the deployment when the KafkaUser SCRAM credential secret changes.
	userSecretChanged, err := r.saslUserSecretChanged(ctx, instance, userSecret)
	if err != nil {
		logger.Error(err, "Failed to detect KafkaUser secret change")
		return ctrl.Result{}, err
	}
	if userSecretChanged {
		dep, err := r.rollDeploymentForSASLUserSecret(instance, ctx, logger, userSecret)
		if err != nil {
			logger.Error(err, "Failed to update deployment after KafkaUser secret changed")
			return ctrl.Result{}, err
		}
		if dep != nil {
			logger.Info("Deployment updated after KafkaUser secret changed", "Deployment.Name", dep.Name, "Deployment.Namespace", instance.Namespace)
			if r.Recorder != nil {
				r.Recorder.Eventf(instance, nil, v1.EventTypeNormal, "SASLCredentialsRolled", "RollCredentials",
					"KafkaUser SCRAM credential secret %s changed; updated Deployment %s to roll pods onto the new credentials", userSecret.Name, dep.Name)
			}
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	return ctrl.Result{}, nil
}

// handleClientAuthTruststoreRotation ensures the cluster-CA truststore secret
// used for REST API mutual TLS exists and is up to date for PLAINTEXT and
// SASL_PLAINTEXT modes (where the Kafka auth path does not already build it).
// When the secret is newly created it records its version on the deployment to
// trigger a rollout.
func (r *StrimziSchemaRegistryReconciler) handleClientAuthTruststoreRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
) (ctrl.Result, error) {
	secret, created, err := r.ensureClientAuthTruststoreSecret(instance, ctx, logger, strimziClusterName)
	if err != nil {
		logger.Error(err, "Failed to ensure client-auth truststore secret")
		return ctrl.Result{}, err
	}
	if created {
		monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
	}
	// Drive the rollout check from the Deployment's pod-template annotation:
	// patch only when the recorded jksVersion differs from the truststore
	// secret's current ResourceVersion. This also retries a rollout whose
	// Deployment update previously failed with a conflict, and is a no-op
	// (no spurious rollout) once the annotation matches.
	patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, jksVersionKey, jksContentHashKey, secretDataHash(secret), secret.ResourceVersion, "client-auth truststore change")
	if err != nil {
		logger.Error(err, "Failed to roll deployment after client-auth truststore change")
		return ctrl.Result{}, err
	}
	if !patched {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

// saslUserSecretChanged reports whether the KafkaUser secret version recorded on
// the deployment differs from the current secret, indicating that the SASL
// credentials have changed and the pods need to be rolled.
func (r *StrimziSchemaRegistryReconciler) saslUserSecretChanged(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	userSecret *v1.Secret,
) (bool, error) {
	for _, deploymentName := range workloadDeploymentNames(instance) {
		dep := &apps.Deployment{}
		if err := r.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: instance.Namespace}, dep); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if dep.Spec.Template.Annotations != nil {
			if recordedHash := dep.Spec.Template.Annotations[saslUserContentHashKey]; recordedHash != "" {
				if recordedHash != secretDataHash(userSecret) {
					return true, nil
				}
				continue
			}
			if dep.Spec.Template.Annotations[saslUserVersionKey] != userSecret.ResourceVersion {
				return true, nil
			}
			continue
		}
		return true, nil
	}
	return false, nil
}

// rollDeploymentForSASLUserSecret records the current KafkaUser secret version
// on the deployment pod template, triggering a rollout so pods pick up the new
// SASL credentials.
func (r *StrimziSchemaRegistryReconciler) rollDeploymentForSASLUserSecret(
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ctx context.Context,
	logger logr.Logger,
	userSecret *v1.Secret,
) (*apps.Deployment, error) {
	contentHash := secretDataHash(userSecret)
	for idx, deploymentName := range workloadDeploymentNames(instance) {
		if isOrdinalHTTPS(instance) {
			ready, err := r.ordinalRolloutReadyForChange(ctx, instance, idx, logger)
			if err != nil {
				return nil, err
			}
			if !ready {
				return nil, nil
			}
		}
		dep := &apps.Deployment{}
		if err := r.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: instance.Namespace}, dep); err != nil {
			logger.Error(err, "Failed to get deployment after KafkaUser secret changed")
			return nil, err
		}
		if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
			return nil, err
		}
		currentHash := ""
		currentVersion := ""
		if dep.Spec.Template.Annotations != nil {
			currentHash = dep.Spec.Template.Annotations[saslUserContentHashKey]
			currentVersion = dep.Spec.Template.Annotations[saslUserVersionKey]
		}
		if currentHash == contentHash || (currentHash == "" && currentVersion == userSecret.ResourceVersion) {
			continue
		}
		base := dep.DeepCopy()
		if dep.Spec.Template.Annotations == nil {
			dep.Spec.Template.Annotations = make(map[string]string)
		}
		dep.Spec.Template.Annotations[saslUserVersionKey] = userSecret.ResourceVersion
		dep.Spec.Template.Annotations[saslUserContentHashKey] = contentHash
		if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
			return nil, err
		}
		return dep, nil
	}
	return nil, nil
}

// rollDeploymentForSecretVersion drives a rotation rollout from the
// Deployment's own pod template annotations (mirroring
// handleUserTLSSecretRotation): the desired annotation value is the current
// ResourceVersion of the secret the pods consume, and the Deployment is
// patched — which changes the pod template and triggers a rollout — only when
// the recorded annotation differs. Comparing against the Deployment state
// instead of the secret's own change markers keeps the rollout recoverable:
// when a Deployment update fails (e.g. a 409 Conflict) the secret already
// carries its new change-marker annotations, so a secret-churn comparison
// would skip the rollout forever and the pods would keep the old in-memory
// keystore/truststore until manually restarted. With the annotation check the
// next reconcile observes the mismatch and retries the patch. It is a no-op
// when the Deployment does not exist (nothing to roll) and when the
// annotation already matches (no spurious rollout).
func (r *StrimziSchemaRegistryReconciler) rollDeploymentForSecretVersion(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	annotationKey string,
	secretVersion string,
	reason string,
) (bool, error) {
	dep := &apps.Deployment{}
	if err := r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, dep); err != nil {
		if errors.IsNotFound(err) {
			// Nothing to roll before the Deployment exists.
			return false, nil
		}
		return false, err
	}
	if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		return false, err
	}
	current := ""
	if dep.Spec.Template.Annotations != nil {
		current = dep.Spec.Template.Annotations[annotationKey]
	}
	if current == secretVersion {
		return false, nil
	}
	base := dep.DeepCopy()
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = make(map[string]string)
	}
	dep.Spec.Template.Annotations[annotationKey] = secretVersion
	if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
		return false, err
	}
	logger.Info("Deployment rolled after "+reason,
		"Deployment.Name", instance.Name+deploySuffix, "Deployment.Namespace", instance.Namespace,
		"Annotation", annotationKey, "Secret.Version", secretVersion)
	return true, nil
}

// rollDeploymentForSecretData is the content-aware form of
// rollDeploymentForSecretVersion: it patches the pod template only when the
// Secret data hash changed, so a metadata-only Secret update does not roll
// pods. The resourceVersion marker is written alongside the content hash
// when a real change occurs, preserving the existing diagnostics and rollout
// marker contract.
func (r *StrimziSchemaRegistryReconciler) rollDeploymentForSecretData(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	versionKey, contentHashKey, contentHash, secretVersion, reason string,
) (bool, error) {
	if !isOrdinalHTTPS(instance) {
		return r.rollDeploymentNamedForSecretData(ctx, instance, instance.Name+deploySuffix, logger,
			versionKey, contentHashKey, contentHash, secretVersion, reason)
	}
	// Ordinal topology: roll one Deployment at a time, waiting for every
	// earlier ordinal's current generation to be updated and ready.
	for i := 0; i < int(effectiveReplicas(instance)); i++ {
		ready, err := r.ordinalRolloutReadyForChange(ctx, instance, i, logger)
		if err != nil {
			return false, err
		}
		if !ready {
			return false, nil
		}
		patched, err := r.rollDeploymentNamedForSecretData(ctx, instance, ordinalResourceName(instance, i), logger,
			versionKey, contentHashKey, contentHash, secretVersion, reason)
		if err != nil {
			return false, err
		}
		if patched {
			return true, nil
		}
	}
	return false, nil
}

// kafkaWatchPredicate filters Kafka CR updates down to the inputs the
// reconciler actually consumes: the Kafka spec, status.listeners (bootstrap
// addresses and certs) and Ready conditions. High-frequency status churn such
// as cluster IDs, operator versions or unrelated conditions no longer fans
// out a List per CR. Create/Delete/Generic events pass through.
func kafkaWatchPredicate() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return true },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
		GenericFunc: func(event.GenericEvent) bool { return true },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldKafka, oldOK := e.ObjectOld.(*kafka.Kafka)
			newKafka, newOK := e.ObjectNew.(*kafka.Kafka)
			if !oldOK || !newOK {
				return true
			}
			if !equality.Semantic.DeepEqual(oldKafka.Spec, newKafka.Spec) {
				return true
			}
			if !equality.Semantic.DeepEqual(kafkaStatusListeners(oldKafka), kafkaStatusListeners(newKafka)) {
				return true
			}
			return !equality.Semantic.DeepEqual(kafkaReadyConditions(oldKafka), kafkaReadyConditions(newKafka))
		},
	}
}

// kafkaStatusListeners returns the Kafka status listeners, tolerating a nil
// status (a freshly created CR Strimzi has not reconciled yet).
func kafkaStatusListeners(k *kafka.Kafka) []kafka.ListenerStatus {
	if k == nil || k.Status == nil {
		return nil
	}
	return k.Status.Listeners
}

// kafkaReadyConditions returns only the Ready conditions of the Kafka status.
func kafkaReadyConditions(k *kafka.Kafka) []kafka.Condition {
	if k == nil || k.Status == nil {
		return nil
	}
	var ready []kafka.Condition
	for _, condition := range k.Status.Conditions {
		if condition.Type == "Ready" {
			ready = append(ready, condition)
		}
	}
	return ready
}

// kafkaWatchMapper returns the function SetupWithManager installs for the
// Kafka watch: the injected KafkaWatchMapper when set, otherwise the
// production name-based mapper. Keeping the mapper behind this accessor means
// the watch wiring does not depend on package internals and a test can inject
// a stub without touching production code.
func (r *StrimziSchemaRegistryReconciler) kafkaWatchMapper() func(ctx context.Context, obj client.Object) []reconcile.Request {
	if r.KafkaWatchMapper != nil {
		return r.KafkaWatchMapper
	}
	return r.mapKafkaToRequests
}

// mapKafkaToRequests enqueues reconcile requests for the StrimziSchemaRegistry
// CRs attached to the Kafka cluster represented by the watched Kafka CR.
//
// Strimzi never sets the strimzi.io/cluster label on the Kafka CR itself — it
// only labels resources it manages and requires the label on KafkaUser CRs.
// The Kafka CR's identity is its name, which is the value the
// StrimziSchemaRegistry CRs carry under strimzi.io/cluster. Matching on the
// name keeps Kafka events (including status.listeners/bootstrap changes)
// flowing to reconciliation without any artificial label on the watched CR.
func (r *StrimziSchemaRegistryReconciler) mapKafkaToRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
	if err := r.List(ctx, list,
		client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{strimziClusterLabel: obj.GetName()},
	); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the Kafka watch mapper")
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      list.Items[i].Name,
				Namespace: list.Items[i].Namespace,
			},
		})
	}
	return requests
}

// storageTopicName returns the effective Kafka storage topic name for the CR:
// spec.kafkastoretopic when set, otherwise the Schema Registry default.
func storageTopicName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	if topic := instance.Spec.KafkastoreTopic; topic != "" {
		return topic
	}
	return "registry-schemas"
}

// mapKafkaTopicToRequests enqueues reconcile requests for the
// StrimziSchemaRegistry CRs whose storage topic is the watched KafkaTopic.
// Without this watch, repairing a misconfigured topic (partitions,
// cleanup.policy, min.insync.replicas) only converged through the error
// backoff clock, and the kafkatopics watch RBAC verb was dead.
func (r *StrimziSchemaRegistryReconciler) mapKafkaTopicToRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
	if err := r.List(ctx, list, client.InNamespace(obj.GetNamespace())); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the KafkaTopic watch mapper")
		return nil
	}
	topicName := obj.GetName()
	topicCluster := obj.GetLabels()[strimziClusterLabel]
	if topicCluster == "" {
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		if storageTopicName(&list.Items[i]) != topicName {
			continue
		}
		crCluster, err := getStrimziClusterName(&list.Items[i])
		if err != nil || crCluster != topicCluster {
			continue
		}
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      list.Items[i].Name,
				Namespace: list.Items[i].Namespace,
			},
		})
	}
	return requests
}

// mapStrimziResourceToRequests enqueues reconcile requests for the
// StrimziSchemaRegistry CRs attached to the same Kafka cluster as the watched
// object, matched via the strimzi.io/cluster label. It backs the KafkaUser
// watch: Strimzi requires that label on KafkaUser CRs and getKafkaUser
// resolves the user by name, so with requireNameMatch=true only the CR whose
// name equals the watched object's name is enqueued, mirroring getKafkaUser.
func (r *StrimziSchemaRegistryReconciler) mapStrimziResourceToRequests(ctx context.Context, obj client.Object, requireNameMatch bool) []reconcile.Request {
	clusterName := obj.GetLabels()[strimziClusterLabel]
	if clusterName == "" {
		return nil
	}
	list := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
	if err := r.List(ctx, list,
		client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{strimziClusterLabel: clusterName},
	); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the Strimzi resource watch mapper")
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		if requireNameMatch && list.Items[i].Name != obj.GetName() {
			continue
		}
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      list.Items[i].Name,
				Namespace: list.Items[i].Namespace,
			},
		})
	}
	return requests
}

// tlsSecretNameFieldIndex is the cache index on spec.tlssecretname. It turns
// the Secret name-path lookup from a namespace-wide List into a keyed cache
// lookup, so cluster-wide Secret churn does not cost O(CRs) per event.
const tlsSecretNameFieldIndex = "spec.tlssecretname"

// certManagerTLSSecretFieldIndex indexes the cert-manager-issued serving
// Secret names (<name>-cm-tls and ordinal <name>-cm-tls-<i>) back to the CR.
// Those Secrets are owned by cert-manager's Certificate, not directly by the
// StrimziSchemaRegistry, so without this mapping their renewal/deletion events
// never enqueue reconciliation once spec.tlssecretname is empty.
const certManagerTLSSecretFieldIndex = "certificate.issuedTLSSecretNames"

func certManagerIssuedSecretNamesForIndex(cr *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) []string {
	if cr.Spec.Certificate == nil {
		return nil
	}
	if isOrdinalHTTPS(cr) {
		names := make([]string, 0, effectiveReplicas(cr))
		for i := 0; i < int(effectiveReplicas(cr)); i++ {
			names = append(names, certManagerTLSSecretNameForOrdinal(cr, i))
		}
		return names
	}
	return []string{certManagerTLSSecretName(cr)}
}

// isCertManagerIssuedTLSSecretName reports whether a Secret name has the
// cert-manager-issued shape (<name>-cm-tls or ordinal <name>-cm-tls-<i>).
func isCertManagerIssuedTLSSecretName(name string) bool {
	if strings.HasSuffix(name, "-cm-tls") {
		return true
	}
	if idx := strings.LastIndex(name, "-cm-tls-"); idx > 0 {
		_, err := strconv.Atoi(name[idx+len("-cm-tls-"):])
		return err == nil
	}
	return false
}

// mapSecretToRequests enqueues reconcile requests for the StrimziSchemaRegistry
// CRs affected by a Secret event. Two matching paths:
//  1. Label fast-path (unchanged): secrets carrying the strimzi.io/cluster
//     label are matched against CRs of the same Kafka cluster — the CR-named
//     user secret and the cluster CA cert and CA key secrets.
//  2. Name path: CRs whose spec.tlssecretname equals the secret's name.
//     User-provided REST API TLS secrets (created with kubectl or cert-manager)
//     typically carry no Strimzi label, so they are matched by name instead.
//
// A CR matching both paths is enqueued once.
//
// Secret events are cluster-wide, so cheap pre-filters exit before any
// CR List call:
//  1. Secrets the operator itself owns — the <name>-jks and <name>-tls
//     outputs and the derived <name>-<tlssecretname>-jks — are written by
//     reconciliation, never inputs to it, so their Create/Update events must
//     not re-trigger reconciliation; secretWatchPredicate filters those out
//     before this mapper runs. Their Delete events DO pass through (a
//     manually deleted output secret must be recreated), so a controlled
//     secret is resolved back to its owning CR straight from the controller
//     owner reference — no List call needed. The controller-owner check
//     (rather than the bare name suffix) keeps user-provided TLS secrets
//     that merely end with -tls/-jks (e.g. the documented
//     schema-registry-tls name) flowing to the matching paths below.
//  2. Cluster CA secrets (<cluster>-cluster-ca-cert and <cluster>-cluster-ca)
//     can only match through the label path: no CR can reference one via
//     spec.tlssecretname (the user TLS secret validation requires keystore
//     material the CA secrets do not carry), so the namespace-wide name-path
//     List is skipped for them.
func (r *StrimziSchemaRegistryReconciler) mapSecretToRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	if owner := metav1.GetControllerOf(obj); owner != nil &&
		owner.Kind == "StrimziSchemaRegistry" &&
		owner.APIVersion == strimziregistryoperatorv1beta1.GroupVersion.String() {
		// Operator-owned output secret: Create/Update events never reach this
		// point unless their data changed (secretWatchPredicate). Delete
		// events must re-trigger reconciliation so the secret is recreated;
		// the owner reference names the CR to enqueue.
		return []reconcile.Request{{
			NamespacedName: types.NamespacedName{Name: owner.Name, Namespace: obj.GetNamespace()},
		}}
	}
	// Cluster CA cert and key secrets never match the name path (see above).
	isClusterCA := strings.HasSuffix(obj.GetName(), clusterCASuffix) ||
		strings.HasSuffix(obj.GetName(), clusterCAKeySuffix)

	requests := make([]reconcile.Request, 0, 1)
	seen := make(map[types.NamespacedName]struct{}, 1)
	add := func(name, namespace string) {
		nn := types.NamespacedName{Name: name, Namespace: namespace}
		if _, ok := seen[nn]; ok {
			return
		}
		seen[nn] = struct{}{}
		requests = append(requests, reconcile.Request{NamespacedName: nn})
	}

	// Label fast-path: all Strimzi secrets we care about (user secrets, cluster
	// CA cert secrets) carry the strimzi.io/cluster label. List only CRs that
	// belong to the same Kafka cluster, using a label selector to minimize the
	// List scope (typically 1 CR per cluster).
	secretClusterName := obj.GetLabels()[strimziClusterLabel]
	if secretClusterName != "" {
		attachedStrimziRegistryOperators := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
		if err := r.List(ctx, attachedStrimziRegistryOperators,
			client.InNamespace(obj.GetNamespace()),
			client.MatchingLabels{strimziClusterLabel: secretClusterName},
		); err != nil {
			log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the Secret label watch path")
		} else {
			for i := range attachedStrimziRegistryOperators.Items {
				item := &attachedStrimziRegistryOperators.Items[i]
				// User secret: the secret name matches the CR name (both are the
				// KafkaUser name).
				if obj.GetName() == item.Name {
					add(item.Name, item.Namespace)
					continue
				}
				// Cluster CA cert secret: name ends with -cluster-ca-cert.
				if strings.HasSuffix(obj.GetName(), clusterCASuffix) {
					add(item.Name, item.Namespace)
					continue
				}
				// Cluster CA key secret: name ends with -cluster-ca. Strimzi
				// creates and rotates the CA key and cert secrets
				// independently — the key secret may appear (or change) after
				// the cert secret — so the CRs of the cluster must converge
				// on key-secret events too (CA-key convergence).
				if strings.HasSuffix(obj.GetName(), clusterCAKeySuffix) {
					add(item.Name, item.Namespace)
				}
			}
		}
	}

	// Name path: user-provided REST API TLS secrets referenced via
	// spec.tlssecretname. The cache index on spec.tlssecretname keeps this a
	// keyed lookup instead of listing every CR in the namespace, so busy
	// clusters with heavy Secret churn (cert-manager, external-secrets) do
	// not pay O(CRs) per event. Skipped entirely for cluster CA cert
	// secrets, which can only match via the label path.
	if !isClusterCA {
		tlsReferencing := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
		if err := r.List(ctx, tlsReferencing,
			client.InNamespace(obj.GetNamespace()),
			client.MatchingFields{tlsSecretNameFieldIndex: obj.GetName()},
		); err != nil {
			log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the Secret name watch path")
		} else {
			for i := range tlsReferencing.Items {
				item := &tlsReferencing.Items[i]
				if item.Spec.TLSSecretName != "" && item.Spec.TLSSecretName == obj.GetName() {
					add(item.Name, item.Namespace)
				}
			}
		}

		// cert-manager-issued serving Secrets: map <name>-cm-tls[-i] back to
		// the CR even though their controller owner is the Certificate. Only
		// names in that shape pay for the second indexed List.
		if isCertManagerIssuedTLSSecretName(obj.GetName()) {
			certManagerReferencing := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
			if err := r.List(ctx, certManagerReferencing,
				client.InNamespace(obj.GetNamespace()),
				client.MatchingFields{certManagerTLSSecretFieldIndex: obj.GetName()},
			); err != nil {
				log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the cert-manager Secret watch path")
			} else {
				for i := range certManagerReferencing.Items {
					item := &certManagerReferencing.Items[i]
					add(item.Name, item.Namespace)
				}
			}
		}
	}

	if len(requests) == 0 {
		return nil
	}
	return requests
}

// secretEventRelevant is the cheap Secret pre-filter: before mapping a
// cluster-wide Secret event to CR Lists, accept only secrets that can affect a
// Schema Registry: Strimzi-labelled secrets (KafkaUser, cluster CA), cluster
// CA name suffixes, PEM/JKS/PKCS12 TLS secrets, and KafkaUser credential
// material. Unrelated Secrets in a busy cluster are dropped here.
func secretEventRelevant(obj client.Object) bool {
	if obj == nil {
		return false
	}
	for key := range obj.GetLabels() {
		if key == strimziClusterLabel || strings.HasPrefix(key, "strimzi.io/") {
			return true
		}
	}
	name := obj.GetName()
	if strings.HasSuffix(name, clusterCASuffix) || strings.HasSuffix(name, clusterCAKeySuffix) {
		return true
	}
	secret, ok := obj.(*v1.Secret)
	if !ok {
		return true
	}
	if secret.Type == v1.SecretTypeTLS {
		return true
	}
	for _, key := range []string{
		"tls.crt", "tls.key",
		"tls-keystore.jks", "tls-keystore.p12",
		"sasl.jaas.config", "user.crt", "user.key", "user.p12",
	} {
		if _, ok := secret.Data[key]; ok {
			return true
		}
	}
	return false
}

// secretWatchPredicate filters Secret events before they reach
// mapSecretToRequests. Secrets the operator controls (the <name>-jks and
// <name>-tls outputs and the derived <tlssecretname>-jks) are written by
// reconciliation, never inputs to it: their Create/Update/Generic events are
// suppressed so the operator's own writes cannot re-enqueue the CR and form
// a reconcile loop. Their Delete events pass through so a manually deleted
// output secret is observed and recreated — mapSecretToRequests resolves the
// owning CR from the controller owner reference. Uncontrolled secrets are
// pre-filtered by secretEventRelevant so unrelated cluster-wide Secret churn
// never reaches the mapper; Strimzi CA/user secrets and all valid user TLS
// secret shapes keep flowing for every event type.
func secretWatchPredicate() predicate.Funcs {
	operatorControlled := func(obj client.Object) bool {
		owner := metav1.GetControllerOf(obj)
		return owner != nil &&
			owner.Kind == "StrimziSchemaRegistry" &&
			owner.APIVersion == strimziregistryoperatorv1beta1.GroupVersion.String()
	}
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			if operatorControlled(e.Object) {
				return false
			}
			return secretEventRelevant(e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldControlled := operatorControlled(e.ObjectOld)
			newControlled := operatorControlled(e.ObjectNew)
			if oldControlled && !newControlled {
				// Ownership was stripped: surface the transition so the
				// mapper can re-evaluate the secret.
				return true
			}
			if !newControlled {
				if oldControlled {
					return true
				}
				// Uncontrolled to uncontrolled: an unrelated Secret is
				// rejected; a relevant secret passes. Comparing both sides
				// lets a valid TLS secret whose data was corrupted flow so
				// validation can report InvalidTLSSecret.
				return secretEventRelevant(e.ObjectOld) || secretEventRelevant(e.ObjectNew)
			}
			if !oldControlled {
				return true
			}
			// Operator-controlled on both sides: only a data change is
			// interesting. Metadata-only updates and the operator's own
			// no-op writes do not form a reconcile loop.
			oldSecret, oldOK := e.ObjectOld.(*v1.Secret)
			newSecret, newOK := e.ObjectNew.(*v1.Secret)
			if !oldOK || !newOK {
				return true
			}
			return !equality.Semantic.DeepEqual(oldSecret.Data, newSecret.Data)
		},
		// Deletions are never self-triggered: the operator recreates a deleted
		// output secret instead of deleting it, so every Delete event is
		// external and must be observed.
		DeleteFunc: func(e event.DeleteEvent) bool {
			return true
		},
		GenericFunc: func(e event.GenericEvent) bool {
			if operatorControlled(e.Object) {
				return false
			}
			return secretEventRelevant(e.Object)
		},
	}
}

// SetupWithManager sets up the controller with the Manager. The managed
// Service and NetworkPolicy are watched via Owns so their manual deletion
// triggers reconciliation and recreation; the Secret watch carries
// secretWatchPredicate so operator-issued Create/Update events stay
// suppressed while deletions of operator-managed secrets are observed.
func (r *StrimziSchemaRegistryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Index spec.tlssecretname so a Secret event resolves its referencing CRs
	// with a keyed cache lookup instead of a namespace-wide List.
	if err := mgr.GetFieldIndexer().IndexField(context.Background(),
		&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, tlsSecretNameFieldIndex,
		func(obj client.Object) []string {
			cr, ok := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry)
			if !ok || cr.Spec.TLSSecretName == "" {
				return nil
			}
			return []string{cr.Spec.TLSSecretName}
		}); err != nil {
		return fmt.Errorf("failed to index StrimziSchemaRegistry by %s: %w", tlsSecretNameFieldIndex, err)
	}
	if err := mgr.GetFieldIndexer().IndexField(context.Background(),
		&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, certManagerTLSSecretFieldIndex,
		func(obj client.Object) []string {
			cr, ok := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry)
			if !ok {
				return nil
			}
			return certManagerIssuedSecretNamesForIndex(cr)
		}); err != nil {
		return fmt.Errorf("failed to index StrimziSchemaRegistry by %s: %w", certManagerTLSSecretFieldIndex, err)
	}

	b := ctrl.NewControllerManagedBy(mgr).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: 4,
			// Cap the per-item exponential failure backoff at 60s instead of
			// the client-go default 1000s. Dependency waits already return a
			// fixed requeue; this bounds genuinely unexpected API failures too.
			RateLimiter: workqueue.NewTypedMaxOfRateLimiter(
				workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](250*time.Millisecond, 60*time.Second),
				&workqueue.TypedBucketRateLimiter[reconcile.Request]{Limiter: rate.NewLimiter(rate.Limit(10), 100)},
			),
		}).
		For(&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}).
		Watches(
			&v1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.mapSecretToRequests),
			builder.WithPredicates(secretWatchPredicate()),
		).
		Watches(
			&kafka.Kafka{},
			handler.EnqueueRequestsFromMapFunc(r.kafkaWatchMapper()),
			builder.WithPredicates(kafkaWatchPredicate()),
		).
		Watches(
			&kafka.KafkaUser{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
				return r.mapStrimziResourceToRequests(ctx, obj, true)
			}),
		).
		Watches(
			&kafka.KafkaTopic{},
			handler.EnqueueRequestsFromMapFunc(r.mapKafkaTopicToRequests),
		).
		Watches(
			&kafka.KafkaNodePool{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
				return r.mapStrimziResourceToRequests(ctx, obj, false)
			}),
		)

	// Watch cert-manager Certificates only when the CRD is served: an informer
	// for a missing kind would prevent the controller from starting on clusters
	// without cert-manager. A cluster that installs cert-manager later picks the
	// watch up on the next operator restart; until then the reconciliation path
	// still reports CertManagerUnavailable.
	if certManagerAPIAvailable(mgr) {
		cert := &unstructured.Unstructured{}
		cert.SetGroupVersionKind(certManagerCertificateGVK)
		b = b.Watches(cert, handler.EnqueueRequestsFromMapFunc(r.certManagerWatchMapper()))
		r.certManagerWatchRegistered = true
	}

	return b.
		Owns(&apps.Deployment{}).
		Owns(&v1.Service{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Complete(r)
}

// updateInstanceCountMetric recomputes the instance count gauge from the list
// of StrimziSchemaRegistry CRs. Recomputing (instead of inc/dec bookkeeping)
// keeps the metric correct across operator restarts, CR deletions and missed
// events. It is called on every reconcile completion, on the early-return
// paths after creating or updating the Deployment/Service (without it
// the gauge lagged one reconcile behind after CR creation), and on the
// deletion paths; a List error is logged and ignored so it never fails
// reconciliation.
func (r *StrimziSchemaRegistryReconciler) updateInstanceCountMetric(ctx context.Context) {
	list := &strimziregistryoperatorv1beta1.StrimziSchemaRegistryList{}
	if err := r.List(ctx, list); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list StrimziSchemaRegistry CRs for the instance count metric")
		return
	}
	monitoring.StrimziSchemaRegistryCurrentInstanceCount.Set(float64(len(list.Items)))
}

// removeManagedFinalizers drops the no-op finalizers (current and legacy) left
// on CRs created by older releases. The operator no longer adds a finalizer:
// owner references already garbage-collect the managed resources, so the
// finalizer provided no cleanup while coupling CR deletion to operator
// availability. When no managed finalizer is present the helper performs
// no write, avoiding a reconcile hot loop; both are removed in a single update
// so a live upgraded CR never keeps a dangling finalizer.
func (r *StrimziSchemaRegistryReconciler) removeManagedFinalizers(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) error {
	changed := false
	for _, f := range []string{finalizer, legacyFinalizer} {
		if controllerutil.ContainsFinalizer(instance, f) {
			controllerutil.RemoveFinalizer(instance, f)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	logger.V(1).Info("Removing no-op finalizers", "Finalizers", instance.Finalizers)
	return r.Update(ctx, instance)
}

// handleTLSCertExpiry renews the operator-managed REST API TLS certificate
// (spec.securehttp with no custom tlssecretname) when it expires within
// tlsCertRenewalThreshold OR when the cluster CA that signed it has rotated
// (detected via the CA-version annotation recorded on the -tls secret,
// in every auth mode — not only mTLS). The renewed secret is updated in
// place and the deployment is rolled via a tlsVersion pod-template annotation
// so the JVM reloads the keystore. Custom TLS secrets are user-managed and
// never touched.
//
// It returns the immediate reconcile result (a short requeue when it took an
// action, which Reconcile propagates directly) plus the periodic recheck
// interval the caller must schedule on the final Reconcile result: without a
// standing requeue, an operator-managed certificate would only ever be
// checked when an unrelated watch event fires and could expire silently on a
// quiet cluster.
func (r *StrimziSchemaRegistryReconciler) handleTLSCertExpiry(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
) (ctrl.Result, time.Duration, error) {
	if !instance.Spec.SecureHTTP {
		return ctrl.Result{}, 0, nil
	}
	if isOrdinalHTTPS(instance) {
		if instance.Spec.Certificate != nil || instance.Spec.TLSSecretName != "" {
			return ctrl.Result{}, 0, nil
		}
		return r.handleOrdinalTLSCertExpiry(ctx, instance, logger, strimziClusterName)
	}
	if instance.Spec.TLSSecretName != "" {
		return ctrl.Result{}, 0, nil
	}
	tlsSecret := &v1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Name: instance.Name + tlsSecretSuffix, Namespace: instance.Namespace}, tlsSecret)
	if err != nil {
		if !errors.IsNotFound(err) {
			logger.Error(err, "Failed to get REST API TLS secret for expiry check")
			return ctrl.Result{}, 0, err
		}
		// createDeployment bootstraps the TLS secret on first reconcile, but
		// it never runs again once the Deployment exists. Recreate a manually
		// deleted secret (and roll the deployment) or the next pod restart
		// fails to mount it.
		result, err := r.recreateMissingTLSSecret(ctx, instance, logger, strimziClusterName)
		return result, 0, err
	}
	if _, ownerErr := r.ensureManagedBy(instance, tlsSecret, "Secret", ownershipPolicyRejectUnowned); ownerErr != nil {
		logger.Error(ownerErr, "Refusing to use a REST API TLS secret not owned by this StrimziSchemaRegistry")
		return ctrl.Result{}, 0, ownerErr
	}
	// renew when the cluster CA that signed the certificate has rotated,
	// independent of the Kafka auth mode and of the certificate's expiry
	// date. The signing CA cert secret's resourceVersion is recorded on the
	// -tls secret at creation/renewal; a mismatch means Strimzi rotated the
	// cluster CA and the REST API would keep serving a certificate signed by
	// the retired CA until the annual renewal window. A missing annotation
	// (secrets created before this tracking existed) also counts as changed,
	// converging legacy secrets on the first reconcile after an operator
	// upgrade.
	caCertSecret := &v1.Secret{}
	caKeySecret := &v1.Secret{}
	caChanged := false
	certFound := false
	keyFound := false
	caCertSecretName, caKeySecretName := r.resolveClusterCASecretNames(ctx, instance, strimziClusterName)
	err = r.Get(ctx, types.NamespacedName{Name: caCertSecretName, Namespace: instance.Namespace}, caCertSecret)
	switch {
	case err == nil:
		certFound = true
	case errors.IsNotFound(err):
		// The cluster CA secret is gone: the version cannot be compared, so
		// only the expiry-based renewal applies this pass.
		logger.Info("Cluster CA cert secret not found; skipping the CA-version renewal check",
			"Secret.Name", caCertSecretName)
	default:
		logger.Error(err, "Failed to get cluster CA cert secret for the CA-version renewal check")
		return ctrl.Result{}, 0, err
	}
	if certFound {
		err = r.Get(ctx, types.NamespacedName{Name: caKeySecretName, Namespace: instance.Namespace}, caKeySecret)
		switch {
		case err == nil:
			keyFound = true
		case errors.IsNotFound(err):
			logger.Info("Cluster CA key secret not found; using the cert version for the CA renewal check",
				"Secret.Name", caKeySecretName)
		default:
			logger.Error(err, "Failed to get cluster CA key secret for the CA-version renewal check")
			return ctrl.Result{}, 0, err
		}
	}
	if certFound {
		if recordedHash := tlsSecret.Annotations[caInputHashKey]; recordedHash != "" {
			var key *v1.Secret
			if keyFound {
				key = caKeySecret
			}
			caChanged = recordedHash != caInputDigest(caCertSecret, key)
		} else {
			// Legacy secrets recorded only the cert resourceVersion. Include
			// the key version when it exists so a cert-first/key-first skew
			// converges on the first reconcile after the upgrade.
			caChanged = tlsSecret.Annotations[CAVersionKey] != caCertSecret.ResourceVersion
			// Only compare the key version when it was recorded: adding the
			// key marker to every legacy secret would force a needless
			// renewal on upgrade. A key-first rotation of a legacy secret is
			// still caught as soon as the CA cert bundle changes, and every
			// secret written by this release records the key marker.
			if keyFound && tlsSecret.Annotations[caKeyVersionKey] != "" && !caChanged {
				caChanged = tlsSecret.Annotations[caKeyVersionKey] != caKeySecret.ResourceVersion
			}
		}
	}

	var renewReason string
	if caChanged {
		// CurrentCAKeyVersion is only meaningful when the key secret exists:
		// logging caKeySecret.ResourceVersion on the key-missing path emitted
		// an empty, confusing version.
		keyVersion := ""
		if keyFound {
			keyVersion = caKeySecret.ResourceVersion
		}
		logger.Info("Cluster CA inputs rotated; renewing the REST API TLS certificate",
			"ClusterCASecret", strimziClusterName+clusterCASuffix,
			"RecordedCAVersion", tlsSecret.Annotations[CAVersionKey],
			"CurrentCAVersion", caCertSecret.ResourceVersion,
			"RecordedCAKeyVersion", tlsSecret.Annotations[caKeyVersionKey],
			"CurrentCAKeyVersion", keyVersion)
		renewReason = fmt.Sprintf("cluster CA cert/key inputs for %s changed", strimziClusterName)
	} else if validationErr := validateManagedTLSSecret(tlsSecret); validationErr != nil {
		// malformed or tampered managed material must be regenerated in
		// place, not logged and skipped until the next source rotation.
		logger.Info("REST API TLS secret is invalid; regenerating it in place", "Reason", validationErr)
		renewReason = fmt.Sprintf("REST API TLS secret is invalid: %v", validationErr)
	} else {
		keystore := tlsSecret.Data["tls-keystore.jks"]
		password := tlsSecret.Data["keystore_password"]

		cp := certprocessor.NewCertProcessor(logger)
		notAfter, err := cp.KeystoreCertExpiry(ctx, keystore, string(password))
		switch {
		case err != nil:
			// a malformed certificate must be regenerated in place. The
			// structural JKS validation above already caught truncation and
			// password damage; this also covers an entry that decodes but has
			// no usable certificate.
			logger.Info("Failed to read REST API TLS certificate expiry; regenerating the secret", "Reason", err)
			renewReason = fmt.Sprintf("REST API TLS certificate is unusable: %v", err)
		case time.Until(notAfter) > tlsCertRenewalThreshold:
			// Valid outside the renewal window: schedule the next check so the
			// renewal happens on time even if no watch event ever fires again.
			// An already-expired or near-expiry certificate (time.Until <=
			// threshold) falls through to the renewal below.
			// No renewal is due, but the rollout for a previous renewal may
			// still be pending after a failed Deployment update: drive the
			// check from the tlsVersion pod-template annotation instead of
			// the secret's change markers, which already match here.
			patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, tlsVersionKey, tlsContentHashKey, secretDataHash(tlsSecret), tlsSecret.ResourceVersion, "REST API TLS secret")
			if err != nil {
				return ctrl.Result{}, 0, err
			}
			if patched {
				return ctrl.Result{RequeueAfter: time.Second}, 0, nil
			}
			return ctrl.Result{}, certRecheckInterval(notAfter), nil
		default:
			logger.Info("REST API TLS certificate is close to expiry, renewing",
				"NotAfter", notAfter.Format(time.RFC3339), "Threshold", tlsCertRenewalThreshold.String())
			renewReason = fmt.Sprintf("REST API TLS certificate expires at %s", notAfter.Format(time.RFC3339))
		}
	}

	newSecret, exists, err := r.createTLSSecret(instance, ctx, logger, strimziClusterName)
	if err != nil {
		logger.Error(err, "Failed to build renewed REST API TLS secret")
		return ctrl.Result{}, 0, err
	}
	if exists {
		err = r.Update(ctx, newSecret)
	} else {
		err = r.Create(ctx, newSecret)
	}
	if err != nil {
		logger.Error(err, "Failed to persist renewed REST API TLS secret")
		return ctrl.Result{}, 0, err
	}
	monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
	if r.Recorder != nil {
		r.Recorder.Eventf(instance, nil, v1.EventTypeNormal, "TLSCertificateRenewed", "RenewCertificate",
			"%s; renewed it and rolling the deployment", renewReason)
	}

	// Roll the deployment so the JVM reloads the renewed keystore. The
	// tlsVersion pod-template annotation changes on every renewal, forcing
	// a rollout even though the JKS secret itself did not change. The check
	// is driven from the pod-template annotation, so a Deployment update
	// that failed with a conflict is retried on the next reconcile.
	patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, tlsVersionKey, tlsContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "REST API TLS certificate renewal")
	if err != nil {
		logger.Error(err, "Failed to roll deployment after TLS certificate renewal")
		return ctrl.Result{}, 0, err
	}
	if !patched {
		return ctrl.Result{}, 0, nil
	}
	// The 1s requeue re-runs the expiry check after the renewal, so no
	// standing interval is needed here.
	return ctrl.Result{RequeueAfter: time.Second}, 0, nil
}

// certRecheckInterval returns how soon the REST API TLS certificate expiry
// must be checked again, given its NotAfter: jittered standing interval
// normally, but shortened to (remaining lifetime - renewal threshold) when the
// certificate would enter the renewal window sooner, so renewal still happens
// on time. The shortened value is deliberately not jittered: it is derived
// from the certificate lifetime, and delaying it could miss the window.
func certRecheckInterval(notAfter time.Time) time.Duration {
	interval := jitteredRecheckInterval(tlsCertRecheckInterval)
	// How long until the certificate enters the renewal window. Checking
	// sooner than the standing interval guarantees the renewal is observed
	// before the window opens even without any watch event.
	if untilWindow := time.Until(notAfter) - tlsCertRenewalThreshold; untilWindow > 0 && untilWindow < interval {
		interval = untilWindow
	}
	return interval
}

// recreateMissingTLSSecret rebuilds a deleted operator-managed REST API TLS
// secret and rolls the deployment so the JVM reloads the recreated keystore.
// It is a no-op before the Deployment exists: createDeployment bootstraps the
// secret on first reconcile.
func (r *StrimziSchemaRegistryReconciler) recreateMissingTLSSecret(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
) (ctrl.Result, error) {
	dep := &apps.Deployment{}
	if err := r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, dep); err != nil {
		if errors.IsNotFound(err) {
			// createDeployment bootstraps the TLS secret on first reconcile.
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get deployment for TLS secret recreation")
		return ctrl.Result{}, err
	}
	logger.Info("REST API TLS secret not found but the Deployment exists; recreating it", "Secret.Name", instance.Name+tlsSecretSuffix)
	newSecret, exists, err := r.createTLSSecret(instance, ctx, logger, strimziClusterName)
	if err != nil {
		logger.Error(err, "Failed to build replacement REST API TLS secret")
		return ctrl.Result{}, err
	}
	if exists {
		err = r.Update(ctx, newSecret)
	} else {
		err = r.Create(ctx, newSecret)
	}
	if err != nil {
		logger.Error(err, "Failed to persist replacement REST API TLS secret")
		return ctrl.Result{}, err
	}
	monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
	if r.Recorder != nil {
		r.Recorder.Eventf(instance, nil, v1.EventTypeNormal, "TLSSecretRecreated", "RecreateSecret",
			"REST API TLS secret %s was deleted; recreated it and rolling the deployment", instance.Name+tlsSecretSuffix)
	}
	// Roll the deployment so the JVM reloads the recreated keystore. The
	// check is driven from the tlsVersion pod-template annotation, so a
	// Deployment update that failed with a conflict is retried on the next
	// reconcile.
	patched, err := r.rollDeploymentForSecretData(ctx, instance, logger, tlsVersionKey, tlsContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "TLS secret recreation")
	if err != nil {
		logger.Error(err, "Failed to roll deployment after TLS secret recreation")
		return ctrl.Result{}, err
	}
	if !patched {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

// handleUserTLSSecretRotation rolls the Deployment when the user-provided REST
// API TLS secret (spec.tlssecretname) has been rotated. The Schema Registry JVM
// reads the JKS keystore once at startup, so a rotated secret must trigger a
// pod rollout: the secret's resourceVersion is recorded in the tlsVersion
// pod-template annotation at deployment create/update time and compared here.
// The handler is idempotent — once the annotation matches the current secret
// version, subsequent reconciles are no-ops. It is a no-op when the secret or
// the Deployment does not exist (the validation step reports a missing secret;
// createDeployment records the version at creation time).
func (r *StrimziSchemaRegistryReconciler) handleUserTLSSecretRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (ctrl.Result, error) {
	if !instance.Spec.SecureHTTP {
		return ctrl.Result{}, nil
	}
	if isOrdinalHTTPS(instance) {
		if instance.Spec.Certificate == nil {
			return ctrl.Result{}, nil
		}
		return r.handleOrdinalCertificateRotation(ctx, instance, logger)
	}
	if instance.Spec.TLSSecretName == "" {
		return ctrl.Result{}, nil
	}
	userSecret := &v1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Name: instance.Spec.TLSSecretName, Namespace: instance.Namespace}, userSecret)
	if err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get user-provided TLS secret for rotation check")
		return ctrl.Result{}, err
	}
	dep := &apps.Deployment{}
	err = r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, dep)
	if err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get deployment for user TLS secret rotation")
		return ctrl.Result{}, err
	}
	if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		logger.Error(err, "Refusing to roll a Deployment not owned by this StrimziSchemaRegistry")
		return ctrl.Result{}, err
	}
	// Regenerate the derived JKS secret when the user secret is a PEM
	// (kubernetes.io/tls) secret so the mounted material matches; the
	// tlsVersion rollout annotation continues to track the USER secret's
	// resourceVersion (roll once, then stable).
	if isPEMTLSSecret(userSecret) {
		if err := r.ensureDerivedJKSSecret(ctx, instance, userSecret, logger); err != nil {
			logger.Error(err, "Failed to regenerate derived JKS secret after user TLS secret rotation")
			return ctrl.Result{}, err
		}
	}
	current := ""
	currentHash := ""
	if dep.Spec.Template.Annotations != nil {
		current = dep.Spec.Template.Annotations[tlsVersionKey]
		currentHash = dep.Spec.Template.Annotations[tlsContentHashKey]
	}
	contentHash := secretDataHash(userSecret)
	upToDate := current == userSecret.ResourceVersion
	if currentHash != "" {
		upToDate = currentHash == contentHash
	}
	expectedMount := restAPITLSMountSecretName(instance, userSecret)
	currentMount := restAPITLSVolumeSecretName(dep)
	// The mount check runs even when the tlsVersion annotation matches: an
	// operator upgrade that changes the derived-secret naming (per-registry
	// <name>-<tlssecretname>-jks) must repoint the mounts and roll the pods
	// once even without a user-secret rotation. A deployment without a
	// secret-backed rest-api-tls volume has no mount to repoint and must not
	// be rolled on every reconcile (that would requeue forever).
	if upToDate && (currentMount == "" || currentMount == expectedMount) {
		return ctrl.Result{}, nil
	}
	base := dep.DeepCopy()
	// When the user secret shape changed (pre-built keystore ↔
	// kubernetes.io/tls) the Deployment mounts the wrong secret; repoint the
	// mounts and env refs at the expected one in the same update that rolls
	// the pods, so the rollout never runs with stale mounts.
	if currentMount != "" && currentMount != expectedMount {
		fixRestAPITLSMount(dep, expectedMount)
	}
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = make(map[string]string)
	}
	dep.Spec.Template.Annotations[tlsVersionKey] = userSecret.ResourceVersion
	dep.Spec.Template.Annotations[tlsContentHashKey] = contentHash
	if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
		logger.Error(err, "Failed to roll deployment after user TLS secret rotation")
		return ctrl.Result{}, err
	}
	monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
	logger.Info("Deployment rolled after user-provided TLS secret rotation",
		"Deployment.Name", instance.Name+deploySuffix, "Deployment.Namespace", instance.Namespace,
		"Secret.Name", instance.Spec.TLSSecretName)
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

// emitConfigOverriddenEvents records a Warning event for each spec.configuration
// key that was skipped because it is operator-managed.
func (r *StrimziSchemaRegistryReconciler) emitConfigOverriddenEvents(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, overridden []string) {
	if r.Recorder == nil {
		return
	}
	for _, key := range overridden {
		r.Recorder.Eventf(instance, nil, v1.EventTypeWarning, "ConfigKeyOverridden", "OverrideConfig",
			"configuration key %q is operator-managed and was ignored", key)
	}
}
