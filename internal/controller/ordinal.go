package controller

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// replicaIndexLabel identifies one ordinal replica's Deployment and headless
// Service in the multi-replica HTTPS topology. It is added to the immutable
// ordinal Deployment selector and the pod labels.
const replicaIndexLabel = keyPrefix + "/replica-index"

// isOrdinalHTTPS reports whether the CR uses the per-ordinal HTTPS topology:
// secure HTTP with more than one replica. Single-replica HTTPS and all
// plain-HTTP multi-replica CRs keep the single-Deployment shape.
func isOrdinalHTTPS(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) bool {
	return instance.Spec.SecureHTTP && effectiveReplicas(instance) > 1
}

func ordinalResourceName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return fmt.Sprintf("%s-%d", instance.Name, ordinal)
}

func ordinalTLSSecretName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return fmt.Sprintf("%s%s-%d", instance.Name, tlsSecretSuffix, ordinal)
}

func certManagerCertificateNameForOrdinal(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return ordinalResourceName(instance, ordinal)
}

func certManagerTLSSecretNameForOrdinal(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return fmt.Sprintf("%s-cm-tls-%d", instance.Name, ordinal)
}

func ordinalDerivedJKSSecretName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return derivedJKSSecretNameFor(instance, certManagerTLSSecretNameForOrdinal(instance, ordinal))
}

func ordinalHostName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) string {
	return fmt.Sprintf("%s.%s.svc", ordinalResourceName(instance, ordinal), instance.Namespace)
}

// sharedServiceDNSNames are the SANs clients use when connecting through the
// shared <name> ClusterIP Service. Every per-ordinal certificate carries them
// so existing clients verify the Service DNS name unchanged.
func sharedServiceDNSNames(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) []string {
	serviceName := instance.Name + "." + instance.Namespace
	return []string{
		instance.Name,
		serviceName,
		serviceName + ".svc",
		serviceName + ".svc.cluster.local",
	}
}

// ordinalReplicaDNSNames are the per-ordinal headless-Service SANs.
func ordinalReplicaDNSNames(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) []string {
	ordinalName := ordinalResourceName(instance, ordinal)
	serviceName := ordinalName + "." + instance.Namespace
	return []string{
		ordinalName,
		serviceName,
		serviceName + ".svc",
		serviceName + ".svc.cluster.local",
	}
}

func ordinalIndexFromName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, name string) (int, bool) {
	prefix := instance.Name + "-"
	if !strings.HasPrefix(name, prefix) {
		return 0, false
	}
	rest := strings.TrimPrefix(name, prefix)
	if rest == "" || strings.Contains(rest, "-") {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

func isOrdinalTLSSecretName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, name string) bool {
	prefix := instance.Name + tlsSecretSuffix + "-"
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	_, err := strconv.Atoi(strings.TrimPrefix(name, prefix))
	return err == nil
}

func isOrdinalCertManagerDerivedJKSName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, name string) bool {
	prefix := instance.Name + "-" + instance.Name + "-cm-tls-"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, jksSecretSuffix) {
		return false
	}
	middle := strings.TrimSuffix(strings.TrimPrefix(name, prefix), jksSecretSuffix)
	_, err := strconv.Atoi(middle)
	return err == nil
}

// isOperatorManagedRESTTLSSecretName reports whether mountSecretName is a
// JKS secret produced by the operator (managed single/ordinal or a derived
// PEM/cert-manager conversion), regardless of spec.keystoretype.
func isOperatorManagedRESTTLSSecretName(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, mountSecretName string) bool {
	if mountSecretName == instance.Name+tlsSecretSuffix || mountSecretName == derivedJKSSecretName(instance) {
		return true
	}
	return isOrdinalTLSSecretName(instance, mountSecretName) || isOrdinalCertManagerDerivedJKSName(instance, mountSecretName)
}

