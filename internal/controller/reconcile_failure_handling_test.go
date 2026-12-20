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
	"testing"
	"time"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	eventsfake "k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// newSASLPlaintextFixture builds a ready Kafka listener for a SASL_PLAINTEXT
// registry so the only missing dependency is the KafkaUser/credential secret.
func newSASLPlaintextFixture() (*strimziregistryoperatorv1beta1.StrimziSchemaRegistry, *kafka.Kafka) {
	inst := newErrorPathInstance()
	inst.Spec.SecurityProtocol = "SASL_PLAINTEXT"
	inst.Spec.Listener = "plain"
	kafkaCR := &kafka.Kafka{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: inst.Namespace},
		Spec: &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
			Listeners: []kafka.GenericKafkaListener{{
				Name:           "plain",
				Port:           9092,
				Tls:            false,
				Type:           kafka.INTERNAL_KAFKALISTENERTYPE,
				Authentication: &kafka.KafkaListenerAuthentication{Type: kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE},
			}},
			Version: testKafkaVersion,
		}},
		Status: &kafka.KafkaStatus{Listeners: []kafka.ListenerStatus{{
			Name:             "plain",
			BootstrapServers: "kafka-cluster-kafka-bootstrap:9092",
		}}},
	}
	return inst, kafkaCR
}

// TestReconcileDependencyNotReadyRequeueAndRecovery covers the dependency
// contract: a missing dependency returns a bounded jittered requeue with no reconcile
// error (not workqueue exponential backoff), surfaces Ready=False /
// DependencyNotReady, and converges immediately once the dependency appears.
func TestReconcileDependencyNotReadyRequeueAndRecovery(t *testing.T) {
	scheme := newErrorPathScheme()
	inst, kafkaCR := newSASLPlaintextFixture()

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}}
	ctx := context.Background()

	result, err := r.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("missing KafkaUser must not be returned as an error, got %v", err)
	}
	if result.RequeueAfter != dependencyNotReadyRecheckInterval {
		t.Errorf("expected RequeueAfter %v, got %v", dependencyNotReadyRecheckInterval, result.RequeueAfter)
	}

	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, req.NamespacedName, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if stored.Status.Status != "NotReady" {
		t.Errorf("expected status.status NotReady, got %q", stored.Status.Status)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "DependencyNotReady" {
		t.Fatalf("expected Ready=False/DependencyNotReady, got %+v", ready)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected no Deployment while the KafkaUser is missing, got %v", err)
	}

	// Dependency appears: the next reconcile converges immediately.
	if err := c.Create(ctx, &kafka.KafkaUser{
		ObjectMeta: metav1.ObjectMeta{
			Name:      inst.Name,
			Namespace: inst.Namespace,
			Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
		},
		Spec: &kafka.KafkaUserSpec{Authentication: &kafka.KafkaUserAuthentication{
			Type: kafka.SCRAM_SHA_512_KAFKAUSERAUTHENTICATIONTYPE,
		}},
	}); err != nil {
		t.Fatalf("failed to create the KafkaUser: %v", err)
	}
	if err := c.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name, Namespace: inst.Namespace},
		Data:       map[string][]byte{"sasl.jaas.config": []byte("jaas")},
	}); err != nil {
		t.Fatalf("failed to create the KafkaUser secret: %v", err)
	}

	result, err = r.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error after the dependency appeared: %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected the Deployment creation requeue of 1s, got %v", result.RequeueAfter)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &apps.Deployment{}); err != nil {
		t.Fatalf("expected the Deployment to be created once the KafkaUser exists: %v", err)
	}
}

