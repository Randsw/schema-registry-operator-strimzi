package controller

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestReconcileCreatesOrdinalHTTPSResources(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}

	result, err := f.r.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("first reconcile failed: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a short requeue after creating ordinal resources")
	}

	for _, i := range []int{0, 1} {
		name := ordinalResourceName(f.inst, i)
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: name, Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("ordinal Deployment %s not created: %v", name, err)
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
			t.Errorf("ordinal Deployment %s replicas = %v, want 1", name, dep.Spec.Replicas)
		}
		if dep.Spec.Strategy.Type != apps.RollingUpdateDeploymentStrategyType || dep.Spec.Strategy.RollingUpdate == nil ||
			dep.Spec.Strategy.RollingUpdate.MaxSurge == nil || dep.Spec.Strategy.RollingUpdate.MaxSurge.IntVal != 0 ||
			dep.Spec.Strategy.RollingUpdate.MaxUnavailable == nil || dep.Spec.Strategy.RollingUpdate.MaxUnavailable.IntVal != 1 {
			t.Errorf("ordinal Deployment %s strategy = %+v, want RollingUpdate maxSurge=0 maxUnavailable=1", name, dep.Spec.Strategy)
		}
		if dep.Spec.Selector.MatchLabels[replicaIndexLabel] != string(rune('0'+i)) {
			t.Errorf("ordinal Deployment %s selector missing replica-index %d: %v", name, i, dep.Spec.Selector.MatchLabels)
		}
		if dep.Spec.Template.Labels["app"] != f.inst.Name {
			t.Errorf("ordinal Deployment %s pod labels lost shared app label: %v", name, dep.Spec.Template.Labels)
		}
		wantHost := ordinalHostName(f.inst, i)
		foundHost := false
		foundTLS := ""
		for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
			if env.Name == "SCHEMA_REGISTRY_HOST_NAME" {
				if env.Value != wantHost {
					t.Errorf("ordinal %d SCHEMA_REGISTRY_HOST_NAME = %q, want %q", i, env.Value, wantHost)
				}
				foundHost = env.ValueFrom == nil
			}
		}
		if !foundHost {
			t.Errorf("ordinal Deployment %s must set a literal SCHEMA_REGISTRY_HOST_NAME", name)
		}
		for _, vol := range dep.Spec.Template.Spec.Volumes {
			if vol.Name == restAPITLSVolumeName && vol.Secret != nil {
				foundTLS = vol.Secret.SecretName
			}
		}
		if foundTLS != ordinalTLSSecretName(f.inst, i) {
			t.Errorf("ordinal Deployment %s mounts TLS secret %q, want %q", name, foundTLS, ordinalTLSSecretName(f.inst, i))
		}

		svc := &corev1.Service{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: name, Namespace: f.inst.Namespace}, svc); err != nil {
			t.Fatalf("ordinal headless Service %s not created: %v", name, err)
		}
		if svc.Spec.ClusterIP != corev1.ClusterIPNone {
			t.Errorf("ordinal Service %s clusterIP = %q, want None", name, svc.Spec.ClusterIP)
		}
		if svc.Spec.Selector["app"] != f.inst.Name || svc.Spec.Selector[replicaIndexLabel] != string(rune('0'+i)) {
			t.Errorf("ordinal Service %s selector = %v", name, svc.Spec.Selector)
		}

		secret := &corev1.Secret{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, i), Namespace: f.inst.Namespace}, secret); err != nil {
			t.Fatalf("ordinal TLS Secret %s not created: %v", ordinalTLSSecretName(f.inst, i), err)
		}
		if !controllerOwnerMatches(f.inst, secret) || !controllerOwnerMatches(f.inst, dep) || !controllerOwnerMatches(f.inst, svc) {
			t.Errorf("ordinal resources must be controller-owned by the CR")
		}
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("single Deployment must not be created in ordinal mode, got err=%v", err)
	}

	// Following reconciles reach steady state and create the shared client
	// Service and PDB that also select all ordinals (the Service creation
	// returns a short requeue before the PDB is reconciled).
	for i := 0; i < 2; i++ {
		if _, err := f.r.Reconcile(ctx, req); err != nil {
			t.Fatalf("follow-up reconcile %d failed: %v", i+1, err)
		}
	}
	clientSvc := &corev1.Service{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}, clientSvc); err != nil {
		t.Fatalf("client Service not created: %v", err)
	}
	if len(clientSvc.Spec.Selector) != 1 || clientSvc.Spec.Selector["app"] != f.inst.Name {
		t.Errorf("client Service selector = %v, want only app=%s", clientSvc.Spec.Selector, f.inst.Name)
	}
	pdb := &policyv1.PodDisruptionBudget{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: f.inst.Name + podDisruptionBudgetSuffix, Namespace: f.inst.Namespace}, pdb); err != nil {
		t.Fatalf("PDB not created: %v", err)
	}
	if pdb.Spec.Selector.MatchLabels["app"] != f.inst.Name {
		t.Errorf("PDB selector = %v, want app=%s", pdb.Spec.Selector.MatchLabels, f.inst.Name)
	}
}

