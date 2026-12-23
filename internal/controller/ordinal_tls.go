package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	monitoring "github.com/randsw/schema-registry-operator-strimzi/metrics"
	apps "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (r *StrimziSchemaRegistryReconciler) handleOrdinalTLSCertExpiry(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
) (ctrl.Result, time.Duration, error) {
	desiredCount := int(effectiveReplicas(instance))
	var minRecheck time.Duration
	requeue := false
	rolled := false

	for i := 0; i < desiredCount; i++ {
		depName := ordinalResourceName(instance, i)
		secretName := ordinalTLSSecretName(instance, i)
		dep := &apps.Deployment{}
		depExists := true
		if err := r.Get(ctx, types.NamespacedName{Name: depName, Namespace: instance.Namespace}, dep); err != nil {
			if errors.IsNotFound(err) {
				depExists = false
			} else {
				return ctrl.Result{}, 0, err
			}
		}
		tlsSecret := &v1.Secret{}
		err := r.Get(ctx, types.NamespacedName{Name: secretName, Namespace: instance.Namespace}, tlsSecret)
		if errors.IsNotFound(err) {
			if !depExists {
				continue
			}
			newSecret, exists, err := r.createOrdinalTLSSecret(instance, ctx, logger, strimziClusterName, i)
			if err != nil {
				return ctrl.Result{}, 0, err
			}
			if exists {
				err = r.Update(ctx, newSecret)
			} else {
				err = r.Create(ctx, newSecret)
			}
			if err != nil {
				return ctrl.Result{}, 0, err
			}
			monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
			if r.Recorder != nil {
				r.Recorder.Eventf(instance, nil, v1.EventTypeNormal, "TLSSecretRecreated", "RecreateSecret",
					"REST API TLS secret %s was deleted; recreated it and rolling ordinal Deployment %s", secretName, depName)
			}
			if depExists {
				if rolled {
					requeue = true
				} else {
					ready, err := r.ordinalRolloutReadyForChange(ctx, instance, i, logger)
					if err != nil {
						return ctrl.Result{}, 0, err
					}
					if ready {
						patched, err := r.rollDeploymentNamedForSecretData(ctx, instance, depName, logger,
							tlsVersionKey, tlsContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "ordinal TLS secret recreation")
						if err != nil {
							return ctrl.Result{}, 0, err
						}
						if patched {
							requeue = true
							rolled = true
						}
					} else {
						requeue = true
					}
				}
			}
			continue
		}
		if err != nil {
			return ctrl.Result{}, 0, err
		}
		if _, err := r.ensureManagedBy(instance, tlsSecret, "Secret", ownershipPolicyRejectUnowned); err != nil {
			return ctrl.Result{}, 0, err
		}

		renewReason, recheck, err := r.ordinalManagedTLSRenewalReason(ctx, instance, logger, strimziClusterName, tlsSecret, secretName)
		if err != nil {
			return ctrl.Result{}, 0, err
		}
		if renewReason == "" {
			if depExists && !rolled {
				ready, err := r.ordinalRolloutReadyForChange(ctx, instance, i, logger)
				if err != nil {
					return ctrl.Result{}, 0, err
				}
				if ready {
					patched, err := r.rollDeploymentNamedForSecretData(ctx, instance, depName, logger,
						tlsVersionKey, tlsContentHashKey, secretDataHash(tlsSecret), tlsSecret.ResourceVersion, "ordinal REST API TLS secret")
					if err != nil {
						return ctrl.Result{}, 0, err
					}
					if patched {
						requeue = true
						rolled = true
					}
				}
			}
			if recheck > 0 && (minRecheck == 0 || recheck < minRecheck) {
				minRecheck = recheck
			}
			continue
		}

		newSecret, exists, err := r.createOrdinalTLSSecret(instance, ctx, logger, strimziClusterName, i)
		if err != nil {
			return ctrl.Result{}, 0, err
		}
		if exists {
			err = r.Update(ctx, newSecret)
		} else {
			err = r.Create(ctx, newSecret)
		}
		if err != nil {
			return ctrl.Result{}, 0, err
		}
		monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
		if r.Recorder != nil {
			r.Recorder.Eventf(instance, nil, v1.EventTypeNormal, "TLSCertificateRenewed", "RenewCertificate",
				"%s; renewed ordinal TLS secret %s and rolling Deployment %s", renewReason, secretName, depName)
		}
		if depExists {
			if rolled {
				requeue = true
			} else {
				ready, err := r.ordinalRolloutReadyForChange(ctx, instance, i, logger)
				if err != nil {
					return ctrl.Result{}, 0, err
				}
				if ready {
					patched, err := r.rollDeploymentNamedForSecretData(ctx, instance, depName, logger,
						tlsVersionKey, tlsContentHashKey, secretDataHash(newSecret), newSecret.ResourceVersion, "ordinal REST API TLS certificate renewal")
					if err != nil {
						return ctrl.Result{}, 0, err
					}
					if patched {
						requeue = true
						rolled = true
					}
				} else {
					requeue = true
				}
			}
		}
	}
	if requeue {
		return ctrl.Result{RequeueAfter: time.Second}, 0, nil
	}
	return ctrl.Result{}, minRecheck, nil
}

