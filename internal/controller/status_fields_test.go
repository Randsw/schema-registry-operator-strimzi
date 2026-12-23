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
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func statusUpdateFixture(t *testing.T, generation int64) (*StrimziSchemaRegistryReconciler, client.Client, *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) {
	t.Helper()
	scheme := newErrorPathScheme()
	inst := newTestInstance()
	inst.Generation = generation
	inst.Status.ObservedGeneration = generation - 1
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		Build()
	return &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}, c, inst
}

func TestUpdateStatusRecordsDeploymentFields(t *testing.T) {
	r, c, inst := statusUpdateFixture(t, 3)
	origStatus := inst.Status.DeepCopy()
	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name + deploySuffix, Namespace: inst.Namespace, Generation: 4},
		Spec: apps.DeploymentSpec{
			Replicas:             ptr.To(int32(2)),
			RevisionHistoryLimit: ptr.To(int32(5)),
			MinReadySeconds:      7,
			Strategy:             apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType},
		},
		Status: apps.DeploymentStatus{
			Replicas:           2,
			ReadyReplicas:      2,
			UpdatedReplicas:    2,
			ObservedGeneration: 4,
		},
	}

	recheck, err := r.updateStatus(context.Background(), inst, origStatus, logr.Logger{}, dep)
	if err != nil {
		t.Fatalf("updateStatus: %v", err)
	}
	if recheck.Failed || recheck.RecheckAfter != 0 {
		t.Error("expected no serving recheck without a REST client")
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if stored.Status.Status != "Ok" {
		t.Errorf("expected status Ok, got %q", stored.Status.Status)
	}
	if stored.Status.ObservedGeneration != 3 {
		t.Errorf("expected observedGeneration=3, got %d", stored.Status.ObservedGeneration)
	}
	if stored.Status.Replicas != 2 || stored.Status.ReadyReplicas != 2 {
		t.Errorf("expected replicas=2 ready=2, got %d/%d", stored.Status.Replicas, stored.Status.ReadyReplicas)
	}
	if stored.Status.DeploymentStrategy != string(apps.RollingUpdateDeploymentStrategyType) {
		t.Errorf("expected strategy RollingUpdate, got %q", stored.Status.DeploymentStrategy)
	}
	if stored.Status.DeploymentPaused {
		t.Error("expected deploymentPaused=false")
	}
	if stored.Status.RevisionHistoryLimit == nil || *stored.Status.RevisionHistoryLimit != 5 {
		t.Errorf("expected revisionHistoryLimit=5, got %v", stored.Status.RevisionHistoryLimit)
	}
	if stored.Status.MinReadySeconds != 7 {
		t.Errorf("expected minReadySeconds=7, got %d", stored.Status.MinReadySeconds)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.ObservedGeneration != 3 {
		t.Errorf("expected Ready=True observed at generation 3, got %+v", ready)
	}
}

func TestUpdateStatusSurfacesPausedDeployment(t *testing.T) {
	r, c, inst := statusUpdateFixture(t, 5)
	origStatus := inst.Status.DeepCopy()
	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name + deploySuffix, Namespace: inst.Namespace, Generation: 6},
		Spec: apps.DeploymentSpec{
			Replicas:             ptr.To(int32(1)),
			Paused:               true,
			RevisionHistoryLimit: ptr.To(int32(2)),
			MinReadySeconds:      11,
			Strategy:             apps.DeploymentStrategy{Type: apps.RecreateDeploymentStrategyType},
		},
		Status: apps.DeploymentStatus{
			Replicas:           1,
			ReadyReplicas:      1,
			UpdatedReplicas:    1,
			ObservedGeneration: 6,
		},
	}

	recheck, err := r.updateStatus(context.Background(), inst, origStatus, logr.Logger{}, dep)
	if err != nil {
		t.Fatalf("updateStatus: %v", err)
	}
	if recheck.Failed || recheck.RecheckAfter != 0 {
		t.Error("a paused deployment must not trigger a serving recheck")
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if stored.Status.Status != "NotReady" {
		t.Errorf("expected paused status NotReady, got %q", stored.Status.Status)
	}
	if !stored.Status.DeploymentPaused {
		t.Error("expected deploymentPaused=true")
	}
	if stored.Status.DeploymentStrategy != string(apps.RecreateDeploymentStrategyType) {
		t.Errorf("expected strategy Recreate, got %q", stored.Status.DeploymentStrategy)
	}
	if stored.Status.RevisionHistoryLimit == nil || *stored.Status.RevisionHistoryLimit != 2 {
		t.Errorf("expected revisionHistoryLimit=2, got %v", stored.Status.RevisionHistoryLimit)
	}
	if stored.Status.MinReadySeconds != 11 {
		t.Errorf("expected minReadySeconds=11, got %d", stored.Status.MinReadySeconds)
	}
	if stored.Status.ObservedGeneration != 5 {
		t.Errorf("expected observedGeneration=5, got %d", stored.Status.ObservedGeneration)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "DeploymentPaused" {
		t.Fatalf("expected Ready=False/DeploymentPaused, got %+v", ready)
	}
	for _, want := range []string{"strategy=Recreate", "revisionHistoryLimit=2", "minReadySeconds=11"} {
		if !strings.Contains(ready.Message, want) {
			t.Errorf("expected paused message to contain %q, got %q", want, ready.Message)
		}
	}
}

func TestPatchStatusAdvancesObservedGeneration(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newTestInstance()
	inst.Generation = 4
	inst.Status.ObservedGeneration = 3
	origStatus := inst.Status.DeepCopy()
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst.DeepCopy()).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	if err := r.patchStatusIfChanged(context.Background(), inst, origStatus); err != nil {
		t.Fatalf("patchStatusIfChanged: %v", err)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if stored.Status.ObservedGeneration != 4 {
		t.Errorf("expected observedGeneration to advance to 4, got %d", stored.Status.ObservedGeneration)
	}
}
