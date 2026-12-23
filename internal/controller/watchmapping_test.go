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
	"sort"
	"testing"

	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// sortedRequestNames returns the requested names as a deterministically
// ordered slice so assertions never depend on List/watch ordering.
func sortedRequestNames(requests []reconcile.Request) []types.NamespacedName {
	names := make([]types.NamespacedName, 0, len(requests))
	for _, req := range requests {
		names = append(names, req.NamespacedName)
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i].Namespace != names[j].Namespace {
			return names[i].Namespace < names[j].Namespace
		}
		return names[i].Name < names[j].Name
	})
	return names
}

// the Kafka CR watch must map by the Kafka CR's name — Strimzi never
// sets the strimzi.io/cluster label on the Kafka CR itself, only on the
// resources it manages and (mandatorily) on KafkaUser CRs. The fixtures below
// therefore deliberately use an unlabeled, real-shaped Kafka CR. If the mapper
// regresses to the old label lookup, every Kafka subtest fails.
func TestMapKafkaToRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	matching := newTestInstance()
	matching.Name = "sr-matching"
	matching.Namespace = "default"
	matching.Labels = map[string]string{strimziClusterLabel: "kafka"}

	otherCluster := newTestInstance()
	otherCluster.Name = "sr-other-cluster"
	otherCluster.Namespace = "default"
	otherCluster.Labels = map[string]string{strimziClusterLabel: "other"}

	otherNamespace := newTestInstance()
	otherNamespace.Name = "sr-other-namespace"
	otherNamespace.Namespace = "other-ns"
	otherNamespace.Labels = map[string]string{strimziClusterLabel: "kafka"}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(matching, otherCluster, otherNamespace).Build()
	reconciler := &StrimziSchemaRegistryReconciler{Client: fakeClient, Scheme: scheme}
	ctx := context.Background()

	// newKafkaCR builds a Kafka object the way Strimzi actually presents it:
	// no strimzi.io/cluster label, cluster identity in the name, and a
	// populated status.listeners entry as emitted by the Kafka operator.
	newKafkaCR := func(name, namespace, bootstrap string) *kafka.Kafka {
		return &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: namespace,
			},
			Status: &kafka.KafkaStatus{
				Listeners: []kafka.ListenerStatus{
					{
						Name:             "tls",
						BootstrapServers: bootstrap,
					},
				},
			},
		}
	}

	t.Run("unlabeled Kafka CR enqueues CRs labelled with its name", func(t *testing.T) {
		kafkaObj := newKafkaCR("kafka", "default", "kafka-kafka-bootstrap.default.svc:9093")
		if _, ok := kafkaObj.Labels[strimziClusterLabel]; ok {
			t.Fatalf("fixture must not carry the %q label", strimziClusterLabel)
		}

		got := sortedRequestNames(reconciler.mapKafkaToRequests(ctx, kafkaObj))
		if len(got) != 1 {
			t.Fatalf("expected exactly 1 request, got %v", got)
		}
		if got[0].Name != "sr-matching" || got[0].Namespace != "default" {
			t.Errorf("expected sr-matching in default, got %v", got[0])
		}
	})

	t.Run("unlabeled Kafka CR for an unknown cluster enqueues nothing", func(t *testing.T) {
		kafkaObj := newKafkaCR("unrelated-kafka", "default", "unrelated-kafka-bootstrap.default.svc:9093")
		if got := reconciler.mapKafkaToRequests(ctx, kafkaObj); len(got) != 0 {
			t.Errorf("expected no requests for a Kafka CR no CR references, got %v", got)
		}
	})

	t.Run("Kafka CR in another namespace does not reach CRs of the same cluster", func(t *testing.T) {
		kafkaObj := newKafkaCR("kafka", "other-ns", "kafka-kafka-bootstrap.other-ns.svc:9093")
		got := sortedRequestNames(reconciler.mapKafkaToRequests(ctx, kafkaObj))
		if len(got) != 1 {
			t.Fatalf("expected exactly 1 namespace-scoped request, got %v", got)
		}
		if got[0].Name != "sr-other-namespace" || got[0].Namespace != "other-ns" {
			t.Errorf("expected sr-other-namespace in other-ns, got %v", got[0])
		}
	})

	t.Run("legacy KafkaUser label plus name path still maps", func(t *testing.T) {
		user := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "sr-matching",
				Namespace: "default",
				Labels:    map[string]string{strimziClusterLabel: "kafka"},
			},
		}
		got := sortedRequestNames(reconciler.mapStrimziResourceToRequests(ctx, user, true))
		if len(got) != 1 {
			t.Fatalf("expected exactly 1 request for the labelled KafkaUser, got %v", got)
		}
		if got[0].Name != "sr-matching" || got[0].Namespace != "default" {
			t.Errorf("expected sr-matching in default, got %v", got[0])
		}

		unlabeled := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{Name: "sr-matching", Namespace: "default"},
		}
		if got := reconciler.mapStrimziResourceToRequests(ctx, unlabeled, true); len(got) != 0 {
			t.Errorf("expected no requests for an unlabelled KafkaUser, got %v", got)
		}
	})
}

