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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	monitoring "github.com/randsw/schema-registry-operator-strimzi/metrics"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
	eventsfake "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	sigsyaml "sigs.k8s.io/yaml"
)

// newTestKafkaCR returns a Kafka CR whose status exposes a "tls" listener so
// getKafkaBootstrapServers resolves against the fake client.
func newTestKafkaCR(name, namespace string) *kafka.Kafka {
	return &kafka.Kafka{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: &kafka.KafkaStatus{
			Listeners: []kafka.ListenerStatus{
				{Name: "tls", BootstrapServers: name + "-kafka-bootstrap:9093"},
			},
		},
	}
}

// TestHTTPSMultiReplicaValidationError is a table-driven test for the
// secure-HTTP replica guard: multi-replica HTTPS with operator-managed
// per-ordinal certificates is valid up to 16 replicas, while the shared
// user-provided TLS secret and counts above 16 stay rejected.
func TestHTTPSMultiReplicaValidationError(t *testing.T) {
	cases := []struct {
		name     string
		replicas *int32
		secure   bool
		tlsName  string
		wantErr  bool
	}{
		{name: "replicas=2 securehttp with managed per-replica certs is valid", replicas: ptr.To(int32(2)), secure: true},
		{name: "replicas=3 securehttp with managed per-replica certs is valid", replicas: ptr.To(int32(3)), secure: true},
		{name: "replicas=1 securehttp is valid", replicas: ptr.To(int32(1)), secure: true},
		{name: "unset replicas (default 1) securehttp is valid", secure: true},
		{name: "replicas=16 securehttp is valid", replicas: ptr.To(int32(16)), secure: true},
		{name: "replicas=17 securehttp exceeds the cap", replicas: ptr.To(int32(17)), secure: true, wantErr: true},
		{name: "replicas=2 securehttp with a shared user tls secret is rejected", replicas: ptr.To(int32(2)), secure: true, tlsName: "user-tls", wantErr: true},
		{name: "replicas=2 plain http is valid", replicas: ptr.To(int32(2))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.SecureHTTP = tc.secure
			inst.Spec.TLSSecretName = tc.tlsName
			inst.Spec.Replicas = tc.replicas

			msg := httpsMultiReplicaValidationError(inst)
			if tc.wantErr && msg == "" {
				t.Error("expected a validation error, got none")
			}
			if !tc.wantErr && msg != "" {
				t.Errorf("expected no validation error, got %q", msg)
			}
		})
	}
}

// TestUpdateExistingDeploymentBootstrapDrift covers the live-input drift
// fix: the Kafka bootstrap address is rendered into the deployment env from
// the Kafka CR's status, which the CR spec hash cannot see. When the Kafka
// listener is rebuilt (different bootstrap service or port) the deployment
// must be updated even though the CR spec — and therefore the hash — is
// unchanged; otherwise the pods keep the stale bootstrap address forever.
func TestUpdateExistingDeploymentBootstrapDrift(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	// PLAINTEXT avoids any JKS/user-secret requirements; only the Kafka CR
	// with status listeners is needed.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
		},
	}

	desiredHash := computeSpecHash(inst)

	// The Kafka CR exposes the current bootstrap address; the deployment
	// under test may carry a stale one.
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	currentBootstrap := kafkaCR.Status.Listeners[0].BootstrapServers

	// The fixture is operator-complete (built by buildDeploymentSpec) so a
	// steady-state reconcile reports no drift; the bootstrap env value and
	// the spec hash are then adjusted per scenario.
	newDeployment := func(hash, bootstrapEnv string) *apps.Deployment {
		dep := newOperatorDeployment(t, scheme, inst, currentBootstrap, "")
		if bootstrapEnv != "" && bootstrapEnv != currentBootstrap {
			// Simulate a stale bootstrap address rendered into the env.
			env := dep.Spec.Template.Spec.Containers[0].Env
			for i := range env {
				if env[i].Name == bootstrapServersEnv {
					env[i].Value = bootstrapEnv
				}
			}
		}
		if hash != "" {
			dep.Annotations[keyPrefix+"/specHash"] = hash
			dep.Spec.Template.Annotations[keyPrefix+"/specHash"] = hash
		}
		return dep
	}

	newReconciler := func(dep *apps.Deployment) *StrimziSchemaRegistryReconciler {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, dep).
			Build()
		return &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
	}

	ctx := context.Background()
	logger := logr.Logger{}

	t.Run("stale bootstrap address triggers a deployment update", func(t *testing.T) {
		dep := newDeployment(desiredHash, "old-bootstrap:9092")
		r := newReconciler(dep)

		updated, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !specChanged {
			t.Fatal("expected specChanged=true when the bootstrap address drifted")
		}
		if got := deploymentBootstrapServers(updated); got != currentBootstrap {
			t.Errorf("expected the deployment env to carry the current bootstrap %q, got %q", currentBootstrap, got)
		}
	})

	t.Run("current bootstrap address stays in steady state", func(t *testing.T) {
		dep := newDeployment(desiredHash, currentBootstrap)
		r := newReconciler(dep)

		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if specChanged {
			t.Fatal("expected specChanged=false when the bootstrap address matches")
		}
	})

	t.Run("drift update is idempotent", func(t *testing.T) {
		dep := newDeployment(desiredHash, "old-bootstrap:9092")
		r := newReconciler(dep)

		updated, _, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error on the drift update: %v", err)
		}
		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, updated)
		if err != nil {
			t.Fatalf("unexpected error on the follow-up reconcile: %v", err)
		}
		if specChanged {
			t.Fatal("expected specChanged=false once the bootstrap address is reconciled")
		}
	})
}

// TestUpdateExistingDeploymentConfigOverriddenEventSpam covers the
// ConfigKeyOverridden Warning events must be emitted only when the
// deployment spec actually changed, not on every reconcile. A CR with
// reserved spec.configuration keys is reconciled repeatedly against a
// Deployment whose spec hash is current: steady-state reconciles must
// produce zero events, while a real spec change must produce exactly one
// event per overridden key.
func TestUpdateExistingDeploymentConfigOverriddenEventSpam(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	recorder := eventsfake.NewFakeRecorder(64)
	events := recorder.Events

	inst := newTestInstance()
	// PLAINTEXT avoids any JKS/user-secret requirements; only the Kafka CR
	// with status listeners is needed.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Configuration = map[string]string{
		// Reserved keys: both are operator-managed and must be reported
		// as overridden (sorted order: heap.opts before schema.registry.group.id?
		// sorted: "heap.opts" < "schema.registry.group.id").
		"schema.registry.group.id": "custom-group",
		"heap.opts":                "-Xmx1g",
	}
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
		},
	}

	desiredHash := computeSpecHash(inst)

	// The fixture is operator-complete (built by buildDeploymentSpec) so a
	// steady-state reconcile reports no drift; the spec hash is adjusted per
	// scenario.
	newDeployment := func(hash string) *apps.Deployment {
		bootstrap := newTestKafkaCR("kafka-cluster", inst.Namespace).Status.Listeners[0].BootstrapServers
		return newOperatorDeployment(t, scheme, inst, bootstrap, hash)
	}

	newReconciler := func(dep *apps.Deployment) (*StrimziSchemaRegistryReconciler, *apps.Deployment) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), dep).
			Build()
		stored := &apps.Deployment{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: dep.Name, Namespace: dep.Namespace}, stored); err != nil {
			t.Fatalf("failed to get the seeded deployment: %v", err)
		}
		return &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme, Recorder: recorder}, stored
	}

	drainEvents := func() []string {
		var got []string
		for {
			select {
			case e := <-events:
				got = append(got, e)
			default:
				return got
			}
		}
	}

	ctx := context.Background()
	logger := logr.Logger{}

	t.Run("zero events when the spec hash is unchanged", func(t *testing.T) {
		r, dep := newReconciler(newDeployment(desiredHash))
		// Several steady-state reconciles: this is exactly the spam pattern
		//  removes — every reconcile rebuilds the desired spec and used to
		// emit one Warning per reserved key.
		for i := 0; i < 3; i++ {
			_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if specChanged {
				t.Fatal("expected specChanged=false for an unchanged spec hash")
			}
		}
		if got := drainEvents(); len(got) != 0 {
			t.Errorf("expected zero events for steady-state reconciles, got %d: %v", len(got), got)
		}
	})

	t.Run("exactly one event per overridden key when the spec changed", func(t *testing.T) {
		// The Deployment carries a stale hash, so the spec is genuinely
		// changed and the reserved keys must be reported.
		r, dep := newReconciler(newDeployment("stale-hash"))
		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !specChanged {
			t.Fatal("expected specChanged=true for a stale spec hash")
		}
		got := drainEvents()
		if len(got) != 2 {
			t.Fatalf("expected exactly 2 ConfigKeyOverridden events (one per reserved key), got %d: %v", len(got), got)
		}
		for _, key := range []string{"heap.opts", "schema.registry.group.id"} {
			found := false
			for _, e := range got {
				if strings.Contains(e, "ConfigKeyOverridden") && strings.Contains(e, key) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected a ConfigKeyOverridden event naming %q, events: %v", key, got)
			}
		}
	})
}

// TestUpdateExistingDeploymentPreservesManualReplicas covers a spec
// change must not reset a manually scaled Deployment. The CR exposes no
// replicas field, so the operator never desires a specific replica count and
// the live Spec.Replicas (set by `kubectl scale`) must survive the update;
// a Deployment left at the default (nil) must stay nil.
func TestUpdateExistingDeploymentPreservesManualReplicas(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	// PLAINTEXT avoids any JKS/user-secret requirements; only the Kafka CR
	// with status listeners is needed.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
		},
	}

	desiredHash := computeSpecHash(inst)

	// The fixture is operator-complete (built by buildDeploymentSpec) so a
	// steady-state reconcile reports no drift; the spec hash and the replica
	// count are adjusted per scenario.
	newDeployment := func(hash string, replicas *int32) *apps.Deployment {
		bootstrap := newTestKafkaCR("kafka-cluster", inst.Namespace).Status.Listeners[0].BootstrapServers
		dep := newOperatorDeployment(t, scheme, inst, bootstrap, hash)
		dep.Spec.Replicas = replicas
		return dep
	}

	newReconciler := func(dep *apps.Deployment) (*StrimziSchemaRegistryReconciler, *apps.Deployment) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), dep).
			Build()
		stored := &apps.Deployment{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: dep.Name, Namespace: dep.Namespace}, stored); err != nil {
			t.Fatalf("failed to get the seeded deployment: %v", err)
		}
		return &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}, stored
	}

	ctx := context.Background()
	logger := logr.Logger{}

	t.Run("manually scaled replicas survive a spec change", func(t *testing.T) {
		r, dep := newReconciler(newDeployment("stale-hash", ptr.To(int32(3))))
		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !specChanged {
			t.Fatal("expected specChanged=true for a stale spec hash")
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 3 {
			t.Errorf("expected the manually scaled replicas (3) to survive the spec update, got %v", dep.Spec.Replicas)
		}
	})

	t.Run("unset replicas stay unset across a spec change", func(t *testing.T) {
		r, dep := newReconciler(newDeployment("stale-hash", nil))
		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !specChanged {
			t.Fatal("expected specChanged=true for a stale spec hash")
		}
		if dep.Spec.Replicas != nil {
			t.Errorf("expected replicas to stay unset, got %d", *dep.Spec.Replicas)
		}
	})

	t.Run("steady-state reconcile leaves replicas untouched", func(t *testing.T) {
		r, dep := newReconciler(newDeployment(desiredHash, ptr.To(int32(5))))
		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if specChanged {
			t.Fatal("expected specChanged=false for an unchanged spec hash")
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 5 {
			t.Errorf("expected replicas to stay 5 in steady state, got %v", dep.Spec.Replicas)
		}
	})
}

// TestBuildDeploymentSpecReplicas covers the desired replica count from
// spec.replicas must be propagated to the Deployment, with an unset value
// defaulting to 1 (the Deployment API default, so CRs created before the
// field existed behave unchanged).
func TestBuildDeploymentSpecReplicas(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	build := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *apps.Deployment {
		t.Helper()
		r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
		dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "",
			kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return dep
	}

	newInst := func() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
		}
		return inst
	}

	t.Run("unset replicas default to 1", func(t *testing.T) {
		dep := build(t, newInst())
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
			t.Errorf("expected the default replica count 1, got %v", dep.Spec.Replicas)
		}
	})

	t.Run("explicit replicas are propagated", func(t *testing.T) {
		inst := newInst()
		inst.Spec.Replicas = ptr.To(int32(3))
		dep := build(t, inst)
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 3 {
			t.Errorf("expected the CR replica count 3 on the Deployment, got %v", dep.Spec.Replicas)
		}
	})
}

// TestUpdateExistingDeploymentAppliesCRReplicas covers when the CR sets
// spec.replicas, the desired replica count must win over a manually scaled
// Deployment on a spec change. The  preservation applies only when the CR
// leaves replicas unset.
func TestUpdateExistingDeploymentAppliesCRReplicas(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Replicas = ptr.To(int32(3))
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
	}

	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			Annotations:     map[string]string{keyPrefix + "/specHash": "stale-hash"},
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			// Operator-created deployments carry the stable identity selector
			// Without it updateExistingDeployment would treat this
			// fixture as a legacy selector and migrate it.
			Selector: &metav1.LabelSelector{MatchLabels: selectorLabelsForStrimziSchemaRegistryOperator(inst.Name)},
			// A manual `kubectl scale` left the Deployment at 5 replicas.
			Replicas: ptr.To(int32(5)),
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
			},
		},
	}

	client := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), dep).
		Build()
	stored := &apps.Deployment{}
	if err := client.Get(context.Background(), types.NamespacedName{Name: dep.Name, Namespace: dep.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the seeded deployment: %v", err)
	}

	r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
	_, specChanged, _ := r.updateExistingDeployment(inst, context.Background(), logr.Logger{}, stored)
	if !specChanged {
		t.Fatal("expected specChanged=true for a stale spec hash")
	}
	if stored.Spec.Replicas == nil || *stored.Spec.Replicas != 3 {
		t.Errorf("expected the CR replicas (3) to override the manually scaled 5, got %v", stored.Spec.Replicas)
	}
}

// TestSelectorLabelsInvariance covers the Deployment selector must be
// built from stable identity labels only. app.kubernetes.io/version is
// derived from the image tag and strimzi.io/cluster from the CR label; both
// are mutable while the selector field is immutable at the API server, so the
// selector must be invariant under image and cluster-label changes and must
// stay contained in the full label set.
func TestSelectorLabelsInvariance(t *testing.T) {
	const name = "test-sr"
	base := selectorLabelsForStrimziSchemaRegistryOperator(name)

	cases := []struct {
		image   string
		cluster string
	}{
		{image: "confluentinc/cp-schema-registry:7.6.1", cluster: "kafka-cluster"},
		{image: "confluentinc/cp-schema-registry:8.4.1", cluster: "other-cluster"},
		{image: "confluentinc/cp-schema-registry", cluster: ""},
	}

	for _, tc := range cases {
		full := labelsForStrimziSchemaRegistryOperator(name, tc.image, tc.cluster)
		sel := selectorLabelsForStrimziSchemaRegistryOperator(name)
		if !equality.Semantic.DeepEqual(sel, base) {
			t.Errorf("selector changed for image %q cluster %q: %v", tc.image, tc.cluster, sel)
		}
		for _, mutable := range []string{"app.kubernetes.io/version", "strimzi.io/cluster"} {
			if _, ok := sel[mutable]; ok {
				t.Errorf("selector contains the mutable label %q", mutable)
			}
		}
		for key, value := range sel {
			if full[key] != value {
				t.Errorf("selector label %q=%q is not contained in the full label set (got %q)", key, value, full[key])
			}
		}
		// The mutable labels remain on the Deployment/pod labels.
		if full["app.kubernetes.io/version"] == "" || full["strimzi.io/cluster"] != tc.cluster {
			t.Errorf("expected the mutable labels on the full label set for image %q cluster %q: %v", tc.image, tc.cluster, full)
		}
	}
}

// TestBuildDeploymentSpecStableSelector covers buildDeploymentSpec must
// place the stable identity subset in Selector.MatchLabels while the pod
// template keeps the full merged label set (the selector must stay contained
// in the pod labels so matching holds).
func TestBuildDeploymentSpecStableSelector(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
	}

	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
	dep, _, _ := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "",
		kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}, logr.Logger{})

	want := selectorLabelsForStrimziSchemaRegistryOperator(inst.Name)
	if !equality.Semantic.DeepEqual(dep.Spec.Selector.MatchLabels, want) {
		t.Errorf("expected the stable selector %v, got %v", want, dep.Spec.Selector.MatchLabels)
	}
	for _, mutable := range []string{"app.kubernetes.io/version", "strimzi.io/cluster"} {
		if _, ok := dep.Spec.Selector.MatchLabels[mutable]; ok {
			t.Errorf("selector contains the mutable label %q", mutable)
		}
	}
	for key, value := range want {
		if dep.Labels[key] != value {
			t.Errorf("expected the Deployment label %q=%q, got %q", key, value, dep.Labels[key])
		}
		if dep.Spec.Template.Labels[key] != value {
			t.Errorf("expected the pod template label %q=%q, got %q", key, value, dep.Spec.Template.Labels[key])
		}
	}
	if dep.Spec.Template.Labels["app.kubernetes.io/version"] != "8.4.1" {
		t.Errorf("expected the image-derived version label on the pod template, got %q", dep.Spec.Template.Labels["app.kubernetes.io/version"])
	}
	if dep.Spec.Template.Labels["strimzi.io/cluster"] != "kafka-cluster" {
		t.Errorf("expected the cluster label on the pod template, got %q", dep.Spec.Template.Labels["strimzi.io/cluster"])
	}
}

// TestUpdateExistingDeploymentRecreatesLegacySelector covers the
// migration: a Deployment whose selector predates the stable-selector fix
// cannot be updated in place (the selector field is immutable), so
// updateExistingDeployment must delete and re-create it via the
// createDeployment path, emit the DeploymentRecreated event, and leave
// operator-created deployments (stable selector) on the normal update path.
func TestUpdateExistingDeploymentRecreatesLegacySelector(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
	}
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)

	legacySelector := map[string]string{
		"app":                          inst.Name,
		"strimzi-schema-registry":      inst.Name,
		"app.kubernetes.io/instance":   inst.Name,
		"app.kubernetes.io/name":       "strimzischemaregistry",
		"app.kubernetes.io/managed-by": "strimzi-registry-operator",
		"app.kubernetes.io/part-of":    inst.Name,
		// Mutable labels a pre-fix operator put into the selector.
		"app.kubernetes.io/version": "7.6.1",
		"strimzi.io/cluster":        "kafka-cluster",
	}

	newDeployment := func(selector map[string]string, hash string) *apps.Deployment {
		return &apps.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + deploySuffix,
				Namespace:       inst.Namespace,
				Annotations:     map[string]string{keyPrefix + "/specHash": hash},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Spec: apps.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: selector},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: selector},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:7.6.1"}}},
				},
			},
		}
	}

	// countDeploymentDeletes returns interceptor.Funcs counting Delete calls
	// on Deployments, so tests can assert the migration (or its absence).
	countDeploymentDeletes := func(deleted *int) interceptor.Funcs {
		return interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*apps.Deployment); ok {
					*deleted++
				}
				return c.Delete(ctx, obj, opts...)
			},
		}
	}

	ctx := context.Background()
	logger := logr.Logger{}

	t.Run("legacy selector is deleted and re-created with the stable selector", func(t *testing.T) {
		recorder := eventsfake.NewFakeRecorder(16)
		dep := newDeployment(legacySelector, "stale-hash")
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, dep).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme, Recorder: recorder}

		updated, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if specChanged {
			t.Error("expected specChanged=false: the re-created Deployment already matches the desired state")
		}
		if updated == nil || updated.Spec.Selector == nil {
			t.Fatal("expected the re-created Deployment to be returned")
		}
		want := selectorLabelsForStrimziSchemaRegistryOperator(inst.Name)
		if !equality.Semantic.DeepEqual(updated.Spec.Selector.MatchLabels, want) {
			t.Errorf("expected the re-created Deployment to carry the stable selector %v, got %v", want, updated.Spec.Selector.MatchLabels)
		}
		if img := updated.Spec.Template.Spec.Containers[0].Image; img != "confluentinc/cp-schema-registry:8.4.1" {
			t.Errorf("expected the re-created Deployment to carry the desired image, got %q", img)
		}

		stored := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, stored); err != nil {
			t.Fatalf("expected the re-created Deployment to exist: %v", err)
		}
		if !equality.Semantic.DeepEqual(stored.Spec.Selector.MatchLabels, want) {
			t.Errorf("expected the stored Deployment to carry the stable selector, got %v", stored.Spec.Selector.MatchLabels)
		}
		select {
		case e := <-recorder.Events:
			if !strings.Contains(e, "DeploymentRecreated") {
				t.Errorf("expected a DeploymentRecreated event, got %q", e)
			}
		default:
			t.Error("expected a DeploymentRecreated event, got none")
		}
	})

	t.Run("stable selector stays on the normal update path", func(t *testing.T) {
		deletes := 0
		dep := newDeployment(selectorLabelsForStrimziSchemaRegistryOperator(inst.Name), "stale-hash")
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, dep).
			WithInterceptorFuncs(countDeploymentDeletes(&deletes)).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !specChanged {
			t.Fatal("expected specChanged=true for a stale spec hash")
		}
		if deletes != 0 {
			t.Errorf("expected no Deployment delete for a stable selector, got %d", deletes)
		}
	})

	t.Run("steady state with a stable selector does nothing", func(t *testing.T) {
		deletes := 0
		// An operator-complete fixture (built by buildDeploymentSpec) so the
		// steady-state reconcile reports no drift.
		dep := newOperatorDeployment(t, scheme, inst, kafkaCR.Status.Listeners[0].BootstrapServers, "")
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, kafkaCR, dep).
			WithInterceptorFuncs(countDeploymentDeletes(&deletes)).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, specChanged, err := r.updateExistingDeployment(inst, ctx, logger, dep)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if specChanged {
			t.Error("expected specChanged=false in steady state")
		}
		if deletes != 0 {
			t.Errorf("expected no Deployment delete in steady state, got %d", deletes)
		}
	})
}