// TestReconcileAuthTypeMismatchIsInvalidSpec covers a KafkaUser whose
// authentication type does not match the CR security protocol is permanent
// configuration and must be reported as InvalidSpec with no requeue.
func TestReconcileAuthTypeMismatchIsInvalidSpec(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.SecurityProtocol = "SSL"
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	kafkaCR.Spec = &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
		Listeners: []kafka.GenericKafkaListener{{
			Name:           "tls",
			Port:           9093,
			Tls:            true,
			Type:           kafka.INTERNAL_KAFKALISTENERTYPE,
			Authentication: &kafka.KafkaListenerAuthentication{Type: kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE},
		}},
		Version: testKafkaVersion,
	}}
	user := &kafka.KafkaUser{
		ObjectMeta: metav1.ObjectMeta{
			Name:      inst.Name,
			Namespace: inst.Namespace,
			Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
		},
		Spec: &kafka.KafkaUserSpec{Authentication: &kafka.KafkaUserAuthentication{
			Type: kafka.SCRAM_SHA_512_KAFKAUSERAUTHENTICATIONTYPE,
		}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR, user).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}

	result, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("expected terminal InvalidSpec with no error, got %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue for terminal InvalidSpec, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if stored.Status.Status != "InvalidSpec" {
		t.Errorf("expected status.status InvalidSpec, got %q", stored.Status.Status)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "InvalidKafkaAuth" {
		t.Fatalf("expected Ready=False/InvalidKafkaAuth, got %+v", ready)
	}
}

// TestReconcileInvalidSpecStillRotatesCredentials covers rotation when spec
// validation fails, credential rotation and REST TLS renewal must still run
// against the existing Deployment. Here a cluster CA rotation must rebuild the
// JKS secret and roll the Deployment even though spec.configuration is invalid.
func TestReconcileInvalidSpecStillRotatesCredentials(t *testing.T) {
	scheme := newErrorPathScheme()
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate the cluster CA: %v", err)
	}
	userCert, err := testutil.GenerateTestUserCert(ca, "user-password")
	if err != nil {
		t.Fatalf("failed to generate the user certificate: %v", err)
	}

	inst := newErrorPathInstance()
	inst.Spec.SecurityProtocol = "SSL"
	inst.Spec.Listener = "tls"
	inst.Spec.SecureHTTP = false
	inst.Spec.TLSSecretName = ""

	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	kafkaCR.Spec = &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
		Listeners: []kafka.GenericKafkaListener{{
			Name:           "tls",
			Port:           9093,
			Tls:            true,
			Type:           kafka.INTERNAL_KAFKALISTENERTYPE,
			Authentication: &kafka.KafkaListenerAuthentication{Type: kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE},
		}},
		Version: testKafkaVersion,
	}}
	kafkaUser := &kafka.KafkaUser{
		ObjectMeta: metav1.ObjectMeta{
			Name:      inst.Name,
			Namespace: inst.Namespace,
			Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
		},
		Spec: &kafka.KafkaUserSpec{Authentication: &kafka.KafkaUserAuthentication{Type: kafka.TLS_KAFKAUSERAUTHENTICATIONTYPE}},
	}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name, Namespace: inst.Namespace},
		Data: map[string][]byte{
			"ca.crt":        []byte(ca.CACertPEM),
			"user.crt":      []byte(userCert.UserCertPEM),
			"user.key":      []byte(userCert.UserKeyPEM),
			"user.p12":      userCert.PKCS12Data,
			"user.password": []byte(userCert.Password),
		},
	}
	caSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCASuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR, kafkaUser, userSecret, caSecret).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}}

	// First reconcile creates the Deployment and the JKS secret.
	if result, err := r.Reconcile(ctx, req); err != nil || result.RequeueAfter != time.Second {
		t.Fatalf("expected initial Deployment creation requeue, got result=%v err=%v", result, err)
	}
	depKey := types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}
	depBefore := &apps.Deployment{}
	if err := c.Get(ctx, depKey, depBefore); err != nil {
		t.Fatalf("failed to get the initial Deployment: %v", err)
	}
	oldJKSVersion := depBefore.Spec.Template.Annotations[jksVersionKey]
	oldJKSHash := depBefore.Spec.Template.Annotations[jksContentHashKey]

	// Break the CR spec and rotate the Strimzi cluster CA secret.
	current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, req.NamespacedName, current); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	current.Spec.Configuration = map[string]string{"bad key!": "broken"}
	if err := c.Update(ctx, current); err != nil {
		t.Fatalf("failed to write the invalid spec: %v", err)
	}
	newCA, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate the rotated CA: %v", err)
	}
	storedCA := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(caSecret), storedCA); err != nil {
		t.Fatalf("failed to get the cluster CA secret: %v", err)
	}
	storedCA.Data["ca.crt"] = []byte(newCA.CACertPEM)
	if err := c.Update(ctx, storedCA); err != nil {
		t.Fatalf("failed to rotate the cluster CA secret: %v", err)
	}

	result, err := r.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("invalid spec must not fail rotation reconciliation, got %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected rotation rollout requeue, got %v", result.RequeueAfter)
	}

	// The invalid spec is still reported, but the JKS secret and rollout
	// annotation were rebuilt and updated.
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, req.NamespacedName, stored); err != nil {
		t.Fatalf("failed to get the CR after rotation: %v", err)
	}
	if stored.Status.Status != "InvalidSpec" {
		t.Errorf("expected status.status InvalidSpec, got %q", stored.Status.Status)
	}
	depAfter := &apps.Deployment{}
	if err := c.Get(ctx, depKey, depAfter); err != nil {
		t.Fatalf("failed to get the Deployment after rotation: %v", err)
	}
	newJKSHash := depAfter.Spec.Template.Annotations[jksContentHashKey]
	newJKSVersion := depAfter.Spec.Template.Annotations[jksVersionKey]
	if newJKSHash == oldJKSHash {
		t.Error("expected the rotated cluster CA to change the recorded JKS content hash and roll the Deployment")
	}
	if newJKSVersion == oldJKSVersion && oldJKSVersion != "" {
		t.Error("expected the Deployment JKS version marker to advance after the rotation rebuild")
	}
}

