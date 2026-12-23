package controller

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestOrdinalHeadlessServiceReconcileDriftAndForeignOwnership(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	logger := logr.Logger{}

	changed, err := f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 0, logger)
	if err != nil || !changed {
		t.Fatalf("first headless Service reconcile: changed=%v err=%v", changed, err)
	}
	changed, err = f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 0, logger)
	if err != nil || changed {
		t.Fatalf("steady headless Service reconcile: changed=%v err=%v", changed, err)
	}

	// API-server-defaulted fields on the live Service must not look like
	// drift: only operator-managed fields participate in the comparison.
	svcDefaulted := &corev1.Service{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, svcDefaulted); err != nil {
		t.Fatalf("failed to get headless Service: %v", err)
	}
	svcDefaulted.Spec.SessionAffinity = corev1.ServiceAffinityNone
	svcDefaulted.Spec.InternalTrafficPolicy = ptr.To(corev1.ServiceInternalTrafficPolicyCluster)
	svcDefaulted.Spec.IPFamilies = []corev1.IPFamily{corev1.IPv4Protocol}
	if err := f.client.Update(ctx, svcDefaulted); err != nil {
		t.Fatalf("failed to store API-defaulted Service fields: %v", err)
	}
	changed, err = f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 0, logger)
	if err != nil || changed {
		t.Fatalf("API-defaulted headless Service was treated as drifted: changed=%v err=%v", changed, err)
	}

	// Drift in selector/labels is converged in place.
	svc := &corev1.Service{}
	key := types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}
	if err := f.client.Get(ctx, key, svc); err != nil {
		t.Fatalf("failed to get headless Service: %v", err)
	}
	svc.Spec.Selector["app"] = "wrong"
	svc.Labels = map[string]string{"wrong": "true"}
	if err := f.client.Update(ctx, svc); err != nil {
		t.Fatalf("failed to drift headless Service: %v", err)
	}
	changed, err = f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 0, logger)
	if err != nil || !changed {
		t.Fatalf("drifted headless Service reconcile: changed=%v err=%v", changed, err)
	}

	// A non-headless Service with the ordinal name is recreated as headless.
	bad := buildOrdinalHeadlessService(f.inst, 1)
	bad.Spec.ClusterIP = "10.0.0.10"
	ExpectSetControllerOwner(t, f, bad)
	if err := f.client.Create(ctx, bad); err != nil {
		t.Fatalf("failed to seed non-headless Service: %v", err)
	}
	changed, err = f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 1, logger)
	if err != nil || !changed {
		t.Fatalf("non-headless Service reconcile: changed=%v err=%v", changed, err)
	}
	recreated := &corev1.Service{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, recreated); err != nil {
		t.Fatalf("failed to get recreated headless Service: %v", err)
	}
	if recreated.Spec.ClusterIP != corev1.ClusterIPNone {
		t.Errorf("recreated Service clusterIP = %q, want None", recreated.Spec.ClusterIP)
	}

	// A foreign-owned headless Service is refused.
	foreign := buildOrdinalHeadlessService(f.inst, 2)
	foreign.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: strimziregistryoperatorv1beta1.GroupVersion.String(),
		Kind:       "StrimziSchemaRegistry",
		Name:       "other",
		UID:        "other-uid",
		Controller: ptr.To(true),
	}}
	if err := f.client.Create(ctx, foreign); err != nil {
		t.Fatalf("failed to seed foreign Service: %v", err)
	}
	if _, err := f.r.reconcileOrdinalHeadlessService(ctx, f.inst, 2, logger); err == nil {
		t.Error("expected a foreign-owned headless Service to be refused")
	}

	// A foreign-owned legacy Deployment is refused by the transition cleanup.
	legacy := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace},
		Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1))},
	}
	legacy.OwnerReferences = foreign.OwnerReferences
	if err := f.client.Create(ctx, legacy); err != nil {
		t.Fatalf("failed to seed foreign legacy Deployment: %v", err)
	}
	if _, _, err := f.r.cleanupLegacySingleDeployment(ctx, f.inst, logger); err == nil {
		t.Error("expected a foreign-owned legacy Deployment to be refused")
	}
}

