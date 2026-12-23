package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	apps "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	eventsfake "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestHTTPSManualScalingAboveOneReplicaRejected(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.UID = "https-scale-uid"
	inst.Spec.SecureHTTP = true
	inst.Spec.Replicas = nil
	inst.Spec.TLSSecretName = ""
	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name + deploySuffix, Namespace: inst.Namespace},
		Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(2))},
	}
	if err := ctrl.SetControllerReference(inst, dep, scheme); err != nil {
		t.Fatalf("failed to set Deployment owner: %v", err)
	}
	recorder := eventsfake.NewFakeRecorder(16)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, dep, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}
	ctx := context.Background()
	result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}})
	if err != nil {
		t.Fatalf("manual HTTPS scaling violation must be terminal status, not reconcile error: %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for terminal invalid spec, got %v", result.RequeueAfter)
	}
	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, updated); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	if updated.Status.Status != "InvalidSpec" {
		t.Errorf("status = %q, want InvalidSpec", updated.Status.Status)
	}
	ready := findCondition(updated, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "HTTPSManualScalingUnsupported" {
		t.Fatalf("expected Ready=False/HTTPSManualScalingUnsupported, got %+v", ready)
	}
	if !strings.Contains(ready.Message, "spec.replicas") || !strings.Contains(ready.Message, "replicas=2") {
		t.Errorf("Ready message not actionable: %q", ready.Message)
	}
	select {
	case event := <-recorder.Events:
		if !strings.Contains(event, "Warning") || !strings.Contains(event, "spec.replicas") {
			t.Errorf("expected actionable Warning event, got %q", event)
		}
	default:
		t.Error("expected a Warning event for unsupported HTTPS manual scaling")
	}
}

func TestStorageTopicClusterMismatchRejectedAndMapped(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Labels = map[string]string{strimziClusterLabel: "cluster-a"}
	inst.Spec.SecureHTTP = false
	inst.Spec.TLSSecretName = ""
	inst.Spec.KafkastoreTopic = "registry-schemas"
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	otherTopic := &kafka.KafkaTopic{
		ObjectMeta: metav1.ObjectMeta{Name: "registry-schemas", Namespace: inst.Namespace, Labels: map[string]string{strimziClusterLabel: "cluster-b"}},
		Spec: &kafka.KafkaTopicSpec{
			Partitions: ptr.To(int32(1)),
			Replicas:   ptr.To(int32(3)),
			Config:     kafka.MapStringObject{"cleanup.policy": "compact"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, otherTopic).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	err := r.validateManagedStorageTopic(context.Background(), inst, "cluster-a")
	if err == nil || !isStorageTopicConfigError(err) {
		t.Fatalf("expected terminal cluster-mismatch storage topic error, got %v", err)
	}
	if !strings.Contains(err.Error(), `belongs to Kafka cluster "cluster-b"`) {
		t.Errorf("expected explicit cluster mismatch message, got %q", err.Error())
	}

	// Watch mapping filters by the selected cluster's label, so a same-name
	// KafkaTopic in cluster-b never enqueues the cluster-a CR.
	crA := newTestInstance()
	crA.Name = "sr-a"
	crA.Labels = map[string]string{strimziClusterLabel: "cluster-a"}
	crA.Spec.KafkastoreTopic = "registry-schemas"
	crB := newTestInstance()
	crB.Name = "sr-b"
	crB.Labels = map[string]string{strimziClusterLabel: "cluster-b"}
	crB.Spec.KafkastoreTopic = "registry-schemas"
	mc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(crA, crB).Build()
	mr := &StrimziSchemaRegistryReconciler{Client: mc, Scheme: scheme}
	got := sortedRequestNames(mr.mapKafkaTopicToRequests(context.Background(), otherTopic))
	if len(got) != 1 || got[0].Name != "sr-b" {
		t.Fatalf("cluster-b topic should enqueue only sr-b, got %v", got)
	}
	otherTopic.Labels[strimziClusterLabel] = "cluster-a"
	got = sortedRequestNames(mr.mapKafkaTopicToRequests(context.Background(), otherTopic))
	if len(got) != 1 || got[0].Name != "sr-a" {
		t.Fatalf("cluster-a topic should enqueue only sr-a, got %v", got)
	}
}

func TestKafkaNodePoolListFailureBlocksReconcile(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	base := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	injected := errors.New("forbidden: kafkanodepools.kafka.strimzi.io")
	c := interceptor.NewClient(base, interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*kafka.KafkaNodePoolList); ok {
				return injected
			}
			return cl.List(ctx, list, opts...)
		},
	})
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	result, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}})
	if err == nil || !errors.Is(err, injected) {
		t.Fatalf("expected KafkaNodePool list failure to propagate, got result=%v err=%v", result, err)
	}
	dep := &apps.Deployment{}
	if getErr := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); getErr == nil {
		t.Error("no Deployment may be rendered while broker discovery is unavailable")
	}
}

func TestKafkaNodePoolScaleRecoversReplicationFactor(t *testing.T) {
	ctx := context.Background()
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.KafkastoreTopicReplicationFactor = ptr.To(int32(2))
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	pool := newBrokerNodePool("brokers", inst.Namespace, "kafka-cluster", 1, kafka.BROKER_PROCESSROLES)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR, pool).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("invalid factor reconcile returned error: %v", err)
	}
	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, req.NamespacedName, updated); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	if updated.Status.Status != "InvalidSpec" {
		t.Fatalf("expected InvalidSpec above broker count, got %q", updated.Status.Status)
	}

	// Scale the KafkaNodePool to two brokers; the mapped event re-runs
	// reconciliation and creates the Deployment with the requested factor.
	if err := c.Get(ctx, types.NamespacedName{Name: pool.Name, Namespace: pool.Namespace}, pool); err != nil {
		t.Fatalf("failed to get pool: %v", err)
	}
	pool.Spec.Replicas = 2
	if err := c.Update(ctx, pool); err != nil {
		t.Fatalf("failed to scale pool: %v", err)
	}
	calls := sortedRequestNames(r.mapStrimziResourceToRequests(ctx, pool, false))
	if len(calls) != 1 || calls[0].Name != inst.Name {
		t.Fatalf("KafkaNodePool scale must map to its CR, got %v", calls)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile after pool scale failed: %v", err)
	}
	dep := &apps.Deployment{}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
		t.Fatalf("Deployment not created after pool scale recovery: %v", err)
	}
	env, ok := envByName(dep.Spec.Template.Spec.Containers[0].Env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR")
	if !ok || env.Value != "2" {
		t.Errorf("replication factor env = ok:%v value:%q, want 2", ok, env.Value)
	}
}
