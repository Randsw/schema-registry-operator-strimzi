package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	monitoring "github.com/randsw/schema-registry-operator-strimzi/metrics"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type ordinalWorkloadInputs struct {
	kafkaBootstrapServer    string
	kafkaClusterName        string
	auth                    kafkaAuth
	jksResourceVersion      string
	jksContentHash          string
	saslUserResourceVersion string
	saslUserContentHash     string
}

func (r *StrimziSchemaRegistryReconciler) prepareOrdinalWorkloadInputs(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (*ordinalWorkloadInputs, error) {
	kafkaBootstrapServer, kafkaClusterName, err := r.getKafkaBootstrapServers(instance, ctx, logger)
	if err != nil {
		return nil, err
	}
	kafkaUser, err := r.getKafkaUser(instance, ctx)
	if err != nil {
		return nil, err
	}
	auth, err := resolveKafkaAuth(instance, kafkaUser)
	if err != nil {
		return nil, err
	}
	inputs := &ordinalWorkloadInputs{
		kafkaBootstrapServer: kafkaBootstrapServer,
		kafkaClusterName:     kafkaClusterName,
		auth:                 auth,
	}
	if auth.NeedsTruststore || auth.NeedsKeystore {
		secret, created, err := r.createSecret(instance, ctx, logger, kafkaClusterName, nil, nil, auth)
		if err != nil {
			return nil, err
		}
		if secret != nil {
			if created {
				if err := r.persistJKSSecret(ctx, secret); err != nil {
					return nil, err
				}
			}
			inputs.jksResourceVersion = secret.ResourceVersion
			inputs.jksContentHash = secretDataHash(secret)
		}
	}
	if clientAuthNeedsTruststoreSecret(instance, auth) {
		clientAuthSecret, _, err := r.ensureClientAuthTruststoreSecret(instance, ctx, logger, kafkaClusterName)
		if err != nil {
			return nil, err
		}
		if clientAuthSecret != nil {
			inputs.jksResourceVersion = clientAuthSecret.ResourceVersion
			inputs.jksContentHash = secretDataHash(clientAuthSecret)
		}
	}
	if auth.NeedsSASL {
		saslSecret, err := r.getSASLUserSecret(instance, ctx, logger)
		if err != nil {
			return nil, err
		}
		inputs.saslUserResourceVersion = saslSecret.ResourceVersion
		inputs.saslUserContentHash = secretDataHash(saslSecret)
	}
	return inputs, nil
}

// ensureOrdinalTLSMaterial ensures the per-ordinal REST TLS secret (or the
// cert-manager-derived JKS secret) exists and returns the secret the ordinal
// Deployment mounts plus its rollout markers.
func (r *StrimziSchemaRegistryReconciler) ensureOrdinalTLSMaterial(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	clusterName string,
	ordinal int,
	logger logr.Logger,
) (mountSecretName, tlsResourceVersion, tlsContentHash string, changed bool, err error) {
	if instance.Spec.Certificate != nil {
		certSecretName := certManagerTLSSecretNameForOrdinal(instance, ordinal)
		certSecret := &v1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: certSecretName, Namespace: instance.Namespace}, certSecret); err != nil {
			if errors.IsNotFound(err) {
				return "", "", "", false, newDependencyNotReadyError("cert-manager secret %s/%s not found; waiting for certificate issuance",
					instance.Namespace, certSecretName)
			}
			return "", "", "", false, err
		}
		if msg := validateOrdinalPEMTLSSecret(instance, ordinal, certSecret); msg != "" {
			return "", "", "", false, newInvalidSpecError("InvalidTLSSecret", "%s", msg)
		}
		mountSecretName = certSecretName
		if isPEMTLSSecret(certSecret) {
			derivedName := ordinalDerivedJKSSecretName(instance, ordinal)
			if err := r.ensureDerivedJKSSecretNamed(ctx, instance, certSecret, derivedName, logger); err != nil {
				return "", "", "", false, err
			}
			mountSecretName = derivedName
		}
		return mountSecretName, certSecret.ResourceVersion, secretDataHash(certSecret), false, nil
	}

	if instance.Spec.TLSSecretName != "" {
		return "", "", "", false, fmt.Errorf("multi-replica HTTPS cannot use the shared spec.tlssecretname %q", instance.Spec.TLSSecretName)
	}

	secretName := ordinalTLSSecretName(instance, ordinal)
	existing := &v1.Secret{}
	err = r.Get(ctx, types.NamespacedName{Name: secretName, Namespace: instance.Namespace}, existing)
	if errors.IsNotFound(err) {
		secret, exists, err := r.createOrdinalTLSSecret(instance, ctx, logger, clusterName, ordinal)
		if err != nil {
			return "", "", "", false, err
		}
		if exists {
			if err := r.Update(ctx, secret); err != nil {
				return "", "", "", false, err
			}
		} else if err := r.Create(ctx, secret); err != nil {
			return "", "", "", false, err
		}
		logger.Info("Created ordinal REST API TLS secret", "Secret.Name", secretName)
		return secret.Name, secret.ResourceVersion, secretDataHash(secret), true, nil
	}
	if err != nil {
		return "", "", "", false, err
	}
	if _, err := r.ensureManagedBy(instance, existing, "Secret", ownershipPolicyRejectUnowned); err != nil {
		return "", "", "", false, err
	}
	return existing.Name, existing.ResourceVersion, secretDataHash(existing), false, nil
}