// TestCRDManifestSchemaContracts guards the CRD contracts the operator relies
// on: the generated CRD must expose spec.replicas as optional with no default
// (an omitted value means "unpinned", so manual scaling survives) and
// the spec.heapopts pattern marker. Reading the generated manifest keeps
// the regeneration step honest — dropping the markers from the type would fail
// here.
//
// The manifest is parsed once and the two contracts are asserted as subtests.
// The heap-opts pattern is only checked for presence: controller-gen compiles
// it at `make manifests` time, so re-compiling it here would verify the build
// step rather than the operator.
func TestCRDManifestSchemaContracts(t *testing.T) {
	crdPath := filepath.Join("..", "..", "config", "crd", "bases",
		"strimziregistryoperator.randsw.code_strimzischemaregistries.yaml")
	data, err := os.ReadFile(crdPath)
	if err != nil {
		t.Fatalf("failed to read the generated CRD: %v", err)
	}

	var crd map[string]any
	if err := sigsyaml.Unmarshal(data, &crd); err != nil {
		t.Fatalf("failed to parse the generated CRD: %v", err)
	}

	t.Run("spec.replicas is optional and has no CRD default", func(t *testing.T) {
		replicas, err := crdSpecProperty(crd, "replicas")
		if err != nil {
			t.Fatalf("spec.replicas missing from the generated CRD: %v", err)
		}

		if got := replicas["type"]; got != "integer" {
			t.Errorf("expected spec.replicas type integer, got %v", got)
		}
		if got, ok := replicas["default"]; ok {
			t.Errorf("expected spec.replicas to have no CRD default (an omitted value must stay unpinned so manual scaling survives), got %v", got)
		}
		minimum, ok := replicas["minimum"].(float64)
		if !ok || minimum != 1 {
			t.Errorf("expected spec.replicas minimum 1, got %v", replicas["minimum"])
		}
	})

	t.Run("spec.heapopts carries the pattern marker", func(t *testing.T) {
		heapopts, err := crdSpecProperty(crd, "heapopts")
		if err != nil {
			t.Fatalf("spec.heapopts missing from the generated CRD: %v", err)
		}
		pattern, ok := heapopts["pattern"].(string)
		if !ok || pattern == "" {
			t.Fatalf("expected spec.heapopts to carry a pattern, got %v", heapopts["pattern"])
		}
	})
}

// crdSpecProperty navigates a parsed CRD manifest down to
// spec.versions[0].schema.openAPIV3Schema.properties.spec.properties[name].
func crdSpecProperty(crd map[string]any, name string) (map[string]any, error) {
	step := func(from any, key string) (any, error) {
		m, ok := from.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected a map at key %q", key)
		}
		v, ok := m[key]
		if !ok {
			return nil, fmt.Errorf("key %q not found", key)
		}
		return v, nil
	}

	versions, err := step(crd, "spec")
	if err != nil {
		return nil, err
	}
	versions, err = step(versions, "versions")
	if err != nil {
		return nil, err
	}
	versionList, ok := versions.([]any)
	if !ok || len(versionList) == 0 {
		return nil, fmt.Errorf("expected a non-empty versions list")
	}
	schema, err := step(versionList[0], "schema")
	if err != nil {
		return nil, err
	}
	schema, err = step(schema, "openAPIV3Schema")
	if err != nil {
		return nil, err
	}
	schema, err = step(schema, "properties")
	if err != nil {
		return nil, err
	}
	schema, err = step(schema, "spec")
	if err != nil {
		return nil, err
	}
	schema, err = step(schema, "properties")
	if err != nil {
		return nil, err
	}
	props, ok := schema.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a map of spec properties")
	}
	prop, ok := props[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("property %q not found", name)
	}
	return prop, nil
}

// newTestInstance creates a minimal StrimziSchemaRegistry for testing.
func newTestInstance() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
	return &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-sr",
			Namespace: "default",
			UID:       "test-uid",
		},
		Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
			Listener:           "tls",
			SecurityProtocol:   "SSL",
			CompatibilityLevel: "backward",
			SecureHTTP:         false,
			HeapOpts:           "-Xms512M -Xmx512M",
			TLSSecretName:      "test-tls-secret",
			Template:           corev1.PodTemplateSpec{},
		},
	}
}

func TestComputeSpecHash(t *testing.T) {
	t.Run("same spec produces same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 != hash2 {
			t.Errorf("expected same hash for identical specs: got %q and %q", hash1, hash2)
		}
		if hash1 == "" {
			t.Error("hash should not be empty")
		}
	})

	t.Run("different CompatibilityLevel produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.CompatibilityLevel = "forward"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different CompatibilityLevel: both %q", hash1)
		}
	})

	t.Run("different SecureHTTP produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.SecureHTTP = true

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different SecureHTTP: both %q", hash1)
		}
	})

	t.Run("different HeapOpts produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.HeapOpts = "-Xms1G -Xmx1G"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different HeapOpts: both %q", hash1)
		}
	})

	t.Run("different Listener produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.Listener = "plaintext"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different Listener: both %q", hash1)
		}
	})

	t.Run("different SecurityProtocol produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.SecurityProtocol = "PLAINTEXT"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different SecurityProtocol: both %q", hash1)
		}
	})

	t.Run("different TLSSecretName produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.TLSSecretName = "other-tls-secret"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)

		if hash1 == hash2 {
			t.Errorf("expected different hashes for different TLSSecretName: both %q", hash1)
		}
	})

	//  regression test: Template changes must affect the hash
	t.Run("different Template produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"},
				},
			},
		}
		inst2 := newTestInstance()
		inst2.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "sr", Image: "confluentinc/cp-schema-registry:7.7.0"},
				},
			},
		}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different container images: both %q", hash1)
		}
	})

	t.Run("different Template resources produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"},
				},
			},
		}
		inst2 := newTestInstance()
		inst2.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU: mustParseQuantity("500m"),
							},
						},
					},
				},
			},
		}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different resource requirements: both %q", hash1)
		}
	})

	// Template env var changes must affect the hash
	t.Run("different Template env vars produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Env: []corev1.EnvVar{
							{Name: "CUSTOM_ENV", Value: "value1"},
						},
					},
				},
			},
		}
		inst2 := newTestInstance()
		inst2.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Env: []corev1.EnvVar{
							{Name: "CUSTOM_ENV", Value: "value2"},
						},
					},
				},
			},
		}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different container env vars: both %q", hash1)
		}
	})

	// replicas must participate in the hash so a replica change triggers
	// a deployment update, while an explicit 1 and an unset replicas (both
	// meaning 1) must hash identically to avoid a spurious rollout.
	t.Run("replicas: explicit one matches unset and two changes the hash", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
		}

		unset := computeSpecHash(inst)

		inst.Spec.Replicas = ptr.To(int32(1))
		explicitOne := computeSpecHash(inst)
		if explicitOne != unset {
			t.Errorf("expected an explicit replicas=1 to hash like the unset default, got %s vs %s", explicitOne, unset)
		}

		inst.Spec.Replicas = ptr.To(int32(2))
		explicitTwo := computeSpecHash(inst)
		if explicitTwo == unset {
			t.Error("expected a replicas change (1 -> 2) to change the spec hash")
		}
	})

	// The storage-identity fields must participate in the hash so changes
	// trigger a deployment rollout.
	t.Run("different KafkastoreTopic produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.KafkastoreTopic = "custom-schemas"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different KafkastoreTopic: both %q", hash1)
		}
	})

	t.Run("different KafkastoreTopicReplicationFactor produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		rf := int32(1)
		inst2.Spec.KafkastoreTopicReplicationFactor = &rf

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different KafkastoreTopicReplicationFactor: both %q", hash1)
		}
	})

	t.Run("different SchemaRegistryGroupID produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.SchemaRegistryGroupID = "custom-group"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different SchemaRegistryGroupID: both %q", hash1)
		}
	})

	t.Run("different MasterEligibility produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		masterEligibility := false
		inst2.Spec.MasterEligibility = &masterEligibility

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different MasterEligibility: both %q", hash1)
		}
	})

	// spec.configuration must be hashed deterministically regardless of map
	// insertion order.
	t.Run("same configuration with different insertion order produces same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Configuration = map[string]string{
			"access.control.allow.origin": "*",
			"authentication.realm":        "Basic",
			"debug":                       "true",
		}
		inst2 := newTestInstance()
		inst2.Spec.Configuration = map[string]string{
			"debug":                       "true",
			"access.control.allow.origin": "*",
			"authentication.realm":        "Basic",
		}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 != hash2 {
			t.Errorf("expected same hash for same configuration with different insertion order: %q vs %q", hash1, hash2)
		}
	})

	t.Run("different configuration produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Configuration = map[string]string{"debug": "true"}
		inst2 := newTestInstance()
		inst2.Spec.Configuration = map[string]string{"debug": "false"}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different configuration values: both %q", hash1)
		}
	})

	// spec.keystoretype must participate in the hash so switching the keystore
	// type triggers a deployment rollout, while unset and explicit JKS (the
	// default) hash identically.
	t.Run("different KeystoreType produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.KeystoreType = "PKCS12"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different KeystoreType: both %q", hash1)
		}
	})

	t.Run("unset and explicit JKS KeystoreType produce the same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.KeystoreType = "JKS"

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 != hash2 {
			t.Errorf("expected same hash for unset and explicit JKS: %q vs %q", hash1, hash2)
		}
	})

	t.Run("different ClientAuth produces different hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.SecureHTTP = true
		inst1.Spec.ClientAuth = false
		inst2 := newTestInstance()
		inst2.Spec.SecureHTTP = true
		inst2.Spec.ClientAuth = true

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for different ClientAuth: both %q", hash1)
		}
	})

	// Service passthrough annotations/labels and NetworkPolicy enablement must
	// NOT participate in the spec hash: they change the Service or
	// NetworkPolicy objects but never the Schema Registry pods, and both are
	// reconciled independently, so hashing them would cause full pod restarts
	// on unrelated metadata edits.
	t.Run("different service annotations produce the same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Service = &strimziregistryoperatorv1beta1.Service{
			Annotations: map[string]string{"prometheus.io/scrape": "true"},
		}
		inst2 := newTestInstance()
		inst2.Spec.Service = &strimziregistryoperatorv1beta1.Service{
			Annotations: map[string]string{"prometheus.io/scrape": "false"},
		}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 != hash2 {
			t.Errorf("expected the same hash for different service annotations: got %q and %q", hash1, hash2)
		}
	})

	t.Run("different service labels produce the same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst1.Spec.Service = &strimziregistryoperatorv1beta1.Service{Labels: map[string]string{"team": "a"}}
		inst2 := newTestInstance()
		inst2.Spec.Service = &strimziregistryoperatorv1beta1.Service{Labels: map[string]string{"team": "b"}}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 != hash2 {
			t.Errorf("expected the same hash for different service labels: got %q and %q", hash1, hash2)
		}
	})

	t.Run("networkpolicy toggle produces the same hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: true}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 != hash2 {
			t.Errorf("expected the same hash when networkpolicy is toggled: got %q and %q", hash1, hash2)
		}
	})

	t.Run("pod-affecting fields still change the hash", func(t *testing.T) {
		inst1 := newTestInstance()
		inst2 := newTestInstance()
		inst2.Spec.Template.Spec.Containers = []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}

		hash1 := computeSpecHash(inst1)
		hash2 := computeSpecHash(inst2)
		if hash1 == hash2 {
			t.Errorf("expected different hashes for a changed pod template: both %q", hash1)
		}
	})

	// Known-answer test pinning the FNV-64a algorithm: the digest of the
	// default test instance must not change unless the hashing scheme is
	// deliberately changed. The value exceeds math.MaxUint32, which also
	// proves the former FNV-32 digest is gone. The digest changed when
	// spec.replicas joined the hashed inputs and again when Service
	// metadata and NetworkPolicy enablement left the hashed inputs — a
	// one-time rewrite of every stored hash that triggers a single rollout on
	// operator upgrade.
	t.Run("known FNV-64a digest for the default test instance", func(t *testing.T) {
		hash := computeSpecHash(newTestInstance())
		if hash != "10680275065260784506" {
			t.Errorf("expected the FNV-64a digest 10680275065260784506, got %q", hash)
		}
	})
}

// TestGetStrimziClusterName covers verify that getStrimziClusterName
// handles nil labels, missing label, empty label, and valid label correctly.
func TestGetStrimziClusterName(t *testing.T) {
	t.Run("nil labels returns error", func(t *testing.T) {
		inst := newTestInstance()
		inst.Labels = nil

		name, err := getStrimziClusterName(inst)
		if err == nil {
			t.Error("expected error for nil labels, got nil")
		}
		if name != "" {
			t.Errorf("expected empty name for nil labels, got %q", name)
		}
	})

	t.Run("missing strimzi.io/cluster label returns error", func(t *testing.T) {
		inst := newTestInstance()
		inst.Labels = map[string]string{
			"other-label": "some-value",
		}

		name, err := getStrimziClusterName(inst)
		if err == nil {
			t.Error("expected error for missing strimzi.io/cluster label, got nil")
		}
		if name != "" {
			t.Errorf("expected empty name for missing label, got %q", name)
		}
	})

	t.Run("empty strimzi.io/cluster label value returns error", func(t *testing.T) {
		inst := newTestInstance()
		inst.Labels = map[string]string{
			"strimzi.io/cluster": "",
		}

		name, err := getStrimziClusterName(inst)
		if err == nil {
			t.Error("expected error for empty strimzi.io/cluster label, got nil")
		}
		if name != "" {
			t.Errorf("expected empty name for empty label value, got %q", name)
		}
	})

	t.Run("valid label returns cluster name", func(t *testing.T) {
		inst := newTestInstance()
		inst.Labels = map[string]string{
			"strimzi.io/cluster": "my-kafka-cluster",
		}

		name, err := getStrimziClusterName(inst)
		if err != nil {
			t.Fatalf("unexpected error for valid label: %v", err)
		}
		if name != "my-kafka-cluster" {
			t.Errorf("expected cluster name 'my-kafka-cluster', got %q", name)
		}
	})

	t.Run("valid label among other labels returns cluster name", func(t *testing.T) {
		inst := newTestInstance()
		inst.Labels = map[string]string{
			"app.kubernetes.io/name": "my-app",
			"strimzi.io/cluster":     "prod-kafka",
			"other-label":            "other",
		}

		name, err := getStrimziClusterName(inst)
		if err != nil {
			t.Fatalf("unexpected error for valid label: %v", err)
		}
		if name != "prod-kafka" {
			t.Errorf("expected cluster name 'prod-kafka', got %q", name)
		}
	})
}

// TestCreateTLSSecretRecordsCAVersion covers the operator-managed -tls
// secret must record the signing cluster CA cert secret's resourceVersion so
// handleTLSCertExpiry can detect a cluster CA rotation in every auth mode.
func TestCreateTLSSecretRecordsCAVersion(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	ca, err := testutil.GenerateClusterCACert("test-ca-version")
	if err != nil {
		t.Fatalf("failed to generate cluster CA: %v", err)
	}

	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Labels = map[string]string{strimziClusterLabel: "test-cluster"}

	caCertSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "test-cluster" + clusterCASuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "1000",
		},
		Data: map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	caKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "test-cluster" + clusterCAKeySuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "1001",
		},
		Data: map[string][]byte{"ca.key": []byte(ca.CAKeyPEM)},
	}

	client := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, caCertSecret, caKeySecret).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

	secret, exists, _ := r.createTLSSecret(inst, context.Background(), logr.Logger{}, "test-cluster")
	if exists {
		t.Error("expected the -tls secret to not exist yet")
	}
	if got := secret.Annotations[CAVersionKey]; got != caCertSecret.ResourceVersion {
		t.Errorf("expected the CAVersionKey annotation %q, got %q", caCertSecret.ResourceVersion, got)
	}
}

// TestHandleTLSCertExpiryRenewsOnCAChange covers the REST API TLS
// certificate must be renewed when the cluster CA rotates, in any auth mode,
// even while the certificate itself is far from expiry; the deployment rolls
// via the tlsVersion pod-template annotation. When the recorded CA version
// matches, only the expiry-based behavior applies.
func TestHandleTLSCertExpiryRenewsOnCAChange(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	ca, err := testutil.GenerateClusterCACert("test-ca-rotation")
	if err != nil {
		t.Fatalf("failed to generate cluster CA: %v", err)
	}

	cluster := "test-cluster"
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	// PLAINTEXT keeps the scenario free of -jks material; the expiry handler
	// is independent of the Kafka auth mode.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "plaintext"
	inst.Labels = map[string]string{strimziClusterLabel: cluster}

	caCertSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            cluster + clusterCASuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "1000",
		},
		Data: map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	caKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            cluster + clusterCAKeySuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "1001",
		},
		Data: map[string][]byte{"ca.key": []byte(ca.CAKeyPEM)},
	}
	// The deployment records the -tls secret's resourceVersion ("2000") in
	// the tlsVersion pod-template annotation, mirroring an operator-created
	// deployment: the annotation-driven rollout check is then a no-op until
	// the secret is renewed (a new ResourceVersion).
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{tlsVersionKey: "2000"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
			},
		},
	}

	t.Run("renews when the recorded CA version differs from the current cluster CA", func(t *testing.T) {
		tlsSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + tlsSecretSuffix,
				Namespace:       inst.Namespace,
				ResourceVersion: "2000",
				Annotations:     map[string]string{CAVersionKey: "999"},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"tls-keystore.jks":  []byte("stale-keystore-bytes"),
				"keystore_password": []byte("stale"),
				"key_password":      []byte("stale"),
			},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, caCertSecret.DeepCopy(), caKeySecret.DeepCopy(), deployment.DeepCopy(), tlsSecret).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		result, recheck, err := r.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after the CA-change renewal")
		}
		if recheck != 0 {
			t.Errorf("expected no standing recheck after an action, got %v", recheck)
		}

		renewed := &corev1.Secret{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, renewed); err != nil {
			t.Fatalf("failed to get the renewed -tls secret: %v", err)
		}
		if string(renewed.Data["tls-keystore.jks"]) == "stale-keystore-bytes" {
			t.Error("expected the keystore material to be regenerated for the new CA")
		}
		if got := renewed.Annotations[CAVersionKey]; got != caCertSecret.ResourceVersion {
			t.Errorf("expected the CAVersionKey annotation to record %q, got %q", caCertSecret.ResourceVersion, got)
		}

		dep := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment: %v", err)
		}
		if got := dep.Spec.Template.Annotations[tlsVersionKey]; got != renewed.ResourceVersion {
			t.Errorf("expected the tlsVersion pod-template annotation %q to roll the deployment, got %q", renewed.ResourceVersion, got)
		}
	})

	t.Run("no renewal when the recorded CA version matches and the certificate is fresh", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, caCertSecret.DeepCopy(), caKeySecret.DeepCopy(), deployment.DeepCopy()).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		// Seed a real -tls secret (signed by the current CA) so the recorded
		// annotation matches and the certificate is far from expiry.
		seeded, exists, err := r.createTLSSecret(inst, ctx, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("failed to seed the -tls secret: %v", err)
		}
		if exists {
			t.Fatal("expected the -tls secret to not exist before seeding")
		}
		if err := client.Create(ctx, seeded); err != nil {
			t.Fatalf("failed to create the seeded -tls secret: %v", err)
		}

		// Record the seeded secret's version on the deployment pod template
		// so the annotation-driven rollout check (no renewal due) is a no-op.
		deployed := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, deployed); err != nil {
			t.Fatalf("failed to get deployment: %v", err)
		}
		if deployed.Spec.Template.Annotations == nil {
			deployed.Spec.Template.Annotations = map[string]string{}
		}
		deployed.Spec.Template.Annotations[tlsVersionKey] = seeded.ResourceVersion
		if err := client.Update(ctx, deployed); err != nil {
			t.Fatalf("failed to record the seeded secret version on the deployment: %v", err)
		}

		result, recheck, err := r.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no immediate requeue once stable, got %v", result.RequeueAfter)
		}
		if recheck != tlsCertRecheckInterval {
			t.Errorf("expected the standing recheck interval %v once stable, got %v", tlsCertRecheckInterval, recheck)
		}

		stored := &corev1.Secret{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, stored); err != nil {
			t.Fatalf("failed to get the -tls secret: %v", err)
		}
		if stored.ResourceVersion != seeded.ResourceVersion {
			t.Errorf("expected the -tls secret to be untouched (RV %s), got %s", seeded.ResourceVersion, stored.ResourceVersion)
		}
	})
}

// TestBuildProbes verifies probe construction: readiness and liveness probes
// carry no InitialDelaySeconds (the startup probe gates them), the startup
// budget is 10s delay + 12 x 10s periods, and the readiness/startup handlers
// switch to TCPSocket for HTTPS or when authentication.method is configured
// (an authenticated listener rejects unauthenticated HTTP GET probes with
// 401).
func TestBuildProbes(t *testing.T) {
	assertStartupBudget := func(t *testing.T, startup *corev1.Probe) {
		t.Helper()
		if startup.InitialDelaySeconds != 10 {
			t.Errorf("expected startup InitialDelaySeconds=10, got %d", startup.InitialDelaySeconds)
		}
		if startup.PeriodSeconds != 10 {
			t.Errorf("expected startup PeriodSeconds=10, got %d", startup.PeriodSeconds)
		}
		if startup.FailureThreshold != 12 {
			t.Errorf("expected startup FailureThreshold=12, got %d", startup.FailureThreshold)
		}
	}

	assertNoInitialDelay := func(t *testing.T, readiness, liveness *corev1.Probe) {
		t.Helper()
		if readiness.InitialDelaySeconds != 0 {
			t.Errorf("expected readiness InitialDelaySeconds=0, got %d", readiness.InitialDelaySeconds)
		}
		if liveness.InitialDelaySeconds != 0 {
			t.Errorf("expected liveness InitialDelaySeconds=0, got %d", liveness.InitialDelaySeconds)
		}
	}

	t.Run("no auth over HTTP keeps HTTPGet probes", func(t *testing.T) {
		readiness, liveness, startup := buildProbes(8081, corev1.URISchemeHTTP, false)
		assertNoInitialDelay(t, readiness, liveness)
		assertStartupBudget(t, startup)

		if readiness.HTTPGet == nil || readiness.TCPSocket != nil {
			t.Fatalf("expected an HTTPGet readiness probe, got %+v", readiness.ProbeHandler)
		}
		if readiness.HTTPGet.Path != "/" || readiness.HTTPGet.Port.IntVal != 8081 || readiness.HTTPGet.Scheme != corev1.URISchemeHTTP {
			t.Errorf("unexpected readiness HTTPGet: %+v", readiness.HTTPGet)
		}
		if startup.HTTPGet == nil || startup.TCPSocket != nil {
			t.Fatalf("expected an HTTPGet startup probe, got %+v", startup.ProbeHandler)
		}
		if startup.HTTPGet.Path != "/" || startup.HTTPGet.Port.IntVal != 8081 {
			t.Errorf("unexpected startup HTTPGet: %+v", startup.HTTPGet)
		}
		if liveness.TCPSocket == nil || liveness.TCPSocket.Port.IntVal != 8081 {
			t.Errorf("expected a TCPSocket liveness probe on 8081, got %+v", liveness.ProbeHandler)
		}
	})

	t.Run("HTTPS keeps TCPSocket probes", func(t *testing.T) {
		readiness, liveness, startup := buildProbes(8085, corev1.URISchemeHTTPS, false)
		assertNoInitialDelay(t, readiness, liveness)
		assertStartupBudget(t, startup)

		if readiness.TCPSocket == nil || readiness.TCPSocket.Port.IntVal != 8085 {
			t.Errorf("expected a TCPSocket readiness probe on 8085, got %+v", readiness.ProbeHandler)
		}
		if startup.TCPSocket == nil || startup.TCPSocket.Port.IntVal != 8085 {
			t.Errorf("expected a TCPSocket startup probe on 8085, got %+v", startup.ProbeHandler)
		}
	})

	t.Run("configured authentication switches HTTP probes to TCPSocket", func(t *testing.T) {
		readiness, liveness, startup := buildProbes(8081, corev1.URISchemeHTTP, true)
		assertNoInitialDelay(t, readiness, liveness)
		assertStartupBudget(t, startup)

		if readiness.TCPSocket == nil || readiness.HTTPGet != nil || readiness.TCPSocket.Port.IntVal != 8081 {
			t.Errorf("expected a TCPSocket readiness probe on 8081, got %+v", readiness.ProbeHandler)
		}
		if startup.TCPSocket == nil || startup.HTTPGet != nil || startup.TCPSocket.Port.IntVal != 8081 {
			t.Errorf("expected a TCPSocket startup probe on 8081, got %+v", startup.ProbeHandler)
		}
	})
}

