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
	"context"
	"errors"
	"fmt"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// certManagerCertificateGVK is the cert-manager Certificate identity. The
// operator uses unstructured objects so it does not take a dependency on the
// cert-manager Go modules, and so a cluster without the cert-manager CRDs can
// still install and run the operator.
var certManagerCertificateGVK = schema.GroupVersionKind{
	Group:   "cert-manager.io",
	Version: "v1",
	Kind:    "Certificate",
}

// certManagerUnavailableError marks the "cert-manager is not installed"
// condition: the Certificate CRD is absent. Reconcile reports it as a terminal
// status (CertManagerUnavailable) with a low-frequency requeue instead of an
// error backoff storm.
type certManagerUnavailableError struct {
	cause error
}

func (e *certManagerUnavailableError) Error() string {
	return fmt.Sprintf("cert-manager Certificate API is not available: %v; install cert-manager or use spec.tlssecretname / operator-managed TLS instead", e.cause)
}

func (e *certManagerUnavailableError) Unwrap() error { return e.cause }

func isCertManagerUnavailable(err error) bool {
	var target *certManagerUnavailableError
	return errors.As(err, &target)
}

func newCertManagerUnavailableError(err error) error {
	return &certManagerUnavailableError{cause: err}
}

// certManagerCertificateName is the Certificate resource name: the CR name.
func certManagerCertificateName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) string {
	return instance.Name
}

// desiredCertificate renders the cert-manager Certificate for this CR.
func desiredCertificate(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) (*unstructured.Unstructured, error) {
	return desiredCertificateWithOrdinal(instance, nil)
}

// desiredCertificateForOrdinal renders the cert-manager Certificate for one
// ordinal replica in the multi-replica HTTPS topology. Its dnsNames carry the
// per-ordinal headless-Service SANs plus the shared client-Service SANs and
// any user-supplied extra DNS names.
func desiredCertificateForOrdinal(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) (*unstructured.Unstructured, error) {
	return desiredCertificateWithOrdinal(instance, &ordinal)
}

func desiredCertificateWithOrdinal(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal *int) (*unstructured.Unstructured, error) {
	cfg := instance.Spec.Certificate
	if cfg == nil {
		return nil, fmt.Errorf("spec.certificate is not set")
	}

	dnsNames := sharedServiceDNSNames(instance)
	certificateName := certManagerCertificateName(instance)
	secretName := certManagerTLSSecretName(instance)
	if ordinal != nil {
		ordinalNames := ordinalReplicaDNSNames(instance, *ordinal)
		dnsNames = append(ordinalNames, dnsNames...)
		certificateName = certManagerCertificateNameForOrdinal(instance, *ordinal)
		secretName = certManagerTLSSecretNameForOrdinal(instance, *ordinal)
	}
	seen := make(map[string]struct{}, len(dnsNames)+len(cfg.DNSNames))
	for _, name := range dnsNames {
		seen[name] = struct{}{}
	}
	for _, name := range cfg.DNSNames {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		dnsNames = append(dnsNames, name)
	}
	dnsValues := make([]interface{}, 0, len(dnsNames))
	for _, name := range dnsNames {
		dnsValues = append(dnsValues, name)
	}

	kind := cfg.IssuerRef.Kind
	if kind == "" {
		kind = "Issuer"
	}
	issuerRef := map[string]interface{}{
		"name": cfg.IssuerRef.Name,
		"kind": kind,
	}
	spec := map[string]interface{}{
		"secretName": secretName,
		"issuerRef":  issuerRef,
		"dnsNames":   dnsValues,
	}
	if cfg.Duration != nil {
		spec["duration"] = cfg.Duration.Duration.String()
	}
	if cfg.RenewBefore != nil {
		spec["renewBefore"] = cfg.RenewBefore.Duration.String()
	}

	cert := &unstructured.Unstructured{}
	cert.SetGroupVersionKind(certManagerCertificateGVK)
	cert.SetName(certificateName)
	cert.SetNamespace(instance.Namespace)
	cert.Object["spec"] = spec
	return cert, nil
}