func (r *StrimziSchemaRegistryReconciler) ordinalManagedTLSRenewalReason(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
	strimziClusterName string,
	tlsSecret *v1.Secret,
	secretName string,
) (string, time.Duration, error) {
	caCertSecret := &v1.Secret{}
	caKeySecret := &v1.Secret{}
	caChanged := false
	certFound := false
	keyFound := false
	caCertSecretName, caKeySecretName := r.resolveClusterCASecretNames(ctx, instance, strimziClusterName)
	err := r.Get(ctx, types.NamespacedName{Name: caCertSecretName, Namespace: instance.Namespace}, caCertSecret)
	switch {
	case err == nil:
		certFound = true
	case errors.IsNotFound(err):
	default:
		return "", 0, err
	}
	if certFound {
		err = r.Get(ctx, types.NamespacedName{Name: caKeySecretName, Namespace: instance.Namespace}, caKeySecret)
		switch {
		case err == nil:
			keyFound = true
		case errors.IsNotFound(err):
		default:
			return "", 0, err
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
			caChanged = tlsSecret.Annotations[CAVersionKey] != caCertSecret.ResourceVersion
			if keyFound && tlsSecret.Annotations[caKeyVersionKey] != "" && !caChanged {
				caChanged = tlsSecret.Annotations[caKeyVersionKey] != caKeySecret.ResourceVersion
			}
		}
	}
	if caChanged {
		return fmt.Sprintf("cluster CA cert/key inputs for %s changed", strimziClusterName), 0, nil
	}
	if validationErr := validateManagedTLSSecret(tlsSecret); validationErr != nil {
		logger.Info("Ordinal REST API TLS secret is invalid; regenerating it in place", "Secret.Name", secretName, "Reason", validationErr)
		return fmt.Sprintf("REST API TLS secret %s is invalid: %v", secretName, validationErr), 0, nil
	}
	cp := certprocessor.NewCertProcessor(logger)
	notAfter, err := cp.KeystoreCertExpiry(ctx, tlsSecret.Data["tls-keystore.jks"], string(tlsSecret.Data["keystore_password"]))
	if err != nil {
		logger.Info("Failed to read ordinal REST API TLS certificate expiry; regenerating the secret", "Secret.Name", secretName, "Reason", err)
		return fmt.Sprintf("REST API TLS certificate in %s is unusable: %v", secretName, err), 0, nil
	}
	if time.Until(notAfter) <= tlsCertRenewalThreshold {
		logger.Info("Ordinal REST API TLS certificate is close to expiry, renewing",
			"Secret.Name", secretName, "NotAfter", notAfter.Format(time.RFC3339), "Threshold", tlsCertRenewalThreshold.String())
		return fmt.Sprintf("REST API TLS certificate in %s expires at %s", secretName, notAfter.Format(time.RFC3339)), 0, nil
	}
	return "", certRecheckInterval(notAfter), nil
}