func TestOrdinalHTTPSRotationRollsOnlyOneDeployment(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("first reconcile failed: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second reconcile failed: %v", err)
	}
	dep0Before := &apps.Deployment{}
	dep1Before := &apps.Deployment{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, dep0Before); err != nil {
		t.Fatalf("failed to get ordinal 0 Deployment: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, dep1Before); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	hash0Before := dep0Before.Spec.Template.Annotations[tlsContentHashKey]
	hash1Before := dep1Before.Spec.Template.Annotations[tlsContentHashKey]

	// Replace only ordinal 0's TLS secret with newly generated valid material.
	newSecret, _, err := f.r.createOrdinalTLSSecret(f.inst, ctx, logr.Logger{}, f.cluster, 0)
	if err != nil {
		t.Fatalf("failed to generate replacement ordinal 0 TLS secret: %v", err)
	}
	stored := &corev1.Secret{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: newSecret.Name, Namespace: newSecret.Namespace}, stored); err != nil {
		t.Fatalf("failed to get ordinal 0 TLS secret: %v", err)
	}
	stored.Data = newSecret.Data
	stored.Annotations = newSecret.Annotations
	if err := f.client.Update(ctx, stored); err != nil {
		t.Fatalf("failed to update ordinal 0 TLS secret: %v", err)
	}

	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("rotation reconcile failed: %v", err)
	}
	dep0After := &apps.Deployment{}
	dep1After := &apps.Deployment{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, dep0After); err != nil {
		t.Fatalf("failed to get ordinal 0 Deployment after rotation: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, dep1After); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment after rotation: %v", err)
	}
	hash0After := dep0After.Spec.Template.Annotations[tlsContentHashKey]
	hash1After := dep1After.Spec.Template.Annotations[tlsContentHashKey]
	if hash0After == hash0Before {
		t.Error("ordinal 0 Deployment must roll after its TLS secret changes")
	}
	if hash1After != hash1Before {
		t.Error("ordinal 1 Deployment must NOT roll when only ordinal 0's TLS secret changes")
	}
}

