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
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

func TestApplySecurePodDefaultsHardensTokenAndInitContainers(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "init", Image: "busybox:1.36"}}

	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
	dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{Mode: authPlaintext, Protocol: "PLAINTEXT"}, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if dep.Spec.Template.Spec.AutomountServiceAccountToken == nil || *dep.Spec.Template.Spec.AutomountServiceAccountToken {
		t.Error("expected automountServiceAccountToken=false by default")
	}
	if len(dep.Spec.Template.Spec.InitContainers) != 1 {
		t.Fatalf("expected the init container to be preserved, got %d", len(dep.Spec.Template.Spec.InitContainers))
	}
	initSC := dep.Spec.Template.Spec.InitContainers[0].SecurityContext
	if initSC == nil || initSC.AllowPrivilegeEscalation == nil || *initSC.AllowPrivilegeEscalation ||
		initSC.RunAsNonRoot == nil || !*initSC.RunAsNonRoot ||
		initSC.Capabilities == nil || len(initSC.Capabilities.Drop) != 1 || initSC.Capabilities.Drop[0] != "ALL" {
		t.Errorf("expected init container to receive the hardened security defaults, got %+v", initSC)
	}

	// An explicit user opt-in to the service account token is preserved.
	pod := inst.Spec.Template.DeepCopy()
	pod.Spec.AutomountServiceAccountToken = ptr.To(true)
	applySecurePodDefaults(pod)
	if pod.Spec.AutomountServiceAccountToken == nil || !*pod.Spec.AutomountServiceAccountToken {
		t.Error("expected an explicit automountServiceAccountToken=true to be preserved")
	}
}

func TestReconcileServingSuccessKeepsReady(t *testing.T) {
	f := newSteadyStateFixture(t)
	f.r.SchemaRegistryClient = &fakeSchemaRegistryClient{mode: "READWRITE", config: "backward"}
	ctx := context.Background()

	dep := &apps.Deployment{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, dep); err != nil {
		t.Fatalf("failed to get Deployment fixture: %v", err)
	}
	dep.Status = apps.DeploymentStatus{
		Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: dep.Generation,
	}
	if err := f.r.Status().Update(ctx, dep); err != nil {
		t.Fatalf("failed to mark Deployment ready: %v", err)
	}

	result, err := reconcileFixture(t, f)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue when serving succeeds, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	serving := meta.FindStatusCondition(stored.Status.Conditions, "Serving")
	if serving == nil || serving.Status != metav1.ConditionTrue {
		t.Fatalf("expected Serving=True, got %+v", serving)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != "Ready" {
		t.Fatalf("expected Ready=True/Ready, got %+v", ready)
	}
	if stored.Status.Status != "Ok" {
		t.Errorf("expected status.status Ok, got %q", stored.Status.Status)
	}
}