// TestAuthenticationMethodConfigured covers the authentication.method lookup
// in spec.configuration, including dash/case variants and empty values.
func TestAuthenticationMethodConfigured(t *testing.T) {
	tests := []struct {
		name          string
		configuration map[string]string
		want          bool
	}{
		{name: "nil configuration", configuration: nil, want: false},
		{name: "empty value means not configured", configuration: map[string]string{"authentication.method": ""}, want: false},
		{name: "BASIC is configured", configuration: map[string]string{"authentication.method": "BASIC"}, want: true},
		{name: "dash variant is configured", configuration: map[string]string{"authentication-method": "BASIC"}, want: true},
		{name: "case variant is configured", configuration: map[string]string{"AUTHENTICATION.METHOD": "BASIC"}, want: true},
		{name: "unrelated keys are ignored", configuration: map[string]string{"debug": "true"}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := authenticationMethodConfigured(tt.configuration); got != tt.want {
				t.Errorf("authenticationMethodConfigured(%v) = %v, want %v", tt.configuration, got, tt.want)
			}
		})
	}
}

// TestBuildPodEnvStorageIdentity verifies the storage and identity env vars,
// including their empty/nil fallback defaults and the nil replication factor
// being omitted entirely.
func TestBuildPodEnvStorageIdentity(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}

	t.Run("defaults when fields are empty or nil", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.KafkastoreTopic = ""
		inst.Spec.KafkastoreTopicReplicationFactor = nil
		inst.Spec.SchemaRegistryGroupID = ""
		inst.Spec.MasterEligibility = nil

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC", "registry-schemas")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_SCHEMA_REGISTRY_GROUP_ID", "schema-registry")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_LEADER_ELIGIBILITY", "true")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR")
	})

	t.Run("explicit values are propagated", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.KafkastoreTopic = "custom-schemas"
		rf := int32(1)
		inst.Spec.KafkastoreTopicReplicationFactor = &rf
		inst.Spec.SchemaRegistryGroupID = "custom-group"
		masterEligibility := false
		inst.Spec.MasterEligibility = &masterEligibility

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC", "custom-schemas")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR", "1")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_SCHEMA_REGISTRY_GROUP_ID", "custom-group")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_LEADER_ELIGIBILITY", "false")
	})
}

func TestConfluentPropertyToEnvName(t *testing.T) {
	tests := []struct {
		key  string
		want string
	}{
		{"kafkastore.timeout.ms", "SCHEMA_REGISTRY_KAFKASTORE_TIMEOUT_MS"},
		{"access.control.allow.origin", "SCHEMA_REGISTRY_ACCESS_CONTROL_ALLOW_ORIGIN"},
		{"authentication.realm", "SCHEMA_REGISTRY_AUTHENTICATION_REALM"},
		{"debug", "SCHEMA_REGISTRY_DEBUG"},
		{"foo-bar.baz", "SCHEMA_REGISTRY_FOO_BAR_BAZ"},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := confluentPropertyToEnvName(tt.key); got != tt.want {
				t.Errorf("confluentPropertyToEnvName(%q) = %q, want %q", tt.key, got, tt.want)
			}
		})
	}
}

// TestIsReservedConfigurationKey covers the reserved-key lookup that filters
// spec.configuration: exact reserved keys, case-insensitive and dash-vs-dot
// variants (every spelling converts to the same SCHEMA_REGISTRY_* env var, so
// all of them must be caught), prefix matches including the reserved
// ssl.truststore. prefix, and non-reserved keys that must stay settable.
func TestIsReservedConfigurationKey(t *testing.T) {
	tests := []struct {
		key      string
		reserved bool
	}{
		// Exact reserved keys.
		{"kafkastore.bootstrap.servers", true},
		{"kafkastore.security.protocol", true},
		{"listeners", true},
		{"host.name", true},
		{"kafkastore.topic", true},
		{"schema.registry.group.id", true},
		{"master.eligibility", true},
		{"schema.compatibility.level", true},
		{"heap.opts", true},
		{"schema.registry.inter.instance.protocol", true},
		{"inter.instance.protocol", true},
		{"ssl.client.authentication", true},
		{"ssl.keystore.type", true},
		{"ssl.key.password", true},
		// Newly reserved keys.
		{"ssl.client.auth", true},
		{"kafkastore.topic.replication.factor", true},
		// Case-insensitive matches.
		{"SSL.KEYSTORE.TYPE", true},
		{"SSL.CLIENT.AUTH", true},
		{"KAFKASTORE.TOPIC.REPLICATION.FACTOR", true},
		{"Listeners", true},
		// Dash-vs-dot variants.
		{"ssl-keystore-location", true},
		{"SSL-CLIENT-AUTH", true},
		{"kafkastore-topic-replication-factor", true},
		{"schema-registry-inter-instance-protocol", true},
		// Prefix matches, including the reserved ssl.truststore. prefix.
		{"kafkastore.ssl.keystore.location", true},
		{"kafkastore.sasl.jaas.config", true},
		{"ssl.keystore.password", true},
		{"ssl.truststore.location", true},
		{"ssl.truststore.type", true},
		{"SSL-TRUSTSTORE-PASSWORD", true},
		// Non-reserved keys must stay settable.
		{"access.control.allow.origin", false},
		{"debug", false},
		{"authentication.realm", false},
		{"avro.compression.level", false},
		// Boundary: the ssl.truststore. prefix requires the trailing dot, so
		// the bare key (not a real Confluent property) is not reserved.
		{"ssl.truststore", false},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := isReservedConfigurationKey(tt.key); got != tt.reserved {
				t.Errorf("isReservedConfigurationKey(%q) = %v, want %v", tt.key, got, tt.reserved)
			}
		})
	}
}

func TestBuildPodEnvConfigurationReserved(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}

	t.Run("reserved keys do not override managed env vars", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.Configuration = map[string]string{
			"kafkastore.security.protocol":     "SSL",
			"listeners":                        "http://10.0.0.1:9999",
			"kafkastore.topic":                 "attacker-topic",
			"kafkastore.ssl.keystore.location": "/tmp/evil.jks",
			"access.control.allow.origin":      "*",
		}

		env, overridden := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_KAFKASTORE_SECURITY_PROTOCOL", "PLAINTEXT")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_LISTENERS", "http://0.0.0.0:8081")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC", "registry-schemas")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_KAFKASTORE_SSL_KEYSTORE_LOCATION")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_ACCESS_CONTROL_ALLOW_ORIGIN", "*")

		wantOverridden := []string{
			"kafkastore.security.protocol",
			"kafkastore.ssl.keystore.location",
			"kafkastore.topic",
			"listeners",
		}
		if len(overridden) != len(wantOverridden) {
			t.Fatalf("expected %d overridden keys, got %d: %v", len(wantOverridden), len(overridden), overridden)
		}
		for i := range wantOverridden {
			if overridden[i] != wantOverridden[i] {
				t.Errorf("overridden[%d] = %q, want %q", i, overridden[i], wantOverridden[i])
			}
		}
	})

	t.Run("modern Confluent keys are reserved and cannot be overridden", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true
		inst.Spec.Configuration = map[string]string{
			"ssl.client.authentication":               "NONE",
			"inter.instance.protocol":                 "http",
			"schema.registry.inter.instance.protocol": "http",
			"ssl.keystore.type":                       "PKCS12",
		}

		env, overridden := buildPodEnv(inst, "kafka:9092", "", auth)

		// The operator-managed values win; user-supplied values are ignored.
		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION", "REQUIRED")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL", "https")
		// ssl.keystore.type follows spec.keystoretype (JKS here), not the
		// user-supplied configuration value.
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTH")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL")

		wantOverridden := []string{
			"inter.instance.protocol",
			"schema.registry.inter.instance.protocol",
			"ssl.client.authentication",
			"ssl.keystore.type",
		}
		if len(overridden) != len(wantOverridden) {
			t.Fatalf("expected %d overridden keys, got %d: %v", len(wantOverridden), len(overridden), overridden)
		}
		for i := range wantOverridden {
			if overridden[i] != wantOverridden[i] {
				t.Errorf("overridden[%d] = %q, want %q", i, overridden[i], wantOverridden[i])
			}
		}
	})

	t.Run("reserved replication-factor key is ignored even when the managed env var is absent", func(t *testing.T) {
		// The operator omits SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR
		// when spec.kafkastoretopicreplicationfactor is unset, so before the
		// key was reserved a user-supplied value leaked straight into the pod
		// env and overrode Confluent's built-in default.
		inst := newTestInstance()
		inst.Spec.KafkastoreTopicReplicationFactor = nil
		inst.Spec.Configuration = map[string]string{
			"kafkastore.topic.replication.factor": "3",
		}

		env, overridden := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR")
		if len(overridden) != 1 || overridden[0] != "kafkastore.topic.replication.factor" {
			t.Errorf("expected overridden to contain the reserved replication-factor key, got %v", overridden)
		}
	})

	t.Run("newly reserved keys and dash/case variants are ignored", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.Configuration = map[string]string{
			"ssl.client.auth":                     "REQUIRED",
			"SSL-CLIENT-AUTH":                     "NONE",
			"ssl.truststore.location":             "/tmp/evil.jks",
			"ssl.truststore.type":                 "JKS",
			"ssl-keystore-type":                   "PKCS12",
			"kafkastore.topic.replication.factor": "5",
		}

		env, overridden := buildPodEnv(inst, "kafka:9092", "", auth)

		// No spelling of the reserved keys may reach the pod env; the
		// operator-managed configuration wins.
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTH")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_LOCATION")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_TYPE")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_KAFKASTORE_TOPIC_REPLICATION_FACTOR")

		wantOverridden := []string{
			"SSL-CLIENT-AUTH",
			"kafkastore.topic.replication.factor",
			"ssl-keystore-type",
			"ssl.client.auth",
			"ssl.truststore.location",
			"ssl.truststore.type",
		}
		if len(overridden) != len(wantOverridden) {
			t.Fatalf("expected %d overridden keys, got %d: %v", len(wantOverridden), len(overridden), overridden)
		}
		for i := range wantOverridden {
			if overridden[i] != wantOverridden[i] {
				t.Errorf("overridden[%d] = %q, want %q", i, overridden[i], wantOverridden[i])
			}
		}
	})

	t.Run("non-reserved key colliding with a managed env var is skipped", func(t *testing.T) {
		// Defense-in-depth beyond the reserved list: a key that is not
		// reserved but whose converted env name matches an operator-managed
		// env var must not override the managed value.
		podEnv := []corev1.EnvVar{{Name: "SCHEMA_REGISTRY_DEBUG", Value: "true"}}
		env, overridden := appendConfigurationEnv(podEnv, map[string]string{"debug": "false"})

		requireEnvValue(t, env, "SCHEMA_REGISTRY_DEBUG", "true")
		if len(overridden) != 1 || overridden[0] != "debug" {
			t.Errorf("expected overridden to contain the colliding key, got %v", overridden)
		}
	})
}

// assertQuantity fails the test when the resource quantity does not equal want.
func assertQuantity(t *testing.T, got resource.Quantity, want string) {
	t.Helper()
	if got.Cmp(mustParseQuantity(want)) != 0 {
		t.Errorf("expected quantity %s, got %s", want, got.String())
	}
}

// TestBuildDeploymentSpecResourceDefaults verifies that resource requests and
// limits are defaulted per-field, rather than only when both are nil.
func TestBuildDeploymentSpecResourceDefaults(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	reconciler := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	t.Run("only limits set gets default requests", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Resources: corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    mustParseQuantity("2000m"),
								corev1.ResourceMemory: mustParseQuantity("2Gi"),
							},
						},
					},
				},
			},
		}

		dep, _, err := reconciler.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		res := dep.Spec.Template.Spec.Containers[0].Resources
		assertQuantity(t, res.Requests[corev1.ResourceCPU], "250m")
		assertQuantity(t, res.Requests[corev1.ResourceMemory], "512Mi")
		assertQuantity(t, res.Limits[corev1.ResourceCPU], "2000m")
		assertQuantity(t, res.Limits[corev1.ResourceMemory], "2Gi")
	})

	t.Run("only requests set gets default limits", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    mustParseQuantity("300m"),
								corev1.ResourceMemory: mustParseQuantity("600Mi"),
							},
						},
					},
				},
			},
		}

		dep, _, err := reconciler.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		res := dep.Spec.Template.Spec.Containers[0].Resources
		assertQuantity(t, res.Requests[corev1.ResourceCPU], "300m")
		assertQuantity(t, res.Requests[corev1.ResourceMemory], "600Mi")
		assertQuantity(t, res.Limits[corev1.ResourceCPU], "1000m")
		assertQuantity(t, res.Limits[corev1.ResourceMemory], "1Gi")
	})

	t.Run("neither requests nor limits get full defaults", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"},
				},
			},
		}

		dep, _, err := reconciler.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		res := dep.Spec.Template.Spec.Containers[0].Resources
		assertQuantity(t, res.Requests[corev1.ResourceCPU], "250m")
		assertQuantity(t, res.Requests[corev1.ResourceMemory], "512Mi")
		assertQuantity(t, res.Limits[corev1.ResourceCPU], "1000m")
		assertQuantity(t, res.Limits[corev1.ResourceMemory], "1Gi")
	})

	// mustParseQuantity is only fed compile-time constants, so an invalid
	// quantity must panic loudly instead of silently degrading the defaults.
	t.Run("invalid quantity panics", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Error(`expected mustParseQuantity("") to panic, but no panic occurred`)
			}
		}()
		mustParseQuantity("")
	})
}

// TestBuildDeploymentSpecDoesNotMutateInput asserts that buildDeploymentSpec
// leaves the given CR untouched: the instance comes from the informer cache,
// and a shallow pod-template copy would share the Containers slice backing
// array (and resource maps) with the cached object, letting the env, resource
// and probe mutations below corrupt it for subsequent reconciles. The
// user-supplied template fields ( merge inputs) must also stay pristine.
func TestBuildDeploymentSpecDoesNotMutateInput(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	reconciler := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	inst := newTestInstance()
	inst.Spec.Template = corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      map[string]string{"team": "data", "app": "user-value"},
			Annotations: map[string]string{"user": "keep"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{
					Name:  "sr",
					Image: "confluentinc/cp-schema-registry:8.4.1",
					Env: []corev1.EnvVar{
						{Name: "MY_CUSTOM", Value: "custom"},
						{Name: "SCHEMA_REGISTRY_HEAP_OPTS", Value: "user-value"},
					},
					VolumeMounts: []corev1.VolumeMount{
						{Name: "extra", MountPath: "/opt/extra"},
					},
				},
			},
			Volumes: []corev1.Volume{
				{Name: "extra", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			},
		},
	}

	before := inst.Spec.Template.DeepCopy()

	_, _, _ = reconciler.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})

	if !equality.Semantic.DeepEqual(*before, inst.Spec.Template) {
		t.Errorf("buildDeploymentSpec mutated the input instance.Spec.Template:\nbefore: %+v\nafter:  %+v", *before, inst.Spec.Template)
	}
}

// TestBuildDeploymentSpecDeclaresContainerPort covers the Schema
// Registry listener port must be declared in the container spec (the Service
// targetPort and the probes reference the numeric port), with the name
// matching the Service port name (http/https), and user-declared ports from
// spec.template must be preserved.
func TestBuildDeploymentSpecDeclaresContainerPort(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	build := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *apps.Deployment {
		t.Helper()
		r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
		dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "",
			kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return dep
	}

	t.Run("plain HTTP declares port 8081 named http", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
		}
		ports := build(t, inst).Spec.Template.Spec.Containers[0].Ports
		if len(ports) != 1 {
			t.Fatalf("expected exactly 1 container port, got %v", ports)
		}
		if ports[0].ContainerPort != 8081 || ports[0].Name != "http" || ports[0].Protocol != corev1.ProtocolTCP {
			t.Errorf("expected container port 8081/TCP named http, got %v", ports[0])
		}
	})

	t.Run("secure HTTP declares port 8085 named https", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
		}
		ports := build(t, inst).Spec.Template.Spec.Containers[0].Ports
		if len(ports) != 1 {
			t.Fatalf("expected exactly 1 container port, got %v", ports)
		}
		if ports[0].ContainerPort != 8085 || ports[0].Name != "https" {
			t.Errorf("expected container port 8085 named https, got %v", ports[0])
		}
	})

	t.Run("user-declared ports are preserved alongside the listener port", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name:  "sr",
				Image: "confluentinc/cp-schema-registry:8.4.1",
				Ports: []corev1.ContainerPort{
					{Name: "metrics", ContainerPort: 9090, Protocol: corev1.ProtocolTCP},
					// Conflicts with the operator listener port: the
					// operator-managed entry wins.
					{Name: "custom", ContainerPort: 8081, Protocol: corev1.ProtocolTCP},
				},
			}}},
		}
		ports := build(t, inst).Spec.Template.Spec.Containers[0].Ports
		if len(ports) != 2 {
			t.Fatalf("expected 2 container ports (listener + user metrics), got %v", ports)
		}
		if ports[0].ContainerPort != 8081 || ports[0].Name != "http" {
			t.Errorf("expected the operator listener port first, got %v", ports[0])
		}
		if ports[1].ContainerPort != 9090 || ports[1].Name != "metrics" {
			t.Errorf("expected the user metrics port preserved, got %v", ports[1])
		}
	})
}

// TestMergeEnvVars is a table-driven test for the  env merge: the
// operator-managed env comes first and wins on name conflicts, user-only vars
// are appended in their original order, duplicates inside the user list are
// collapsed, and empty inputs merge without allocating surprises.
func TestMergeEnvVars(t *testing.T) {
	env := func(names ...string) []corev1.EnvVar {
		out := make([]corev1.EnvVar, 0, len(names))
		for _, n := range names {
			out = append(out, corev1.EnvVar{Name: n, Value: "v-" + n})
		}
		return out
	}
	names := func(vars []corev1.EnvVar) []string {
		out := make([]string, 0, len(vars))
		for _, e := range vars {
			out = append(out, e.Name)
		}
		return out
	}

	tests := []struct {
		name     string
		operator []corev1.EnvVar
		user     []corev1.EnvVar
		want     []string
	}{
		{name: "no user env keeps operator list", operator: env("A", "B"), user: nil, want: []string{"A", "B"}},
		{name: "no operator env keeps user list", operator: nil, user: env("X", "Y"), want: []string{"X", "Y"}},
		{name: "both empty yields empty", operator: nil, user: nil, want: nil},
		{name: "operator wins on conflict", operator: env("A", "B"), user: env("B", "X"), want: []string{"A", "B", "X"}},
		{name: "user extras appended in order", operator: env("A"), user: env("Z", "Y", "X"), want: []string{"A", "Z", "Y", "X"}},
		{name: "duplicates inside user list collapse", operator: env("A"), user: env("X", "X", "Y"), want: []string{"A", "X", "Y"}},
		{name: "duplicates inside operator list collapse", operator: env("A", "A"), user: env("A", "B"), want: []string{"A", "A", "B"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeEnvVars(tt.operator, tt.user)
			if len(tt.want) == 0 && len(got) == 0 {
				return
			}
			if want, gotNames := strings.Join(tt.want, ","), strings.Join(names(got), ","); want != gotNames {
				t.Errorf("merged env names mismatch: want [%s], got [%s]", want, gotNames)
			}
			// Conflict keys must carry the operator value.
			operatorCount := map[string]int{}
			for _, e := range tt.operator {
				operatorCount[e.Name]++
			}
			seen := map[string]int{}
			for _, e := range got {
				seen[e.Name]++
				if c := operatorCount[e.Name]; c > 0 && e.Value != "v-"+e.Name {
					t.Errorf("env %q must carry the operator value, got %q", e.Name, e.Value)
				}
			}
			for n, count := range seen {
				// Operator duplicates pass through as-is; user-added names
				// must never duplicate anything.
				if want := operatorCount[n]; want <= 1 && count > 1 {
					t.Errorf("duplicate env name %q in merged output (%d occurrences)", n, count)
				}
			}
		})
	}
}

