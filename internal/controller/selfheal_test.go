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

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// countSecretDeletes returns interceptor.Funcs that count Delete calls on
// Secrets, so tests can assert the B4 in-place update path performs no
// delete-then-recreate. Pass it to the fake client builder via
// WithInterceptorFuncs and read the counter after the operation.
func countSecretDeletes(deleted *int) interceptor.Funcs {
	return interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*corev1.Secret); ok {
				*deleted++
			}
			return c.Delete(ctx, obj, opts...)
		},
	}
}

// TestHandleMTLSSecretRotationSelfHeal verifies that a manually deleted -jks
// secret is recreated (and the deployment rolled) when the Deployment already
// exists: without this the next pod restart fails to mount the secret.
func TestHandleMTLSSecretRotationSelfHeal(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	user, err := testutil.GenerateTestUserCert(ca, "user-password")
	if err != nil {
		t.Fatalf("failed to generate user certificate: %v", err)
	}

	cluster := "test-cluster"
	inst := newTestInstance()
	inst.Labels = map[string]string{strimziClusterLabel: cluster}
	auth := kafkaAuth{Protocol: "SSL", Mode: authMTLS, NeedsTruststore: true, NeedsKeystore: true}

	clusterCASecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            cluster + clusterCASuffix,
			Namespace:       inst.Namespace,
			ResourceVersion: "1000",
		},
		Data: map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name,
			Namespace:       inst.Namespace,
			ResourceVersion: "2000",
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"ca.crt":        []byte(ca.CACertPEM),
			"user.crt":      []byte(user.UserCertPEM),
			"user.key":      []byte(user.UserKeyPEM),
			"user.p12":      user.PKCS12Data,
			"user.password": []byte(user.Password),
		},
	}
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
			},
		},
	}

	t.Run("recreates a deleted -jks secret and rolls the deployment", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy(), deployment.DeepCopy()).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		result, err := reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after recreating the secret")
		}

		recreated := &corev1.Secret{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + jksSecretSuffix, Namespace: inst.Namespace}, recreated); err != nil {
			t.Fatalf("expected the -jks secret to be recreated: %v", err)
		}
		if len(recreated.Data["truststore.jks"]) == 0 || len(recreated.Data["keystore.jks"]) == 0 {
			t.Error("expected the recreated secret to contain keystore and truststore material")
		}
		if got := recreated.Annotations[CAVersionKey]; got != clusterCASecret.ResourceVersion {
			t.Errorf("expected CAVersionKey annotation %q, got %q", clusterCASecret.ResourceVersion, got)
		}
		if got := recreated.Annotations[userVersionKey]; got != userSecret.ResourceVersion {
			t.Errorf("expected userVersionKey annotation %q, got %q", userSecret.ResourceVersion, got)
		}

		dep := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment: %v", err)
		}
		if got := dep.Spec.Template.Annotations[keyPrefix+"/jksVersion"]; got == "" {
			t.Error("expected the jksVersion pod-template annotation to trigger a rollout")
		}
	})

	t.Run("stable once the secret is recreated", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy(), deployment.DeepCopy()).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		// First reconcile heals the missing secret.
		if _, err := reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth); err != nil {
			t.Fatalf("unexpected error on healing reconcile: %v", err)
		}

		// Second reconcile: the recreated secret's annotations match the user
		// and cluster CA secret versions, so nothing changes.
		result, err := reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth)
		if err != nil {
			t.Fatalf("unexpected error on second reconcile: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no requeue once stable, got %v", result.RequeueAfter)
		}
	})

	t.Run("stale secret is updated in place without any delete", func(t *testing.T) {
		// B4: a stale -jks secret used to be deleted and recreated later,
		// leaving a window in which a pod restart failed to mount it. The
		// rotation must update the secret in place instead.
		deletes := 0
		stale := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + jksSecretSuffix,
				Namespace:       inst.Namespace,
				ResourceVersion: "5000",
				Annotations: map[string]string{
					CAVersionKey:   "stale-ca-version",
					userVersionKey: "stale-user-version",
				},
				OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				"truststore.jks":      []byte("stale-truststore-bytes"),
				"keystore.jks":        []byte("stale-keystore-bytes"),
				"truststore_password": []byte("stale"),
				"keystore_password":   []byte("stale"),
			},
		}
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy(), deployment.DeepCopy(), stale).
			WithInterceptorFuncs(countSecretDeletes(&deletes)).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		result, err := reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after the stale secret rotation")
		}
		if deletes != 0 {
			t.Errorf("expected zero Delete calls on the stale -jks secret, got %d", deletes)
		}

		updated := &corev1.Secret{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + jksSecretSuffix, Namespace: inst.Namespace}, updated); err != nil {
			t.Fatalf("expected the -jks secret to still exist: %v", err)
		}
		if string(updated.Data["truststore.jks"]) == "stale-truststore-bytes" || string(updated.Data["keystore.jks"]) == "stale-keystore-bytes" {
			t.Error("expected the stale secret material to be replaced in place")
		}
		if len(updated.Data["truststore.jks"]) == 0 || len(updated.Data["keystore.jks"]) == 0 {
			t.Error("expected fresh keystore and truststore material after the in-place update")
		}
		if got := updated.Annotations[CAVersionKey]; got != clusterCASecret.ResourceVersion {
			t.Errorf("expected CAVersionKey annotation %q, got %q", clusterCASecret.ResourceVersion, got)
		}
		if got := updated.Annotations[userVersionKey]; got != userSecret.ResourceVersion {
			t.Errorf("expected userVersionKey annotation %q, got %q", userSecret.ResourceVersion, got)
		}

		dep := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment: %v", err)
		}
		if got := dep.Spec.Template.Annotations[keyPrefix+"/jksVersion"]; got == "" {
			t.Error("expected the jksVersion pod-template annotation to trigger a rollout")
		}
	})
}

