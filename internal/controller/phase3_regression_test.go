package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestCertificateReadyRequiresCurrentObservedGeneration(t *testing.T) {
	inst := newCertManagerInstance()
	cert, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("desiredCertificate: %v", err)
	}
	cert.SetGeneration(3)
	setConditions := func(observed int64) {
		_ = unstructured.SetNestedSlice(cert.Object, []interface{}{map[string]interface{}{
			"type":               "Ready",
			"status":             "True",
			"observedGeneration": observed,
		}}, "status", "conditions")
	}
	setConditions(2)
	if certificateIsReady(cert) {
		t.Error("stale Ready condition with observedGeneration 2 must not be accepted for generation 3")
	}
	setConditions(3)
	if !certificateIsReady(cert) {
		t.Error("Ready condition with current observedGeneration must be accepted")
	}
	_ = unstructured.SetNestedSlice(cert.Object, []interface{}{map[string]interface{}{
		"type": "Ready", "status": "True",
	}}, "status", "conditions")
	if certificateIsReady(cert) {
		t.Error("Ready condition without observedGeneration must not be accepted for a non-zero generation")
	}
}

func TestObsoleteCertificateCleanupDeletesOwnedOnly(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newCertManagerInstance()
	inst.Spec.Replicas = ptr1()
	owned, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("desiredCertificate: %v", err)
	}
	if err := ctrl.SetControllerReference(inst, owned, scheme); err != nil {
		t.Fatalf("set owner: %v", err)
	}
	foreign := owned.DeepCopy()
	foreign.SetName("foreign-cert")
	foreign.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "example.com/v1", Kind: "Foreign", Name: "other", UID: "uid", Controller: ptrBool(true),
	}})
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, owned, foreign).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	// Disable cert-manager: the previously owned Certificate is outside the
	// desired set and must be cleaned up, while foreign Certificates remain.
	inst.Spec.Certificate = nil
	r.gcObsoleteCertificates(context.Background(), inst, logr.Logger{})

	ownedCheck := &unstructured.Unstructured{}
	ownedCheck.SetGroupVersionKind(certManagerCertificateGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Name: owned.GetName(), Namespace: inst.Namespace}, ownedCheck); !apierrors.IsNotFound(err) {
		t.Errorf("obsolete owned Certificate should be deleted, got %v", err)
	}
	check := &unstructured.Unstructured{}
	check.SetGroupVersionKind(certManagerCertificateGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Name: "foreign-cert", Namespace: inst.Namespace}, check); err != nil {
		t.Errorf("foreign Certificate must not be deleted: %v", err)
	}
}

func TestDeleteOrdinalResourcesDeletesCertificateEvenWhenDisabled(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	f.inst.Spec.Certificate = nil
	cert := certManagerCertificateForDeletion(f.inst, 1)
	ExpectSetControllerOwner(t, f, cert)
	if err := f.client.Create(ctx, cert); err != nil {
		t.Fatalf("seed certificate: %v", err)
	}
	if err := f.r.deleteOrdinalResources(ctx, f.inst, 1, logr.Logger{}); err != nil {
		t.Fatalf("deleteOrdinalResources: %v", err)
	}
	check := certManagerCertificateForDeletion(f.inst, 1)
	if err := f.client.Get(ctx, types.NamespacedName{Name: check.GetName(), Namespace: check.GetNamespace()}, check); !apierrors.IsNotFound(err) {
		t.Errorf("ordinal Certificate should be deleted when spec.certificate is disabled, got %v", err)
	}
}

func TestStaleCertificateReadyRemovedWhenCertManagerDisabled(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.Certificate = nil
	inst.Status.Conditions = []metav1.Condition{{
		Type: "CertificateReady", Status: metav1.ConditionFalse, Reason: "CertificateNotReady",
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get CR: %v", err)
	}
	if cond := meta.FindStatusCondition(stored.Status.Conditions, "CertificateReady"); cond != nil {
		t.Errorf("stale CertificateReady condition must be removed when cert-manager is disabled, got %+v", cond)
	}
}

func TestResolveCustomClusterCASecret(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newTestInstance()
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	inst.Spec.Replicas = ptr1()
	inst.Spec.SecureHTTP = true
	raw := &unstructured.Unstructured{}
	raw.SetGroupVersionKind(kafkaSchemaGVK())
	raw.SetName("kafka-cluster")
	raw.SetNamespace(inst.Namespace)
	if err := unstructured.SetNestedMap(raw.Object, map[string]interface{}{
		"clusterCa": map[string]interface{}{
			"certificateAndKey": map[string]interface{}{"secretName": "custom-cluster-ca"},
		},
	}, "spec"); err != nil {
		t.Fatalf("set raw Kafka spec: %v", err)
	}
	ca, err := testutil.GenerateClusterCACert("CUSTOM-CA")
	if err != nil {
		t.Fatalf("generate CA: %v", err)
	}
	customCA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "custom-cluster-ca", Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM), "ca.key": []byte(ca.CAKeyPEM)},
	}
	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, customCA).Build()
	c := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind() == kafkaSchemaGVK() && key.Name == "kafka-cluster" {
				raw.DeepCopyInto(u)
				return nil
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	})
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	certName, keyName := r.resolveClusterCASecretNames(context.Background(), inst, "kafka-cluster")
	if certName != "custom-cluster-ca" || keyName != "custom-cluster-ca" {
		t.Fatalf("resolved names = %q/%q, want custom-cluster-ca both", certName, keyName)
	}
	secret, _, err := r.createTLSSecret(inst, context.Background(), logr.Logger{}, "kafka-cluster")
	if err != nil || secret == nil {
		t.Fatalf("createTLSSecret with custom cluster CA failed: secret=%v err=%v", secret, err)
	}
	if err := validateManagedTLSSecret(secret); err != nil {
		t.Errorf("generated TLS secret invalid with custom CA: %v", err)
	}
}

func TestRESTResponseBodyIsBounded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxRESTResponseBytes+1)))
	}))
	defer server.Close()
	_, err := NewHTTPSchemaRegistryClient().GetMode(context.Background(), server.URL, nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected bounded response error, got %v", err)
	}
}

func TestHTTPSchemaRegistryClientRejectsUnauthorizedAsAuthError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	_, err := NewHTTPSchemaRegistryClient().GetMode(context.Background(), server.URL, nil)
	if err == nil || !isSchemaRegistryAuthError(err) {
		t.Fatalf("expected auth error for 401, got %v", err)
	}
	other := errors.New("other")
	if isSchemaRegistryAuthError(other) {
		t.Error("non-HTTP error must not be classified as auth error")
	}
}

func kafkaSchemaGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "kafka.strimzi.io", Version: "v1", Kind: "Kafka"}
}

func ptr1() *int32         { v := int32(1); return &v }
func ptrBool(v bool) *bool { return &v }