// TestMergeVolumes covers the  volume merge: operator volumes come first
// and win on name conflicts; user volumes are appended in order; duplicates
// inside the user list collapse.
func TestMergeVolumes(t *testing.T) {
	vol := func(names ...string) []corev1.Volume {
		out := make([]corev1.Volume, 0, len(names))
		for _, n := range names {
			out = append(out, corev1.Volume{Name: n, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
		}
		return out
	}
	names := func(vols []corev1.Volume) []string {
		out := make([]string, 0, len(vols))
		for _, v := range vols {
			out = append(out, v.Name)
		}
		return out
	}

	tests := []struct {
		name     string
		operator []corev1.Volume
		user     []corev1.Volume
		want     []string
	}{
		{name: "no user volumes", operator: vol("tls"), user: nil, want: []string{"tls"}},
		{name: "no operator volumes", operator: nil, user: vol("extra"), want: []string{"extra"}},
		{name: "empty both", operator: nil, user: nil, want: nil},
		{name: "operator wins on name conflict", operator: vol("tls"), user: vol("tls", "extra"), want: []string{"tls", "extra"}},
		{name: "user extras appended in order", operator: vol("a"), user: vol("z", "y"), want: []string{"a", "z", "y"}},
		{name: "duplicates in user list collapse", operator: vol("a"), user: vol("x", "x"), want: []string{"a", "x"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeVolumes(tt.operator, tt.user)
			if len(tt.want) == 0 && len(got) == 0 {
				return
			}
			if want, gotNames := strings.Join(tt.want, ","), strings.Join(names(got), ","); want != gotNames {
				t.Errorf("merged volume names mismatch: want [%s], got [%s]", want, gotNames)
			}
		})
	}
}

// TestMergeVolumeMounts covers the  mount merge: operator mounts win on
// both name and mount-path conflicts; user-only mounts are appended.
func TestMergeVolumeMounts(t *testing.T) {
	mnt := func(name, path string) corev1.VolumeMount {
		return corev1.VolumeMount{Name: name, MountPath: path}
	}
	desc := func(mounts []corev1.VolumeMount) []string {
		out := make([]string, 0, len(mounts))
		for _, m := range mounts {
			out = append(out, m.Name+":"+m.MountPath)
		}
		return out
	}

	tests := []struct {
		name     string
		operator []corev1.VolumeMount
		user     []corev1.VolumeMount
		want     []string
	}{
		{
			name:     "no user mounts",
			operator: []corev1.VolumeMount{mnt("rest-api-tls", "/var/rest-api-tls")},
			user:     nil,
			want:     []string{"rest-api-tls:/var/rest-api-tls"},
		},
		{
			name:     "user mount name conflict drops user entry",
			operator: []corev1.VolumeMount{mnt("rest-api-tls", "/var/rest-api-tls")},
			user:     []corev1.VolumeMount{mnt("rest-api-tls", "/elsewhere"), mnt("extra", "/opt/extra")},
			want:     []string{"rest-api-tls:/var/rest-api-tls", "extra:/opt/extra"},
		},
		{
			name:     "user mount path conflict with different name drops user entry",
			operator: []corev1.VolumeMount{mnt("rest-api-tls", "/var/rest-api-tls")},
			user:     []corev1.VolumeMount{mnt("user-vol", "/var/rest-api-tls")},
			want:     []string{"rest-api-tls:/var/rest-api-tls"},
		},
		{
			name:     "user extras preserved in order",
			operator: []corev1.VolumeMount{mnt("tls", "/var/schemaregistry")},
			user:     []corev1.VolumeMount{mnt("c", "/opt/c"), mnt("a", "/opt/a")},
			want:     []string{"tls:/var/schemaregistry", "c:/opt/c", "a:/opt/a"},
		},
		{
			name:     "duplicates within user list collapse",
			operator: nil,
			user:     []corev1.VolumeMount{mnt("x", "/opt/x"), mnt("x2", "/opt/x")},
			want:     []string{"x:/opt/x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeVolumeMounts(tt.operator, tt.user)
			if want, gotDesc := strings.Join(tt.want, ","), strings.Join(desc(got), ","); want != gotDesc {
				t.Errorf("merged mounts mismatch: want [%s], got [%s]", want, gotDesc)
			}
		})
	}
}

// TestBuildDeploymentSpecMergesUserTemplateFields is the end-to-end check for
// user-provided env vars, volumes, mounts, labels and annotations in
// spec.template survive buildDeploymentSpec, operator-managed values win on
// conflicts, and the output is deterministic across calls (spec-hash
// semantics stay stable).
func TestBuildDeploymentSpecMergesUserTemplateFields(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	reconciler := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	newInst := func() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.Template = corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      map[string]string{"team": "data", "app": "user-label"},
				Annotations: map[string]string{"user.io/keep": "yes"},
			},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{
					{
						Name:  "sr",
						Image: "confluentinc/cp-schema-registry:8.4.1",
						Env: []corev1.EnvVar{
							// collides with an operator-managed env var
							{Name: "SCHEMA_REGISTRY_HEAP_OPTS", Value: "user-value"},
							{Name: "MY_CUSTOM", Value: "custom-value"},
						},
						VolumeMounts: []corev1.VolumeMount{
							// collides with the operator rest-api-tls mount name
							{Name: "rest-api-tls", MountPath: "/wrong"},
							{Name: "extra", MountPath: "/opt/extra"},
						},
					},
				},
				Volumes: []corev1.Volume{
					// collides with the operator-managed volume name
					{Name: "rest-api-tls", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					{Name: "extra", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				},
			},
		}
		return inst
	}

	envValue := func(env []corev1.EnvVar, name string) (string, int) {
		count := 0
		value := ""
		for _, e := range env {
			if e.Name == name {
				count++
				value = e.Value
			}
		}
		return value, count
	}

	dep, _, _ := reconciler.buildDeploymentSpec(newInst(), "kafka:9092", "kafka-cluster", "", "", "", "test-tls-secret", kafkaAuth{}, logr.Logger{})

	container := dep.Spec.Template.Spec.Containers[0]

	// Operator wins on env name conflicts.
	if v, count := envValue(container.Env, "SCHEMA_REGISTRY_HEAP_OPTS"); count != 1 || v != "-Xms512M -Xmx512M" {
		t.Errorf("expected the operator heap opts value, got %q (count %d)", v, count)
	}
	// User extras preserved.
	if v, count := envValue(container.Env, "MY_CUSTOM"); count != 1 || v != "custom-value" {
		t.Errorf("expected user env MY_CUSTOM to survive, got %q (count %d)", v, count)
	}

	// Volumes: operator-managed rest-api-tls wins (must be secret-backed, not
	// the user's emptyDir), user extra volume preserved.
	var restVol, extraVol *corev1.Volume
	for i := range dep.Spec.Template.Spec.Volumes {
		switch dep.Spec.Template.Spec.Volumes[i].Name {
		case "rest-api-tls":
			restVol = &dep.Spec.Template.Spec.Volumes[i]
		case "extra":
			extraVol = &dep.Spec.Template.Spec.Volumes[i]
		}
	}
	if restVol == nil || restVol.Secret == nil || restVol.Secret.SecretName != "test-tls-secret" {
		t.Errorf("expected the operator-managed secret-backed rest-api-tls volume, got %+v", restVol)
	}
	if extraVol == nil {
		t.Error("expected the user-provided extra volume to survive")
	}

	// Mounts: operator rest-api-tls mount kept at its path, user's colliding
	// mount dropped, user's extra mount preserved.
	var restMnt, userWrong, extraMnt *corev1.VolumeMount
	for i := range container.VolumeMounts {
		m := &container.VolumeMounts[i]
		switch {
		case m.Name == "rest-api-tls" && m.MountPath == "/var/rest-api-tls":
			restMnt = m
		case m.MountPath == "/wrong":
			userWrong = m
		case m.Name == "extra":
			extraMnt = m
		}
	}
	if restMnt == nil {
		t.Error("expected the operator rest-api-tls mount")
	}
	if userWrong != nil {
		t.Error("expected the user mount conflicting on name to be dropped")
	}
	if extraMnt == nil {
		t.Error("expected the user extra volume mount to survive")
	}

	// Labels: operator overrides conflicting keys, user extras preserved.
	if got := dep.Spec.Template.Labels["app"]; got != newInst().Name {
		t.Errorf("expected operator app label %q, got %q", newInst().Name, got)
	}
	if got := dep.Spec.Template.Labels["team"]; got != "data" {
		t.Errorf("expected user label team=data, got %q", got)
	}

	// Annotations: user annotation preserved alongside operator rollout
	// markers.
	if got := dep.Spec.Template.Annotations["user.io/keep"]; got != "yes" {
		t.Errorf("expected user annotation to survive, got %q", got)
	}
	if _, ok := dep.Spec.Template.Annotations[keyPrefix+"/jksVersion"]; !ok {
		t.Error("expected the operator jksVersion annotation")
	}

	// Selector must remain the operator label set (user labels excluded).
	if dep.Spec.Selector.MatchLabels["team"] != "" {
		t.Error("expected user labels NOT to leak into the Deployment selector")
	}

	// Determinism: a second build with an identical input produces an
	// identical pod template, keeping spec-hash comparison semantics stable.
	dep2, _, err := reconciler.buildDeploymentSpec(newInst(), "kafka:9092", "kafka-cluster", "", "", "", "test-tls-secret", kafkaAuth{}, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected error on second build: %v", err)
	}
	if !equality.Semantic.DeepEqual(dep.Spec.Template, dep2.Spec.Template) {
		t.Error("buildDeploymentSpec output must be deterministic across calls")
	}
}

// TestReadyCondition is a table-driven test for the Ready condition helper: a
// Deployment with zero replicas (as observed immediately after creation) must
// not be reported as Ready, partial readiness must report NotReady, a
// scale-down in progress (surplus replicas still running) must not report
// Ready prematurely, a rollout still replacing pods (UpdatedReplicas
// below the desired count) must not report Ready, and a generation the
// Deployment controller has not observed yet must not report Ready.
func TestReadyCondition(t *testing.T) {
	tests := []struct {
		name            string
		desiredReplicas int32
		replicas        int32
		readyReplicas   int32
		updatedReplicas int32
		depGeneration   int64
		observedGen     int64
		wantStatus      metav1.ConditionStatus
		wantReason      string
		wantObservedGen int64
	}{
		{name: "0/0 replicas (fresh Deployment) is NotReady", desiredReplicas: 1, replicas: 0, readyReplicas: 0, updatedReplicas: 0, depGeneration: 1, observedGen: 0, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		{name: "1/2 replicas is NotReady", desiredReplicas: 2, replicas: 2, readyReplicas: 1, updatedReplicas: 2, depGeneration: 1, observedGen: 1, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		{name: "2/2 replicas is Ready", desiredReplicas: 2, replicas: 2, readyReplicas: 2, updatedReplicas: 2, depGeneration: 1, observedGen: 1, wantStatus: metav1.ConditionTrue, wantReason: "Ready", wantObservedGen: 7},
		{name: "1/1 replica is Ready", desiredReplicas: 1, replicas: 1, readyReplicas: 1, updatedReplicas: 1, depGeneration: 1, observedGen: 1, wantStatus: metav1.ConditionTrue, wantReason: "Ready", wantObservedGen: 7},
		{name: "0 ready of 1 replica is NotReady", desiredReplicas: 1, replicas: 1, readyReplicas: 0, updatedReplicas: 1, depGeneration: 1, observedGen: 1, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		// during a scale-down from 3 to 1 the old replicas are still
		// running and ready; the deployment has not converged on the desired
		// count and must not be reported as Ready.
		{name: "scale-down in progress (3 running/ready, 1 desired) is NotReady", desiredReplicas: 1, replicas: 3, readyReplicas: 3, updatedReplicas: 1, depGeneration: 1, observedGen: 1, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		// A rollout still replacing pods: the updated count is below the
		// desired count even though every current replica is ready.
		{name: "rollout in progress (2 updated of 3 desired) is NotReady", desiredReplicas: 3, replicas: 3, readyReplicas: 3, updatedReplicas: 2, depGeneration: 2, observedGen: 2, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		// A spec change the Deployment controller has not observed yet: the
		// status may still describe the previous generation.
		{name: "generation not observed is NotReady", desiredReplicas: 1, replicas: 1, readyReplicas: 1, updatedReplicas: 1, depGeneration: 2, observedGen: 1, wantStatus: metav1.ConditionFalse, wantReason: "NotReady", wantObservedGen: 7},
		// The observed generation catching up (>=) makes the converged state
		// Ready again.
		{name: "observed generation caught up is Ready", desiredReplicas: 1, replicas: 1, readyReplicas: 1, updatedReplicas: 1, depGeneration: 2, observedGen: 2, wantStatus: metav1.ConditionTrue, wantReason: "Ready", wantObservedGen: 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cond := readyCondition(tt.desiredReplicas, tt.replicas, tt.readyReplicas, tt.updatedReplicas, 7, tt.depGeneration, tt.observedGen)
			if cond.Type != "Ready" {
				t.Errorf("expected condition type Ready, got %q", cond.Type)
			}
			if cond.Status != tt.wantStatus {
				t.Errorf("desired=%d replicas=%d readyReplicas=%d updated=%d: expected status %v, got %v", tt.desiredReplicas, tt.replicas, tt.readyReplicas, tt.updatedReplicas, tt.wantStatus, cond.Status)
			}
			if cond.Reason != tt.wantReason {
				t.Errorf("desired=%d replicas=%d readyReplicas=%d updated=%d: expected reason %q, got %q", tt.desiredReplicas, tt.replicas, tt.readyReplicas, tt.updatedReplicas, tt.wantReason, cond.Reason)
			}
			if cond.ObservedGeneration != tt.wantObservedGen {
				t.Errorf("expected ObservedGeneration %d, got %d", tt.wantObservedGen, cond.ObservedGeneration)
			}
		})
	}
}

// TestMergeServicePorts covers the node-port preservation logic used when
// updating an existing Service: the API-server-allocated nodePort is carried
// over only when the target service type still uses node ports. Copying it
// into a ClusterIP service would make the update fail with
// "nodePort: Forbidden", deadlocking reconciliation.
func TestMergeServicePorts(t *testing.T) {
	newPort := func(nodePort int32) corev1.ServicePort {
		return corev1.ServicePort{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8081), NodePort: nodePort}
	}

	tests := []struct {
		name             string
		desiredType      corev1.ServiceType
		desiredNodePort  int32
		existingNodePort int32
		wantNodePort     int32
	}{
		{name: "NodePort to ClusterIP drops the allocated nodePort", desiredType: corev1.ServiceTypeClusterIP, existingNodePort: 31234, wantNodePort: 0},
		{name: "NodePort to NodePort preserves the allocated nodePort", desiredType: corev1.ServiceTypeNodePort, existingNodePort: 31234, wantNodePort: 31234},
		{name: "NodePort to LoadBalancer preserves the allocated nodePort", desiredType: corev1.ServiceTypeLoadBalancer, existingNodePort: 31234, wantNodePort: 31234},
		{name: "ClusterIP to NodePort picks up the allocated nodePort", desiredType: corev1.ServiceTypeNodePort, existingNodePort: 31234, wantNodePort: 31234},
		{name: "explicitly pinned nodePort is kept as-is", desiredType: corev1.ServiceTypeNodePort, desiredNodePort: 30123, existingNodePort: 31234, wantNodePort: 30123},
		{name: "ClusterIP to ClusterIP stays nodePort-free", desiredType: corev1.ServiceTypeClusterIP, wantNodePort: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []corev1.ServicePort{newPort(tt.desiredNodePort)}
			existing := []corev1.ServicePort{newPort(tt.existingNodePort)}

			got := mergeServicePorts(tt.desiredType, desired, existing)
			if len(got) != 1 {
				t.Fatalf("expected one port, got %d", len(got))
			}
			if got[0].NodePort != tt.wantNodePort {
				t.Errorf("expected nodePort %d, got %d", tt.wantNodePort, got[0].NodePort)
			}
			if got[0].Port != 80 || got[0].TargetPort.IntVal != 8081 || got[0].Name != "http" {
				t.Errorf("unexpected port mutation: %+v", got[0])
			}
		})
	}

	t.Run("missing existing ports leaves the desired spec untouched", func(t *testing.T) {
		got := mergeServicePorts(corev1.ServiceTypeNodePort, []corev1.ServicePort{newPort(0)}, nil)
		if got[0].NodePort != 0 {
			t.Errorf("expected nodePort 0 with no existing ports, got %d", got[0].NodePort)
		}
	})
}

func TestCreateServicePassthrough(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	reconciler := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	inst := newTestInstance()
	inst.Labels = map[string]string{"strimzi.io/cluster": "kafka-cluster"}
	inst.Spec.Service = &strimziregistryoperatorv1beta1.Service{
		Annotations: map[string]string{"prometheus.io/scrape": "true"},
		Labels:      map[string]string{"monitoring.example.com/team": "schemas"},
	}

	svc, err := reconciler.createService(inst, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected error creating service: %v", err)
	}

	if svc.Annotations["type"] != "http" {
		t.Errorf("expected operator-managed type annotation 'http', got %q", svc.Annotations["type"])
	}
	if svc.Annotations["prometheus.io/scrape"] != "true" {
		t.Errorf("expected passthrough annotation to be applied, got %v", svc.Annotations)
	}
	if svc.Labels["strimzi.io/cluster"] != "kafka-cluster" {
		t.Errorf("expected CR labels to be preserved, got %v", svc.Labels)
	}
	if svc.Labels["monitoring.example.com/team"] != "schemas" {
		t.Errorf("expected passthrough label to be applied, got %v", svc.Labels)
	}
}

func TestCreateServiceTypePortPassthrough(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	reconciler := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	t.Run("defaults are ClusterIP on 80/443", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		svc, err := reconciler.createService(inst, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if svc.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Errorf("expected ClusterIP, got %q", svc.Spec.Type)
		}
		if svc.Spec.Ports[0].Port != 80 {
			t.Errorf("expected port 80, got %d", svc.Spec.Ports[0].Port)
		}
		if svc.Spec.Ports[0].NodePort != 0 {
			t.Errorf("expected no nodePort, got %d", svc.Spec.Ports[0].NodePort)
		}
	})

	t.Run("type, port and nodeport are rendered", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		port := int32(8443)
		nodePort := int32(30443)
		inst.Spec.Service = &strimziregistryoperatorv1beta1.Service{
			Type:     "NodePort",
			Port:     &port,
			NodePort: &nodePort,
		}
		svc, err := reconciler.createService(inst, logr.Logger{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if svc.Spec.Type != corev1.ServiceTypeNodePort {
			t.Errorf("expected NodePort, got %q", svc.Spec.Type)
		}
		if svc.Spec.Ports[0].Port != 8443 {
			t.Errorf("expected port 8443, got %d", svc.Spec.Ports[0].Port)
		}
		if svc.Spec.Ports[0].NodePort != 30443 {
			t.Errorf("expected nodePort 30443, got %d", svc.Spec.Ports[0].NodePort)
		}
		if svc.Spec.Ports[0].TargetPort.IntVal != 8085 {
			t.Errorf("expected targetPort 8085, got %d", svc.Spec.Ports[0].TargetPort.IntVal)
		}
	})
}

// TestServiceValidationError covers the controller-side defense for the
// nodeport+ClusterIP combination the API server rejects with
// "nodePort: Forbidden", deadlocking reconciliation.
func TestServiceValidationError(t *testing.T) {
	nodePort := int32(30123)
	tests := []struct {
		name    string
		service *strimziregistryoperatorv1beta1.Service
		want    string
	}{
		{name: "no service block is valid", service: nil, want: ""},
		{name: "nodeport unset is valid", service: &strimziregistryoperatorv1beta1.Service{Type: "ClusterIP"}, want: ""},
		{name: "nodeport with default (ClusterIP) type is invalid",
			service: &strimziregistryoperatorv1beta1.Service{NodePort: &nodePort},
			want:    "spec.service.nodeport is only valid when spec.service.type is NodePort or LoadBalancer, not ClusterIP"},
		{name: "nodeport with explicit ClusterIP is invalid",
			service: &strimziregistryoperatorv1beta1.Service{Type: "ClusterIP", NodePort: &nodePort},
			want:    "spec.service.nodeport is only valid when spec.service.type is NodePort or LoadBalancer, not ClusterIP"},
		{name: "nodeport with NodePort is valid", service: &strimziregistryoperatorv1beta1.Service{Type: "NodePort", NodePort: &nodePort}, want: ""},
		{name: "nodeport with LoadBalancer is valid", service: &strimziregistryoperatorv1beta1.Service{Type: "LoadBalancer", NodePort: &nodePort}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.Service = tt.service
			if got := serviceValidationError(inst); got != tt.want {
				t.Errorf("serviceValidationError() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestMergeServiceAnnotations verifies the update-path merge: operator-managed
// keys are added or updated in place and foreign keys are never deleted.
func TestMergeServiceAnnotations(t *testing.T) {
	t.Run("foreign annotation survives and operator keys are updated", func(t *testing.T) {
		existing := map[string]string{
			"type":              "http",
			"example.com/owner": "platform-team",
		}
		desired := map[string]string{
			"type":                 "https",
			"prometheus.io/scrape": "false",
		}

		merged := mergeServiceAnnotations(existing, desired)

		if merged["type"] != "https" {
			t.Errorf("expected the operator type annotation updated to https, got %q", merged["type"])
		}
		if merged["prometheus.io/scrape"] != "false" {
			t.Errorf("expected the passthrough annotation added, got %q", merged["prometheus.io/scrape"])
		}
		if merged["example.com/owner"] != "platform-team" {
			t.Errorf("expected the foreign annotation preserved, got %v", merged)
		}
	})

	t.Run("nil existing annotations are handled", func(t *testing.T) {
		merged := mergeServiceAnnotations(nil, map[string]string{"type": "http"})
		if merged["type"] != "http" {
			t.Errorf("expected the operator annotation, got %v", merged)
		}
		if merged[managedServiceAnnotationsKey] != "type" {
			t.Errorf("expected the managed-annotation tracker to list type, got %v", merged)
		}
	})
}

// TestServiceAnnotationsDrifted verifies the diff only considers
// operator-managed (desired) keys: foreign annotations neither trigger an
// update nor mask operator drift.
func TestServiceAnnotationsDrifted(t *testing.T) {
	tests := []struct {
		name     string
		existing map[string]string
		desired  map[string]string
		want     bool
	}{
		{name: "identical maps are not drifted", existing: map[string]string{"type": "http"}, desired: map[string]string{"type": "http"}, want: false},
		{name: "operator key changed is drifted", existing: map[string]string{"type": "http"}, desired: map[string]string{"type": "https"}, want: true},
		{name: "operator key missing is drifted", existing: map[string]string{}, desired: map[string]string{"type": "http"}, want: true},
		{name: "foreign-only difference is not drifted", existing: map[string]string{"type": "http", "example.com/owner": "platform-team"}, desired: map[string]string{"type": "http"}, want: false},
		{name: "nil maps are not drifted", existing: nil, desired: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := serviceAnnotationsDrifted(tt.existing, tt.desired); got != tt.want {
				t.Errorf("serviceAnnotationsDrifted(%v, %v) = %v, want %v", tt.existing, tt.desired, got, tt.want)
			}
		})
	}
}

// TestReconcileServiceDriftAndAnnotationPreservation covers the Service
// reconciliation hardening: Protocol and named-TargetPort drift are corrected,
// foreign annotations survive the update, and operator-managed annotations are
// corrected in place.
func TestReconcileServiceDriftAndAnnotationPreservation(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	ctx := context.Background()

	newInst := func() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.UID = "cr-uid"
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Listener = "tls"
		inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
			},
		}
		return inst
	}

	// A Deployment in its desired shape (operator-complete, built by
	// buildDeploymentSpec) so reconciliation reaches the Service block.
	newDeployment := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *apps.Deployment {
		t.Helper()
		bootstrap := newTestKafkaCR("kafka-cluster", inst.Namespace).Status.Listeners[0].BootstrapServers
		return newOperatorDeployment(t, scheme, inst, bootstrap, "")
	}

	// driftedService builds the desired Service (without the controller
	// reference) and applies the given drift to it.
	driftedService := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, drift func(*corev1.Service)) *corev1.Service {
		t.Helper()
		emptyClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		r0 := &StrimziSchemaRegistryReconciler{Client: emptyClient, Scheme: scheme}
		svc, err := r0.createService(inst, logr.Logger{})
		if err != nil {
			t.Fatalf("failed to build the desired service: %v", err)
		}
		svc.OwnerReferences = nil
		drift(svc)
		return svc
	}

	reconcileOnce := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, svc *corev1.Service) client.Client {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), newDeployment(t, inst), svc).
			WithStatusSubresource(inst).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		if _, err := r.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return c
	}

	fetchService := func(t *testing.T, c client.Client, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *corev1.Service {
		t.Helper()
		svc := &corev1.Service{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, svc); err != nil {
			t.Fatalf("failed to get the Service: %v", err)
		}
		return svc
	}

	t.Run("protocol drift is corrected", func(t *testing.T) {
		inst := newInst()
		svc := driftedService(t, inst, func(s *corev1.Service) { s.Spec.Ports[0].Protocol = "UDP" })

		c := reconcileOnce(t, inst, svc)
		got := fetchService(t, c, inst)
		if got.Spec.Ports[0].Protocol != corev1.ProtocolTCP {
			t.Errorf("expected the protocol corrected to TCP, got %q", got.Spec.Ports[0].Protocol)
		}
	})

	t.Run("named targetPort drift is corrected", func(t *testing.T) {
		inst := newInst()
		svc := driftedService(t, inst, func(s *corev1.Service) { s.Spec.Ports[0].TargetPort = intstr.FromString("schema-registry") })

		c := reconcileOnce(t, inst, svc)
		got := fetchService(t, c, inst)
		if got.Spec.Ports[0].TargetPort.IntVal != 8081 || got.Spec.Ports[0].TargetPort.StrVal != "" {
			t.Errorf("expected the targetPort corrected to 8081, got %+v", got.Spec.Ports[0].TargetPort)
		}
	})

	t.Run("foreign annotation survives and operator annotations are corrected", func(t *testing.T) {
		inst := newInst()
		inst.Spec.Service = &strimziregistryoperatorv1beta1.Service{
			Annotations: map[string]string{"prometheus.io/scrape": "false"},
		}
		svc := driftedService(t, inst, func(s *corev1.Service) {
			s.Annotations["type"] = "https"                      // stale operator annotation
			s.Annotations["prometheus.io/scrape"] = "true"       // stale passthrough value
			s.Annotations["example.com/owner"] = "platform-team" // foreign
			s.Spec.Ports[0].Port = 8080                          // port drift so an update is required
		})

		c := reconcileOnce(t, inst, svc)
		got := fetchService(t, c, inst)
		if got.Annotations["type"] != "http" {
			t.Errorf("expected the operator type annotation corrected to http, got %q", got.Annotations["type"])
		}
		if got.Annotations["prometheus.io/scrape"] != "false" {
			t.Errorf("expected the passthrough annotation corrected, got %q", got.Annotations["prometheus.io/scrape"])
		}
		if got.Annotations["example.com/owner"] != "platform-team" {
			t.Errorf("expected the foreign annotation preserved, got %v", got.Annotations)
		}
		if got.Spec.Ports[0].Port != 80 {
			t.Errorf("expected the port corrected to 80, got %d", got.Spec.Ports[0].Port)
		}
	})
}