func ordinalSelectorLabels(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) map[string]string {
	labels := selectorLabelsForStrimziSchemaRegistryOperator(instance.Name)
	labels[replicaIndexLabel] = strconv.Itoa(ordinal)
	return labels
}

func buildOrdinalHeadlessService(instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, ordinal int) *v1.Service {
	targetPort, _ := listenerPortAndScheme(instance)
	servicePort := int32(443)
	portName := "https"
	if !instance.Spec.SecureHTTP {
		servicePort = 80
		portName = "http"
	}
	if instance.Spec.Service != nil && instance.Spec.Service.Port != nil {
		servicePort = *instance.Spec.Service.Port
	}
	index := strconv.Itoa(ordinal)
	return &v1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ordinalResourceName(instance, ordinal),
			Namespace: instance.Namespace,
			Labels:    ordinalSelectorLabels(instance, ordinal),
		},
		Spec: v1.ServiceSpec{
			Type:                     v1.ServiceTypeClusterIP,
			ClusterIP:                v1.ClusterIPNone,
			PublishNotReadyAddresses: true,
			Selector: map[string]string{
				"app":             instance.Name,
				replicaIndexLabel: index,
			},
			Ports: []v1.ServicePort{{
				Name:       portName,
				Protocol:   v1.ProtocolTCP,
				Port:       servicePort,
				TargetPort: intstr.FromInt32(targetPort),
			}},
		},
	}
}

func (r *StrimziSchemaRegistryReconciler) reconcileOrdinalHeadlessService(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ordinal int,
	logger logr.Logger,
) (bool, error) {
	desired := buildOrdinalHeadlessService(instance, ordinal)
	if err := ctrl.SetControllerReference(instance, desired, r.Scheme); err != nil {
		return false, err
	}
	existing := &v1.Service{}
	err := r.Get(ctx, types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}, existing)
	if errors.IsNotFound(err) {
		if err := r.Create(ctx, desired); err != nil {
			return false, err
		}
		logger.Info("Created ordinal headless Service", "Service.Name", desired.Name)
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := r.ensureManagedBy(instance, existing, "Service", ownershipPolicyRejectUnowned); err != nil {
		return false, err
	}
	// Compare only the fields the operator manages. The API server defaults
	// SessionAffinity, IPFamilies, InternalTrafficPolicy and similar fields on
	// the live Service, so a whole-Spec DeepEqual would report phantom drift on
	// every reconcile and keep the ordinal reconcile early-returning forever.
	drifted := existing.Spec.Type != desired.Spec.Type ||
		existing.Spec.ClusterIP != desired.Spec.ClusterIP ||
		existing.Spec.PublishNotReadyAddresses != desired.Spec.PublishNotReadyAddresses ||
		!equality.Semantic.DeepEqual(existing.Spec.Selector, desired.Spec.Selector) ||
		!equality.Semantic.DeepEqual(existing.Spec.Ports, desired.Spec.Ports) ||
		!equality.Semantic.DeepEqual(existing.Labels, desired.Labels)
	if drifted {
		base := existing.DeepCopy()
		// ClusterIP is immutable: None cannot be changed in place. A drifted
		// non-headless Service with this name is recreated.
		if existing.Spec.ClusterIP != v1.ClusterIPNone {
			if err := r.Delete(ctx, existing, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !errors.IsNotFound(err) {
				return false, err
			}
			if err := r.Create(ctx, desired); err != nil {
				return false, err
			}
			return true, nil
		}
		existing.Spec.Type = desired.Spec.Type
		existing.Spec.PublishNotReadyAddresses = desired.Spec.PublishNotReadyAddresses
		existing.Spec.Selector = desired.Spec.Selector
		existing.Spec.Ports = desired.Spec.Ports
		existing.Labels = desired.Labels
		if err := r.Patch(ctx, existing, client.MergeFrom(base)); err != nil {
			return false, err
		}
		logger.Info("Updated ordinal headless Service", "Service.Name", desired.Name)
		return true, nil
	}
	return false, nil
}