func TestOrdinalScaleDownWaitsForTerminationBeforeDeletingResources(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("initial reconcile failed: %v", err)
	}
	// Mark ordinal 1 as still serving one ready replica.
	dep1 := &apps.Deployment{}
	key1 := types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}
	if err := f.client.Get(ctx, key1, dep1); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	dep1.Status.Replicas = 1
	dep1.Status.ReadyReplicas = 1
	if err := f.client.Status().Update(ctx, dep1); err != nil {
		t.Fatalf("failed to update ordinal 1 Deployment status: %v", err)
	}

	// Scale the CR to a single replica: it leaves ordinal mode and ordinal 1
	// must drain before its Service/Secret/Deployment are removed.
	current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.client.Get(ctx, req.NamespacedName, current); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	current.Spec.Replicas = ptr.To(int32(1))
	if err := f.client.Update(ctx, current); err != nil {
		t.Fatalf("failed to update CR replicas: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("scale-down reconcile failed: %v", err)
	}
	if err := f.client.Get(ctx, key1, dep1); err != nil {
		t.Fatalf("ordinal 1 Deployment disappeared before termination: %v", err)
	}
	if dep1.Spec.Replicas == nil || *dep1.Spec.Replicas != 0 {
		t.Errorf("ordinal 1 Deployment spec.replicas = %v, want 0", dep1.Spec.Replicas)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Secret{}); err != nil {
		t.Errorf("ordinal 1 TLS secret must remain while its pod is still ready: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Service{}); err != nil {
		t.Errorf("ordinal 1 headless Service must remain while its pod is still ready: %v", err)
	}

	// Still ready: another reconcile must keep waiting.
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second scale-down reconcile failed: %v", err)
	}
	if err := f.client.Get(ctx, key1, dep1); err != nil {
		t.Fatalf("ordinal 1 Deployment disappeared while still ready: %v", err)
	}

	// Once terminated, resources are removed.
	dep1.Status.Replicas = 0
	dep1.Status.ReadyReplicas = 0
	if err := f.client.Status().Update(ctx, dep1); err != nil {
		t.Fatalf("failed to mark ordinal 1 terminated: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("termination cleanup reconcile failed: %v", err)
	}
	if err := f.client.Get(ctx, key1, &apps.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal 1 Deployment should be deleted after termination, got %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal 1 TLS secret should be deleted after termination, got %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Service{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal 1 headless Service should be deleted after termination, got %v", err)
	}

	// Continuing to reconcile drains ordinal 0 and converges on the single
	// Deployment shape for replicas=1.
	for i := 0; i < 8; i++ {
		if _, err := f.r.Reconcile(ctx, req); err != nil {
			t.Fatalf("post-scale-down reconcile %d failed: %v", i+1, err)
		}
	}
	single := &apps.Deployment{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, single); err != nil {
		t.Fatalf("single Deployment was not created after scaling to one replica: %v", err)
	}
	if single.Spec.Replicas == nil || *single.Spec.Replicas != 1 {
		t.Errorf("single Deployment replicas = %v, want 1", single.Spec.Replicas)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal 0 Deployment should be deleted after scaling to one replica, got %v", err)
	}
}

func TestOrdinalScaleUpCreatesNewOrdinalWithoutRollingExisting(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	for i := 0; i < 3; i++ {
		if _, err := f.r.Reconcile(ctx, req); err != nil {
			t.Fatalf("initial reconcile %d failed: %v", i+1, err)
		}
	}
	before := map[int]string{}
	for _, i := range []int{0, 1} {
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		before[i] = dep.ResourceVersion
	}
	current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.client.Get(ctx, req.NamespacedName, current); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	current.Spec.Replicas = ptr.To(int32(3))
	if err := f.client.Update(ctx, current); err != nil {
		t.Fatalf("failed to update CR replicas: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("scale-up reconcile failed: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 2), Namespace: f.inst.Namespace}, &apps.Deployment{}); err != nil {
		t.Fatalf("scale-up must create ordinal 2 Deployment: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, 2), Namespace: f.inst.Namespace}, &corev1.Secret{}); err != nil {
		t.Fatalf("scale-up must create ordinal 2 TLS Secret: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 2), Namespace: f.inst.Namespace}, &corev1.Service{}); err != nil {
		t.Fatalf("scale-up must create ordinal 2 headless Service: %v", err)
	}
	for _, i := range []int{0, 1} {
		dep := &apps.Deployment{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, i), Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment after scale-up: %v", i, err)
		}
		if dep.ResourceVersion != before[i] {
			t.Errorf("scale-up rolled existing ordinal %d Deployment (resourceVersion %s -> %s)", i, before[i], dep.ResourceVersion)
		}
	}
}

func TestSingleReplicaHTTPSAndPlainMultiReplicaKeepSingleDeploymentShape(t *testing.T) {
	t.Run("single-replica HTTPS", func(t *testing.T) {
		f := newOrdinalTestFixture(t, 1)
		req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
		if _, err := f.r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile failed: %v", err)
		}
		if err := f.client.Get(context.Background(), types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, &apps.Deployment{}); err != nil {
			t.Fatalf("single Deployment not created for single-replica HTTPS: %v", err)
		}
		if err := f.client.Get(context.Background(), types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
			t.Errorf("ordinal Deployment must not exist for single-replica HTTPS, got %v", err)
		}
	})

	t.Run("plain HTTP multi-replica", func(t *testing.T) {
		f := newOrdinalTestFixture(t, 2)
		f.inst.Spec.SecureHTTP = false
		if err := f.client.Update(context.Background(), f.inst); err != nil {
			t.Fatalf("failed to update CR: %v", err)
		}
		req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
		if _, err := f.r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile failed: %v", err)
		}
		dep := &apps.Deployment{}
		if err := f.client.Get(context.Background(), types.NamespacedName{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace}, dep); err != nil {
			t.Fatalf("single Deployment not created for plain HTTP multi-replica: %v", err)
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 2 {
			t.Errorf("single Deployment replicas = %v, want 2", dep.Spec.Replicas)
		}
		if err := f.client.Get(context.Background(), types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, &apps.Deployment{}); !apierrors.IsNotFound(err) {
			t.Errorf("ordinal Deployment must not exist for plain HTTP multi-replica, got %v", err)
		}
	})
}

func TestOrdinalCertificateReadyConvergesWithPerOrdinalDerivedJKS(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newCertManagerInstance()
	inst.Spec.Replicas = ptr.To(int32(2))
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	clusterCA, err := testutil.GenerateClusterCACert("ORDINAL-CM")
	if err != nil {
		t.Fatalf("failed to generate cluster CA: %v", err)
	}
	objs := []client.Object{
		inst,
		newTestKafkaCR("kafka-cluster", inst.Namespace),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCASuffix, Namespace: inst.Namespace}, Data: map[string][]byte{"ca.crt": []byte(clusterCA.CACertPEM)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCAKeySuffix, Namespace: inst.Namespace}, Data: map[string][]byte{"ca.key": []byte(clusterCA.CAKeyPEM)}},
	}
	for i := 0; i < 2; i++ {
		user, err := testutil.GenerateTestUserCert(ca, "")
		if err != nil {
			t.Fatalf("failed to generate ordinal cert: %v", err)
		}
		desired, err := desiredCertificateForOrdinal(inst, i)
		if err != nil {
			t.Fatalf("failed to render desired ordinal Certificate: %v", err)
		}
		if err := ctrl.SetControllerReference(inst, desired, scheme); err != nil {
			t.Fatalf("failed to set Certificate owner: %v", err)
		}
		_ = unstructuredSetNestedSlice(desired.Object, []interface{}{map[string]interface{}{
			"type":   "Ready",
			"status": "True",
		}}, "status", "conditions")
		objs = append(objs, desired, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: certManagerTLSSecretNameForOrdinal(inst, i), Namespace: inst.Namespace},
			Type:       corev1.SecretTypeTLS,
			Data: map[string][]byte{
				"tls.crt": []byte(user.UserCertPEM),
				"tls.key": []byte(user.UserKeyPEM),
				"ca.crt":  []byte(ca.CACertPEM),
			},
		})
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("ordinal cert-manager reconcile failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		dep := &apps.Deployment{}
		if err := c.Get(ctx, types.NamespacedName{Name: ordinalResourceName(inst, i), Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("ordinal %d Deployment not created: %v", i, err)
		}
		derived := ordinalDerivedJKSSecretName(inst, i)
		if err := c.Get(ctx, types.NamespacedName{Name: derived, Namespace: inst.Namespace}, &corev1.Secret{}); err != nil {
			t.Errorf("derived JKS secret %s not created: %v", derived, err)
		}
		if got := restAPITLSVolumeSecretName(dep); got != derived {
			t.Errorf("ordinal %d Deployment mounts %q, want derived JKS %q", i, got, derived)
		}
	}

	// Rotating one ordinal's cert-manager secret must roll only that ordinal.
	before := map[int]string{}
	for i := 0; i < 2; i++ {
		dep := &apps.Deployment{}
		if err := c.Get(ctx, types.NamespacedName{Name: ordinalResourceName(inst, i), Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment: %v", i, err)
		}
		before[i] = dep.Spec.Template.Annotations[tlsContentHashKey]
	}
	newUser, err := testutil.GenerateTestUserCert(ca, "")
	if err != nil {
		t.Fatalf("failed to generate replacement cert: %v", err)
	}
	secret0 := &corev1.Secret{}
	if err := c.Get(ctx, types.NamespacedName{Name: certManagerTLSSecretNameForOrdinal(inst, 0), Namespace: inst.Namespace}, secret0); err != nil {
		t.Fatalf("failed to get ordinal 0 cert-manager secret: %v", err)
	}
	secret0.Data["tls.crt"] = []byte(newUser.UserCertPEM)
	secret0.Data["tls.key"] = []byte(newUser.UserKeyPEM)
	if err := c.Update(ctx, secret0); err != nil {
		t.Fatalf("failed to rotate ordinal 0 cert-manager secret: %v", err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("ordinal cert-manager rotation reconcile failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		dep := &apps.Deployment{}
		if err := c.Get(ctx, types.NamespacedName{Name: ordinalResourceName(inst, i), Namespace: inst.Namespace}, dep); err != nil {
			t.Fatalf("failed to get ordinal %d Deployment after rotation: %v", i, err)
		}
		got := dep.Spec.Template.Annotations[tlsContentHashKey]
		if i == 0 && got == before[i] {
			t.Error("ordinal 0 Deployment must roll after its cert-manager secret rotates")
		}
		if i == 1 && got != before[i] {
			t.Error("ordinal 1 Deployment must not roll when only ordinal 0's cert-manager secret rotates")
		}
	}
}