func TestCleanupLegacySingleDeploymentStateMachine(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	logger := logr.Logger{}
	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: f.inst.Name + deploySuffix, Namespace: f.inst.Namespace},
		Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(2))},
	}
	ExpectSetControllerOwner(t, f, dep)
	if err := f.client.Create(ctx, dep); err != nil {
		t.Fatalf("failed to seed legacy Deployment: %v", err)
	}

	handled, result, err := f.r.cleanupLegacySingleDeployment(ctx, f.inst, logger)
	if err != nil || !handled || result.RequeueAfter == 0 {
		t.Fatalf("expected legacy scale-down step: handled=%v result=%v err=%v", handled, result, err)
	}
	if err := f.client.Get(ctx, client.ObjectKeyFromObject(dep), dep); err != nil {
		t.Fatalf("failed to get legacy Deployment: %v", err)
	}
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		t.Fatalf("legacy Deployment replicas = %v, want 0", dep.Spec.Replicas)
	}
	dep.Status.Replicas = 1
	dep.Status.ReadyReplicas = 1
	if err := f.client.Status().Update(ctx, dep); err != nil {
		t.Fatalf("failed to update legacy Deployment status: %v", err)
	}
	handled, _, err = f.r.cleanupLegacySingleDeployment(ctx, f.inst, logger)
	if err != nil || !handled {
		t.Fatalf("expected wait for legacy termination: handled=%v err=%v", handled, err)
	}
	dep.Status.Replicas = 0
	dep.Status.ReadyReplicas = 0
	if err := f.client.Status().Update(ctx, dep); err != nil {
		t.Fatalf("failed to mark legacy Deployment terminated: %v", err)
	}
	handled, _, err = f.r.cleanupLegacySingleDeployment(ctx, f.inst, logger)
	if err != nil || !handled {
		t.Fatalf("expected legacy Deployment deletion: handled=%v err=%v", handled, err)
	}
	if err := f.client.Get(ctx, client.ObjectKeyFromObject(dep), &apps.Deployment{}); !apierrors.IsNotFound(err) {
		t.Errorf("legacy Deployment should be deleted, got %v", err)
	}
	handled, _, err = f.r.cleanupLegacySingleDeployment(ctx, f.inst, logger)
	if err != nil || handled {
		t.Errorf("expected no legacy work once gone: handled=%v err=%v", handled, err)
	}
}

