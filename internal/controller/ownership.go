package controller

import (
	"fmt"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Ownership policy for managed resources:
//
//   - A controller owner reference must point at this CR by API group, kind,
//     name and UID. A reference to another controller, or a stale UID from a
//     deleted and re-created CR with the same name, is a hard conflict.
//   - Services are the only managed kind that may adopt an unowned object:
//     the historical adoption path is kept so manually created Services keep
//     working, and it is announced with a ServiceAdopted event.
//   - Deployments, NetworkPolicies, PodDisruptionBudgets and operator-managed
//     Secrets refuse unowned objects. Adopting a same-name workload or Secret
//     could destroy unrelated data, so users must remove or rename the object
//     first.
const (
	ownershipPolicyRejectUnowned = false
	ownershipPolicyAdoptUnowned  = true
)

// controllerOwnerMatches reports whether obj is controlled by this exact CR.
// The API group, kind, name and UID are all checked; comparing only the name
// would let a deleted-and-recreated CR (new UID) adopt the old CR's resources.
func controllerOwnerMatches(
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	obj metav1.Object,
) bool {
	owner := metav1.GetControllerOf(obj)
	if owner == nil {
		return false
	}
	return owner.APIVersion == strimziregistryoperatorv1beta1.GroupVersion.String() &&
		owner.Kind == "StrimziSchemaRegistry" &&
		owner.Name == instance.Name &&
		owner.UID == instance.UID
}

// ensureManagedBy enforces the ownership policy before a managed object is
// updated, deleted, adopted, rolled or used to render a Deployment. It
// returns true when an unowned object was adopted.
func (r *StrimziSchemaRegistryReconciler) ensureManagedBy(
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	obj client.Object,
	kind string,
	allowAdopt bool,
) (bool, error) {
	if controllerOwnerMatches(instance, obj) {
		return false, nil
	}
	owner := metav1.GetControllerOf(obj)
	if owner != nil {
		return false, fmt.Errorf(
			"%s %s/%s is controlled by %s %q (apiVersion %s, uid %s) instead of StrimziSchemaRegistry %q (uid %s); refusing to modify or adopt it - rename the object or the StrimziSchemaRegistry so the operator can manage its own",
			kind, obj.GetNamespace(), obj.GetName(), owner.Kind, owner.Name, owner.APIVersion, owner.UID,
			instance.Name, instance.UID)
	}
	if !allowAdopt {
		return false, fmt.Errorf(
			"%s %s/%s already exists but is not controlled by StrimziSchemaRegistry %q (uid %s); refusing to adopt or modify it - delete the object or rename the StrimziSchemaRegistry so the operator can manage its own",
			kind, obj.GetNamespace(), obj.GetName(), instance.Name, instance.UID)
	}
	if err := ctrl.SetControllerReference(instance, obj, r.Scheme); err != nil {
		return false, fmt.Errorf("failed to set the controller reference on %s %s/%s: %w",
			kind, obj.GetNamespace(), obj.GetName(), err)
	}
	return true, nil
}