// TestReconcileMigratesNilSelectorDeployment covers a legacy Deployment
// with a nil selector must be migrated (deleted and recreated) instead of
// panicking while logging found.Spec.Selector.MatchLabels.
func TestReconcileMigratesNilSelectorDeployment(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
	legacy := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      inst.Name + deploySuffix,
			Namespace: inst.Namespace,
		},
		Spec: apps.DeploymentSpec{
			Selector: nil,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}}},
			},
		},
	}
	ownForTest(inst, legacy)

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, kafkaCR, legacy).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}

	result, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("nil-selector legacy Deployment must migrate without panic or error, got %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected the post-migration recreate requeue, got %v", result.RequeueAfter)
	}
	migrated := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, migrated); err != nil {
		t.Fatalf("failed to get the migrated Deployment: %v", err)
	}
	if migrated.Spec.Selector == nil {
		t.Fatal("expected the migrated Deployment to carry the stable identity selector")
	}
	if !deploymentSelectorMatches(migrated, inst.Name) {
		t.Errorf("expected the migrated Deployment selector to match the stable identity selector, got %v", migrated.Spec.Selector.MatchLabels)
	}
}

// TestReconcileServingFailureRequeues covers a failed REST serving check
// must schedule a jittered ~1m requeue instead of leaving Serving=False stale
// until an unrelated watch event fires.
func TestReconcileServingFailureRequeues(t *testing.T) {
	f := newSteadyStateFixture(t)
	f.r.SchemaRegistryClient = &fakeSchemaRegistryClient{modeErr: errors.New("connection refused")}

	ctx := context.Background()
	dep := &apps.Deployment{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, dep); err != nil {
		t.Fatalf("failed to get the Deployment fixture: %v", err)
	}
	dep.Status = apps.DeploymentStatus{
		Replicas:           1,
		ReadyReplicas:      1,
		UpdatedReplicas:    1,
		ObservedGeneration: dep.Generation,
	}
	if err := f.r.Status().Update(ctx, dep); err != nil {
		t.Fatalf("failed to mark the Deployment ready: %v", err)
	}

	result, err := reconcileFixture(t, f)
	if err != nil {
		t.Fatalf("unexpected reconcile error: %v", err)
	}
	if result.RequeueAfter != time.Minute {
		t.Errorf("expected the ~1m Serving recheck requeue, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.r.Get(ctx, types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	serving := meta.FindStatusCondition(stored.Status.Conditions, "Serving")
	if serving == nil || serving.Status != metav1.ConditionFalse || serving.Reason != "ServingCheckFailed" {
		t.Fatalf("expected Serving=False/ServingCheckFailed, got %+v", serving)
	}
	if stored.Status.Status != "NotReady" {
		t.Errorf("expected status.status NotReady while Serving is False, got %q", stored.Status.Status)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "ServingNotReady" {
		t.Fatalf("expected Ready=False/ServingNotReady while Serving is False, got %+v", ready)
	}
}
