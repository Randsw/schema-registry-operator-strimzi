package controller

import (
	"context"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// ordinalRolloutSettled reports whether an ordinal Deployment has finished
// its current rollout generation: controller has observed the latest
// generation, exactly the single desired replica is updated, and that replica
// is ready. Only then may the next ordinal be changed, so a multi-ordinal
// availability set never rolls more than one single-replica Deployment at a
// time (maxSurge=0/maxUnavailable=1 would otherwise take every ordinal down
// together).
func ordinalRolloutSettled(dep *apps.Deployment) bool {
	if dep == nil {
		return false
	}
	desired := int32(1)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	return dep.Status.ObservedGeneration >= dep.Generation &&
		dep.Status.UpdatedReplicas >= desired &&
		dep.Status.ReadyReplicas >= desired
}

// ordinalRolloutReadyForChange reports whether every earlier ordinal is
// settled (or not created yet, which is permitted so initial scale-up can
// create Deployments in parallel). When a previous ordinal is still rolling
// the caller must defer changing this ordinal to a later reconcile.
func (r *StrimziSchemaRegistryReconciler) ordinalRolloutReadyForChange(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	ordinal int,
	logger logr.Logger,
) (bool, error) {
	if ordinal <= 0 {
		return true, nil
	}
	for j := 0; j < ordinal; j++ {
		dep := &apps.Deployment{}
		err := r.Get(ctx, types.NamespacedName{
			Name:      ordinalResourceName(instance, j),
			Namespace: instance.Namespace,
		}, dep)
		if errors.IsNotFound(err) {
			// Missing earlier ordinal: initial scale-up creates ordinals in
			// parallel and is allowed. A scale-down path handles removal.
			continue
		}
		if err != nil {
			return false, err
		}
		if !ordinalRolloutSettled(dep) {
			logger.V(1).Info("Waiting for previous ordinal Deployment rollout before changing next ordinal",
				"Deployment.Name", dep.Name,
				"PreviousOrdinal", j,
				"TargetOrdinal", ordinal,
				"Generation", dep.Generation,
				"ObservedGeneration", dep.Status.ObservedGeneration,
				"UpdatedReplicas", dep.Status.UpdatedReplicas,
				"ReadyReplicas", dep.Status.ReadyReplicas)
			return false, nil
		}
	}
	return true, nil
}