func validateOrdinalPEMTLSSecret(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int, secret *v1.Secret) string {
	name := certManagerTLSSecretNameForOrdinal(instance, ordinal)
	if secret == nil {
		return fmt.Sprintf("cert-manager secret %q not found", name)
	}
	if !hasPEMTLSSecretKeys(secret) {
		return fmt.Sprintf("cert-manager secret %q does not contain PEM tls.crt/tls.key material", name)
	}
	var missing []string
	for _, key := range []string{"tls.crt", "tls.key"} {
		if len(secret.Data[key]) == 0 {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return fmt.Sprintf("cert-manager secret %q is missing required key(s) or has empty values: %s", name, strings.Join(missing, ", "))
	}
	if msg := pemTLSSecretMaterialError(name, secret); msg != "" {
		return msg
	}
	derived := ordinalDerivedJKSSecretName(instance, ordinal)
	if len(derived) > 253 {
		return fmt.Sprintf("cert-manager secret %q would be converted into derived secret %q whose name exceeds the Kubernetes 253-character object-name limit", name, derived)
	}
	return ""
}

func (r *StrimziSchemaRegistryReconciler) desiredOrdinalDeployment(
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ordinal int,
	inputs *ordinalWorkloadInputs,
	tlsSecretName, tlsResourceVersion, tlsContentHash string,
	logger logr.Logger,
) (*apps.Deployment, []string, error) {
	dep, overridden, err := r.buildDeploymentSpecWithOrdinal(instance, inputs.kafkaBootstrapServer, inputs.kafkaClusterName,
		inputs.jksResourceVersion, inputs.saslUserResourceVersion, tlsResourceVersion, tlsSecretName, inputs.auth, &ordinal, logger)
	if err != nil {
		return nil, nil, err
	}
	applyContentHashMarkers(dep, inputs.jksContentHash, inputs.saslUserContentHash, tlsContentHash)
	return dep, overridden, nil
}

func (r *StrimziSchemaRegistryReconciler) reconcileOrdinalDeployment(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ordinal int,
	desired *apps.Deployment,
	logger logr.Logger,
) (*apps.Deployment, bool, bool, error) {
	existing := &apps.Deployment{}
	err := r.Get(ctx, types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}, existing)
	if errors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil {
			return nil, false, false, err
		}
		logger.Info("Created ordinal Deployment", "Deployment.Name", desired.Name)
		return desired, true, true, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	if _, err := r.ensureManagedBy(instance, existing, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		return nil, false, false, err
	}
	if existing.Spec.Selector == nil || !equality.Semantic.DeepEqual(existing.Spec.Selector.MatchLabels, desired.Spec.Selector.MatchLabels) {
		if err := r.Delete(ctx, existing, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !errors.IsNotFound(err) {
			return nil, false, false, err
		}
		if err := r.Create(ctx, desired); err != nil {
			return nil, false, false, err
		}
		return desired, true, true, nil
	}
	updated := desired.DeepCopy()
	for _, key := range []string{
		jksVersionKey, tlsVersionKey, saslUserVersionKey,
		jksContentHashKey, tlsContentHashKey, saslUserContentHashKey,
	} {
		preservePodTemplateAnnotation(existing, updated, key)
	}
	existingHash := existing.Annotations[keyPrefix+"/specHash"]
	desiredHash := updated.Annotations[keyPrefix+"/specHash"]
	labelsDrifted := !equality.Semantic.DeepEqual(existing.Labels, updated.Labels)
	specDrift := deploymentSpecDrifted(existing, updated, true)
	if existingHash == desiredHash && !labelsDrifted && !specDrift {
		return existing, false, false, nil
	}
	base := existing.DeepCopy()
	existing.Spec.Replicas = updated.Spec.Replicas
	if specDrift {
		existing.Spec.Template = *updated.Spec.Template.DeepCopy()
	}
	existing.Labels = updated.Labels
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	existing.Annotations[keyPrefix+"/specHash"] = desiredHash
	if err := r.Patch(ctx, existing, client.MergeFrom(base)); err != nil {
		return nil, false, false, err
	}
	monitoring.StrimziSchemaRegistryDeploymentUpdateTotal.Inc()
	logger.Info("Updated ordinal Deployment", "Deployment.Name", desired.Name)
	return existing, false, true, nil
}

func ordinalDeploymentTerminated(dep *apps.Deployment) bool {
	if dep == nil {
		return true
	}
	return dep.Status.Replicas == 0 && dep.Status.ReadyReplicas == 0
}

func (r *StrimziSchemaRegistryReconciler) deleteOrdinalResources(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ordinal int,
	logger logr.Logger,
) error {
	svc := &v1.Service{}
	svcKey := types.NamespacedName{Name: ordinalResourceName(instance, ordinal), Namespace: instance.Namespace}
	if err := r.Get(ctx, svcKey, svc); err == nil {
		if _, err := r.ensureManagedBy(instance, svc, "Service", ownershipPolicyRejectUnowned); err != nil {
			return err
		}
		if err := r.Delete(ctx, svc); err != nil && !errors.IsNotFound(err) {
			return err
		}
	} else if !errors.IsNotFound(err) {
		return err
	}

	// Always look for the ordinal Certificate, regardless of the current spec:
	// disabling spec.certificate or switching topology must clean up the
	// previously owned Certificate instead of leaking it.
	cert := certManagerCertificateForDeletion(instance, ordinal)
	if err := r.Get(ctx, client.ObjectKey{Name: cert.GetName(), Namespace: cert.GetNamespace()}, cert); err == nil {
		if _, err := r.ensureManagedBy(instance, cert, "Certificate", ownershipPolicyRejectUnowned); err != nil {
			return err
		}
		if err := r.Delete(ctx, cert); err != nil && !errors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			return err
		}
	} else if err != nil && !errors.IsNotFound(err) && !meta.IsNoMatchError(err) {
		return err
	}

	for _, name := range []string{ordinalTLSSecretName(instance, ordinal), ordinalDerivedJKSSecretName(instance, ordinal)} {
		secret := &v1.Secret{}
		err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: instance.Namespace}, secret)
		if errors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !controllerOwnerMatches(instance, secret) {
			continue
		}
		if err := r.Delete(ctx, secret); err != nil && !errors.IsNotFound(err) {
			return err
		}
		logger.Info("Deleted ordinal TLS secret after termination", "Secret.Name", name)
	}
	return nil
}

