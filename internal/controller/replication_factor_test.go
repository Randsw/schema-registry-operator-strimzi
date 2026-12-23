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
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	apps "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	eventsfake "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func newBrokerNodePool(name, namespace, cluster string, replicas int32, role kafka.ProcessRoles) *kafka.KafkaNodePool {
	return &kafka.KafkaNodePool{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{strimziClusterLabel: cluster},
		},
		Spec: &kafka.KafkaNodePoolSpec{
			Replicas: replicas,
			Roles:    []kafka.ProcessRoles{role},
		},
	}
}

func TestResolveTopicReplicationFactorFromNodePools(t *testing.T) {
	scheme := newErrorPathScheme()
	tests := []struct {
		name       string
		brokers    []*kafka.KafkaNodePool
		explicit   *int32
		wantFactor *int32
		wantErrSub string
		wantCopy   bool
	}{
		{
			name:       "unset on one broker defaults to 1",
			brokers:    []*kafka.KafkaNodePool{newBrokerNodePool("brokers", "default", "kafka-cluster", 1, kafka.BROKER_PROCESSROLES), newBrokerNodePool("controllers", "default", "kafka-cluster", 1, kafka.CONTROLLER_PROCESSROLES)},
			wantFactor: ptr.To(int32(1)),
			wantCopy:   true,
		},
		{
			name:       "unset on two brokers defaults to 2",
			brokers:    []*kafka.KafkaNodePool{newBrokerNodePool("brokers", "default", "kafka-cluster", 2, kafka.BROKER_PROCESSROLES)},
			wantFactor: ptr.To(int32(2)),
			wantCopy:   true,
		},
		{
			name:    "unset on three brokers preserves built-in default",
			brokers: []*kafka.KafkaNodePool{newBrokerNodePool("brokers", "default", "kafka-cluster", 3, kafka.BROKER_PROCESSROLES)},
		},
		{
			name:       "explicit factor within broker count is kept",
			brokers:    []*kafka.KafkaNodePool{newBrokerNodePool("brokers", "default", "kafka-cluster", 2, kafka.BROKER_PROCESSROLES)},
			explicit:   ptr.To(int32(2)),
			wantFactor: ptr.To(int32(2)),
		},
		{
			name:       "explicit factor above broker count is rejected",
			brokers:    []*kafka.KafkaNodePool{newBrokerNodePool("brokers", "default", "kafka-cluster", 1, kafka.BROKER_PROCESSROLES)},
			explicit:   ptr.To(int32(2)),
			wantErrSub: "exceeds the 1 Kafka broker",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inst := newErrorPathInstance()
			inst.Spec.KafkastoreTopicReplicationFactor = tc.explicit
			builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst)
			for _, pool := range tc.brokers {
				builder = builder.WithObjects(pool)
			}
			c := builder.Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

			got, err := r.resolveTopicReplicationFactor(context.Background(), inst, "kafka-cluster", logr.Logger{})
			if tc.wantErrSub != "" {
				if err == nil || !isInvalidSpecError(err) || !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("expected InvalidSpec error containing %q, got %v", tc.wantErrSub, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantFactor == nil {
				if got.Spec.KafkastoreTopicReplicationFactor != nil {
					t.Errorf("expected replication factor to stay unset, got %d", *got.Spec.KafkastoreTopicReplicationFactor)
				}
				return
			}
			if got.Spec.KafkastoreTopicReplicationFactor == nil || *got.Spec.KafkastoreTopicReplicationFactor != *tc.wantFactor {
				t.Fatalf("expected effective factor %d, got %v", *tc.wantFactor, got.Spec.KafkastoreTopicReplicationFactor)
			}
			if tc.wantCopy && got == inst {
				t.Error("expected a deep copy when the effective factor differs from the CR spec")
			}
		})
	}
}

func isInvalidSpecError(err error) bool {
	_, ok := invalidSpecErrorDetails(err)
	return ok
}

func TestKafkaBrokerCountLegacyUnstructuredReplicas(t *testing.T) {
	// Use a scheme without the typed Kafka registration so the fake client
	// preserves the unstructured legacy spec.kafka.replicas field.
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newErrorPathInstance()
	raw := &unstructured.Unstructured{}
	raw.SetGroupVersionKind(schema.GroupVersionKind{Group: "kafka.strimzi.io", Version: "v1", Kind: "Kafka"})
	raw.SetName("kafka-cluster")
	raw.SetNamespace(inst.Namespace)
	raw.Object["spec"] = map[string]interface{}{
		"kafka": map[string]interface{}{"replicas": int64(2)},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, raw).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	got, known, err := r.kafkaBrokerCount(context.Background(), inst, "kafka-cluster", logr.Logger{})
	if err != nil || !known || got != 2 {
		t.Fatalf("expected legacy spec.kafka.replicas=2 to be read, got count=%d known=%v err=%v", got, known, err)
	}
}

func TestReconcileDefaultReplicationFactorAndRejectTooLarge(t *testing.T) {
	ctx := context.Background()

	t.Run("one-broker cluster defaults the factor in the rendered Deployment", func(t *testing.T) {
		scheme := newErrorPathScheme()
		inst := newErrorPathInstance()
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Listener = "tls"
		kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
		pool := newBrokerNodePool("brokers", inst.Namespace, "kafka-cluster", 1, kafka.BROKER_PROCESSROLES)
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, pool).
			WithStatusSubresource(inst, &apps.Deployment{}).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}

		result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}})
		if err != nil || result.RequeueAfter != time.Second {
			t.Fatalf("expected Deployment creation, got result=%v err=%v", result, err)
		}
		dep := &apps.Deployment{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get Deployment: %v", err)
		}
		env, ok := envByName(dep.Spec.Template.Spec.Containers[0].Env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR")
		if !ok || env.Value != "1" {
			t.Fatalf("expected defaulted replication factor env 1, got ok=%v value=%q", ok, env.Value)
		}
	})

	t.Run("explicit factor above broker count is terminal InvalidSpec", func(t *testing.T) {
		scheme := newErrorPathScheme()
		inst := newErrorPathInstance()
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Listener = "tls"
		inst.Spec.KafkastoreTopicReplicationFactor = ptr.To(int32(2))
		kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
		pool := newBrokerNodePool("brokers", inst.Namespace, "kafka-cluster", 1, kafka.BROKER_PROCESSROLES)
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, pool).
			WithStatusSubresource(inst, &apps.Deployment{}).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}

		result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}})
		if err != nil || result.RequeueAfter != 0 {
			t.Fatalf("expected terminal InvalidSpec with no requeue, got result=%v err=%v", result, err)
		}
		stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
			t.Fatalf("failed to get CR: %v", err)
		}
		if stored.Status.Status != "InvalidSpec" {
			t.Errorf("expected status.status InvalidSpec, got %q", stored.Status.Status)
		}
		ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
		if ready == nil || ready.Reason != "InvalidReplicationFactor" {
			t.Fatalf("expected Ready=False/InvalidReplicationFactor, got %+v", ready)
		}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
			t.Fatalf("expected no Deployment for an invalid replication factor, got %v", err)
		}
	})
}
