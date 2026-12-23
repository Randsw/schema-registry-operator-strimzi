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
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func markDeploymentSettled(t *testing.T, c client.Client, name, namespace string) {
	t.Helper()
	dep := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: namespace}, dep); err != nil {
		t.Fatalf("failed to get Deployment %s/%s: %v", namespace, name, err)
	}
	dep.Status.ObservedGeneration = dep.Generation
	dep.Status.Replicas = 1
	dep.Status.UpdatedReplicas = 1
	dep.Status.ReadyReplicas = 1
	if err := c.Status().Update(context.Background(), dep); err != nil {
		t.Fatalf("failed to mark Deployment %s/%s settled: %v", namespace, name, err)
	}
}

func markDeploymentRolling(t *testing.T, c client.Client, name, namespace string) {
	t.Helper()
	dep := &apps.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: namespace}, dep); err != nil {
		t.Fatalf("failed to get Deployment %s/%s: %v", namespace, name, err)
	}
	dep.Status.ObservedGeneration = dep.Generation - 1
	dep.Status.Replicas = 1
	dep.Status.UpdatedReplicas = 1
	dep.Status.ReadyReplicas = 0
	if err := c.Status().Update(context.Background(), dep); err != nil {
		t.Fatalf("failed to mark Deployment %s/%s rolling: %v", namespace, name, err)
	}
}

func TestOrdinalSpecRolloutSerializesThreeOrdinals(t *testing.T) {
	f := newOrdinalTestFixture(t, 3)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	// Initial scale-up creates all ordinal Deployments.
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("initial reconcile failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, i), f.inst.Namespace)
	}
	image := func(i int) string {
		t.Helper()
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		return dep.Spec.Template.Spec.Containers[0].Image
	}

	current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.client.Get(ctx, req.NamespacedName, current); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	current.Spec.Template.Spec.Containers[0].Image = "confluentinc/cp-schema-registry:8.5.0"
	if err := f.client.Update(ctx, current); err != nil {
		t.Fatalf("failed to update CR image: %v", err)
	}

	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 1 failed: %v", err)
	}
	if got := image(0); got != "confluentinc/cp-schema-registry:8.5.0" {
		t.Errorf("ordinal 0 image = %q, want updated", got)
	}
	if image(1) != "confluentinc/cp-schema-registry:8.4.1" || image(2) != "confluentinc/cp-schema-registry:8.4.1" {
		t.Fatal("only ordinal 0 may change in the first pass")
	}

	// Ordinal 0 reports a rollout in progress: no later ordinal may change.
	markDeploymentRolling(t, f.client, ordinalResourceName(f.inst, 0), f.inst.Namespace)
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile while ordinal 0 rolling failed: %v", err)
	}
	if image(1) != "confluentinc/cp-schema-registry:8.4.1" || image(2) != "confluentinc/cp-schema-registry:8.4.1" {
		t.Fatal("later ordinals must wait for ordinal 0 readiness")
	}

	markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, 0), f.inst.Namespace)
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 2 failed: %v", err)
	}
	if got := image(1); got != "confluentinc/cp-schema-registry:8.5.0" {
		t.Errorf("ordinal 1 image = %q, want updated", got)
	}
	if got := image(2); got != "confluentinc/cp-schema-registry:8.4.1" {
		t.Errorf("ordinal 2 image = %q, must still wait", got)
	}

	markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, 1), f.inst.Namespace)
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 3 failed: %v", err)
	}
	if got := image(2); got != "confluentinc/cp-schema-registry:8.5.0" {
		t.Errorf("ordinal 2 image = %q, want updated", got)
	}
}

func TestOrdinalSASLRotationRollsOneOrdinalAtATime(t *testing.T) {
	f := newOrdinalTestFixture(t, 3)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("initial reconcile failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, i), f.inst.Namespace)
	}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: f.inst.Name, Namespace: f.inst.Namespace, ResourceVersion: "42"},
		Data:       map[string][]byte{"sasl.jaas.config": []byte("changed")},
	}
	hash := func(i int) string {
		t.Helper()
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		return dep.Spec.Template.Annotations[saslUserContentHashKey]
	}

	dep, err := f.r.rollDeploymentForSASLUserSecret(f.inst, ctx, logr.Logger{}, userSecret)
	if err != nil || dep == nil || dep.Name != ordinalResourceName(f.inst, 0) {
		t.Fatalf("first SASL roll should patch ordinal 0, got dep=%v err=%v", dep, err)
	}
	if hash(0) != secretDataHash(userSecret) || hash(1) != "" || hash(2) != "" {
		t.Fatal("only ordinal 0 may be patched in the first pass")
	}

	markDeploymentRolling(t, f.client, ordinalResourceName(f.inst, 0), f.inst.Namespace)
	dep, err = f.r.rollDeploymentForSASLUserSecret(f.inst, ctx, logr.Logger{}, userSecret)
	if err != nil || dep != nil {
		t.Fatalf("SASL roll must wait while ordinal 0 is rolling, got dep=%v err=%v", dep, err)
	}
	if hash(1) != "" || hash(2) != "" {
		t.Fatal("later ordinal SASL annotations must not change while ordinal 0 is rolling")
	}

	markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, 0), f.inst.Namespace)
	dep, err = f.r.rollDeploymentForSASLUserSecret(f.inst, ctx, logr.Logger{}, userSecret)
	if err != nil || dep == nil || dep.Name != ordinalResourceName(f.inst, 1) {
		t.Fatalf("second SASL roll should patch ordinal 1, got dep=%v err=%v", dep, err)
	}
	if hash(2) != "" {
		t.Fatal("ordinal 2 must still wait for ordinal 1")
	}
}

