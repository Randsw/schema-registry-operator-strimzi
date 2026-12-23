package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
)

func (r *StrimziSchemaRegistryReconciler) convergeOrdinalWorkload(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	effectiveInstance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	strimziClusterName string,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
) ([]*apps.Deployment, time.Duration, ctrl.Result, bool, error) {
	desiredCount := int(effectiveReplicas(instance))

	if handled, result, err := r.cleanupLegacySingleDeployment(ctx, instance, logger); handled || err != nil {
		if err != nil {
			return nil, 0, ctrl.Result{}, true, err
		}
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Transitioning Schema Registry to per-ordinal HTTPS deployments")
		r.updateInstanceCountMetric(ctx)
		return nil, 0, result, true, nil
	}
	if handled, result, err := r.ordinalScaleDown(ctx, instance, desiredCount, logger); handled || err != nil {
		if err != nil {
			return nil, 0, ctrl.Result{}, true, err
		}
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Scaling down stale Schema Registry ordinal replica")
		r.updateInstanceCountMetric(ctx)
		return nil, 0, result, true, nil
	}

	inputs, err := r.prepareOrdinalWorkloadInputs(ctx, effectiveInstance, logger)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}

	deps := make([]*apps.Deployment, 0, desiredCount)
	resourcesChanged := false
	for i := 0; i < desiredCount; i++ {
		svcChanged, err := r.reconcileOrdinalHeadlessService(ctx, effectiveInstance, i, logger)
		if err != nil {
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		resourcesChanged = resourcesChanged || svcChanged
		tlsMountName, tlsVersion, tlsHash, tlsChanged, err := r.ensureOrdinalTLSMaterial(ctx, effectiveInstance, strimziClusterName, i, logger)
		if err != nil {
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		resourcesChanged = resourcesChanged || tlsChanged
		desired, overridden, err := r.desiredOrdinalDeployment(effectiveInstance, i, inputs, tlsMountName, tlsVersion, tlsHash, logger)
		if err != nil {
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		r.emitConfigOverriddenEvents(instance, overridden)

		// Serialize existing ordinal rollouts: one ordinal Deployment is
		// patched at a time and the next waits until the previous ordinal's
		// current generation reports UpdatedReplicas=desired and
		// ReadyReplicas=desired. Missing ordinals may still be created in
		// parallel during initial scale-up.
		if i > 0 {
			existing := &apps.Deployment{}
			err := r.Get(ctx, types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}, existing)
			if err == nil {
				ready, readyErr := r.ordinalRolloutReadyForChange(ctx, effectiveInstance, i, logger)
				if readyErr != nil {
					res, err := r.reconcileFailure(ctx, instance, origStatus, logger, readyErr)
					return nil, 0, res, true, err
				}
				if !ready {
					deps = append(deps, existing)
					continue
				}
			} else if !errors.IsNotFound(err) {
				res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
				return nil, 0, res, true, err
			}
		}

		dep, created, depChanged, err := r.reconcileOrdinalDeployment(ctx, effectiveInstance, i, desired, logger)
		if err != nil {
			res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
			return nil, 0, res, true, err
		}
		resourcesChanged = resourcesChanged || depChanged
		deps = append(deps, dep)
		if depChanged && !created {
			// A spec/rollout update of an existing ordinal was applied:
			// requeue without touching later ordinals until this
			// deployment's rollout generation is ready.
			break
		}
	}

	if resourcesChanged {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Schema Registry ordinal resources changed; rollout is in progress")
		r.updateInstanceCountMetric(ctx)
		return deps, 0, ctrl.Result{RequeueAfter: time.Second}, true, nil
	}

	result, err := r.handleSecretRotation(ctx, instance, logger, strimziClusterName)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "Kafka credential or cluster CA rotation is rolling the ordinal Deployments")
		return deps, 0, result, true, nil
	}

	result, tlsRecheck, err := r.handleTLSCertExpiry(ctx, instance, logger, strimziClusterName)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "REST API TLS certificate renewal is rolling an ordinal Deployment")
		return deps, tlsRecheck, result, true, nil
	}

	result, err = r.handleUserTLSSecretRotation(ctx, instance, logger)
	if err != nil {
		res, err := r.reconcileFailure(ctx, instance, origStatus, logger, err)
		return nil, 0, res, true, err
	}
	if result.RequeueAfter > 0 {
		r.setProgressingStatus(ctx, instance, origStatus, logger, "REST API TLS secret rotation is rolling an ordinal Deployment")
		return deps, tlsRecheck, result, true, nil
	}
	return deps, tlsRecheck, ctrl.Result{}, false, nil
}