func TestOrdinalTLSCertExpiryRecreatesAndRenewsPerOrdinalSecrets(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	for i := 0; i < 3; i++ {
		if _, err := f.r.Reconcile(ctx, req); err != nil {
			t.Fatalf("initial reconcile %d failed: %v", i+1, err)
		}
	}

	dep1Before := &apps.Deployment{}
	key1 := types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}
	if err := f.client.Get(ctx, key1, dep1Before); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	hash1Before := dep1Before.Spec.Template.Annotations[tlsContentHashKey]

	// Missing secret path: deleting ordinal 0's secret recreates it and rolls
	// only ordinal 0's Deployment.
	secret0Name := ordinalTLSSecretName(f.inst, 0)
	if err := f.client.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secret0Name, Namespace: f.inst.Namespace}}); err != nil {
		t.Fatalf("failed to delete ordinal 0 TLS secret: %v", err)
	}
	result, _, err := f.r.handleTLSCertExpiry(ctx, f.inst, logr.Logger{}, f.cluster)
	if err != nil {
		t.Fatalf("handleTLSCertExpiry missing-secret path failed: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a requeue after recreating the missing ordinal TLS secret")
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: secret0Name, Namespace: f.inst.Namespace}, &corev1.Secret{}); err != nil {
		t.Errorf("ordinal 0 TLS secret was not recreated: %v", err)
	}
	dep0After := &apps.Deployment{}
	key0 := types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}
	if err := f.client.Get(ctx, key0, dep0After); err != nil {
		t.Fatalf("failed to get ordinal 0 Deployment: %v", err)
	}
	if dep0After.Spec.Template.Annotations[tlsContentHashKey] == "" {
		t.Error("ordinal 0 Deployment should record the recreated secret content hash")
	}
	dep1After := &apps.Deployment{}
	if err := f.client.Get(ctx, key1, dep1After); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	if dep1After.Spec.Template.Annotations[tlsContentHashKey] != hash1Before {
		t.Error("recreating ordinal 0's TLS secret must not roll ordinal 1")
	}

	// CA rotation path: replace the cluster CA cert/key secrets; both ordinal
	// secrets are renewed and both Deployments roll.
	newCA, err := testutil.GenerateClusterCACert("ORDINAL-ROTATED")
	if err != nil {
		t.Fatalf("failed to generate rotated CA: %v", err)
	}
	caCertName := types.NamespacedName{Name: f.cluster + clusterCASuffix, Namespace: f.inst.Namespace}
	caCertSecret := &corev1.Secret{}
	if err := f.client.Get(ctx, caCertName, caCertSecret); err != nil {
		t.Fatalf("failed to get CA cert secret: %v", err)
	}
	caCertSecret.Data["ca.crt"] = []byte(newCA.CACertPEM)
	if err := f.client.Update(ctx, caCertSecret); err != nil {
		t.Fatalf("failed to rotate CA cert secret: %v", err)
	}
	caKeyName := types.NamespacedName{Name: f.cluster + clusterCAKeySuffix, Namespace: f.inst.Namespace}
	caKeySecret := &corev1.Secret{}
	if err := f.client.Get(ctx, caKeyName, caKeySecret); err != nil {
		t.Fatalf("failed to get CA key secret: %v", err)
	}
	caKeySecret.Data["ca.key"] = []byte(newCA.CAKeyPEM)
	if err := f.client.Update(ctx, caKeySecret); err != nil {
		t.Fatalf("failed to rotate CA key secret: %v", err)
	}
	result, _, err = f.r.handleTLSCertExpiry(ctx, f.inst, logr.Logger{}, f.cluster)
	if err != nil {
		t.Fatalf("handleTLSCertExpiry CA rotation failed: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a requeue after renewing ordinal TLS secrets for CA rotation")
	}
	for i := 0; i < 2; i++ {
		secret := &corev1.Secret{}
		if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, i), Namespace: f.inst.Namespace}, secret); err != nil {
			t.Fatalf("failed to get ordinal %d TLS secret: %v", i, err)
		}
		if err := validateManagedTLSSecret(secret); err != nil {
			t.Errorf("ordinal %d renewed secret invalid: %v", i, err)
		}
	}

	// Corrupt one secret's data (same source markers) -> invalid branch
	// regenerates it in place.
	secret1 := &corev1.Secret{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, 1), Namespace: f.inst.Namespace}, secret1); err != nil {
		t.Fatalf("failed to get ordinal 1 TLS secret: %v", err)
	}
	secret1.Data["tls-keystore.jks"] = []byte("corrupt")
	if err := f.client.Update(ctx, secret1); err != nil {
		t.Fatalf("failed to corrupt ordinal 1 TLS secret: %v", err)
	}
	result, _, err = f.r.handleTLSCertExpiry(ctx, f.inst, logr.Logger{}, f.cluster)
	if err != nil {
		t.Fatalf("handleTLSCertExpiry invalid-secret path failed: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a requeue after regenerating the invalid ordinal TLS secret")
	}
}