// SetupWithManager installs the Kafka watch mapper through
// kafkaWatchMapper(), whose value can be supplied as a constructor argument
// (KafkaWatchMapper). A nil field must select the production name-based mapper
// so the  behavior is unchanged; a set field must be used verbatim so the
// watch pipeline can be exercised without reaching into package internals.
func TestKafkaWatchMapperInjection(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	matching := newTestInstance()
	matching.Name = "sr-injected"
	matching.Namespace = "default"
	matching.Labels = map[string]string{strimziClusterLabel: "kafka"}

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(matching).Build()
	ctx := context.Background()
	obj := &kafka.Kafka{ObjectMeta: metav1.ObjectMeta{Name: "kafka", Namespace: "default"}}

	t.Run("nil mapper falls back to the production mapper", func(t *testing.T) {
		reconciler := &StrimziSchemaRegistryReconciler{Client: fakeClient, Scheme: scheme}
		got := sortedRequestNames(reconciler.kafkaWatchMapper()(ctx, obj))
		if len(got) != 1 || got[0].Name != "sr-injected" || got[0].Namespace != "default" {
			t.Errorf("expected the default mapper to enqueue sr-injected/default, got %v", got)
		}
	})

	t.Run("injected mapper is used verbatim", func(t *testing.T) {
		calls := 0
		want := reconcile.Request{NamespacedName: types.NamespacedName{Name: "stub", Namespace: "stub-ns"}}
		reconciler := &StrimziSchemaRegistryReconciler{
			Client: fakeClient,
			Scheme: scheme,
			KafkaWatchMapper: func(context.Context, client.Object) []reconcile.Request {
				calls++
				return []reconcile.Request{want}
			},
		}

		got := reconciler.kafkaWatchMapper()(ctx, obj)
		if calls != 1 {
			t.Errorf("expected the injected mapper to be called once, got %d", calls)
		}
		if len(got) != 1 || got[0].NamespacedName != want.NamespacedName {
			t.Errorf("expected the injected mapper result %v, got %v", want, got)
		}
	})
}