// TestReconcileSkipsNodePortWithClusterIP covers the controller-side
// validation: spec.service.nodeport combined with the default ClusterIP type
// is reported as InvalidSpec and reconciliation is skipped before any
// Deployment or Service is created or updated.
func TestReconcileSkipsNodePortWithClusterIP(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	nodePort := int32(30123)
	inst := newTestInstance()
	inst.UID = "cr-uid"
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Service = &strimziregistryoperatorv1beta1.Service{Type: "ClusterIP", NodePort: &nodePort}

	recorder := eventsfake.NewFakeRecorder(16)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}

	result, _ := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for an invalid spec, got %v", result.RequeueAfter)
	}

	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, updated); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if updated.Status.Status != "InvalidSpec" {
		t.Errorf("expected status.status InvalidSpec, got %q", updated.Status.Status)
	}
	var ready *metav1.Condition
	for i := range updated.Status.Conditions {
		if updated.Status.Conditions[i].Type == "Ready" {
			ready = &updated.Status.Conditions[i]
			break
		}
	}
	if ready == nil || ready.Reason != "NodePortRequiresNonClusterIP" {
		t.Errorf("expected a Ready condition with reason NodePortRequiresNonClusterIP, got %+v", ready)
	}

	// Reconciliation is skipped: no Deployment and no Service may exist.
	dep := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err == nil {
		t.Error("expected no Deployment to be created for an invalid spec")
	}
	svc := &corev1.Service{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, svc); err == nil {
		t.Error("expected no Service to be created for an invalid spec")
	}
}

// TestReconcileSkipsMultiReplicaHTTPSWithSharedUserTLSSecret covers the
// controller-side validation: a single shared spec.tlssecretname cannot give
// each ordinal replica a distinct key pair, so multi-replica secure HTTP with
// tlssecretname is rejected terminally with InvalidSpec before any Deployment
// is created. The CRD CEL validation rule rejects the same combination at
// admission time; this fake-client test keeps the controller-side
// defense-in-depth covered.
func TestReconcileSkipsMultiReplicaHTTPSWithSharedUserTLSSecret(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.UID = "cr-uid"
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = "shared-user-tls"
	inst.Spec.Replicas = ptr.To(int32(2))

	recorder := eventsfake.NewFakeRecorder(16)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}

	result, _ := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for an invalid spec, got %v", result.RequeueAfter)
	}

	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, updated); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if updated.Status.Status != "InvalidSpec" {
		t.Errorf("expected status.status InvalidSpec, got %q", updated.Status.Status)
	}
	var ready *metav1.Condition
	for i := range updated.Status.Conditions {
		if updated.Status.Conditions[i].Type == "Ready" {
			ready = &updated.Status.Conditions[i]
			break
		}
	}
	if ready == nil || ready.Reason != "ReplicasRequirePerReplicaTLS" {
		t.Errorf("expected a Ready condition with reason ReplicasRequirePerReplicaTLS, got %+v", ready)
	}

	// Reconciliation is skipped: no Deployment may exist.
	dep := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err == nil {
		t.Error("expected no Deployment to be created for an invalid spec")
	}
}

func TestBuildNetworkPolicyCrossNamespaceIngress(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = false
	inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{
		Enabled:                    true,
		AllowCrossNamespaceIngress: true,
	}

	np, err := buildNetworkPolicy(inst, "kafka-cluster", "kafka-cluster-kafka-bootstrap.kafka.svc:9093")
	if err != nil {
		t.Fatalf("unexpected error building networkpolicy: %v", err)
	}

	// An empty From list allows ingress from all namespaces.
	if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].From) != 0 {
		t.Fatalf("expected a single ingress rule with an empty From list, got %v", np.Spec.Ingress)
	}
}

func TestBuildNetworkPolicy(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = false

	np, err := buildNetworkPolicy(inst, "kafka-cluster", "kafka-cluster-kafka-bootstrap.kafka.svc:9093")
	if err != nil {
		t.Fatalf("unexpected error building networkpolicy: %v", err)
	}

	if np.Name != "test-sr-network-policy" {
		t.Errorf("expected name test-sr-network-policy, got %q", np.Name)
	}
	if np.Spec.PodSelector.MatchLabels["app"] != "test-sr" {
		t.Errorf("expected pod selector app=test-sr, got %v", np.Spec.PodSelector.MatchLabels)
	}
	if len(np.Spec.PolicyTypes) != 2 {
		t.Fatalf("expected Ingress and Egress policy types, got %v", np.Spec.PolicyTypes)
	}
	if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].Ports) != 1 {
		t.Fatalf("expected a single ingress rule with one port, got %v", np.Spec.Ingress)
	}
	if np.Spec.Ingress[0].Ports[0].Port.IntVal != 8081 {
		t.Errorf("expected ingress on SR listener port 8081, got %d", np.Spec.Ingress[0].Ports[0].Port.IntVal)
	}
	if len(np.Spec.Egress) != 3 {
		t.Fatalf("expected three egress rules (Kafka + DNS + inter-instance), got %v", np.Spec.Egress)
	}
	if len(np.Spec.Egress[0].Ports) != 1 {
		t.Fatalf("expected a single port on the Kafka egress rule, got %v", np.Spec.Egress[0].Ports)
	}
	if np.Spec.Egress[0].Ports[0].Port.IntVal != 9093 {
		t.Errorf("expected egress to Kafka bootstrap port 9093, got %d", np.Spec.Egress[0].Ports[0].Port.IntVal)
	}
	if len(np.Spec.Egress[0].To) != 1 {
		t.Fatalf("expected one egress peer, got %v", np.Spec.Egress[0].To)
	}
	if np.Spec.Egress[0].To[0].PodSelector.MatchLabels["strimzi.io/cluster"] != "kafka-cluster" {
		t.Errorf("expected egress peer to target strimzi.io/cluster=kafka-cluster, got %v",
			np.Spec.Egress[0].To[0].PodSelector.MatchLabels)
	}

	// The DNS egress rule is required so the Schema Registry can resolve the
	// Kafka bootstrap service name in default-deny namespaces. It matches
	// port 53 on any destination so non-standard cluster DNS implementations
	// (custom namespace, pod labels or node-local DNS) keep working.
	dns := np.Spec.Egress[1]
	if len(dns.Ports) != 2 {
		t.Fatalf("expected two ports (UDP+TCP 53) on the DNS egress rule, got %v", dns.Ports)
	}
	for _, p := range dns.Ports {
		if p.Port.IntVal != 53 {
			t.Errorf("expected DNS port 53, got %d", p.Port.IntVal)
		}
	}
	if dns.Ports[0].Protocol == nil || *dns.Ports[0].Protocol != corev1.ProtocolUDP {
		t.Errorf("expected first DNS port protocol UDP, got %v", dns.Ports[0].Protocol)
	}
	if dns.Ports[1].Protocol == nil || *dns.Ports[1].Protocol != corev1.ProtocolTCP {
		t.Errorf("expected second DNS port protocol TCP, got %v", dns.Ports[1].Protocol)
	}
	if len(dns.To) != 0 {
		t.Errorf("expected the DNS egress rule to allow any destination, got %v", dns.To)
	}

	// Inter-instance egress: replicas advertise their own pod IP as
	// host.name, so peer forwarding connects pod-to-pod on the listener
	// port. Without this rule a multi-replica registry with the policy
	// enabled cannot forward requests between instances.
	peers := np.Spec.Egress[2]
	if len(peers.To) != 1 {
		t.Fatalf("expected one peer on the inter-instance egress rule, got %v", peers.To)
	}
	if peers.To[0].PodSelector == nil || peers.To[0].PodSelector.MatchLabels["app"] != "test-sr" {
		t.Errorf("expected inter-instance peer selector app=test-sr, got %v", peers.To[0].PodSelector)
	}
	if len(peers.Ports) != 1 || peers.Ports[0].Port.IntVal != 8081 {
		t.Errorf("expected inter-instance egress on the listener port 8081, got %v", peers.Ports)
	}
	if peers.Ports[0].Protocol == nil || *peers.Ports[0].Protocol != corev1.ProtocolTCP {
		t.Errorf("expected inter-instance egress protocol TCP, got %v", peers.Ports[0].Protocol)
	}
}

// TestReconcileNetworkPolicyPreservesAnnotations covers updating an
// existing NetworkPolicy must not wipe annotations set on it. The operator
// never sets annotations and the desired spec carries none, so the previous
// existing.Annotations = desired.Annotations assignment destroyed any
// user-managed annotations on every spec change.
func TestReconcileNetworkPolicyPreservesAnnotations(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)

	inst := newTestInstance()
	// PLAINTEXT avoids any JKS/user-secret requirements; only the Kafka CR
	// with status listeners is needed.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: true}

	existing := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      inst.Name + networkPolicySuffix,
			Namespace: inst.Namespace,
			Annotations: map[string]string{
				"example.com/owner": "platform-team",
			},
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		// A stale spec (no egress rules) so the update path runs.
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": inst.Name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}

	client := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), existing).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

	if err := r.reconcileNetworkPolicy(context.Background(), inst, logr.Logger{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	updated := &networkingv1.NetworkPolicy{}
	if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + networkPolicySuffix, Namespace: inst.Namespace}, updated); err != nil {
		t.Fatalf("failed to get the updated NetworkPolicy: %v", err)
	}
	if updated.Annotations["example.com/owner"] != "platform-team" {
		t.Errorf("expected the existing annotation to be preserved, got %v", updated.Annotations)
	}
	// The spec must still be reconciled to the desired state.
	if len(updated.Spec.Egress) == 0 {
		t.Error("expected the spec to be updated with the desired egress rules")
	}
}

// TestReconcileNetworkPolicyDisableDeletesExisting covers the disable path of
// reconcileNetworkPolicy: spec.networkpolicy.enabled=false must delete the
// operator-managed NetworkPolicy and leave every other policy alone, while a
// disabled CR with no existing policy is a no-op. Deletion is name-scoped to
// <cr-name>-network-policy in the CR's namespace, so a same-named policy in
// another namespace or a differently named policy in the same namespace must
// survive.
func TestReconcileNetworkPolicyDisableDeletesExisting(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)

	// A nil spec.networkpolicy is disabled, but the explicit false value is
	// the case under test.
	newInstance := func() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: false}
		return inst
	}

	// newOperatorPolicy returns a policy in the shape the operator creates:
	// the suffixed name, the operator labels, and the CR as controller owner.
	newOperatorPolicy := func(inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *networkingv1.NetworkPolicy {
		policy := &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name:      inst.Name + networkPolicySuffix,
				Namespace: inst.Namespace,
				Labels:    map[string]string{"app": inst.Name},
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": inst.Name}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			},
		}
		if err := ctrl.SetControllerReference(inst, policy, scheme); err != nil {
			t.Fatalf("failed to set the controller reference on the fixture NetworkPolicy: %v", err)
		}
		return policy
	}

	ctx := context.Background()

	t.Run("disabled deletes the operator-owned policy only", func(t *testing.T) {
		inst := newInstance()
		owned := newOperatorPolicy(inst)
		if len(owned.OwnerReferences) == 0 {
			t.Fatal("fixture NetworkPolicy must be operator-owned")
		}

		// Same name, different namespace: a namespaced delete must not reach it.
		otherNamespace := owned.DeepCopy()
		otherNamespace.Namespace = "other"
		otherNamespace.OwnerReferences = nil
		// A differently named policy in the same namespace is not managed by
		// this operator and must not be deleted.
		unrelated := &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "platform-default-deny",
				Namespace: inst.Namespace,
			},
		}

		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, owned, otherNamespace, unrelated).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

		if err := r.reconcileNetworkPolicy(ctx, inst, logr.Logger{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if err := c.Get(ctx, types.NamespacedName{Name: owned.Name, Namespace: owned.Namespace}, &networkingv1.NetworkPolicy{}); !apierrors.IsNotFound(err) {
			t.Errorf("expected the operator-owned NetworkPolicy %q to be deleted, got err=%v", owned.Name, err)
		}
		if err := c.Get(ctx, types.NamespacedName{Name: unrelated.Name, Namespace: unrelated.Namespace}, &networkingv1.NetworkPolicy{}); err != nil {
			t.Errorf("expected the unrelated NetworkPolicy %q to survive, got err=%v", unrelated.Name, err)
		}
		if err := c.Get(ctx, types.NamespacedName{Name: otherNamespace.Name, Namespace: otherNamespace.Namespace}, &networkingv1.NetworkPolicy{}); err != nil {
			t.Errorf("expected the same-named policy in namespace %q to survive, got err=%v", otherNamespace.Namespace, err)
		}
	})

	t.Run("disabled with no existing policy is a no-op", func(t *testing.T) {
		inst := newInstance()
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

		if err := r.reconcileNetworkPolicy(ctx, inst, logr.Logger{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		policies := &networkingv1.NetworkPolicyList{}
		if err := c.List(ctx, policies, client.InNamespace(inst.Namespace)); err != nil {
			t.Fatalf("failed to list NetworkPolicies: %v", err)
		}
		if len(policies.Items) != 0 {
			t.Errorf("expected no NetworkPolicy in namespace %q, got %d", inst.Namespace, len(policies.Items))
		}
	})
}

// TestNetworkPoliciesEqual pins the drift comparison used by
// reconcileNetworkPolicy. Spec and labels are operator-managed and must match;
// annotations are user-managed (the operator never sets them and preserves the
// existing ones on update,), so an annotations-only difference must still
// report equal. A naive reflect.DeepEqual on the whole object would fail this
// case and cause an Update on every reconcile, wiping nothing but churning the
// object (and defeating the  preservation test's intent).
func TestNetworkPoliciesEqual(t *testing.T) {
	newPolicy := func() *networkingv1.NetworkPolicy {
		return &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-sr-network-policy",
				Namespace: "default",
				Labels:    map[string]string{"app": "test-sr", strimziClusterLabel: "kafka-cluster"},
			},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "test-sr"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			},
		}
	}

	tests := []struct {
		name   string
		mutate func(existing, desired *networkingv1.NetworkPolicy)
		want   bool
	}{
		{
			name:   "identical policies are equal",
			mutate: func(_, _ *networkingv1.NetworkPolicy) {},
			want:   true,
		},
		{
			name: "differing spec is not equal",
			mutate: func(existing, _ *networkingv1.NetworkPolicy) {
				existing.Spec.PolicyTypes = []networkingv1.PolicyType{
					networkingv1.PolicyTypeIngress,
					networkingv1.PolicyTypeEgress,
				}
			},
			want: false,
		},
		{
			name: "differing labels are not equal",
			mutate: func(existing, _ *networkingv1.NetworkPolicy) {
				existing.Labels["app"] = "other"
			},
			want: false,
		},
		{
			name: "annotations-only difference is equal",
			mutate: func(existing, _ *networkingv1.NetworkPolicy) {
				existing.Annotations = map[string]string{"example.com/owner": "platform-team"}
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			existing := newPolicy()
			desired := newPolicy()
			tc.mutate(existing, desired)
			if got := networkPoliciesEqual(existing, desired); got != tc.want {
				t.Errorf("networkPoliciesEqual() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestReconcileNetworkPolicyGetBootstrapError covers the bootstrap-resolution
// failure: when the Kafka CR does not expose the listener the CR asks for,
// reconcileNetworkPolicy returns an actionable error and must not create the
// NetworkPolicy (the desired object cannot even be built without the Kafka
// egress port).
func TestReconcileNetworkPolicyGetBootstrapError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)

	inst := newTestInstance()
	// PLAINTEXT keeps the test focused on bootstrap resolution: no JKS or
	// user-secret requirements are involved.
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: true}

	// The Kafka CR exists but exposes only a "plain" listener.
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	kafkaCR.Status.Listeners[0].Name = "plain"

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, kafkaCR).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	err := r.reconcileNetworkPolicy(context.Background(), inst, logr.Logger{})
	if err == nil {
		t.Fatal("expected an error when the Kafka CR lacks the requested listener")
	}
	if !strings.Contains(err.Error(), `"tls"`) {
		t.Errorf("expected the error to name the requested listener, got: %v", err)
	}

	policies := &networkingv1.NetworkPolicyList{}
	if err := c.List(context.Background(), policies, client.InNamespace(inst.Namespace)); err != nil {
		t.Fatalf("failed to list NetworkPolicies: %v", err)
	}
	if len(policies.Items) != 0 {
		t.Errorf("expected no NetworkPolicy to be created after a bootstrap error, got %d", len(policies.Items))
	}
}

// TestGetKafkaBootstrapServersError covers the bootstrap lookup error
// must be actionable — it names the requested listener, the Kafka cluster
// and the requesting CR, and lists the listeners the Kafka CR exposes.
func TestGetKafkaBootstrapServersError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	newInstance := func(listener string) *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.Spec.Listener = listener
		inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
		return inst
	}

	t.Run("missing listener names the request and the available listeners", func(t *testing.T) {
		// The Kafka CR exposes only the "plain" listener; the CR asks for "tls".
		kafkaCR := newTestKafkaCR("kafka-cluster", "default")
		kafkaCR.Status.Listeners[0].Name = "plain"
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(newInstance("tls"), kafkaCR).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, _, err := r.getKafkaBootstrapServers(newInstance("tls"), context.Background(), logr.Logger{})
		if err == nil {
			t.Fatal("expected an error for a missing listener")
		}
		for _, want := range []string{`"tls"`, "kafka-cluster", "test-sr", "plain"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected the error to contain %q, got: %s", want, err.Error())
			}
		}
	})

	t.Run("no listeners at all is reported explicitly", func(t *testing.T) {
		kafkaCR := newTestKafkaCR("kafka-cluster", "default")
		kafkaCR.Status.Listeners = nil
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(newInstance("tls"), kafkaCR).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, _, err := r.getKafkaBootstrapServers(newInstance("tls"), context.Background(), logr.Logger{})
		if err == nil {
			t.Fatal("expected an error when the Kafka CR has no listeners")
		}
		if !strings.Contains(err.Error(), "no status.listeners") {
			t.Errorf("expected the error to mention the missing status.listeners, got: %s", err.Error())
		}
	})

	t.Run("nil status is reported as no listeners instead of panicking", func(t *testing.T) {
		// A Kafka CR that Strimzi has never reconciled carries a nil status
		// rather than an empty one; the lookup must not dereference it.
		kafkaCR := newTestKafkaCR("kafka-cluster", "default")
		kafkaCR.Status = nil
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(newInstance("tls"), kafkaCR).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, _, err := r.getKafkaBootstrapServers(newInstance("tls"), context.Background(), logr.Logger{})
		if err == nil {
			t.Fatal("expected an error when the Kafka CR status is nil")
		}
		if !strings.Contains(err.Error(), "no status.listeners") {
			t.Errorf("expected the error to mention the missing status.listeners, got: %s", err.Error())
		}
	})
}