func TestDeleteOrdinalResourcesRemovesCertificateAndSecrets(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	f.inst.Spec.Certificate = &strimziregistryoperatorv1beta1.CertificateConfig{
		IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "issuer", Kind: "Issuer"},
	}
	ctx := context.Background()

	cert := certManagerCertificateForDeletion(f.inst, 1)
	ExpectSetControllerOwner(t, f, cert)
	if err := f.client.Create(ctx, cert); err != nil {
		t.Fatalf("failed to seed ordinal Certificate: %v", err)
	}
	for _, name := range []string{ordinalTLSSecretName(f.inst, 1), ordinalDerivedJKSSecretName(f.inst, 1)} {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: f.inst.Namespace}}
		ExpectSetControllerOwner(t, f, secret)
		if err := f.client.Create(ctx, secret); err != nil {
			t.Fatalf("failed to seed secret %s: %v", name, err)
		}
	}
	svc := buildOrdinalHeadlessService(f.inst, 1)
	ExpectSetControllerOwner(t, f, svc)
	if err := f.client.Create(ctx, svc); err != nil {
		t.Fatalf("failed to seed headless Service: %v", err)
	}
	if err := f.r.deleteOrdinalResources(ctx, f.inst, 1, logr.Logger{}); err != nil {
		t.Fatalf("deleteOrdinalResources failed: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Service{}); !apierrors.IsNotFound(err) {
		t.Errorf("headless Service should be deleted, got %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalTLSSecretName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal TLS secret should be deleted, got %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalDerivedJKSSecretName(f.inst, 1), Namespace: f.inst.Namespace}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal derived JKS secret should be deleted, got %v", err)
	}
	certCheck := certManagerCertificateForDeletion(f.inst, 1)
	if err := f.client.Get(ctx, client.ObjectKeyFromObject(certCheck), certCheck); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal Certificate should be deleted, got %v", err)
	}
}

func TestOrdinalDeploymentDriftUpdateAndSelectorRecreate(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}}
	for i := 0; i < 2; i++ {
		if _, err := f.r.Reconcile(ctx, req); err != nil {
			t.Fatalf("initial reconcile %d failed: %v", i+1, err)
		}
	}
	// Image change updates only the first ordinal Deployment per pass; the
	// next ordinal waits until ordinal 0's current generation is updated and
	// ready.
	current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.client.Get(ctx, req.NamespacedName, current); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	current.Spec.Template.Spec.Containers[0].Image = "confluentinc/cp-schema-registry:8.5.0"
	if err := f.client.Update(ctx, current); err != nil {
		t.Fatalf("failed to update CR image: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("image-change reconcile failed: %v", err)
	}
	dep0 := &apps.Deployment{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}, dep0); err != nil {
		t.Fatalf("failed to get ordinal 0 Deployment: %v", err)
	}
	if dep0.Spec.Template.Spec.Containers[0].Image != "confluentinc/cp-schema-registry:8.5.0" {
		t.Errorf("ordinal 0 image not updated: %q", dep0.Spec.Template.Spec.Containers[0].Image)
	}
	dep1 := &apps.Deployment{}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, dep1); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	if dep1.Spec.Template.Spec.Containers[0].Image != "confluentinc/cp-schema-registry:8.4.1" {
		t.Errorf("ordinal 1 image must not roll before ordinal 0 is ready, got %q", dep1.Spec.Template.Spec.Containers[0].Image)
	}
	// Mark ordinal 0's current generation complete; the next pass advances
	// ordinal 1.
	dep0.Status.ObservedGeneration = dep0.Generation
	dep0.Status.UpdatedReplicas = 1
	dep0.Status.ReadyReplicas = 1
	if err := f.client.Status().Update(ctx, dep0); err != nil {
		t.Fatalf("failed to mark ordinal 0 ready: %v", err)
	}
	if _, err := f.r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second image-change reconcile failed: %v", err)
	}
	if err := f.client.Get(ctx, types.NamespacedName{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace}, dep1); err != nil {
		t.Fatalf("failed to get ordinal 1 Deployment: %v", err)
	}
	if dep1.Spec.Template.Spec.Containers[0].Image != "confluentinc/cp-schema-registry:8.5.0" {
		t.Errorf("ordinal 1 image not updated after ordinal 0 ready: %q", dep1.Spec.Template.Spec.Containers[0].Image)
	}

	// Selector mismatch triggers delete-and-recreate of the ordinal Deployment.
	existing := &apps.Deployment{}
	key := types.NamespacedName{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace}
	if err := f.client.Get(ctx, key, existing); err != nil {
		t.Fatalf("failed to get ordinal 0 Deployment: %v", err)
	}
	existing.Spec.Selector.MatchLabels["broken"] = "selector"
	if err := f.client.Update(ctx, existing); err != nil {
		t.Fatalf("failed to store broken selector: %v", err)
	}
	inputs, err := f.r.prepareOrdinalWorkloadInputs(ctx, f.inst, logr.Logger{})
	if err != nil {
		t.Fatalf("failed to prepare inputs: %v", err)
	}
	tlsName, tlsVersion, tlsHash, _, err := f.r.ensureOrdinalTLSMaterial(ctx, f.inst, f.cluster, 0, logr.Logger{})
	if err != nil {
		t.Fatalf("failed to ensure ordinal TLS material: %v", err)
	}
	desired, _, err := f.r.desiredOrdinalDeployment(f.inst, 0, inputs, tlsName, tlsVersion, tlsHash, logr.Logger{})
	if err != nil {
		t.Fatalf("failed to build desired ordinal Deployment: %v", err)
	}
	recreated, created, changed, err := f.r.reconcileOrdinalDeployment(ctx, f.inst, 0, desired, logr.Logger{})
	if err != nil || !created || !changed || recreated == nil {
		t.Fatalf("selector recreate: created=%v changed=%v err=%v", created, changed, err)
	}
	check := &apps.Deployment{}
	if err := f.client.Get(ctx, key, check); err != nil {
		t.Fatalf("failed to get recreated Deployment: %v", err)
	}
	if _, broken := check.Spec.Selector.MatchLabels["broken"]; broken {
		t.Error("Broken selector label survived recreate")
	}
}

