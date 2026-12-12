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
	"os"
	"testing"
	"time"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// TestRapidGenerationChurnSingleRollout covers the generation-churn blind spot
// from the audit: five successive CR spec updates arriving before the
// workqueue processes the request collapse into a single Deployment rollout
// against the final spec. The workqueue's coalescing is simulated by updating
// the CR five times and reconciling once; the spec hash then guarantees no
// further Deployment write on the next pass.
func TestRapidGenerationChurnSingleRollout(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.UID = "churn-uid"
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "plain"
	inst.Spec.SecureHTTP = false
	inst.Spec.TLSSecretName = ""
	inst.Spec.CompatibilityLevel = "backward"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCRWithListener("kafka-cluster", inst.Namespace, "plain")).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()
	key := types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}
	depKey := types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}

	if err := os.Setenv("STRIMZIREGISTRYOPERATOR_IMAGE", "ghcr.io/randsw/strimzi-schema-registry-operator"); err != nil {
		t.Fatalf("failed to set the operator image env var: %v", err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("STRIMZIREGISTRYOPERATOR_IMAGE") })

	logStep := func(msg string) { t.Log(msg) }
	logStep("creating the initial Deployment")
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatalf("initial reconcile failed: %v", err)
	}
	created := &appsv1.Deployment{}
	if err := c.Get(ctx, depKey, created); err != nil {
		t.Fatalf("expected the Deployment to be created: %v", err)
	}
	stableResourceVersion := created.ResourceVersion

	logStep("applying five rapid spec updates without reconciling in between")
	levels := []string{"forward", "full", "none", "backward_transitive", "forward_transitive"}
	for _, level := range levels {
		current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := c.Get(ctx, key, current); err != nil {
			t.Fatalf("failed to get the CR: %v", err)
		}
		current.Spec.CompatibilityLevel = level
		if err := c.Update(ctx, current); err != nil {
			t.Fatalf("failed to update the CR to %q: %v", level, err)
		}
	}

	logStep("reconciling once: the Deployment must receive the final spec exactly once")
	result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	if err != nil {
		t.Fatalf("reconcile after the churn failed: %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected a rollout requeue after the coalesced spec change, got %v", result.RequeueAfter)
	}
	rolled := &appsv1.Deployment{}
	if err := c.Get(ctx, depKey, rolled); err != nil {
		t.Fatalf("failed to get the Deployment after the churn: %v", err)
	}
	if rolled.ResourceVersion == stableResourceVersion {
		t.Fatal("expected the Deployment to be updated with the final spec")
	}
	env, ok := envByName(rolled.Spec.Template.Spec.Containers[0].Env, "SCHEMA_REGISTRY_SCHEMA_COMPATIBILITY_LEVEL")
	if !ok {
		t.Fatal("expected the compatibility-level env var on the Deployment")
	}
	if env.Value != "forward_transitive" {
		t.Errorf("expected the final spec value forward_transitive, got %q", env.Value)
	}

	logStep("reconciling again: the spec hash short-circuit must not roll the pods again")
	afterRoll := rolled.ResourceVersion
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatalf("steady-state reconcile failed: %v", err)
	}
	steady := &appsv1.Deployment{}
	if err := c.Get(ctx, depKey, steady); err != nil {
		t.Fatalf("failed to get the Deployment in steady state: %v", err)
	}
	if steady.ResourceVersion != afterRoll {
		t.Errorf("expected no further Deployment write once the final spec is applied, ResourceVersion changed %s -> %s",
			afterRoll, steady.ResourceVersion)
	}
}

// newTestKafkaCRWithListener builds a Kafka CR with a populated status listener
// of the given name.
func newTestKafkaCRWithListener(name, namespace, listener string) *kafka.Kafka {
	return &kafka.Kafka{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: &kafka.KafkaStatus{
			Listeners: []kafka.ListenerStatus{{
				Name:             listener,
				BootstrapServers: name + "-kafka-bootstrap:9092",
			}},
		},
	}
}
