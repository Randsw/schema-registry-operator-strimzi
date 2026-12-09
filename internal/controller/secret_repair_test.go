package controller

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestHandleMTLSSecretRotationRepairsCorruptManagedSecret covers H-2: a
// managed -jks secret whose data was corrupted in place (matching source
// annotations, stale content digest) must be regenerated exactly once through
// the normal rotation path and then reach a zero-write steady state.
func TestHandleMTLSSecretRotationRepairsCorruptManagedSecret(t *testing.T) {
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
	deployment := &apps.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name:            inst.Name + deploySuffix,
		Namespace:       inst.Namespace,
		OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
	}}

	// Build a valid managed secret through the production builder, then
	// corrupt its payload without updating the content digest.
	seedClient := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy()).
		Build()
	seed := &StrimziSchemaRegistryReconciler{Client: seedClient, Scheme: scheme}
	valid, created, err := seed.createMTLSSecret(inst, context.Background(), logr.Logger{}, cluster, clusterCASecret, userSecret)
	if err != nil || !created {
		t.Fatalf("failed to build a valid managed secret: created=%v err=%v", created, err)
	}
	if valid.Data["truststore.jks"] == nil {
		t.Fatal("expected generated truststore material")
	}
	valid.Data["truststore.jks"][0] ^= 0xff
	if managedSecretDigestIntact(valid) {
		t.Fatal("corrupting the payload must invalidate the recorded content digest")
	}

	client := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy(), deployment.DeepCopy(), valid).
		Build()
	reconciler := &StrimziSchemaRegistryReconciler{Client: client, Scheme: scheme}
	ctx := context.Background()

	result, err := reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth)
	if err != nil {
		t.Fatalf("unexpected error repairing the corrupt secret: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a requeue after regenerating the corrupt secret and rolling the deployment")
	}

	repaired := &corev1.Secret{}
	repairKey := types.NamespacedName{Name: inst.Name + jksSecretSuffix, Namespace: inst.Namespace}
	if err := client.Get(ctx, repairKey, repaired); err != nil {
		t.Fatalf("failed to get the repaired secret: %v", err)
	}
	if err := validateManagedMTLSSecretData(repaired); err != nil {
		t.Errorf("expected repaired JKS material to validate, got %v", err)
	}
	if !managedSecretDigestIntact(repaired) {
		t.Error("expected the repaired secret to carry a matching content digest")
	}
	if repaired.ResourceVersion == valid.ResourceVersion {
		t.Error("expected the corrupt secret to be updated in place")
	}

	// The next reconcile must be a no-op: the secret is valid and the
	// deployment marker already records its version.
	result, err = reconciler.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, cluster, auth)
	if err != nil {
		t.Fatalf("unexpected error on the steady-state reconcile: %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected zero-write steady state after the repair, got requeue %v", result.RequeueAfter)
	}
}