func TestOrdinalStatusPausedAndServingFailure(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	deps := []*apps.Deployment{
		{
			ObjectMeta: metav1.ObjectMeta{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace, Generation: 1},
			Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1)), Paused: true, Strategy: apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType}},
			Status:     apps.DeploymentStatus{Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: 1},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace, Generation: 1},
			Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1)), Strategy: apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType}},
			Status:     apps.DeploymentStatus{Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: 1},
		},
	}
	orig := f.inst.Status.DeepCopy()
	if _, err := f.r.updateOrdinalStatus(ctx, f.inst, orig, logr.Logger{}, deps); err != nil {
		t.Fatalf("updateOrdinalStatus paused failed: %v", err)
	}
	if cond := findCondition(f.inst, "Ready"); cond == nil || cond.Reason != "DeploymentPaused" {
		t.Fatalf("expected DeploymentPaused condition, got %+v", cond)
	}

	deps[0].Spec.Paused = false
	f.r.SchemaRegistryClient = &failingSchemaRegistryClient{}
	orig = f.inst.Status.DeepCopy()
	recheck, err := f.r.updateOrdinalStatus(ctx, f.inst, orig, logr.Logger{}, deps)
	if err != nil {
		t.Fatalf("updateOrdinalStatus serving failure failed: %v", err)
	}
	if !recheck.Failed || recheck.RecheckAfter == 0 {
		t.Errorf("expected failed serving outcome with recheck, got %+v", recheck)
	}
	if cond := findCondition(f.inst, "Ready"); cond == nil || cond.Reason != "ServingNotReady" {
		t.Fatalf("expected ServingNotReady condition, got %+v", cond)
	}
}

type failingSchemaRegistryClient struct{}