// TestHandleTLSCertExpirySelfHeal verifies that a manually deleted
// operator-managed -tls secret is recreated (and the deployment rolled) when
// the Deployment already exists, and that nothing happens before the
// Deployment exists (createDeployment bootstraps the secret then).
func TestHandleTLSCertExpirySelfHeal(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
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
		ObjectMeta: metav1.ObjectMeta{Name: cluster + clusterCASuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	caKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: cluster + clusterCAKeySuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.key": []byte(ca.CAKeyPEM)},
	}
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
			},
		},
	}

	t.Run("recreates a deleted -tls secret and rolls the deployment", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, caCertSecret.DeepCopy(), caKeySecret.DeepCopy(), deployment.DeepCopy()).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		result, _, err := reconciler.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter == 0 {
			t.Error("expected a requeue after recreating the secret")
		}

		recreated := &corev1.Secret{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, recreated); err != nil {
			t.Fatalf("expected the -tls secret to be recreated: %v", err)
		}
		if len(recreated.Data["tls-keystore.jks"]) == 0 || len(recreated.Data["keystore_password"]) == 0 {
			t.Error("expected the recreated secret to contain keystore material")
		}

		dep := &apps.Deployment{}
		if err := client.Get(ctx, types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get deployment: %v", err)
		}
		if got := dep.Spec.Template.Annotations[tlsVersionKey]; got == "" {
			t.Error("expected the tlsVersion pod-template annotation to trigger a rollout")
		}
	})

	t.Run("stable once the secret is recreated", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, caCertSecret.DeepCopy(), caKeySecret.DeepCopy(), deployment.DeepCopy()).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		// First reconcile heals the missing secret.
		if _, _, err := reconciler.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster); err != nil {
			t.Fatalf("unexpected error on healing reconcile: %v", err)
		}

		// Second reconcile: the recreated certificate is fresh, so it is not
		// inside the renewal window and nothing changes immediately; the
		// periodic recheck is scheduled instead (B1).
		result, recheck, err := reconciler.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error on second reconcile: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no immediate requeue once stable, got %v", result.RequeueAfter)
		}
		if recheck != tlsCertRecheckInterval {
			t.Errorf("expected the standing recheck interval %v once stable, got %v", tlsCertRecheckInterval, recheck)
		}
	})

	t.Run("no-op when the Deployment does not exist yet", func(t *testing.T) {
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, caCertSecret.DeepCopy(), caKeySecret.DeepCopy()).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
		ctx := context.Background()

		result, recheck, err := reconciler.handleTLSCertExpiry(ctx, inst, logr.Logger{}, cluster)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.RequeueAfter != 0 {
			t.Errorf("expected no requeue before the Deployment exists, got %v", result.RequeueAfter)
		}
		// No secret exists yet and the Deployment does not either; nothing
		// was recreated, so no periodic recheck is scheduled.
		if recheck != 0 {
			t.Errorf("expected no periodic recheck before the Deployment exists, got %v", recheck)
		}
		err = client.Get(ctx, types.NamespacedName{Name: inst.Name + tlsSecretSuffix, Namespace: inst.Namespace}, &corev1.Secret{})
		if !apierrors.IsNotFound(err) {
			t.Errorf("expected no -tls secret to be created before the Deployment exists, got %v", err)
		}
	})
}

// TestRecreateMissingTLSSecretErrorPaths guards the error branches of
// recreateMissingTLSSecret: a Deployment Get failure or a cluster CA secret
// Get failure must be returned to the caller, not swallowed as a no-op (U-6).
// A swallowed error would leave the deleted -tls secret unrecreated while
// reconciliation reports success.
func TestRecreateMissingTLSSecretErrorPaths(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)

	cluster := "test-cluster"
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Labels = map[string]string{strimziClusterLabel: cluster}
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
	}

	t.Run("deployment get error is returned", func(t *testing.T) {
		injected := errors.New("injected deployment get failure")
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, deployment.DeepCopy()).
			WithInterceptorFuncs(failGets(&apps.Deployment{}, inst.Name+deploySuffix, injected)).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, err := reconciler.recreateMissingTLSSecret(context.Background(), inst, logr.Logger{}, cluster)
		if !errors.Is(err, injected) {
			t.Fatalf("expected the Deployment Get error to be returned, got %v", err)
		}
	})

	t.Run("cluster CA secret get error is returned", func(t *testing.T) {
		injected := errors.New("injected cluster CA secret get failure")
		client := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(inst, deployment.DeepCopy()).
			WithInterceptorFuncs(failGets(&corev1.Secret{}, cluster+clusterCASuffix, injected)).
			Build()
		reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}

		_, err := reconciler.recreateMissingTLSSecret(context.Background(), inst, logr.Logger{}, cluster)
		if !errors.Is(err, injected) {
			t.Fatalf("expected the cluster CA secret Get error to be returned, got %v", err)
		}
	})
}