// reconcileCertificate creates or updates the cert-manager Certificate and
// reports whether it is Ready. The caller gates the Deployment on this so a
// pod never mounts a secret that cert-manager has not issued yet.
func (r *StrimziSchemaRegistryReconciler) reconcileCertificate(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (bool, error) {
	desired, err := desiredCertificate(instance)
	if err != nil {
		return false, err
	}
	return r.reconcileCertificateResource(ctx, instance, desired, logger)
}

// reconcileCertificates reconciles one Certificate in single-Deployment mode,
// or one Certificate per ordinal in the multi-replica HTTPS topology. It
// reports Ready only when every required Certificate is Ready.
func (r *StrimziSchemaRegistryReconciler) reconcileCertificates(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) (bool, error) {
	if !isOrdinalHTTPS(instance) {
		return r.reconcileCertificate(ctx, instance, logger)
	}
	allReady := true
	for i := 0; i < int(effectiveReplicas(instance)); i++ {
		desired, err := desiredCertificateForOrdinal(instance, i)
		if err != nil {
			return false, err
		}
		ready, err := r.reconcileCertificateResource(ctx, instance, desired, logger)
		if err != nil {
			return false, err
		}
		if !ready {
			allReady = false
		}
	}
	return allReady, nil
}

func (r *StrimziSchemaRegistryReconciler) reconcileCertificateResource(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	desired *unstructured.Unstructured,
	logger logr.Logger,
) (bool, error) {
	key := types.NamespacedName{Name: desired.GetName(), Namespace: desired.GetNamespace()}

	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(certManagerCertificateGVK)
	err := r.Get(ctx, key, existing)
	switch {
	case err == nil:
		if _, ownerErr := r.ensureManagedBy(instance, existing, "Certificate", ownershipPolicyRejectUnowned); ownerErr != nil {
			return false, ownerErr
		}
		desiredSpec, _, _ := unstructured.NestedMap(desired.Object, "spec")
		existingSpec, _, _ := unstructured.NestedMap(existing.Object, "spec")
		if !equality.Semantic.DeepEqual(desiredSpec, existingSpec) {
			logger.Info("Updating cert-manager Certificate to match the spec", "Certificate.Name", existing.GetName())
			existing.Object["spec"] = desiredSpec
			if updateErr := r.Update(ctx, existing); updateErr != nil {
				if meta.IsNoMatchError(updateErr) {
					return false, newCertManagerUnavailableError(updateErr)
				}
				return false, updateErr
			}
			// cert-manager will reissue; report not-ready until the watch
			// observes the new Ready condition.
			return false, nil
		}
		return certificateIsReady(existing), nil
	case meta.IsNoMatchError(err):
		return false, newCertManagerUnavailableError(err)
	case apierrors.IsNotFound(err):
		if ownerErr := ctrl.SetControllerReference(instance, desired, r.Scheme); ownerErr != nil {
			return false, fmt.Errorf("failed to set the controller reference on Certificate %s/%s: %w",
				desired.GetNamespace(), desired.GetName(), ownerErr)
		}
		if createErr := r.Create(ctx, desired); createErr != nil {
			if meta.IsNoMatchError(createErr) {
				return false, newCertManagerUnavailableError(createErr)
			}
			return false, createErr
		}
		secretName, _, _ := unstructured.NestedString(desired.Object, "spec", "secretName")
		logger.Info("Created cert-manager Certificate", "Certificate.Name", desired.GetName(), "Secret.Name", secretName)
		return false, nil
	default:
		return false, err
	}
}

// certificateIsReady reads the cert-manager Ready condition from an
// unstructured Certificate.
func certificateIsReady(cert *unstructured.Unstructured) bool {
	conditions, found, err := unstructured.NestedSlice(cert.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}
	generation := cert.GetGeneration()
	for _, raw := range conditions {
		condition, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		if condition["type"] != "Ready" || condition["status"] != "True" {
			continue
		}
		if generation > 0 {
			observed, ok := unstructuredInt64(condition["observedGeneration"])
			if !ok || observed < generation {
				continue
			}
		}
		return true
	}
	return false
}

// unstructuredInt64 converts numeric unstructured condition fields to int64.
func unstructuredInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case int32:
		return int64(v), true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	default:
		return 0, false
	}
}

// mapCertificateToRequests maps a cert-manager Certificate event back to its
// owning CR via the controller owner reference.
func (r *StrimziSchemaRegistryReconciler) mapCertificateToRequests(ctx context.Context, obj client.Object) []reconcile.Request {
	owner := metav1.GetControllerOf(obj)
	if owner == nil ||
		owner.Kind != "StrimziSchemaRegistry" ||
		owner.APIVersion != strimziregistryoperatorv1beta1.GroupVersion.String() {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{Name: owner.Name, Namespace: obj.GetNamespace()},
	}}
}

// certManagerWatchMapper is the accessor used by SetupWithManager; kept
// separate so tests can exercise the mapper without a manager.
func (r *StrimziSchemaRegistryReconciler) certManagerWatchMapper() func(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.mapCertificateToRequests
}

// certManagerAPIAvailable reports whether the cert-manager Certificate CRD is
// served. The watch is only registered when it is, because an informer for a
// missing kind prevents the controller from starting.
func certManagerAPIAvailable(mgr ctrl.Manager) bool {
	_, err := mgr.GetRESTMapper().RESTMapping(certManagerCertificateGVK.GroupKind(), certManagerCertificateGVK.Version)
	return err == nil
}

// desiredCertificateNames returns the Certificates that should exist for the
// current CR spec/topology.
func desiredCertificateNames(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) map[string]struct{} {
	names := map[string]struct{}{}
	if instance.Spec.Certificate == nil {
		return names
	}
	if isOrdinalHTTPS(instance) {
		for i := 0; i < int(effectiveReplicas(instance)); i++ {
			names[certManagerCertificateNameForOrdinal(instance, i)] = struct{}{}
		}
		return names
	}
	names[certManagerCertificateName(instance)] = struct{}{}
	return names
}

// gcObsoleteCertificates deletes cert-manager Certificates controlled by this
// CR that are outside the desired set (for example after cert-manager is
// disabled or the topology switches between single and ordinal). It is best
// effort hygiene and never touches user/foreign Certificates.
func (r *StrimziSchemaRegistryReconciler) gcObsoleteCertificates(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	logger logr.Logger,
) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(certManagerCertificateGVK.GroupVersion().WithKind("CertificateList"))
	if err := r.List(ctx, list, client.InNamespace(instance.Namespace)); err != nil {
		if !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
			logger.V(1).Info("Unable to list cert-manager Certificates for obsolete resource cleanup", "Reason", err)
		}
		return
	}
	desired := desiredCertificateNames(instance)
	for i := range list.Items {
		item := &list.Items[i]
		if _, ok := desired[item.GetName()]; ok {
			continue
		}
		if !controllerOwnerMatches(instance, item) {
			continue
		}
		if err := r.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			logger.V(1).Info("Failed to delete obsolete Certificate", "Certificate.Name", item.GetName(), "Reason", err)
			continue
		}
		logger.Info("Deleted obsolete cert-manager Certificate", "Certificate.Name", item.GetName())
	}
}