func TestOrdinalCertificateRenewalRollsOneOrdinalAtATime(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newTestInstance()
	inst.UID = "ordinal-cert-uid"
	inst.Spec.SecureHTTP = true
	inst.Spec.Replicas = ptr.To(int32(3))
	inst.Spec.Certificate = &strimziregistryoperatorv1beta1.CertificateConfig{
		IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "issuer", Kind: "Issuer"},
	}
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	objs := []client.Object{inst}
	for i := 0; i < 3; i++ {
		user, err := testutil.GenerateTestUserCert(ca, "")
		if err != nil {
			t.Fatalf("failed to generate user cert: %v", err)
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: certManagerTLSSecretNameForOrdinal(inst, i), Namespace: inst.Namespace},
			Type:       corev1.SecretTypeTLS,
			Data: map[string][]byte{
				"tls.crt": []byte(user.UserCertPEM),
				"tls.key": []byte(user.UserKeyPEM),
				"ca.crt":  []byte(ca.CACertPEM),
			},
		}
		dep := &apps.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: ordinalResourceName(inst, i), Namespace: inst.Namespace},
			Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1))},
		}
		if err := ctrl.SetControllerReference(inst, dep, scheme); err != nil {
			t.Fatalf("failed to set Deployment owner: %v", err)
		}
		objs = append(objs, secret, dep)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()
	hash := func(i int) string {
		t.Helper()
		dep := &apps.Deployment{}
		if err := c.Get(ctx, types.NamespacedName{Name: ordinalResourceName(inst, i), Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		return dep.Spec.Template.Annotations[tlsContentHashKey]
	}

	result, err := r.handleOrdinalCertificateRotation(ctx, inst, logr.Logger{})
	if err != nil || result.RequeueAfter == 0 {
		t.Fatalf("first certificate rotation should requeue, got result=%v err=%v", result, err)
	}
	if hash(0) == "" || hash(1) != "" || hash(2) != "" {
		t.Fatal("only ordinal 0 may be patched in the first pass")
	}

	// Ordinal 0 is still rolling (unsettled status): ordinal 1 must wait.
	result, err = r.handleOrdinalCertificateRotation(ctx, inst, logr.Logger{})
	if err != nil {
		t.Fatalf("second certificate rotation call failed: %v", err)
	}
	if hash(1) != "" || hash(2) != "" {
		t.Fatal("later ordinals must wait for ordinal 0 readiness")
	}

	markDeploymentSettled(t, c, ordinalResourceName(inst, 0), inst.Namespace)
	if _, err := r.handleOrdinalCertificateRotation(ctx, inst, logr.Logger{}); err != nil {
		t.Fatalf("third certificate rotation call failed: %v", err)
	}
	if hash(1) == "" || hash(2) != "" {
		t.Fatal("only ordinal 1 may be patched after ordinal 0 is settled")
	}
}

func TestOrdinalClusterCARotationRollsOneOrdinalAtATime(t *testing.T) {
	f := newOrdinalTestFixture(t, 3)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("initial reconcile failed: %v", err)
	}
	for i := 0; i < 3; i++ {
		markDeploymentSettled(t, f.client, ordinalResourceName(f.inst, i), f.inst.Namespace)
	}
	before := map[int]string{}
	for i := 0; i < 3; i++ {
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		before[i] = dep.Spec.Template.Annotations[tlsContentHashKey]
	}

	rotatedCA, err := testutil.GenerateClusterCACert("ORDINAL-ROTATED")
	if err != nil {
		t.Fatalf("failed to generate rotated CA: %v", err)
	}
	for _, update := range []struct {
		name string
		key  string
		data []byte
	}{
		{name: f.cluster + clusterCASuffix, key: "ca.crt", data: []byte(rotatedCA.CACertPEM)},
		{name: f.cluster + clusterCAKeySuffix, key: "ca.key", data: []byte(rotatedCA.CAKeyPEM)},
	} {
		secret := &corev1.Secret{}
		key := types.NamespacedName{Name: update.name, Namespace: f.inst.Namespace}
		if err := f.client.Get(ctx, key, secret); err != nil {
			t.Fatalf("failed to get CA input secret %s: %v", update.name, err)
		}
		secret.Data[update.key] = update.data
		if err := f.client.Update(ctx, secret); err != nil {
			t.Fatalf("failed to rotate CA input secret %s: %v", update.name, err)
		}
	}

	result, _, err := f.r.handleTLSCertExpiry(ctx, f.inst, logr.Logger{}, f.cluster)
	if err != nil {
		t.Fatalf("CA rotation handler failed: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected requeue after rolling first ordinal for CA rotation")
	}
	for i := 0; i < 3; i++ {
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		got := dep.Spec.Template.Annotations[tlsContentHashKey]
		if i == 0 && got == before[i] {
			t.Error("ordinal 0 must roll for CA rotation")
		}
		if i > 0 && got != before[i] {
			t.Errorf("ordinal %d must not roll in the same pass as ordinal 0", i)
		}
	}
}