// TestReconcileSkipsInvalidClientAuthCombination covers when
// spec.clientauth is enabled without spec.securehttp, reconciliation is
// skipped and a previously created Deployment keeps serving unreconciled.
// The skip must be announced with a ReconciliationSkipped Warning event so
// the stale-deployment situation is visible, not just the validation error.
func TestReconcileSkipsInvalidClientAuthCombination(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	recorder := eventsfake.NewFakeRecorder(16)
	events := recorder.Events

	inst := newTestInstance()
	inst.Spec.ClientAuth = true
	inst.Spec.SecureHTTP = false
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}

	client := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme, Recorder: recorder}

	result, _ := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for the skipped reconciliation, got %v", result.RequeueAfter)
	}

	drainEvents := func() []string {
		var got []string
		for {
			select {
			case e := <-events:
				got = append(got, e)
			default:
				return got
			}
		}
	}
	got := drainEvents()
	var hasValidation, hasSkip bool
	for _, e := range got {
		if strings.Contains(e, "ClientAuthRequiresSecureHTTP") {
			hasValidation = true
		}
		if strings.Contains(e, "ReconciliationSkipped") {
			hasSkip = true
		}
	}
	if !hasValidation {
		t.Errorf("expected a ClientAuthRequiresSecureHTTP event, got %v", got)
	}
	if !hasSkip {
		t.Errorf("expected a ReconciliationSkipped event announcing the skipped reconciliation, got %v", got)
	}

	// The CR status must still report the invalid spec.
	updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, updated); err != nil {
		t.Fatalf("failed to get the updated CR: %v", err)
	}
	if updated.Status.Status != "InvalidSpec" {
		t.Errorf("expected status.status InvalidSpec, got %q", updated.Status.Status)
	}
}

func TestPortFromBootstrapServer(t *testing.T) {
	t.Run("valid host port", func(t *testing.T) {
		port, err := portFromBootstrapServer("kafka-bootstrap.kafka.svc:9093")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if port != 9093 {
			t.Errorf("expected 9093, got %d", port)
		}
	})

	t.Run("missing port returns error", func(t *testing.T) {
		if _, err := portFromBootstrapServer("kafka-bootstrap.kafka.svc"); err == nil {
			t.Error("expected error for missing port")
		}
	})

	t.Run("non-numeric port returns error", func(t *testing.T) {
		if _, err := portFromBootstrapServer("kafka-bootstrap.kafka.svc:notaport"); err == nil {
			t.Error("expected error for non-numeric port")
		}
	})
}

func TestRemoveManagedFinalizers(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	// the operator no longer adds a finalizer (owner references already
	// garbage-collect the managed resources), but it must strip the no-op
	// finalizers left by older releases so upgraded CRs can be deleted.
	t.Run("legacy finalizer is removed without adding the current one", func(t *testing.T) {
		inst := newTestInstance()
		inst.Finalizers = []string{legacyFinalizer}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		if err := reconciler.removeManagedFinalizers(context.Background(), inst, logr.Logger{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: "test-sr", Namespace: "default"}, got); err != nil {
			t.Fatalf("unexpected get error: %v", err)
		}
		if len(got.Finalizers) != 0 {
			t.Errorf("expected no finalizers after cleanup, got %v", got.Finalizers)
		}
	})

	t.Run("current no-op finalizer is removed", func(t *testing.T) {
		inst := newTestInstance()
		inst.Finalizers = []string{finalizer}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		if err := reconciler.removeManagedFinalizers(context.Background(), inst, logr.Logger{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		got := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: "test-sr", Namespace: "default"}, got); err != nil {
			t.Fatalf("unexpected get error: %v", err)
		}
		if len(got.Finalizers) != 0 {
			t.Errorf("expected the no-op finalizer to be removed, got %v", got.Finalizers)
		}
	})

	t.Run("no managed finalizer issues no update", func(t *testing.T) {
		inst := newTestInstance()
		updates := 0
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry); ok {
					updates++
				}
				return c.Update(ctx, obj, opts...)
			},
		}).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: fakeClient, Scheme: scheme}

		if err := reconciler.removeManagedFinalizers(context.Background(), inst, logr.Logger{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if updates != 0 {
			t.Errorf("expected no Update calls for a CR without managed finalizers, got %d", updates)
		}
	})
}

func TestClientAuthValidationError(t *testing.T) {
	t.Run("valid when ClientAuth is false", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.ClientAuth = false
		if msg := clientAuthValidationError(inst); msg != "" {
			t.Errorf("expected no validation error, got %q", msg)
		}
	})

	t.Run("valid when ClientAuth is true with SecureHTTP", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true
		if msg := clientAuthValidationError(inst); msg != "" {
			t.Errorf("expected no validation error, got %q", msg)
		}
	})

	t.Run("invalid when ClientAuth is true without SecureHTTP", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.ClientAuth = true
		if msg := clientAuthValidationError(inst); msg == "" {
			t.Error("expected validation error, got empty message")
		}
	})
}

func TestClientAuthNeedsTruststoreSecret(t *testing.T) {
	t.Run("requires truststore for PLAINTEXT with ClientAuth and SecureHTTP", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true
		if !clientAuthNeedsTruststoreSecret(inst, kafkaAuth{Mode: authPlaintext}) {
			t.Error("expected truststore secret to be required")
		}
	})

	t.Run("no additional truststore for SSL", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true
		if clientAuthNeedsTruststoreSecret(inst, kafkaAuth{Mode: authMTLS, NeedsTruststore: true}) {
			t.Error("expected no additional truststore secret for SSL")
		}
	})

	t.Run("no truststore when ClientAuth is disabled", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = false
		if clientAuthNeedsTruststoreSecret(inst, kafkaAuth{Mode: authPlaintext}) {
			t.Error("expected no truststore secret when ClientAuth is disabled")
		}
	})
}

func TestBuildPodEnvClientAuth(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}

	t.Run("client auth env is emitted when SecureHTTP is true", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION", "REQUIRED")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_LOCATION", "/var/schemaregistry/truststore.jks")
		truststorePassword, ok := envByName(env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_PASSWORD")
		if !ok {
			t.Fatal("expected SCHEMA_REGISTRY_SSL_TRUSTSTORE_PASSWORD to be present")
		}
		requireSecretRef(t, truststorePassword, inst.Name+jksSecretSuffix, "truststore_password")
	})

	t.Run("client auth env is absent when ClientAuth is false", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = false

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTH")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_LOCATION")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_TRUSTSTORE_PASSWORD")
	})
}

// TestBuildPodEnvNonDeprecatedProperties verifies that the operator emits the
// modern Confluent property spellings: ssl.client.authentication=REQUIRED for
// REST API mutual TLS and inter.instance.protocol=https for secure listeners,
// and never the deprecated ssl.client.auth /
// schema.registry.inter.instance.protocol names.
func TestBuildPodEnvNonDeprecatedProperties(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}

	t.Run("secure listener emits inter.instance.protocol=https", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL", "https")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL")
	})

	t.Run("insecure listener emits no inter-instance property", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SCHEMA_REGISTRY_INTER_INSTANCE_PROTOCOL")
	})

	t.Run("client auth emits ssl.client.authentication=REQUIRED", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION", "REQUIRED")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_CLIENT_AUTH")
	})
}

// TestBuildPodEnvKeystoreType verifies the REST API TLS keystore env vars for
// both keystore types: JKS (the default, including unset) keeps the current
// behavior (tls-keystore.jks, no ssl.keystore.type property), while PKCS12
// points at tls-keystore.p12 and emits SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE.
func TestBuildPodEnvKeystoreType(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}

	t.Run("JKS default keeps the current keystore location and no type property", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.KeystoreType = ""

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION", "/var/rest-api-tls/tls-keystore.jks")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
	})

	t.Run("explicit JKS behaves like the default", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.KeystoreType = "JKS"

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION", "/var/rest-api-tls/tls-keystore.jks")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
	})

	t.Run("PKCS12 emits the p12 location and keystore type", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.KeystoreType = "PKCS12"

		env, _ := buildPodEnv(inst, "kafka:9092", inst.Spec.TLSSecretName, auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION", "/var/rest-api-tls/tls-keystore.p12")
		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE", "PKCS12")
		keystorePassword, ok := envByName(env, "SCHEMA_REGISTRY_SSL_KEYSTORE_PASSWORD")
		if !ok {
			t.Fatal("expected SCHEMA_REGISTRY_SSL_KEYSTORE_PASSWORD to be present")
		}
		requireSecretRef(t, keystorePassword, inst.Spec.TLSSecretName, "keystore_password")
	})

	t.Run("PKCS12 does not affect the operator-managed TLS secret", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.TLSSecretName = ""
		inst.Spec.KeystoreType = "PKCS12"

		env, _ := buildPodEnv(inst, "kafka:9092", inst.Name+tlsSecretSuffix, auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION", "/var/rest-api-tls/tls-keystore.jks")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
	})

	t.Run("PKCS12 does not affect a PEM-derived JKS secret", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.TLSSecretName = "user-pem-tls"
		inst.Spec.KeystoreType = "PKCS12"

		env, _ := buildPodEnv(inst, "kafka:9092", derivedJKSSecretName(inst), auth)

		requireEnvValue(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION", "/var/rest-api-tls/tls-keystore.jks")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
	})

	t.Run("keystore type is not emitted without securehttp", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = false
		inst.Spec.KeystoreType = "PKCS12"

		env, _ := buildPodEnv(inst, "kafka:9092", "", auth)

		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_LOCATION")
		requireEnvAbsent(t, env, "SCHEMA_REGISTRY_SSL_KEYSTORE_TYPE")
	})
}

func TestBuildPodVolumesClientAuth(t *testing.T) {
	t.Run("client auth mounts JKS volume even for PLAINTEXT", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.ClientAuth = true
		auth := kafkaAuth{Mode: authPlaintext}

		volumes, mounts := buildPodVolumes(inst, "tls-secret", auth)
		v, ok := volumeByName(volumes, "tls")
		if !ok {
			t.Fatal("expected tls volume for client auth")
		}
		if v.Secret == nil || v.Secret.SecretName != inst.Name+jksSecretSuffix {
			t.Errorf("expected tls volume to reference %q", inst.Name+jksSecretSuffix)
		}
		if len(mounts) == 0 || mounts[0].MountPath != "/var/schemaregistry" {
			t.Errorf("expected /var/schemaregistry volume mount")
		}
	})
}

// TestMapStrimziResourceToRequests covers the KafkaUser watch mapping: a
// KafkaUser carries the strimzi.io/cluster label (Strimzi requires it on
// KafkaUser CRs) and the mapper enqueues only the StrimziSchemaRegistry CR of
// the same name in the same namespace. The Kafka CR watch does not use this
// mapper because Strimzi never labels the Kafka CR itself — see
// TestMapKafkaToRequests.
func TestMapStrimziResourceToRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	srA := newTestInstance()
	srA.Name = "sr-a"
	srA.Labels = map[string]string{"strimzi.io/cluster": "kafka-cluster"}
	srB := newTestInstance()
	srB.Name = "sr-b"
	srB.Labels = map[string]string{"strimzi.io/cluster": "other-cluster"}
	srC := newTestInstance()
	srC.Name = "sr-c"
	srC.Namespace = "other-ns"
	srC.Labels = map[string]string{"strimzi.io/cluster": "kafka-cluster"}

	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(srA, srB, srC).Build()
	reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
	ctx := context.Background()

	t.Run("KafkaUser event requires name match", func(t *testing.T) {
		matching := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "sr-a",
				Namespace: "default",
				Labels:    map[string]string{"strimzi.io/cluster": "kafka-cluster"},
			},
		}
		requests := reconciler.mapStrimziResourceToRequests(ctx, matching, true)
		if len(requests) != 1 || requests[0].Name != "sr-a" || requests[0].Namespace != "default" {
			t.Fatalf("expected 1 request for sr-a in default, got %v", requests)
		}

		nonMatching := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "unrelated-user",
				Namespace: "default",
				Labels:    map[string]string{"strimzi.io/cluster": "kafka-cluster"},
			},
		}
		if requests := reconciler.mapStrimziResourceToRequests(ctx, nonMatching, true); len(requests) != 0 {
			t.Errorf("expected no requests for an unrelated KafkaUser, got %v", requests)
		}
	})

	t.Run("KafkaUser in another namespace is not matched", func(t *testing.T) {
		namespaceScoped := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "sr-c",
				Namespace: "other-ns",
				Labels:    map[string]string{"strimzi.io/cluster": "kafka-cluster"},
			},
		}
		requests := reconciler.mapStrimziResourceToRequests(ctx, namespaceScoped, true)
		if len(requests) != 1 || requests[0].Name != "sr-c" || requests[0].Namespace != "other-ns" {
			t.Fatalf("expected 1 request for sr-c in other-ns, got %v", requests)
		}
	})

	t.Run("KafkaUser without the cluster label enqueues nothing", func(t *testing.T) {
		unlabeled := &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{Name: "sr-a", Namespace: "default"},
		}
		if requests := reconciler.mapStrimziResourceToRequests(ctx, unlabeled, true); len(requests) != 0 {
			t.Errorf("expected no requests without the cluster label, got %v", requests)
		}
	})
}

// TestHandleTLSCertExpiry covers the TLS certificate expiry-based renewal and
// the periodic recheck scheduling:
//   - with the default threshold a freshly generated one-year certificate is
//     not renewed but a standing requeue interval is returned, so the expiry
//     keeps being checked even when no watch event ever fires;
//   - a certificate inside the renewal window (threshold forced larger than
//     its validity, or an actually expired certificate) is renewed in place
//     and the deployment is rolled via the tlsVersion pod-template
//     annotation;
//   - a custom user-managed TLS secret is never touched and never forces a
//     requeue.
func TestHandleTLSCertExpiry(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	cp := certprocessor.NewCertProcessor(logr.Logger{})
	keystore, password, err := cp.GenerateTLSforHTTP(context.Background(), ca.CACertPEM, ca.CAKeyPEM, "test1234", "test-sr", "default")
	if err != nil {
		t.Fatalf("failed to generate TLS keystore: %v", err)
	}

	cluster := "test-cluster"
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Labels = map[string]string{"strimzi.io/cluster": cluster}

	// The -tls secret records the signing CA cert secret's resourceVersion
	// The fixtures pin both sides to "1000" so the expiry-based
	// subtests below exercise the expiry path, not a CA change.
	caCertSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: cluster + clusterCASuffix, Namespace: inst.Namespace, ResourceVersion: "1000"},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	caKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: cluster + clusterCAKeySuffix, Namespace: inst.Namespace, ResourceVersion: "1001"},
		Data:       map[string][]byte{"ca.key": []byte(ca.CAKeyPEM)},
	}
	tlsSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + tlsSecretSuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "2000",
			Annotations:     map[string]string{CAVersionKey: "1000"},
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"tls-keystore.jks":  keystore,
			"keystore_password": []byte(password),
			"key_password":      []byte(password),
		},
	}
	jksSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name + jksSecretSuffix, Namespace: inst.Namespace},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"truststore.jks": []byte("stub")},
	}
	// The deployment records the -tls secret's resourceVersion in the
	// tlsVersion pod-template annotation, mirroring an operator-created
	// deployment: the annotation-driven rollout check is then a no-op until
	// the secret is renewed (a new ResourceVersion).
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{tlsVersionKey: "2000"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
			},
		},
	}

	t.Run("no renewal while the certificate is valid, standing recheck scheduled", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, tlsSecret.DeepCopy(), jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no immediate requeue for a valid certificate, got %v", result.RequeueAfter)
		}
		// a valid certificate must still schedule the periodic recheck
		// so the renewal fires on time without any watch event.
		if recheck != tlsCertRecheckInterval {
			t.Errorf("expected the standing recheck interval %v, got %v", tlsCertRecheckInterval, recheck)
		}
	})

	t.Run("renewal window sooner than the standing interval shortens the recheck", func(t *testing.T) {
		// A certificate expiring in 40 days enters the default 30-day
		// renewal window in about 10 days, which is sooner than the
		// (temporarily enlarged) standing interval; the returned recheck
		// must be the shorter value so renewal is observed before the
		// window opens.
		originalInterval := tlsCertRecheckInterval
		tlsCertRecheckInterval = 100 * 24 * time.Hour
		defer func() { tlsCertRecheckInterval = originalInterval }()

		cp := certprocessor.NewCertProcessor(logr.Logger{})
		ca, err := testutil.GenerateTestCA()
		if err != nil {
			t.Fatalf("failed to generate CA: %v", err)
		}
		uc, err := testutil.GenerateTestUserCertWithValidity(ca, "shortpw123", time.Now().AddDate(0, -1, 0), time.Now().AddDate(0, 0, 40))
		if err != nil {
			t.Fatalf("failed to generate user cert: %v", err)
		}
		keystore, password, err := cp.ConvertPEMToJKS(context.Background(), uc.UserCertPEM, uc.UserKeyPEM, "", "shortpw123")
		if err != nil {
			t.Fatalf("failed to build keystore: %v", err)
		}
		freshTLSSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + tlsSecretSuffix,
				Namespace:       inst.Namespace,
				ResourceVersion: "2000",
				Annotations:     map[string]string{CAVersionKey: "1000"},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"tls-keystore.jks":  keystore,
				"keystore_password": []byte(password),
				"key_password":      []byte(password),
			},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, freshTLSSecret, jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no immediate requeue (certificate outside the renewal window), got %v", result.RequeueAfter)
		}
		if recheck >= tlsCertRecheckInterval {
			t.Errorf("expected a recheck shortened below the standing interval %v, got %v", tlsCertRecheckInterval, recheck)
		}
		// 40 days lifetime minus the 30-day renewal threshold is about 10 days.
		if recheck < 9*24*time.Hour || recheck > 10*24*time.Hour+time.Minute {
			t.Errorf("expected a recheck of about 10 days, got %v", recheck)
		}
	})

	t.Run("renews and rolls when the certificate is close to expiry", func(t *testing.T) {
		originalThreshold := tlsCertRenewalThreshold
		tlsCertRenewalThreshold = 400 * 24 * time.Hour
		defer func() { tlsCertRenewalThreshold = originalThreshold }()

		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, tlsSecret.DeepCopy(), jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after renewal")
		}
		// The immediate requeue re-runs the check; no standing interval is
		// needed on top of it.
		if recheck != 0 {
			t.Errorf("expected no standing recheck alongside the immediate requeue, got %v", recheck)
		}

		renewed := &corev1.Secret{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, renewed); err != nil {
			t.Fatalf("failed to get renewed TLS secret: %v", err)
		}
		if string(renewed.Data["keystore_password"]) == password {
			t.Error("expected the renewed secret to have fresh keystore material")
		}

		dep := &apps.Deployment{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment after renewal: %v", err)
		}
		if dep.Spec.Template.Annotations[tlsVersionKey] == "" {
			t.Error("expected the tlsVersion pod-template annotation to trigger a rollout")
		}
	})

	t.Run("certificate expiring exactly at the renewal threshold is renewed", func(t *testing.T) {
		//  boundary: the renewal condition is time.Until(notAfter) <=
		// tlsCertRenewalThreshold, so a certificate whose remaining lifetime
		// EQUALS the threshold must be renewed, not skipped. A strict <
		// comparison would leave such a certificate un-renewed until the
		// next recheck observes it inside the window.
		originalThreshold := tlsCertRenewalThreshold
		tlsCertRenewalThreshold = 30 * 24 * time.Hour
		defer func() { tlsCertRenewalThreshold = originalThreshold }()

		cp := certprocessor.NewCertProcessor(logr.Logger{})
		uc, err := testutil.GenerateTestUserCertWithValidity(ca, "boundarypw123",
			time.Now().Add(-time.Hour), time.Now().Add(tlsCertRenewalThreshold))
		if err != nil {
			t.Fatalf("failed to generate the boundary certificate: %v", err)
		}
		keystore, keystorePassword, err := cp.ConvertPEMToJKS(context.Background(), uc.UserCertPEM, uc.UserKeyPEM, "", "boundarypw123")
		if err != nil {
			t.Fatalf("failed to build the boundary keystore: %v", err)
		}
		boundaryTLSSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + tlsSecretSuffix,
				Namespace:       inst.Namespace,
				ResourceVersion: "2000",
				Annotations:     map[string]string{CAVersionKey: "1000"},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"tls-keystore.jks":  keystore,
				"keystore_password": []byte(keystorePassword),
				"key_password":      []byte(keystorePassword),
			},
		}

		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, boundaryTLSSecret, jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, _, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Fatal("expected a requeue after the boundary renewal")
		}

		renewed := &corev1.Secret{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, renewed); err != nil {
			t.Fatalf("failed to get the renewed TLS secret: %v", err)
		}
		if string(renewed.Data["keystore_password"]) == "boundarypw123" {
			t.Error("expected the boundary certificate to be renewed (fresh keystore material)")
		}
	})

	t.Run("renews without a -jks secret (PLAINTEXT + securehttp)", func(t *testing.T) {
		originalThreshold := tlsCertRenewalThreshold
		tlsCertRenewalThreshold = 400 * 24 * time.Hour
		defer func() { tlsCertRenewalThreshold = originalThreshold }()

		// PLAINTEXT without clientauth never produces a -jks secret. The
		// renewal must still succeed and roll the deployment instead of
		// error-looping once the certificate enters the renewal window.
		plaintextInst := inst.DeepCopy()
		plaintextInst.Spec.SecurityProtocol = "PLAINTEXT"
		plaintextInst.Spec.Listener = "plaintext"

		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(plaintextInst, caCertSecret, caKeySecret, tlsSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, _, err := reconciler.handleTLSCertExpiry(context.Background(), plaintextInst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after renewal")
		}

		dep := &apps.Deployment{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment after renewal: %v", err)
		}
		if dep.Spec.Template.Annotations[tlsVersionKey] == "" {
			t.Error("expected the tlsVersion pod-template annotation to trigger a rollout")
		}
		if got := dep.Spec.Template.Annotations[keyPrefix+"/jksVersion"]; got != "" {
			t.Errorf("expected no jksVersion annotation when no -jks secret exists, got %q", got)
		}
	})

	t.Run("custom TLSSecretName is never touched", func(t *testing.T) {
		inst := newTestInstance()
		inst.Spec.SecureHTTP = true
		inst.Spec.TLSSecretName = "user-managed"
		inst.Labels = map[string]string{"strimzi.io/cluster": cluster}

		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no requeue for a custom TLS secret, got %v", result.RequeueAfter)
		}
		// a user-managed TLS secret is never expiry-checked by the
		// operator, so no periodic requeue may be forced.
		if recheck != 0 {
			t.Errorf("expected no periodic recheck for a custom TLS secret, got %v", recheck)
		}
	})

	t.Run("malformed managed keystore is regenerated in place and rolled", func(t *testing.T) {
		// a -tls secret whose tls-keystore.jks does not decode must be
		// regenerated in place (not logged and skipped until the next source
		// rotation), and the Deployment rolled exactly so the JVM reloads it.
		malformed := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + tlsSecretSuffix,
				Namespace:       inst.Namespace,
				ResourceVersion: "2000",
				Annotations:     map[string]string{CAVersionKey: "1000"},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				// Structurally valid data that is not a JKS keystore.
				"tls-keystore.jks":  []byte(caCertSecret.Data["ca.crt"]),
				"keystore_password": []byte("test1234"),
			},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, malformed, jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("expected the malformed keystore to be regenerated without an error, got %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after regenerating and rolling the certificate")
		}
		if recheck != 0 {
			t.Errorf("expected no standing recheck alongside the immediate requeue, got %v", recheck)
		}
		regenerated := &corev1.Secret{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, regenerated); err != nil {
			t.Fatalf("failed to get the TLS secret: %v", err)
		}
		if regenerated.ResourceVersion == "2000" {
			t.Error("expected the malformed managed secret to be replaced in place")
		}
		if err := validateManagedTLSSecret(regenerated); err != nil {
			t.Errorf("expected regenerated TLS material to validate, got %v", err)
		}
		if regenerated.Annotations[managedSecretDigestKey] == "" {
			t.Error("expected the regenerated managed secret to carry a content digest")
		}
		dep := &apps.Deployment{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get the deployment: %v", err)
		}
		if got := dep.Spec.Template.Annotations[tlsVersionKey]; got != regenerated.ResourceVersion {
			t.Errorf("expected the tlsVersion annotation %q to roll the deployment, got %q", regenerated.ResourceVersion, got)
		}
	})

	t.Run("already-expired certificate is renewed with the default threshold", func(t *testing.T) {
		//  failure path: with the default 30-day threshold, a certificate
		// whose NotAfter is already in the past must enter the renewal
		// branch immediately (time.Until(notAfter) <= threshold), instead
		// of being skipped until some watch event fires.
		cp := certprocessor.NewCertProcessor(logr.Logger{})
		ca, err := testutil.GenerateTestCA()
		if err != nil {
			t.Fatalf("failed to generate CA: %v", err)
		}
		uc, err := testutil.GenerateTestUserCertWithValidity(ca, "expired123", time.Now().AddDate(0, -2, 0), time.Now().AddDate(0, 0, -1))
		if err != nil {
			t.Fatalf("failed to generate expired user cert: %v", err)
		}
		keystore, password, err := cp.ConvertPEMToJKS(context.Background(), uc.UserCertPEM, uc.UserKeyPEM, "", "expired123")
		if err != nil {
			t.Fatalf("failed to build keystore from expired cert: %v", err)
		}
		expiredTLSSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + tlsSecretSuffix,
				Namespace:       inst.Namespace,
				Annotations:     map[string]string{CAVersionKey: "1000"},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"tls-keystore.jks":  keystore,
				"keystore_password": []byte(password),
				"key_password":      []byte(password),
			},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, caCertSecret, caKeySecret, expiredTLSSecret, jksSecret.DeepCopy(), deployment.DeepCopy()).Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		result, recheck, err := reconciler.handleTLSCertExpiry(context.Background(), inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after renewing the expired certificate")
		}
		if recheck != 0 {
			t.Errorf("expected no standing recheck alongside the immediate requeue, got %v", recheck)
		}

		renewed := &corev1.Secret{}
		if err := client.Get(context.Background(), types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, renewed); err != nil {
			t.Fatalf("failed to get renewed TLS secret: %v", err)
		}
		if string(renewed.Data["keystore_password"]) == password {
			t.Error("expected the renewed secret to replace the expired keystore material")
		}
		newNotAfter, err := cp.KeystoreCertExpiry(context.Background(), renewed.Data["tls-keystore.jks"], string(renewed.Data["keystore_password"]))
		if err != nil {
			t.Fatalf("failed to read the renewed keystore expiry: %v", err)
		}
		if !newNotAfter.After(time.Now()) {
			t.Errorf("expected the renewed certificate to be valid, NotAfter=%v", newNotAfter)
		}
	})
}