func (r *StrimziSchemaRegistryReconciler) updateOrdinalStatus(
	ctx context.Context,
	instance *strimziregistryoperatorv1beta1.StrimziSchemaRegistry,
	origStatus *strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus,
	logger logr.Logger,
	deps []*apps.Deployment,
) (bool, error) {
	desiredTotal := effectiveReplicas(instance)
	var readyTotal, replicasTotal, updatedTotal int32
	allReady := true
	pausedOrdinal := ""
	ordinalStatuses := make([]strimziregistryoperatorv1beta1.OrdinalReplicaStatus, 0, len(deps))
	parts := make([]string, 0, len(deps))
	messages := make([]string, 0, len(deps))

	if len(deps) > 0 {
		instance.Status.DeploymentStrategy = string(deps[0].Spec.Strategy.Type)
		instance.Status.DeploymentPaused = deps[0].Spec.Paused
		instance.Status.RevisionHistoryLimit = deps[0].Spec.RevisionHistoryLimit
		instance.Status.MinReadySeconds = deps[0].Spec.MinReadySeconds
	}

	for _, dep := range deps {
		idx, _ := ordinalIndexFromName(instance, dep.Name)
		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}
		replicasTotal += dep.Status.Replicas
		readyTotal += dep.Status.ReadyReplicas
		updatedTotal += dep.Status.UpdatedReplicas
		cond := readyCondition(desired, dep.Status.Replicas, dep.Status.ReadyReplicas, dep.Status.UpdatedReplicas,
			instance.Generation, dep.Generation, dep.Status.ObservedGeneration)
		replicaReady := cond.Status == metav1.ConditionTrue && !dep.Spec.Paused
		if !replicaReady {
			allReady = false
		}
		if dep.Spec.Paused && pausedOrdinal == "" {
			pausedOrdinal = dep.Name
			instance.Status.DeploymentPaused = true
		}
		tlsSecretName := ""
		if restName := restAPITLSVolumeSecretName(dep); restName != "" {
			tlsSecretName = restName
		}
		ordinalStatuses = append(ordinalStatuses, strimziregistryoperatorv1beta1.OrdinalReplicaStatus{
			Index:           int32(idx),
			Deployment:      dep.Name,
			ReadyReplicas:   dep.Status.ReadyReplicas,
			DesiredReplicas: desired,
			Ready:           replicaReady,
			TLSSecret:       tlsSecretName,
		})
		parts = append(parts, fmt.Sprintf("replica %d %d/%d ready", idx, dep.Status.ReadyReplicas, desired))
		messages = append(messages, fmt.Sprintf("replica %d: %d/%d ready (%d updated, %d running; observed generation %d of %d)",
			idx, dep.Status.ReadyReplicas, desired, dep.Status.UpdatedReplicas, dep.Status.Replicas,
			dep.Status.ObservedGeneration, dep.Generation))
	}

	instance.Status.Replicas = desiredTotal
	instance.Status.ReadyReplicas = readyTotal
	instance.Status.OrdinalReplicas = ordinalStatuses

	servingNeedsRecheck := false
	if pausedOrdinal != "" {
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "DeploymentPaused",
			Message:            fmt.Sprintf("Schema Registry ordinal Deployment %s is manually paused; unpause it to resume rollouts", pausedOrdinal),
			ObservedGeneration: instance.Generation,
		})
		instance.Status.Status = "NotReady"
	} else if allReady && int32(len(deps)) == desiredTotal && replicasTotal == desiredTotal && updatedTotal == desiredTotal {
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			Message:            fmt.Sprintf("Schema Registry is ready with %d replicas (%s)", readyTotal, strings.Join(parts, ", ")),
			ObservedGeneration: instance.Generation,
		})
		servingNeedsRecheck = r.reconcileFunctionalState(ctx, instance, logger)
		if servingNeedsRecheck {
			message := "Schema Registry ordinal Deployments are ready but the REST serving check failed"
			if serving := meta.FindStatusCondition(instance.Status.Conditions, "Serving"); serving != nil && serving.Message != "" {
				message = serving.Message
			}
			meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
				Type:               "Ready",
				Status:             metav1.ConditionFalse,
				Reason:             "ServingNotReady",
				Message:            message,
				ObservedGeneration: instance.Generation,
			})
			instance.Status.Status = "NotReady"
		} else {
			instance.Status.Status = "Ok"
		}
	} else {
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionFalse,
			Reason:             "NotReady",
			Message:            fmt.Sprintf("Schema Registry ordinal deployments are not ready: %s", strings.Join(messages, "; ")),
			ObservedGeneration: instance.Generation,
		})
		instance.Status.Status = "NotReady"
		if r.SchemaRegistryClient != nil {
			meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
				Type:               "Serving",
				Status:             metav1.ConditionFalse,
				Reason:             "NotReady",
				Message:            "Schema Registry Deployments are not ready; REST serving not checked",
				ObservedGeneration: instance.Generation,
			})
		}
	}
	if err := r.patchStatusIfChanged(ctx, instance, origStatus); err != nil {
		logger.Error(err, "Failed to update CR Status")
		return servingNeedsRecheck, err
	}
	return servingNeedsRecheck, nil
}
