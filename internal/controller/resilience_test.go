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
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBuildPodDisruptionBudget(t *testing.T) {
	inst := newTestInstance()
	pdb := buildPodDisruptionBudget(inst)

	if pdb.Name != inst.Name+podDisruptionBudgetSuffix || pdb.Namespace != inst.Namespace {
		t.Fatalf("unexpected PDB identity %s/%s", pdb.Namespace, pdb.Name)
	}
	if pdb.Spec.MaxUnavailable == nil || *pdb.Spec.MaxUnavailable != intstr.FromInt32(1) {
		t.Fatalf("expected maxUnavailable=1 so drains evict at most one replica, got %+v", pdb.Spec.MaxUnavailable)
	}
	wantSelector := selectorLabelsForStrimziSchemaRegistryOperator(inst.Name)
	if pdb.Spec.Selector == nil || len(pdb.Spec.Selector.MatchLabels) != len(wantSelector) {
		t.Fatalf("unexpected PDB selector %+v", pdb.Spec.Selector)
	}
	for key, want := range wantSelector {
		if got := pdb.Spec.Selector.MatchLabels[key]; got != want {
			t.Errorf("selector label %s = %q, want %q", key, got, want)
		}
	}
}

func TestReconcilePodDisruptionBudget(t *testing.T) {
	ctx := context.Background()
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	key := types.NamespacedName{Name: inst.Name + podDisruptionBudgetSuffix, Namespace: inst.Namespace}

	if err := r.reconcilePodDisruptionBudget(ctx, inst, logr.Logger{}); err != nil {
		t.Fatalf("create PDB: %v", err)
	}
	stored := &policyv1.PodDisruptionBudget{}
	if err := c.Get(ctx, key, stored); err != nil {
		t.Fatalf("failed to get created PDB: %v", err)
	}
	if !controllerOwnerMatches(inst, stored) {
		t.Errorf("expected the PDB to be controlled by the CR, got %+v", stored.OwnerReferences)
	}

	// Drift in spec and labels is repaired, while user annotations survive.
	stored.Spec.MaxUnavailable = ptr.To(intstr.FromInt32(2))
	stored.Labels = map[string]string{"drifted": "true"}
	stored.Annotations = map[string]string{"platform.example.com/owner": "sre"}
	if err := c.Update(ctx, stored); err != nil {
		t.Fatalf("failed to introduce PDB drift: %v", err)
	}
	if err := r.reconcilePodDisruptionBudget(ctx, inst, logr.Logger{}); err != nil {
		t.Fatalf("update PDB: %v", err)
	}
	repaired := &policyv1.PodDisruptionBudget{}
	if err := c.Get(ctx, key, repaired); err != nil {
		t.Fatalf("failed to get repaired PDB: %v", err)
	}
	if repaired.Spec.MaxUnavailable == nil || *repaired.Spec.MaxUnavailable != intstr.FromInt32(1) {
		t.Errorf("expected maxUnavailable=1 after repair, got %+v", repaired.Spec.MaxUnavailable)
	}
	if repaired.Labels["app"] != inst.Name {
		t.Errorf("expected operator labels to be restored, got %v", repaired.Labels)
	}
	if repaired.Annotations["platform.example.com/owner"] != "sre" {
		t.Errorf("expected user annotations to be preserved, got %v", repaired.Annotations)
	}

	// A PDB owned by another controller is never adopted or overwritten.
	foreign := &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: strimziregistryoperatorv1beta1.GroupVersion.String(),
				Kind:       "StrimziSchemaRegistry",
				Name:       "other-registry",
				UID:        "other-uid",
				Controller: ptr.To(true),
			}},
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: ptr.To(intstr.FromInt32(1)),
		},
	}
	cForeign := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, foreign).Build()
	rForeign := &StrimziSchemaRegistryReconciler{Client: cForeign, Scheme: scheme}
	if err := rForeign.reconcilePodDisruptionBudget(ctx, inst, logr.Logger{}); err == nil {
		t.Fatal("expected a foreign-owned PDB to be refused")
	}
}

func TestDeploymentPreStopHookDefaultsAndUserOverride(t *testing.T) {
	build := func(inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) corev1.Container {
		t.Helper()
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Listener = "tls"
		inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
		if len(inst.Spec.Template.Spec.Containers) == 0 {
			inst.Spec.Template.Spec.Containers = []corev1.Container{{
				Name:  "sr",
				Image: "confluentinc/cp-schema-registry:8.4.1",
			}}
		}
		r := &StrimziSchemaRegistryReconciler{Scheme: newErrorPathScheme()}
		dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "",
			kafkaAuth{Mode: authPlaintext, Protocol: "PLAINTEXT"}, logr.Logger{})
		if err != nil {
			t.Fatalf("buildDeploymentSpec: %v", err)
		}
		return dep.Spec.Template.Spec.Containers[0]
	}

	defaulted := build(newTestInstance())
	if defaulted.Lifecycle == nil || defaulted.Lifecycle.PreStop == nil || defaulted.Lifecycle.PreStop.Exec == nil {
		t.Fatalf("expected a default preStop exec hook, got %+v", defaulted.Lifecycle)
	}
	command := strings.Join(defaulted.Lifecycle.PreStop.Exec.Command, " ")
	if !strings.Contains(command, "sleep") {
		t.Errorf("expected a brief sleep in the default preStop command, got %q", command)
	}

	user := newTestInstance()
	user.Spec.Template.Spec.Containers = []corev1.Container{{
		Name:  "sr",
		Image: "confluentinc/cp-schema-registry:8.4.1",
		Lifecycle: &corev1.Lifecycle{
			PostStart: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}},
			PreStop:   &corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"custom-stop"}}},
		},
	}}
	overridden := build(user)
	if overridden.Lifecycle == nil || overridden.Lifecycle.PreStop == nil ||
		overridden.Lifecycle.PreStop.Exec == nil ||
		len(overridden.Lifecycle.PreStop.Exec.Command) != 1 ||
		overridden.Lifecycle.PreStop.Exec.Command[0] != "custom-stop" {
		t.Errorf("expected the user preStop hook to win, got %+v", overridden.Lifecycle)
	}
	if overridden.Lifecycle.PostStart == nil {
		t.Error("expected the user postStart hook to be preserved")
	}
}