func (r *StrimziSchemaRegistryReconciler) handleOrdinalCertificateRotation(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (ctrl.Result, error) {
	if instance.Spec.Certificate == nil {
		return ctrl.Result{}, nil
	}
	desiredCount := int(effectiveReplicas(instance))
	requeue := false
	for i := 0; i < desiredCount; i++ {
		depName := ordinalResourceName(instance, i)
		userSecretName := certManagerTLSSecretNameForOrdinal(instance, i)
		userSecret := &v1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Name: userSecretName, Namespace: instance.Namespace}, userSecret); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return ctrl.Result{}, err
		}
		expectedMount := userSecretName
		if isPEMTLSSecret(userSecret) {
			derivedName := ordinalDerivedJKSSecretName(instance, i)
			if err := r.ensureDerivedJKSSecretNamed(ctx, instance, userSecret, derivedName, logger); err != nil {
				return ctrl.Result{}, err
			}
			expectedMount = derivedName
		}
		dep := &apps.Deployment{}
		if err := r.Get(ctx, types.NamespacedName{Name: depName, Namespace: instance.Namespace}, dep); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return ctrl.Result{}, err
		}
		if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
			return ctrl.Result{}, err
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
		currentMount := restAPITLSVolumeSecretName(dep)
		if upToDate && (currentMount == "" || currentMount == expectedMount) {
			continue
		}
		ready, err := r.ordinalRolloutReadyForChange(ctx, instance, i, logger)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !ready {
			// An earlier ordinal is still rolling; defer this ordinal until
			// the next reconcile after that rollout completes.
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		base := dep.DeepCopy()
		if currentMount != "" && currentMount != expectedMount {
			fixRestAPITLSMount(dep, expectedMount)
		}
		if dep.Spec.Template.Annotations == nil {
			dep.Spec.Template.Annotations = map[string]string{}
		}
		dep.Spec.Template.Annotations[tlsVersionKey] = userSecret.ResourceVersion
		dep.Spec.Template.Annotations[tlsContentHashKey] = contentHash
		if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, err
		}
		monitoring.StrimziSchemaRegistrySecretRotationTotal.Inc()
		logger.Info("Ordinal Deployment rolled after cert-manager TLS secret rotation",
			"Deployment.Name", depName, "Secret.Name", userSecretName)
		// Patch only one ordinal per reconcile; the next ordinal is rolled
		// after this one's rollout generation is ready.
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if requeue {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	return ctrl.Result{}, nil
}

func certManagerCertificateForDeletion(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) *unstructured.Unstructured {
	cert := &unstructured.Unstructured{}
	cert.SetGroupVersionKind(certManagerCertificateGVK)
	cert.SetName(certManagerCertificateNameForOrdinal(instance, ordinal))
	cert.SetNamespace(instance.Namespace)
	return cert
}

// rotateDeploymentNameList returns the Deployment names that shared-secret
// rotation handlers must roll: all ordinal Deployments in ordinal mode, or
// the single Deployment otherwise.
func workloadDeploymentNames(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) []string {
	if !isOrdinalHTTPS(instance) {
		return []string{instance.Name + deploySuffix}
	}
	names := make([]string, 0, effectiveReplicas(instance))
	for i := 0; i < int(effectiveReplicas(instance)); i++ {
		names = append(names, ordinalResourceName(instance, i))
	}
	return names
}

// rollDeploymentNamedForSecretData is the content-aware rollout patcher for
// one named Deployment. It is the ordinal-aware core of
// rollDeploymentForSecretData.
func (r *StrimziSchemaRegistryReconciler) rollDeploymentNamedForSecretData(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	deploymentName string,
	logger logr.Logger,
	versionKey, contentHashKey, contentHash, secretVersion, reason string,
) (bool, error) {
	dep := &apps.Deployment{}
	if err := r.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: instance.Namespace}, dep); err != nil {
		if errors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if _, err := r.ensureManagedBy(instance, dep, "Deployment", ownershipPolicyRejectUnowned); err != nil {
		return false, err
	}
	currentHash := ""
	currentVersion := ""
	if dep.Spec.Template.Annotations != nil {
		currentHash = dep.Spec.Template.Annotations[contentHashKey]
		currentVersion = dep.Spec.Template.Annotations[versionKey]
	}
	if contentHash != "" && currentHash != "" {
		if currentHash == contentHash {
			return false, nil
		}
	} else if currentVersion == secretVersion {
		return false, nil
	}
	base := dep.DeepCopy()
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = make(map[string]string)
	}
	if contentHash != "" {
		dep.Spec.Template.Annotations[contentHashKey] = contentHash
	}
	dep.Spec.Template.Annotations[versionKey] = secretVersion
	if err := r.Patch(ctx, dep, client.MergeFrom(base)); err != nil {
		return false, err
	}
	logger.Info("Deployment rolled after "+reason,
		"Deployment.Name", deploymentName, "Deployment.Namespace", instance.Namespace,
		"Annotation", versionKey, "Secret.Version", secretVersion, "ContentHash", contentHash)
	return true, nil
}