// TestCertRecheckInterval is a table-driven test for the periodic recheck
// scheduling helper: the standing interval applies while the renewal
// window is further away than the interval; the recheck shortens to the time
// until the window opens when that is sooner; expired or in-window
// certificates fall through to the renewal path so the helper is not used
// there, but it must still never return a non-positive interval.
func TestCertRecheckInterval(t *testing.T) {
	originalThreshold := tlsCertRenewalThreshold
	originalInterval := tlsCertRecheckInterval
	tlsCertRenewalThreshold = 30 * 24 * time.Hour
	// A long standing interval lets the shortening branch be exercised: the
	// recheck is clamped to the time until the renewal window opens when
	// that is sooner than the interval.
	tlsCertRecheckInterval = 100 * 24 * time.Hour
	defer func() {
		tlsCertRenewalThreshold = originalThreshold
		tlsCertRecheckInterval = originalInterval
	}()

	tests := []struct {
		name      string
		notAfter  time.Time
		wantExact bool // interval equals the standing value exactly
		tolerance time.Duration
		min       time.Duration
		max       time.Duration
	}{
		{
			name:      "far-from-expiry certificate uses the standing interval",
			notAfter:  time.Now().AddDate(0, 6, 0),
			wantExact: true,
		},
		{
			name:     "certificate entering the window in about 10 days shortens the recheck",
			notAfter: time.Now().AddDate(0, 0, 40),
			min:      9 * 24 * time.Hour,
			max:      10*24*time.Hour + time.Minute,
		},
		{
			name:      "already-expired certificate still yields a positive interval",
			notAfter:  time.Now().AddDate(0, 0, -5),
			wantExact: true,
		},
		{
			name:      "inside the renewal window yields the standing interval",
			notAfter:  time.Now().AddDate(0, 0, 10),
			wantExact: true,
		},
		{
			//  boundary: untilWindow == the standing interval exactly.
			// The shortening branch requires untilWindow < interval, so the
			// standing interval must be returned unchanged (no off-by-one
			// shortening to a value one tick below the standing interval).
			// The notAfter is computed from the test's own clock, so a few
			// microseconds elapse before certRecheckInterval reads the clock
			// again; the tolerance covers that skew while still failing for
			// any real off-by-one (which would be a full tick or more).
			name:      "window opening exactly at the standing interval keeps it",
			notAfter:  time.Now().Add(tlsCertRenewalThreshold + tlsCertRecheckInterval),
			wantExact: true,
			tolerance: time.Minute,
		},
		{
			// One tick past the boundary: the shortening branch applies and
			// the interval is clamped to (just under) the standing value.
			name:      "window opening one tick sooner shortens the recheck",
			notAfter:  time.Now().Add(tlsCertRenewalThreshold + tlsCertRecheckInterval - time.Minute),
			tolerance: time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := certRecheckInterval(tt.notAfter)
			if got <= 0 {
				t.Fatalf("recheck interval must be positive, got %v", got)
			}
			if tt.wantExact {
				if diff := got - tlsCertRecheckInterval; diff > tt.tolerance || diff < -tt.tolerance {
					t.Errorf("expected the standing interval %v (±%v), got %v", tlsCertRecheckInterval, tt.tolerance, got)
				}
				return
			}
			if got >= tlsCertRecheckInterval-tt.tolerance {
				t.Errorf("expected the recheck to be shortened below the standing interval %v (±%v), got %v", tlsCertRecheckInterval, tt.tolerance, got)
			}
		})
	}
}

// TestCreateMTLSSecretFieldValidation verifies the explicit presence checks
// for the KafkaUser secret fields consumed by the mTLS keystore pipeline:
// each missing key produces a clear error naming it, a pre-built user.p12
// makes the PEM fields unnecessary (they are only dereferenced on the PEM
// path), and a complete secret proceeds to build the JKS secret.
func TestCreateMTLSSecretFieldValidation(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	uc, err := testutil.GenerateTestUserCert(ca, "test1234")
	if err != nil {
		t.Fatalf("failed to generate user cert: %v", err)
	}

	clusterCASecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster-cluster-ca-cert", Namespace: "default"},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}

	fullPEMData := map[string][]byte{
		"ca.crt":        []byte(ca.CACertPEM),
		"user.crt":      []byte(uc.UserCertPEM),
		"user.key":      []byte(uc.UserKeyPEM),
		"user.password": []byte("test1234"),
	}

	tests := []struct {
		name       string
		userData   map[string][]byte
		wantErrKey string // empty means no validation error is expected
	}{
		{name: "missing ca.crt", userData: dropKey(fullPEMData, "ca.crt"), wantErrKey: "ca.crt"},
		{name: "missing user.crt", userData: dropKey(fullPEMData, "user.crt"), wantErrKey: "user.crt"},
		{name: "missing user.key", userData: dropKey(fullPEMData, "user.key"), wantErrKey: "user.key"},
		// user.password only belongs to the legacy PKCS12 path; a PEM-only
		// secret (no user.p12, no user.password) is Strimzi 1.4.0's default
		// posture and must still yield a valid keystore.
		{name: "PEM-only secret without user.p12 or user.password proceeds", userData: map[string][]byte{
			"ca.crt":   []byte(ca.CACertPEM),
			"user.crt": []byte(uc.UserCertPEM),
			"user.key": []byte(uc.UserKeyPEM),
		}, wantErrKey: ""},
		{name: "missing user.password without user.p12 proceeds on the PEM path", userData: dropKey(fullPEMData, "user.password"), wantErrKey: ""},
		{name: "all PEM fields present proceeds", userData: fullPEMData, wantErrKey: ""},
		{name: "user.p12 present without PEM fields proceeds", userData: map[string][]byte{
			"user.p12":      uc.PKCS12Data,
			"user.password": []byte("test1234"),
		}, wantErrKey: ""},
		{name: "user.p12 present without user.password is rejected", userData: map[string][]byte{
			"user.p12": uc.PKCS12Data,
		}, wantErrKey: "user.password"},
		// An empty user.password cannot unlock a pre-built user.p12 (the
		// PKCS12 decode uses it as the source store password), so it must be
		// rejected with a clear validation error instead of a broken keystore
		// generation downstream. On the PEM path an empty password is fine:
		// the keystore is sealed with the generated password itself.
		{name: "empty user.password with user.p12 is rejected", userData: map[string][]byte{
			"user.p12":      uc.PKCS12Data,
			"user.password": {},
		}, wantErrKey: "user.password"},
		{name: "empty user.password without user.p12 proceeds on the PEM path", userData: map[string][]byte{
			"ca.crt":        []byte(ca.CACertPEM),
			"user.crt":      []byte(uc.UserCertPEM),
			"user.key":      []byte(uc.UserKeyPEM),
			"user.password": {},
		}, wantErrKey: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "test-sr", Namespace: "default"},
				Data:       tt.userData,
			}
			r := &StrimziSchemaRegistryReconciler{
				Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(clusterCASecret, userSecret).Build(),
				Scheme: scheme,
			}
			inst := newTestInstance()

			secret, created, err := r.createMTLSSecret(inst, context.Background(), logr.Logger{}, "test-cluster", clusterCASecret, userSecret)
			if tt.wantErrKey != "" {
				if err == nil {
					t.Fatalf("expected an error naming %q, got nil", tt.wantErrKey)
				}
				if !strings.Contains(err.Error(), tt.wantErrKey) {
					t.Errorf("expected the error to name the missing key %q, got: %v", tt.wantErrKey, err)
				}
				if secret != nil || created {
					t.Errorf("expected nil secret and created=false on validation failure, got secret!=nil=%v created=%v", secret != nil, created)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if secret == nil {
				t.Fatal("expected a JKS secret to be produced")
			}
			if !created {
				t.Error("expected created=true for a freshly built JKS secret")
			}
			for _, key := range []string{"truststore.jks", "keystore.jks", "truststore_password", "keystore_password"} {
				if len(secret.Data[key]) == 0 {
					t.Errorf("expected non-empty %q in the produced secret", key)
				}
			}
			if _, err := certprocessor.NewCertProcessor(logr.Logger{}).KeystoreCertExpiry(
				context.Background(), secret.Data["keystore.jks"], string(secret.Data["keystore_password"]),
			); err != nil {
				t.Errorf("expected a decodable JKS keystore, got: %v", err)
			}
		})
	}
}

// dropKey returns a copy of the map without the given key.
func dropKey(m map[string][]byte, key string) map[string][]byte {
	out := make(map[string][]byte, len(m))
	for k, v := range m {
		if k != key {
			out[k] = v
		}
	}
	return out
}

// TestGCOrphanedSecrets covers the conservative orphaned-secret garbage
// collection: secrets controlled by a deleted StrimziSchemaRegistry and stale
// derived <name>-<old>-jks secrets of a live CR are deleted, while a live
// CR's own outputs, another live CR's secrets, user TLS secrets and Strimzi
// CA/user secrets are never touched.
func TestGCOrphanedSecrets(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	// controlledSecret returns a secret carrying a controller owner
	// reference to the named StrimziSchemaRegistry, as the operator's own
	// output secrets do (including the app label the GC List selects on).
	inst := newTestInstance()
	inst.Name = "test-sr"
	inst.Spec.TLSSecretName = "new-tls"
	otherCR := newTestInstance()
	otherCR.Name = "other-sr"

	controlledSecret := func(name, ownerName string) *corev1.Secret {
		uid := types.UID("uid-" + ownerName)
		switch ownerName {
		case inst.Name:
			uid = inst.UID
		case otherCR.Name:
			uid = otherCR.UID
		}
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: "default",
				Labels:    map[string]string{operatorAppLabelKey: operatorAppLabelValue},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "strimziregistryoperator.randsw.code/v1beta1",
					Kind:       "StrimziSchemaRegistry",
					Name:       ownerName,
					UID:        uid,
					Controller: ptr.To(true),
				}},
			},
			Data: map[string][]byte{"payload": []byte("x")},
		}
	}
	uncontrolledSecret := func(name string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Data:       map[string][]byte{"payload": []byte("x")},
		}
	}
	exists := func(t *testing.T, c client.Client, name string) bool {
		t.Helper()
		err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &corev1.Secret{})
		if err == nil {
			return true
		}
		if client.IgnoreNotFound(err) == nil {
			return false
		}
		t.Fatalf("failed to get secret %q: %v", name, err)
		return false
	}

	t.Run("orphan of a deleted CR is deleted", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, controlledSecret("gone-sr-jks", "gone-sr"), controlledSecret("gone-sr-tls", "gone-sr")).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if exists(t, c, "gone-sr-jks") || exists(t, c, "gone-sr-tls") {
			t.Error("expected the secrets of the deleted CR to be garbage-collected")
		}
	})

	t.Run("stale derived jks secret of a live CR is deleted", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst,
				controlledSecret("test-sr-old-tls-jks", "test-sr"), // <old> != spec.tlssecretname
				controlledSecret("test-sr-new-tls-jks", "test-sr"), // matches spec.tlssecretname
			).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if exists(t, c, "test-sr-old-tls-jks") {
			t.Error("expected the stale derived secret to be garbage-collected")
		}
		if !exists(t, c, "test-sr-new-tls-jks") {
			t.Error("expected the derived secret matching spec.tlssecretname to be kept")
		}
	})

	t.Run("live CR's jks and tls outputs are never deleted", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst,
				controlledSecret("test-sr-jks", "test-sr"),
				controlledSecret("test-sr-tls", "test-sr"),
			).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if !exists(t, c, "test-sr-jks") || !exists(t, c, "test-sr-tls") {
			t.Error("expected the live CR's own output secrets to be kept")
		}
	})

	t.Run("another live CR's secrets are never deleted", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, otherCR, controlledSecret("other-sr-jks", "other-sr")).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if !exists(t, c, "other-sr-jks") {
			t.Error("expected the other live CR's secret to be kept")
		}
	})

	t.Run("user TLS and Strimzi CA/user secrets are never touched", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst,
				uncontrolledSecret("user-tls"),                      // user-provided REST API TLS secret
				uncontrolledSecret("kafka-cluster-cluster-ca"),      // Strimzi cluster CA key secret
				uncontrolledSecret("kafka-cluster-cluster-ca-cert"), // Strimzi cluster CA cert secret
				uncontrolledSecret("test-sr"),                       // Strimzi KafkaUser secret
			).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		for _, name := range []string{"user-tls", "kafka-cluster-cluster-ca", "kafka-cluster-cluster-ca-cert", "test-sr"} {
			if !exists(t, c, name) {
				t.Errorf("expected the uncontrolled secret %q to be kept", name)
			}
		}
	})

	t.Run("controller-owned secrets without the operator app label are not listed", func(t *testing.T) {
		// The GC List is label-scoped to the operator's app label. A
		// controller-owned secret that lacks the label (for example a
		// hand-crafted or pre-upgrade object) is outside the operator's
		// label set, so the GC must never fetch or delete it.
		unlabeled := controlledSecret("gone-sr-jks", "gone-sr")
		unlabeled.Labels = nil
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, unlabeled).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if !exists(t, c, "gone-sr-jks") {
			t.Error("expected a controller-owned secret without the operator app label to be kept; the GC List must be label-scoped")
		}
	})

	t.Run("no error loop after a GC deletion", func(t *testing.T) {
		// Deleting an orphan emits a Secret Delete event that maps back to
		// the CR named in the owner reference. For a deleted owner the
		// reconcile must return cleanly (NotFound early return — no error,
		// no loop); for a live owner the mapper resolves the CR so the extra
		// reconcile observes the secret is gone and converges.
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, controlledSecret("test-sr-old-tls-jks", "test-sr")).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		ctx := context.Background()
		r.gcOrphanedSecrets(ctx, inst, logr.Logger{})
		if exists(t, c, "test-sr-old-tls-jks") {
			t.Fatal("expected the stale derived secret to be garbage-collected")
		}

		// The Delete event of the GC'd secret maps to its live owner.
		deleted := controlledSecret("test-sr-old-tls-jks", "test-sr")
		requests := r.mapSecretToRequests(ctx, deleted)
		if len(requests) != 1 || requests[0].Name != "test-sr" || requests[0].Namespace != "default" {
			t.Fatalf("expected exactly one request for the live owner, got %v", requests)
		}

		// A GC'd secret of a deleted owner maps to the dead CR; reconciling
		// that request must return cleanly.
		dead := controlledSecret("gone-sr-jks", "gone-sr")
		deadRequests := r.mapSecretToRequests(ctx, dead)
		if len(deadRequests) != 1 || deadRequests[0].Name != "gone-sr" {
			t.Fatalf("expected exactly one request for the dead owner, got %v", deadRequests)
		}
		if _, err := r.Reconcile(ctx, deadRequests[0]); err != nil {
			t.Fatalf("expected the reconcile of the deleted owner to return cleanly, got: %v", err)
		}
	})

	t.Run("same-name owner with a different UID is an orphan of a recreated CR", func(t *testing.T) {
		// The CR was deleted and recreated with the same name but a new UID.
		// The old secret still carries the old UID, so it must be collected;
		// otherwise stale TLS material survives the recreation.
		recreated := controlledSecret("test-sr-jks", "test-sr")
		recreated.OwnerReferences[0].UID = "old-uid"
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, recreated).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if exists(t, c, "test-sr-jks") {
			t.Error("expected a same-name secret with a different owner UID to be garbage-collected")
		}
	})

	t.Run("orphans in another namespace are outside the GC scope", func(t *testing.T) {
		foreign := controlledSecret("gone-sr-jks", "gone-sr")
		foreign.Namespace = "other-namespace"
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, foreign).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
		r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})
		if !existsInNamespace(t, c, "other-namespace", "gone-sr-jks") {
			t.Error("expected an orphan in another namespace to be left untouched")
		}
	})
}

// existsInNamespace reports whether the named Secret exists in namespace.
func existsInNamespace(t *testing.T, c client.Client, namespace, name string) bool {
	t.Helper()
	err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: namespace}, &corev1.Secret{})
	if err == nil {
		return true
	}
	if client.IgnoreNotFound(err) == nil {
		return false
	}
	t.Fatalf("failed to get secret %s/%s: %v", namespace, name, err)
	return false
}

// TestGCOrphanedSecretsOwnerGetError covers the owner-lookup failure during
// garbage collection: when the owning CR cannot be read (a generic API error,
// not NotFound), the secret must be skipped — never deleted — because the
// operator cannot prove the owner is gone. Secret hygiene must also never fail
// reconciliation.
func TestGCOrphanedSecretsOwnerGetError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Name = "test-sr"
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other-sr-jks",
			Namespace: "default",
			Labels:    map[string]string{operatorAppLabelKey: operatorAppLabelValue},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "strimziregistryoperator.randsw.code/v1beta1",
				Kind:       "StrimziSchemaRegistry",
				Name:       "other-sr",
				UID:        types.UID("uid-other-sr"),
				Controller: ptr.To(true),
			}},
		},
		Data: map[string][]byte{"payload": []byte("x")},
	}
	injected := errors.New("injected owner CR get failure")

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, owned).
		WithInterceptorFuncs(failGets(&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, "other-sr", injected)).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	// Must not panic and must leave the secret in place.
	r.gcOrphanedSecrets(context.Background(), inst, logr.Logger{})

	if err := c.Get(context.Background(),
		types.NamespacedName{Name: "other-sr-jks", Namespace: "default"}, &corev1.Secret{}); err != nil {
		t.Errorf("expected the secret whose owner lookup failed to be kept, got %v", err)
	}
}

// TestIsStaleDerivedJKSSecret covers the boundaries of the derived-JKS
// staleness predicate that drives the spec.tlssecretname transition cleanup:
// only a <name>-<middle>-jks secret whose middle segment differs from the
// current spec.tlssecretname is stale. The mTLS keystore (-jks with an empty
// middle), the REST API TLS secret (-tls) and foreign names never match.
func TestIsStaleDerivedJKSSecret(t *testing.T) {
	inst := newTestInstance()
	inst.Name = "test-sr"
	inst.Spec.TLSSecretName = "user-tls"

	cases := []struct {
		name       string
		secretName string
		tlsName    string
		want       bool
	}{
		{name: "no CR-name prefix", secretName: "other-sr-old-jks", tlsName: "user-tls", want: false},
		{name: "mTLS keystore has an empty middle segment", secretName: "test-sr-jks", tlsName: "user-tls", want: false},
		{name: "double dash leaves an empty middle segment", secretName: "test-sr--jks", tlsName: "user-tls", want: false},
		{name: "REST API TLS secret is not -jks suffixed", secretName: "test-sr-tls", tlsName: "user-tls", want: false},
		{name: "derived secret matches the current tlssecretname", secretName: "test-sr-user-tls-jks", tlsName: "user-tls", want: false},
		{name: "derived secret of a previous tlssecretname is stale", secretName: "test-sr-old-tls-jks", tlsName: "user-tls", want: true},
		{name: "unrelated -jks suffix appended to the full name", secretName: "test-sr-user-tls-jks-extra", tlsName: "user-tls", want: false},
		{name: "derived secret is stale when tlssecretname is empty", secretName: "test-sr-old-tls-jks", tlsName: "", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inst.Spec.TLSSecretName = tc.tlsName
			if got := isStaleDerivedJKSSecret(inst, tc.secretName); got != tc.want {
				t.Errorf("isStaleDerivedJKSSecret(%q) with tlssecretname %q = %v, want %v",
					tc.secretName, tc.tlsName, got, tc.want)
			}
		})
	}
}