// ordinalScaleDown processes the highest stale ordinal Deployment: scale it to
// zero, wait until it has terminated, then delete its Service, Certificate and
// owned Secrets. It returns handled=true when it acted (with a short requeue).
func (r *StrimziSchemaRegistryReconciler) ordinalScaleDown(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	desiredCount int,
	logger logr.Logger,
) (bool, ctrl.Result, error) {
	list := &apps.DeploymentList{}
	if err := r.List(ctx, list, client.InNamespace(instance.Namespace), client.MatchingLabels{"app": instance.Name}); err != nil {
		return false, ctrl.Result{}, err
	}
	var stale []apps.Deployment
	for i := range list.Items {
		dep := &list.Items[i]
		index, ok := ordinalIndexFromName(instance, dep.Name)
		if !ok || index < desiredCount {
			continue
		}
		if !controllerOwnerMatches(instance, dep) {
			continue
		}
		stale = append(stale, *dep)
	}
	if len(stale) == 0 {
		return false, ctrl.Result{}, nil
	}
	sort.Slice(stale, func(i, j int) bool {
		iIdx, _ := ordinalIndexFromName(instance, stale[i].Name)
		jIdx, _ := ordinalIndexFromName(instance, stale[j].Name)
		return iIdx > jIdx
	})
	dep := &stale[0]
	index, _ := ordinalIndexFromName(instance, dep.Name)
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		base := dep.DeepCopy()
		dep.Spec.Replicas = ptrInt32(0)
		if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
			return false, ctrl.Result{}, err
		}
		logger.Info("Scaling down stale ordinal Deployment to zero", "Deployment.Name", dep.Name, "Ordinal", index)
		return true, ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if !ordinalDeploymentTerminated(dep) {
		logger.Info("Waiting for stale ordinal Deployment termination before deleting its resources",
			"Deployment.Name", dep.Name, "ReadyReplicas", dep.Status.ReadyReplicas, "Replicas", dep.Status.Replicas)
		return true, ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if err := r.deleteOrdinalResources(ctx, instance, index, logger); err != nil {
		return false, ctrl.Result{}, err
	}
	if err := r.Delete(ctx, dep, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !errors.IsNotFound(err) {
		return false, ctrl.Result{}, err
	}
	logger.Info("Deleted terminated stale ordinal Deployment", "Deployment.Name", dep.Name, "Ordinal", index)
	return true, ctrl.Result{RequeueAfter: time.Second}, nil
}

func ptrInt32(v int32) *int32 { return &v }

// cleanupLegacySingleDeployment scales down and removes the legacy
// single-Deployment workload when a CR transitions to the ordinal topology.
func (r *StrimziSchemaRegistryReconciler) cleanupLegacySingleDeployment(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (bool, ctrl.Result, error) {
	dep := &apps.Deployment{}
	err := r.Get(ctx, types.NamespacedName{Name: instance.Name + deploySuffix, Namespace: instance.Namespace}, dep)
	if errors.IsNotFound(err) {
		return false, ctrl.Result{}, nil
	}
	if err != nil {
		return false, ctrl.Result{}, err
	}
	if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		return false, ctrl.Result{}, err
	}
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		base := dep.DeepCopy()
		dep.Spec.Replicas = ptrInt32(0)
		if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
			return false, ctrl.Result{}, err
		}
		logger.Info("Scaling down single Deployment while transitioning to ordinal HTTPS topology", "Deployment.Name", dep.Name)
		return true, ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if !ordinalDeploymentTerminated(dep) {
		return true, ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if err := r.Delete(ctx, dep, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !errors.IsNotFound(err) {
		return false, ctrl.Result{}, err
	}
	logger.Info("Deleted single Deployment after transitioning to ordinal HTTPS topology", "Deployment.Name", dep.Name)
	return true, ctrl.Result{RequeueAfter: time.Second}, nil
}

// convergeOrdinalWorkload reconciles the per-ordinal Deployments, headless
// Services and TLS Secrets for a secure HTTP multi-replica CR.