func (f *failingSchemaRegistryClient) GetMode(context.Context, string, *tls.Config) (string, error) {
	return "", fmt.Errorf("serving failure")
}
func (f *failingSchemaRegistryClient) GetConfig(context.Context, string, *tls.Config) (string, error) {
	return "", fmt.Errorf("serving failure")
}
func (f *failingSchemaRegistryClient) PutConfig(context.Context, string, string, *tls.Config) error {
	return fmt.Errorf("serving failure")
}

func TestOrdinalEnsureTLSMaterialCertManagerErrorBranches(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	f.inst.Spec.Certificate = &strimziregistryoperatorv1beta1.CertificateConfig{
		IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "issuer", Kind: "Issuer"},
	}
	_, _, _, _, err := f.r.ensureOrdinalTLSMaterial(ctx, f.inst, f.cluster, 0, logr.Logger{})
	if err == nil || !isDependencyNotReady(err) {
		t.Fatalf("expected a dependency-not-ready error for a missing cert-manager secret, got %v", err)
	}
	certName := certManagerTLSSecretNameForOrdinal(f.inst, 0)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: certName, Namespace: f.inst.Namespace},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{"tls.crt": []byte("not-a-cert")},
	}
	if err := f.client.Create(ctx, secret); err != nil {
		t.Fatalf("failed to create partial cert-manager secret: %v", err)
	}
	_, _, _, _, err = f.r.ensureOrdinalTLSMaterial(ctx, f.inst, f.cluster, 0, logr.Logger{})
	if err == nil || !strings.Contains(err.Error(), "missing required key") {
		t.Fatalf("expected missing-key validation error, got %v", err)
	}
	secret.Data["tls.key"] = []byte("not-a-key")
	if err := f.client.Update(ctx, secret); err != nil {
		t.Fatalf("failed to update invalid TLS secret: %v", err)
	}
	_, _, _, _, err = f.r.ensureOrdinalTLSMaterial(ctx, f.inst, f.cluster, 0, logr.Logger{})
	if err == nil {
		t.Fatal("expected an invalid PEM validation error")
	}
	if msg := validateOrdinalPEMTLSSecret(f.inst, 0, nil); !strings.Contains(msg, "not found") {
		t.Errorf("validateOrdinalPEMTLSSecret(nil) = %q", msg)
	}
	nonPEM := &corev1.Secret{Data: map[string][]byte{"other": []byte("x")}}
	if msg := validateOrdinalPEMTLSSecret(f.inst, 0, nonPEM); !strings.Contains(msg, "does not contain PEM") {
		t.Errorf("validateOrdinalPEMTLSSecret(non-PEM) = %q", msg)
	}
	badPEM := &corev1.Secret{Data: map[string][]byte{"tls.crt": []byte("not-a-cert"), "tls.key": []byte("not-a-key")}}
	if msg := validateOrdinalPEMTLSSecret(f.inst, 0, badPEM); msg == "" {
		t.Error("expected invalid PEM material to be rejected")
	}
}

func TestOrdinalScaleDownIgnoresForeignDeployment(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	foreign := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ordinalResourceName(f.inst, 5),
			Namespace: f.inst.Namespace,
			Labels:    map[string]string{"app": f.inst.Name},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: strimziregistryoperatorv1beta1.GroupVersion.String(),
				Kind:       "StrimziSchemaRegistry",
				Name:       "other",
				UID:        "other-uid",
				Controller: ptr.To(true),
			}},
		},
		Spec: apps.DeploymentSpec{Replicas: ptr.To(int32(1))},
	}
	if err := f.client.Create(ctx, foreign); err != nil {
		t.Fatalf("failed to seed foreign Deployment: %v", err)
	}
	handled, _, err := f.r.ordinalScaleDown(ctx, f.inst, 2, logr.Logger{})
	if err != nil || handled {
		t.Fatalf("expected foreign Deployment to be ignored: handled=%v err=%v", handled, err)
	}
}