// TestImageVersionLabel covers the app.kubernetes.io/version label is
// derived from the substring after the last ':' of the image reference. A
// digest-pinned image (image@sha256:<64 hex chars>) yields a 64-character
// value that exceeds the 63-character Kubernetes label limit, so the digest
// must be truncated.
func TestImageVersionLabel(t *testing.T) {
	cases := []struct {
		name  string
		image string
		want  string
	}{
		{name: "normal tag", image: "confluentinc/cp-schema-registry:7.6.1", want: "7.6.1"},
		{name: "registry port does not become tag", image: "localhost:5000/repo:1.2.3", want: "1.2.3"},
		{name: "tag plus digest keeps valid tag", image: "confluentinc/cp-schema-registry:7.6.1@sha256:" + strings.Repeat("a", 64), want: "7.6.1"},
		{name: "leading underscore is sanitized", image: "repo:_tag"},
		{name: "trailing dash is sanitized", image: "repo:tag-"},
		{name: "trailing dot is sanitized", image: "repo:tag."},
		{name: "long tag is normalized to 63 chars", image: "repo:" + strings.Repeat("a", 80)},
		{name: "digest-pinned image is normalized", image: "confluentinc/cp-schema-registry@sha256:" + strings.Repeat("a", 64)},
		{name: "no tag defaults to latest", image: "confluentinc/cp-schema-registry", want: "latest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := imageVersionLabel(tc.image)
			if tc.want != "" && got != tc.want {
				t.Errorf("imageVersionLabel(%q) = %q, want %q", tc.image, got, tc.want)
			}
			if errs := validation.IsValidLabelValue(got); len(errs) > 0 {
				t.Errorf("imageVersionLabel(%q) = %q is not a valid Kubernetes label value: %v", tc.image, got, errs)
			}
			if len(got) > maxLabelValueLength {
				t.Errorf("label value %q exceeds the %d-char Kubernetes limit", got, maxLabelValueLength)
			}
		})
	}

	// Malformed tags that normalize are distinct via the short image digest.
	a := imageVersionLabel("repo:_tag")
	b := imageVersionLabel("repo:tag-")
	if a == b {
		t.Errorf("different malformed tags collided into the same label %q", a)
	}
	ls := labelsForStrimziSchemaRegistryOperator("test-sr", "confluentinc/cp-schema-registry@sha256:"+strings.Repeat("a", 64), "kafka")
	if errs := validation.IsValidLabelValue(ls["app.kubernetes.io/version"]); len(errs) > 0 {
		t.Errorf("version label from digest image is invalid: %v", errs)
	}
}

// TestReconcileServiceOwnership covers a pre-existing Service named after
// the CR must not be silently taken over. A Service controlled by another
// controller is a hard conflict: reconciliation fails with a ReconcileError
// and the Service is left untouched. An unowned Service is adopted (the
// controller reference is set exactly like createService does for
// operator-created Services), announced with a ServiceAdopted Warning event
// and updated; an already owned Service is updated normally with no adoption
// event.
func TestReconcileServiceOwnership(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	ctx := context.Background()
	logger := logr.Logger{}

	newInst := func() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
		inst := newTestInstance()
		inst.UID = "cr-uid"
		inst.Spec.SecurityProtocol = "PLAINTEXT"
		inst.Spec.Listener = "tls"
		inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
		inst.Spec.Template = corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
			},
		}
		return inst
	}

	// desiredService builds the Service the operator wants (without the
	// controller reference) so fixtures can start from the desired shape.
	desiredService := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *corev1.Service {
		t.Helper()
		emptyClient := fake.NewClientBuilder().WithScheme(scheme).Build()
		r0 := &StrimziSchemaRegistryReconciler{Client: emptyClient, Scheme: scheme}
		svc, err := r0.createService(inst, logger)
		if err != nil {
			t.Fatalf("failed to build the desired service: %v", err)
		}
		svc.OwnerReferences = nil
		return svc
	}

	// A Deployment in its desired shape (operator-complete, built by
	// buildDeploymentSpec) so reconciliation reaches the Service block.
	newDeployment := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) *apps.Deployment {
		t.Helper()
		bootstrap := newTestKafkaCR("kafka-cluster", inst.Namespace).Status.Listeners[0].BootstrapServers
		return newOperatorDeployment(t, scheme, inst, bootstrap, "")
	}

	reconcile := func(t *testing.T, inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, svc *corev1.Service) (client.Client, *eventsfake.FakeRecorder, reconcile.Result, error) {
		t.Helper()
		recorder := eventsfake.NewFakeRecorder(16)
		c := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), newDeployment(t, inst), svc).
			WithStatusSubresource(inst).
			Build()
		r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}
		result, err := r.Reconcile(ctx, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
		})
		return c, recorder, result, err
	}

	drainEvents := func(recorder *eventsfake.FakeRecorder) []string {
		var got []string
		for {
			select {
			case e := <-recorder.Events:
				got = append(got, e)
			default:
				return got
			}
		}
	}

	t.Run("foreign-owned Service is refused and left untouched", func(t *testing.T) {
		inst := newInst()
		svc := desiredService(t, inst)
		svc.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "example.com/v1",
			Kind:       "ForeignResource",
			Name:       "someone-else",
			UID:        "foreign-uid",
			Controller: ptr.To(true),
		}}
		// Diverge the spec too: the ownership check must fire before any
		// update would happen.
		svc.Spec.Ports[0].Port = 9999

		c, recorder, _, err := reconcile(t, inst, svc)
		if err == nil {
			t.Fatal("expected an error for a foreign-owned Service")
		}
		if !strings.Contains(err.Error(), "controlled by") {
			t.Errorf("expected the error to name the conflicting controller, got: %s", err.Error())
		}

		fetched := &corev1.Service{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, fetched); err != nil {
			t.Fatalf("failed to get the Service: %v", err)
		}
		if fetched.Spec.Ports[0].Port != 9999 {
			t.Errorf("expected the foreign-owned Service spec to be untouched, got port %d", fetched.Spec.Ports[0].Port)
		}
		if len(fetched.OwnerReferences) != 1 || fetched.OwnerReferences[0].UID != "foreign-uid" {
			t.Errorf("expected the foreign owner reference to be preserved, got %v", fetched.OwnerReferences)
		}
		for _, e := range drainEvents(recorder) {
			if strings.Contains(e, "ServiceAdopted") {
				t.Error("expected no ServiceAdopted event for a foreign-owned Service")
			}
		}

		updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, updated); err != nil {
			t.Fatalf("failed to get the updated CR: %v", err)
		}
		if updated.Status.Status != "ReconcileError" {
			t.Errorf("expected status.status ReconcileError, got %q", updated.Status.Status)
		}
	})

	t.Run("unowned Service is adopted with an event and updated", func(t *testing.T) {
		inst := newInst()
		svc := desiredService(t, inst)
		svc.Spec.Ports[0].Port = 9999

		c, recorder, result, err := reconcile(t, inst, svc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != time.Second {
			t.Errorf("expected the Service-update early return (RequeueAfter=1s), got %v", result.RequeueAfter)
		}

		fetched := &corev1.Service{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, fetched); err != nil {
			t.Fatalf("failed to get the Service: %v", err)
		}
		if fetched.Spec.Ports[0].Port == 9999 {
			t.Error("expected the adopted Service spec to be updated to the desired state")
		}
		owner := metav1.GetControllerOf(fetched)
		if owner == nil || owner.UID != inst.UID {
			t.Errorf("expected the Service to be adopted by the CR (uid %s), got %v", inst.UID, owner)
		}
		var adopted bool
		for _, e := range drainEvents(recorder) {
			if strings.Contains(e, "ServiceAdopted") {
				adopted = true
			}
		}
		if !adopted {
			t.Error("expected a ServiceAdopted Warning event for the adopted Service")
		}
	})

	t.Run("unowned Service matching the desired spec is still adopted", func(t *testing.T) {
		inst := newInst()
		svc := desiredService(t, inst)

		c, recorder, _, err := reconcile(t, inst, svc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		fetched := &corev1.Service{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, fetched); err != nil {
			t.Fatalf("failed to get the Service: %v", err)
		}
		owner := metav1.GetControllerOf(fetched)
		if owner == nil || owner.UID != inst.UID {
			t.Errorf("expected the controller reference to be persisted on adoption, got %v", owner)
		}
		var adopted bool
		for _, e := range drainEvents(recorder) {
			if strings.Contains(e, "ServiceAdopted") {
				adopted = true
			}
		}
		if !adopted {
			t.Error("expected a ServiceAdopted Warning event for the adopted Service")
		}
	})

	t.Run("already-owned Service is updated normally", func(t *testing.T) {
		inst := newInst()
		svc := desiredService(t, inst)
		svc.Spec.Ports[0].Port = 9999
		svc.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: strimziregistryoperatorv1beta1.GroupVersion.String(),
			Kind:       "StrimziSchemaRegistry",
			Name:       inst.Name,
			UID:        inst.UID,
			Controller: ptr.To(true),
		}}

		c, recorder, result, err := reconcile(t, inst, svc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != time.Second {
			t.Errorf("expected the Service-update early return (RequeueAfter=1s), got %v", result.RequeueAfter)
		}

		fetched := &corev1.Service{}
		if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, fetched); err != nil {
			t.Fatalf("failed to get the Service: %v", err)
		}
		if fetched.Spec.Ports[0].Port == 9999 {
			t.Error("expected the owned Service spec to be updated to the desired state")
		}
		owner := metav1.GetControllerOf(fetched)
		if owner == nil || owner.UID != inst.UID {
			t.Errorf("expected the owner reference to be preserved, got %v", owner)
		}
		for _, e := range drainEvents(recorder) {
			if strings.Contains(e, "ServiceAdopted") {
				t.Error("expected no ServiceAdopted event for an already owned Service")
			}
		}
	})
}

// TestReconcileUpdatesInstanceCountGaugeOnCreatePath covers the
// instance-count gauge must already reflect the instance count on the
// early-return paths (after the Deployment/Service create or update), not
// only on the final reconcile path, so it is correct on the first reconcile.
func TestReconcileUpdatesInstanceCountGaugeOnCreatePath(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
		},
	}
	// A second CR that is never reconciled: the gauge counts all CRs.
	other := newTestInstance()
	other.Name = "other-sr"
	other.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	other.Spec.Template = inst.Spec.Template

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, other, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst, other).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	result, _ := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	// The early return after the Deployment create is reached.
	if result.RequeueAfter != time.Second {
		t.Fatalf("expected the Deployment-create early return (RequeueAfter=1s), got %v", result.RequeueAfter)
	}
	dep := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
		t.Fatalf("expected the Deployment to be created: %v", err)
	}

	// Read the gauge the same way the metrics package tests do: register the
	// collector into a fresh registry and gather its value.
	registry := prometheus.NewRegistry()
	if err := registry.Register(monitoring.StrimziSchemaRegistryCurrentInstanceCount); err != nil {
		t.Fatalf("failed to register the instance count gauge: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("failed to gather metrics: %v", err)
	}
	value := -1.0
	for _, mf := range families {
		if mf.GetName() != "strimzi_schema_registry_instance_current_count" {
			continue
		}
		for _, m := range mf.GetMetric() {
			value = m.GetGauge().GetValue()
		}
	}
	if value != 2 {
		t.Errorf("expected the gauge to expose 2 instances on the create early-return path, got %v", value)
	}
}

// TestUpdateInstanceCountMetricListError covers the log-and-ignore contract of
// updateInstanceCountMetric: a List failure must leave the gauge untouched and
// must neither panic nor surface an error, so metric bookkeeping can never
// fail reconciliation.
func TestUpdateInstanceCountMetricListError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	gauge := monitoring.StrimziSchemaRegistryCurrentInstanceCount
	original := promtestutil.ToFloat64(gauge)
	defer gauge.Set(original)

	gauge.Set(7)
	injected := errors.New("injected list failure")
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				return injected
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	// Must not panic and must not touch the gauge.
	r.updateInstanceCountMetric(context.Background())

	if got := promtestutil.ToFloat64(gauge); got != 7 {
		t.Errorf("expected the gauge to stay at 7 after the List failure, got %v", got)
	}
}

// TestNormalizeVolumesForCompare covers the volume defaultMode normalization
// podTemplateEqual applies to a deep copy of the live pod template. The API
// server materializes defaultMode=420 on Secret, ConfigMap, Projected and
// DownwardAPI sources; when the desired volume leaves it unset the live value
// must be cleared, otherwise every reconcile reads a freshly defaulted
// Deployment as drifted. When the desired volume sets defaultMode explicitly
// it is operator-managed and must NOT be cleared, so a genuine change still
// reads as drift.
func TestNormalizeVolumesForCompare(t *testing.T) {
	const (
		apiServerDefaultMode = int32(420) // 0644, what the API server materializes
		explicitMode         = int32(256) // 0400, explicitly set in the desired volume
	)

	deepCopyVolumes := func(in []corev1.Volume) []corev1.Volume {
		if in == nil {
			return nil
		}
		out := make([]corev1.Volume, len(in))
		for i := range in {
			out[i] = *in[i].DeepCopy()
		}
		return out
	}

	configMapVolume := func(mode *int32) corev1.Volume {
		return corev1.Volume{
			Name: "sr-config",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: "sr-config"},
					DefaultMode:          mode,
				},
			},
		}
	}
	projectedVolume := func(mode *int32) corev1.Volume {
		return corev1.Volume{
			Name: "sr-projected",
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{DefaultMode: mode},
			},
		}
	}
	downwardAPIVolume := func(mode *int32) corev1.Volume {
		return corev1.Volume{
			Name: "sr-downward-api",
			VolumeSource: corev1.VolumeSource{
				DownwardAPI: &corev1.DownwardAPIVolumeSource{DefaultMode: mode},
			},
		}
	}
	secretVolume := func(mode *int32) corev1.Volume {
		return corev1.Volume{
			Name: "sr-secret",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: "sr-secret", DefaultMode: mode},
			},
		}
	}

	tests := []struct {
		name      string
		live      []corev1.Volume
		desired   []corev1.Volume
		wantEqual bool
	}{
		{
			name:      "configmap defaultMode is cleared",
			live:      []corev1.Volume{configMapVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{configMapVolume(nil)},
			wantEqual: true,
		},
		{
			name:      "projected defaultMode is cleared",
			live:      []corev1.Volume{projectedVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{projectedVolume(nil)},
			wantEqual: true,
		},
		{
			name:      "downwardAPI defaultMode is cleared",
			live:      []corev1.Volume{downwardAPIVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{downwardAPIVolume(nil)},
			wantEqual: true,
		},
		{
			name:      "secret defaultMode is cleared",
			live:      []corev1.Volume{secretVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{secretVolume(nil)},
			wantEqual: true,
		},
		{
			name:      "explicit desired defaultMode is not cleared",
			live:      []corev1.Volume{configMapVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{configMapVolume(ptr.To(explicitMode))},
			wantEqual: false,
		},
		{
			name:      "matching explicit defaultMode stays equal",
			live:      []corev1.Volume{configMapVolume(ptr.To(explicitMode))},
			desired:   []corev1.Volume{configMapVolume(ptr.To(explicitMode))},
			wantEqual: true,
		},
		{
			name:      "mismatched volume counts are left untouched",
			live:      []corev1.Volume{configMapVolume(nil)},
			desired:   []corev1.Volume{configMapVolume(nil), projectedVolume(nil)},
			wantEqual: false,
		},
		{
			name:      "mismatched source types are not normalized",
			live:      []corev1.Volume{secretVolume(ptr.To(apiServerDefaultMode))},
			desired:   []corev1.Volume{configMapVolume(nil)},
			wantEqual: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			desiredBefore := deepCopyVolumes(tc.desired)

			// podTemplateEqual normalizes a deep copy of the live template;
			// normalizing our own copy keeps the table fixtures reusable.
			live := deepCopyVolumes(tc.live)
			normalizeVolumesForCompare(live, tc.desired)

			if got := equality.Semantic.DeepEqual(live, tc.desired); got != tc.wantEqual {
				t.Errorf("after normalization DeepEqual(live, desired) = %v, want %v (live=%+v, desired=%+v)",
					got, tc.wantEqual, live, tc.desired)
			}
			if !equality.Semantic.DeepEqual(tc.desired, desiredBefore) {
				t.Error("normalizeVolumesForCompare must not mutate the desired volumes")
			}
		})
	}
}

// TestNormalizeProbeForCompare covers the probe default clearing podTemplateEqual
// relies on: the API server fills in success threshold 1, timeout 1s, period
// 10s and failure threshold 3, and an initial delay may linger from an earlier
// template, so all of them must be cleared whenever the desired probe leaves
// them unset. Explicit desired values are operator-managed and must stay, so a
// genuinely different probe still reads as drift; nil probes on either side are
// a no-op.
func TestNormalizeProbeForCompare(t *testing.T) {
	newHandlerProbe := func(path string) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt32(8081)},
			},
		}
	}

	tests := []struct {
		name      string
		live      *corev1.Probe
		desired   *corev1.Probe
		wantEqual bool
	}{
		{
			name:      "nil live probe is a no-op",
			live:      nil,
			desired:   newHandlerProbe("/health"),
			wantEqual: false,
		},
		{
			name:      "nil desired probe is a no-op",
			live:      newHandlerProbe("/health"),
			desired:   nil,
			wantEqual: false,
		},
		{
			name: "API-server defaults and initial delay are cleared",
			live: func() *corev1.Probe {
				p := newHandlerProbe("/health")
				p.InitialDelaySeconds = 15
				p.TimeoutSeconds = 1
				p.PeriodSeconds = 10
				p.SuccessThreshold = 1
				p.FailureThreshold = 3
				return p
			}(),
			desired:   newHandlerProbe("/health"),
			wantEqual: true,
		},
		{
			name:      "genuinely different handlers stay different",
			live:      newHandlerProbe("/health"),
			desired:   newHandlerProbe("/status"),
			wantEqual: false,
		},
		{
			name: "explicit desired thresholds are not cleared",
			live: func() *corev1.Probe {
				p := newHandlerProbe("/health")
				p.TimeoutSeconds = 5
				return p
			}(),
			desired: func() *corev1.Probe {
				p := newHandlerProbe("/health")
				p.TimeoutSeconds = 10
				return p
			}(),
			wantEqual: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			desiredBefore := tc.desired.DeepCopy()

			normalizeProbeForCompare(tc.live, tc.desired)

			if got := equality.Semantic.DeepEqual(tc.live, tc.desired); got != tc.wantEqual {
				t.Errorf("after normalization DeepEqual(live, desired) = %v, want %v (live=%+v, desired=%+v)",
					got, tc.wantEqual, tc.live, tc.desired)
			}
			if !equality.Semantic.DeepEqual(tc.desired, desiredBefore) {
				t.Error("normalizeProbeForCompare must not mutate the desired probe")
			}
		})
	}
}

// TestPreservePodTemplateAnnotation covers the rollout-marker carry-over used
// before replacing a drifted pod template: a non-empty annotation on the live
// Deployment is copied into the desired template so a spec patch does not drop
// a marker the desired build could not determine. A nil found map, a missing
// key or an empty value are no-ops; a nil desired map must be allocated.
func TestPreservePodTemplateAnnotation(t *testing.T) {
	newDeployment := func(annotations map[string]string) *apps.Deployment {
		return &apps.Deployment{
			Spec: apps.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Annotations: annotations},
				},
			},
		}
	}

	// tlsVersionKey is one of the two rollout markers the operator preserves.
	const key = tlsVersionKey

	tests := []struct {
		name          string
		found         map[string]string
		desired       map[string]string
		wantPreserved bool
		wantValue     string
	}{
		{
			name:    "nil found annotations is a no-op",
			found:   nil,
			desired: nil,
		},
		{
			name:    "empty value is not preserved",
			found:   map[string]string{key: ""},
			desired: nil,
		},
		{
			name:    "key missing from found is a no-op",
			found:   map[string]string{"example.com/other": "value"},
			desired: map[string]string{"existing": "kept"},
		},
		{
			name:          "existing value is preserved into a nil desired map",
			found:         map[string]string{key: "12345"},
			desired:       nil,
			wantPreserved: true,
			wantValue:     "12345",
		},
		{
			name:          "existing value is preserved alongside desired annotations",
			found:         map[string]string{key: "12345"},
			desired:       map[string]string{"existing": "kept"},
			wantPreserved: true,
			wantValue:     "12345",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			found := newDeployment(tc.found)
			foundBefore := found.DeepCopy()
			desired := newDeployment(tc.desired)

			preservePodTemplateAnnotation(found, desired, key)

			got, ok := desired.Spec.Template.Annotations[key]
			if ok != tc.wantPreserved {
				t.Fatalf("expected key %q preserved=%v, got %v (annotations=%v)",
					key, tc.wantPreserved, ok, desired.Spec.Template.Annotations)
			}
			if ok && got != tc.wantValue {
				t.Errorf("expected the preserved value %q, got %q", tc.wantValue, got)
			}
			for k, v := range tc.desired {
				if desired.Spec.Template.Annotations[k] != v {
					t.Errorf("expected the pre-existing desired annotation %s=%q to survive, got %q",
						k, v, desired.Spec.Template.Annotations[k])
				}
			}
			if !equality.Semantic.DeepEqual(found, foundBefore) {
				t.Error("preservePodTemplateAnnotation must not mutate the found Deployment")
			}
		})
	}
}

func TestServiceSpecDriftedSelector(t *testing.T) {
	tcp := corev1.ProtocolTCP
	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "test-sr",
			Namespace:   "default",
			Labels:      map[string]string{"app": "test-sr"},
			Annotations: map[string]string{"type": "http"},
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: map[string]string{"app": "test-sr"},
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Port:       80,
				TargetPort: intstr.FromInt32(8081),
				Protocol:   tcp,
			}},
		},
	}

	tests := []struct {
		name   string
		mutate func(*corev1.Service)
		want   bool
	}{
		{name: "identical service is not drifted", mutate: func(*corev1.Service) {}, want: false},
		{
			name: "wrong selector is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Selector = map[string]string{"app": "some-other-workload"}
			},
			want: true,
		},
		{
			name: "missing selector is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Selector = nil
			},
			want: true,
		},
		{
			name: "foreign annotations alone are not drift",
			mutate: func(svc *corev1.Service) {
				svc.Annotations = map[string]string{"type": "http", "example.com/foreign": "keep"}
			},
			want: false,
		},
		{
			name: "operator annotation drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Annotations = map[string]string{"type": "https"}
			},
			want: true,
		},
		{
			name: "port protocol drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Ports[0].Protocol = corev1.ProtocolUDP
			},
			want: true,
		},
		{
			name: "label drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Labels = map[string]string{"app": "wrong"}
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			existing := desired.DeepCopy()
			tc.mutate(existing)
			if got := serviceSpecDrifted(existing, desired); got != tc.want {
				t.Errorf("serviceSpecDrifted() = %v, want %v", got, tc.want)
			}
		})
	}
}