// TestMapKafkaTopicToRequests covers the KafkaTopic watch mapper: a
// topic event must enqueue exactly the CRs whose effective storage topic is
// that topic. Repairing the topic then converges the CR without waiting for
// the error backoff clock.
func TestMapKafkaTopicToRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	explicit := newTestInstance()
	explicit.Name = "sr-explicit"
	explicit.Namespace = "default"
	explicit.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	explicit.Spec.KafkastoreTopic = "sr-schemas"

	defaulted := newTestInstance()
	defaulted.Name = "sr-default"
	defaulted.Namespace = "default"
	defaulted.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	defaulted.Spec.KafkastoreTopic = ""

	unrelated := newTestInstance()
	unrelated.Name = "sr-unrelated"
	unrelated.Namespace = "default"
	unrelated.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	unrelated.Spec.KafkastoreTopic = "other-topic"

	otherNamespace := newTestInstance()
	otherNamespace.Name = "sr-other-namespace"
	otherNamespace.Namespace = "other-ns"
	otherNamespace.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	otherNamespace.Spec.KafkastoreTopic = "sr-schemas"

	reconciler := &StrimziSchemaRegistryReconciler{
		Client: fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(explicit, defaulted, unrelated, otherNamespace).Build(),
		Scheme: scheme,
	}
	ctx := context.Background()

	topic := func(namespace, name string) *kafka.KafkaTopic {
		return &kafka.KafkaTopic{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: map[string]string{strimziClusterLabel: "kafka-cluster"}}}
	}

	t.Run("explicit storage topic enqueues its CR only", func(t *testing.T) {
		got := sortedRequestNames(reconciler.mapKafkaTopicToRequests(ctx, topic("default", "sr-schemas")))
		want := []types.NamespacedName{{Namespace: "default", Name: "sr-explicit"}}
		if len(got) != 1 || got[0] != want[0] {
			t.Errorf("expected %v, got %v", want, got)
		}
	})

	t.Run("default storage topic name matches a CR with an unset field", func(t *testing.T) {
		got := sortedRequestNames(reconciler.mapKafkaTopicToRequests(ctx, topic("default", "registry-schemas")))
		want := []types.NamespacedName{{Namespace: "default", Name: "sr-default"}}
		if len(got) != 1 || got[0] != want[0] {
			t.Errorf("expected %v, got %v", want, got)
		}
	})

	t.Run("unrelated topic enqueues nothing", func(t *testing.T) {
		if got := reconciler.mapKafkaTopicToRequests(ctx, topic("default", "not-a-storage-topic")); len(got) != 0 {
			t.Errorf("expected no requests, got %v", got)
		}
	})

	t.Run("same topic name in another namespace is not matched", func(t *testing.T) {
		if got := reconciler.mapKafkaTopicToRequests(ctx, topic("other-ns-2", "sr-schemas")); len(got) != 0 {
			t.Errorf("expected no requests, got %v", got)
		}
	})
}

// TestKafkaWatchPredicate covers the Kafka watch predicate: updates flow only
// when the spec, status.listeners or Ready conditions changed; unrelated
// high-frequency status churn is ignored without breaking Create/Delete.
func TestKafkaWatchPredicate(t *testing.T) {
	p := kafkaWatchPredicate()
	newKafka := func() *kafka.Kafka {
		return &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka", Namespace: "default"},
			Spec:       &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{Version: "4.3.2"}},
			Status: &kafka.KafkaStatus{
				ClusterId: "cluster-1",
				Listeners: []kafka.ListenerStatus{{
					Name:             "plain",
					BootstrapServers: "kafka-bootstrap:9092",
				}},
				Conditions: []kafka.Condition{
					{Type: "Ready", Status: "True", Reason: "Ready"},
					{Type: "Warning", Status: "False", Reason: "Other"},
				},
			},
		}
	}

	oldObj := newKafka()
	if !p.Create(event.CreateEvent{Object: oldObj}) {
		t.Error("expected Create events to pass")
	}
	if !p.Delete(event.DeleteEvent{Object: oldObj}) {
		t.Error("expected Delete events to pass")
	}
	if !p.Generic(event.GenericEvent{Object: oldObj}) {
		t.Error("expected Generic events to pass")
	}
	if p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newKafka()}) {
		t.Error("expected an identical Kafka update to be filtered")
	}

	specChanged := newKafka()
	specChanged.Spec.Kafka.Version = "4.4.0"
	if !p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: specChanged}) {
		t.Error("expected a spec change to pass")
	}

	listenerChanged := newKafka()
	listenerChanged.Status.Listeners[0].BootstrapServers = "kafka-bootstrap:9192"
	if !p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: listenerChanged}) {
		t.Error("expected a status.listeners change to pass")
	}

	readyChanged := newKafka()
	readyChanged.Status.Conditions[0].Status = "False"
	if !p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: readyChanged}) {
		t.Error("expected a Ready condition change to pass")
	}

	unrelatedStatus := newKafka()
	unrelatedStatus.Status.ClusterId = "cluster-2"
	unrelatedStatus.Status.KafkaVersion = "4.3.2"
	unrelatedStatus.Status.Conditions[1].Message = "unrelated condition churn"
	if p.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: unrelatedStatus}) {
		t.Error("expected unrelated Kafka status churn to be filtered")
	}

	nilStatus := newKafka()
	nilStatus.Status = nil
	if !p.Update(event.UpdateEvent{ObjectOld: nilStatus, ObjectNew: oldObj}) {
		t.Error("expected status.listeners appearing from a nil status to pass")
	}
}
