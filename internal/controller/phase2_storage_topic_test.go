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
	"strings"
	"testing"
	"time"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	eventsfake "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// TestReconcileTerminalInvalidStorageTopic guards M-2: a KafkaTopic with an
// unsupported configuration is a terminal user error. Reconcile must record
// Ready=False/InvalidStorageTopic, emit exactly one Warning event and return
// without requeue or an error (no endless backoff). The KafkaTopic watch then
// re-triggers reconciliation once the topic is repaired.
func TestReconcileTerminalInvalidStorageTopic(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.UID = "cr-uid"
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Spec.KafkastoreTopic = "registry-schemas"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}

	partitions := int32(3)
	replicas := int32(3)
	topic := &kafka.KafkaTopic{
		ObjectMeta: metav1.ObjectMeta{Name: "registry-schemas", Namespace: inst.Namespace},
		Spec: &kafka.KafkaTopicSpec{
			Partitions: &partitions,
			Replicas:   &replicas,
			Config:     kafka.MapStringObject{"cleanup.policy": "compact"},
		},
	}

	recorder := eventsfake.NewFakeRecorder(16)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), topic).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}
	ctx := context.Background()
	key := types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}

	if err := os.Setenv("STRIMZIREGISTRYOPERATOR_IMAGE", "ghcr.io/randsw/strimzi-schema-registry-operator"); err != nil {
		t.Fatalf("failed to set the operator image env var: %v", err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("STRIMZIREGISTRYOPERATOR_IMAGE") })

	result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	if err != nil {
		t.Fatalf("a misconfigured storage topic must not be returned as a reconcile error, got %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for a terminal storage-topic error, got %v", result.RequeueAfter)
	}

	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, key, updated); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if updated.Status.Status != "InvalidStorageTopic" {
		t.Errorf("expected status.status InvalidStorageTopic, got %q", updated.Status.Status)
	}
	ready := apimeta.FindStatusCondition(updated.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "InvalidStorageTopic" || ready.Status != metav1.ConditionFalse {
		t.Fatalf("expected Ready=False/InvalidStorageTopic, got %+v", ready)
	}

	select {
	case event := <-recorder.Events:
		if !strings.Contains(event, "InvalidStorageTopic") || !strings.Contains(event, "Warning") {
			t.Errorf("expected a Warning InvalidStorageTopic event, got %q", event)
		}
	default:
		t.Fatal("expected one Warning event for the invalid storage topic")
	}
	select {
	case event := <-recorder.Events:
		t.Errorf("expected exactly one event, got a second one: %q", event)
	default:
	}

	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &appsv1.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("expected no Deployment for an invalid storage topic, got err=%v", err)
	}

	// Repairing the topic must converge without an operator restart: the
	// KafkaTopic watch enqueues this CR (P2.1), exercised here by reconciling.
	repaired := &kafka.KafkaTopic{}
	if err := c.Get(ctx, types.NamespacedName{Name: topic.Name, Namespace: topic.Namespace}, repaired); err != nil {
		t.Fatalf("failed to get the KafkaTopic: %v", err)
	}
	repaired.Spec.Partitions = ptr.To(int32(1))
	if err := c.Update(ctx, repaired); err != nil {
		t.Fatalf("failed to repair the KafkaTopic: %v", err)
	}

	result, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	if err != nil {
		t.Fatalf("expected reconciliation to proceed after the topic repair, got %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected a rollout requeue after the topic repair, got %v", result.RequeueAfter)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &appsv1.Deployment{}); err != nil {
		t.Errorf("expected a Deployment after the topic repair, got %v", err)
	}
}

// TestShouldRunOrphanedSecretGC covers the L-1 gate: the labeled GC List runs
// on CR creation/upgrade and on generation changes (e.g. a tlssecretname
// rename), but not on every steady-state reconcile (including the periodic
// TLS recheck).
func TestShouldRunOrphanedSecretGC(t *testing.T) {
	tests := []struct {
		name       string
		generation int64
		observed   *int64
		want       bool
	}{
		{name: "no Ready condition yet", generation: 1, want: true},
		{name: "generation not yet observed", generation: 2, observed: ptr.To(int64(1)), want: true},
		{name: "steady state", generation: 2, observed: ptr.To(int64(2)), want: false},
		{name: "observed ahead of generation", generation: 2, observed: ptr.To(int64(3)), want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Generation = tc.generation
			if tc.observed != nil {
				inst.Status.Conditions = []metav1.Condition{{
					Type:               "Ready",
					Status:             metav1.ConditionTrue,
					Reason:             "Ready",
					ObservedGeneration: *tc.observed,
				}}
			}
			if got := shouldRunOrphanedSecretGC(inst); got != tc.want {
				t.Errorf("shouldRunOrphanedSecretGC() = %v, want %v", got, tc.want)
			}
		})
	}
}
