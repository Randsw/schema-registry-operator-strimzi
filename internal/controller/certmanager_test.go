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
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	eventsfake "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func newCertManagerInstance() *strimziregistryoperatorv1beta1.StrimziSchemaRegistry {
	inst := newTestInstance()
	inst.UID = "cm-uid"
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Spec.Certificate = &strimziregistryoperatorv1beta1.CertificateConfig{
		IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "test-issuer", Kind: "ClusterIssuer"},
	}
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	return inst
}

func TestDesiredCertificate(t *testing.T) {
	inst := newCertManagerInstance()
	inst.Spec.Certificate.Duration = &metav1.Duration{Duration: 100 * time.Hour}
	inst.Spec.Certificate.RenewBefore = &metav1.Duration{Duration: 20 * time.Hour}
	inst.Spec.Certificate.DNSNames = []string{"extra.example.com", inst.Name}

	cert, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cert.GetName() != inst.Name || cert.GetNamespace() != inst.Namespace {
		t.Errorf("expected Certificate %s/%s, got %s/%s", inst.Namespace, inst.Name, cert.GetNamespace(), cert.GetName())
	}
	spec, _, err := unstructured.NestedMap(cert.Object, "spec")
	if err != nil {
		t.Fatalf("failed to read the desired spec: %v", err)
	}
	if got := spec["secretName"]; got != inst.Name+"-cm-tls" {
		t.Errorf("expected secretName %q, got %v", inst.Name+"-cm-tls", got)
	}
	issuer, _ := spec["issuerRef"].(map[string]interface{})
	if issuer["name"] != "test-issuer" || issuer["kind"] != "ClusterIssuer" {
		t.Errorf("unexpected issuerRef: %v", issuer)
	}
	if spec["duration"] != "100h0m0s" || spec["renewBefore"] != "20h0m0s" {
		t.Errorf("unexpected duration/renewBefore: %v / %v", spec["duration"], spec["renewBefore"])
	}
	dns, _ := spec["dnsNames"].([]interface{})
	want := []string{
		"test-sr",
		"test-sr.default",
		"test-sr.default.svc",
		"test-sr.default.svc.cluster.local",
		"extra.example.com",
	}
	if len(dns) != len(want) {
		t.Fatalf("expected SANs %v, got %v", want, dns)
	}
	for i, name := range want {
		if dns[i] != name {
			t.Errorf("SAN %d: expected %q, got %v", i, name, dns[i])
		}
	}
}

func TestReconcileCertificateUpdatesDriftAndRefusesForeignOwner(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	inst := newCertManagerInstance()

	desired, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("failed to render the desired Certificate: %v", err)
	}
	existing := desired.DeepCopy()
	if err := ctrl.SetControllerReference(inst, existing, scheme); err != nil {
		t.Fatalf("failed to set the owner reference: %v", err)
	}
	spec, _, _ := unstructured.NestedMap(existing.Object, "spec")
	spec["dnsNames"] = []interface{}{"stale.example.com"}
	_ = unstructured.SetNestedMap(existing.Object, spec, "spec")

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	ready, err := r.reconcileCertificate(context.Background(), inst, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ready {
		t.Error("a Certificate without a Ready condition must not be reported ready")
	}
	refreshed := &unstructured.Unstructured{}
	refreshed.SetGroupVersionKind(certManagerCertificateGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, refreshed); err != nil {
		t.Fatalf("failed to get the Certificate: %v", err)
	}
	refreshedSpec, _, _ := unstructured.NestedMap(refreshed.Object, "spec")
	refreshedDNS, _ := refreshedSpec["dnsNames"].([]interface{})
	if len(refreshedDNS) != 4 || refreshedDNS[0] != "test-sr" {
		t.Errorf("expected the drifted SANs to be corrected, got %v", refreshedDNS)
	}

	foreign := desired.DeepCopy()
	foreign.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "example.com/v1",
		Kind:       "Foreign",
		Name:       "someone-else",
		UID:        "foreign-uid",
		Controller: ptr.To(true),
	}})
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(foreign).Build()
	r2 := &StrimziSchemaRegistryReconciler{Client: c2, Scheme: scheme}
	_, err = r2.reconcileCertificate(context.Background(), inst, logr.Logger{})
	if err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("expected a foreign-owned Certificate to be refused, got %v", err)
	}
}

func TestCertificateNotReadyGatesReconciliation(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	inst := newCertManagerInstance()

	desired, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("failed to render the desired Certificate: %v", err)
	}
	// Cert-manager has not issued: no Ready condition.
	cert := desired.DeepCopy()
	if err := ctrl.SetControllerReference(inst, cert, scheme); err != nil {
		t.Fatalf("failed to set the owner reference: %v", err)
	}
	recorder := eventsfake.NewFakeRecorder(16)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, cert).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}

	result, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("expected no error while cert-manager is issuing, got %v", err)
	}
	if result.RequeueAfter != time.Minute {
		t.Errorf("expected the 1m fallback requeue while the Certificate watch is unregistered, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if stored.Status.Status != "NotReady" {
		t.Errorf("expected NotReady, got %q", stored.Status.Status)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "CertificateNotReady" {
		t.Fatalf("expected Ready=False/CertificateNotReady, got %+v", ready)
	}
	certReady := meta.FindStatusCondition(stored.Status.Conditions, "CertificateReady")
	if certReady == nil || certReady.Status != metav1.ConditionFalse {
		t.Fatalf("expected a CertificateReady=False condition, got %+v", certReady)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, &appsv1.Deployment{}); err == nil {
		t.Error("expected no Deployment before the Certificate is Ready")
	}

	// Once the Certificate watch is registered the watch re-triggers
	// reconciliation on issuance, so no fallback requeue is needed.
	r.certManagerWatchRegistered = true
	result, err = r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("expected no error while cert-manager is issuing, got %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected no requeue with the Certificate watch registered, got %v", result.RequeueAfter)
	}
}

func TestCertManagerUnavailableStatus(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	inst := newCertManagerInstance()
	recorder := eventsfake.NewFakeRecorder(16)

	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if u, ok := obj.(*unstructured.Unstructured); ok && u.GroupVersionKind() == certManagerCertificateGVK {
					return noMatch
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: recorder}

	result, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("a missing cert-manager CRD must not be a reconcile error, got %v", err)
	}
	if result.RequeueAfter != 5*time.Minute {
		t.Errorf("expected the low-frequency 5m requeue, got %v", result.RequeueAfter)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Reason != "CertManagerUnavailable" {
		t.Fatalf("expected Ready=False/CertManagerUnavailable, got %+v", ready)
	}
	select {
	case event := <-recorder.Events:
		if !strings.Contains(event, "CertManagerUnavailable") {
			t.Errorf("unexpected event %q", event)
		}
	default:
		t.Fatal("expected one Warning event for the missing cert-manager CRD")
	}
}

func TestCertificateReadyConvergesWithDerivedJKS(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newCertManagerInstance()
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate a CA: %v", err)
	}
	user, err := testutil.GenerateTestUserCert(ca, "")
	if err != nil {
		t.Fatalf("failed to generate the certificate: %v", err)
	}

	desired, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("failed to render the desired Certificate: %v", err)
	}
	if err := ctrl.SetControllerReference(inst, desired, scheme); err != nil {
		t.Fatalf("failed to set the owner reference: %v", err)
	}
	_ = unstructured.SetNestedSlice(desired.Object, []interface{}{map[string]interface{}{
		"type":   "Ready",
		"status": "True",
	}}, "status", "conditions")

	cmSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      certManagerTLSSecretName(inst),
			Namespace: inst.Namespace,
			Annotations: map[string]string{
				"cert-manager.io/certificate-name": inst.Name,
			},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			"tls.crt": []byte(user.UserCertPEM),
			"tls.key": []byte(user.UserKeyPEM),
			"ca.crt":  []byte(ca.CACertPEM),
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), desired, cmSecret).
		WithStatusSubresource(inst, &appsv1.Deployment{}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme, Recorder: eventsfake.NewFakeRecorder(16)}

	result, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
	})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if result.RequeueAfter != time.Second {
		t.Errorf("expected the Deployment creation requeue, got %v", result.RequeueAfter)
	}
	dep := &appsv1.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name + deploySuffix, Namespace: inst.Namespace}, dep); err != nil {
		t.Fatalf("expected a Deployment once the Certificate is Ready: %v", err)
	}
	derived := derivedJKSSecretNameFor(inst, certManagerTLSSecretName(inst))
	var mounted string
	for _, volume := range dep.Spec.Template.Spec.Volumes {
		if volume.Secret != nil && volume.Name == restAPITLSVolumeName {
			mounted = volume.Secret.SecretName
		}
	}
	if mounted != derived {
		t.Errorf("expected the derived JKS secret %q to be mounted, got %q", derived, mounted)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Name: derived, Namespace: inst.Namespace}, &corev1.Secret{}); err != nil {
		t.Errorf("expected the derived JKS secret to be created: %v", err)
	}

	// Without the Certificate watch (cert-manager installed after startup),
	// validation schedules a fallback recheck even after Certificate readiness.
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get CR: %v", err)
	}
	r.certManagerWatchRegistered = false
	validated, _, done, err := r.validateSpec(context.Background(), stored, stored.Status.DeepCopy(), logr.Logger{})
	if err != nil || done || validated == nil {
		t.Fatalf("validateSpec failed: validated=%v done=%v err=%v", validated, done, err)
	}
	if validated.certManagerFallbackCheck <= 0 {
		t.Error("expected a fallback recheck when the Certificate watch is unavailable even after readiness")
	}
	r.certManagerWatchRegistered = true
	validated, _, done, err = r.validateSpec(context.Background(), stored, stored.Status.DeepCopy(), logr.Logger{})
	if err != nil || done || validated == nil {
		t.Fatalf("validateSpec with watch failed: validated=%v done=%v err=%v", validated, done, err)
	}
	if validated.certManagerFallbackCheck != 0 {
		t.Errorf("expected no fallback recheck with Certificate watch registered, got %v", validated.certManagerFallbackCheck)
	}
}

func TestMapCertificateToRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newCertManagerInstance()
	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	cert, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("failed to render the Certificate: %v", err)
	}
	if err := ctrl.SetControllerReference(inst, cert, scheme); err != nil {
		t.Fatalf("failed to set the owner reference: %v", err)
	}
	requests := r.mapCertificateToRequests(context.Background(), cert)
	if len(requests) != 1 || requests[0].Name != inst.Name || requests[0].Namespace != inst.Namespace {
		t.Fatalf("expected one request for %s/%s, got %v", inst.Namespace, inst.Name, requests)
	}

	unowned, _ := desiredCertificate(inst)
	if requests := r.mapCertificateToRequests(context.Background(), unowned); len(requests) != 0 {
		t.Errorf("expected no requests for an unowned Certificate, got %v", requests)
	}

	foreign, _ := desiredCertificate(inst)
	foreign.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "example.com/v1",
		Kind:       "Foreign",
		Name:       "someone-else",
		UID:        "foreign-uid",
		Controller: ptr.To(true),
	}})
	if requests := r.mapCertificateToRequests(context.Background(), foreign); len(requests) != 0 {
		t.Errorf("expected no requests for a foreign-owned Certificate, got %v", requests)
	}
}

// TestCertManagerSecretShapeAccepted guards the Layer-0 promise: a secret
// shaped exactly like cert-manager's output (type kubernetes.io/tls, tls.crt +
// tls.key + ca.crt, certificate-name annotation) is accepted by the existing
// PEM validation and detected by the conversion pipeline.
func TestCertManagerSecretShapeAccepted(t *testing.T) {
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate a CA: %v", err)
	}
	user, err := testutil.GenerateTestUserCert(ca, "")
	if err != nil {
		t.Fatalf("failed to generate a certificate: %v", err)
	}

	inst := newCertManagerInstance()
	inst.Spec.TLSSecretName = certManagerTLSSecretName(inst)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      certManagerTLSSecretName(inst),
			Namespace: inst.Namespace,
			Annotations: map[string]string{
				"cert-manager.io/certificate-name": inst.Name,
			},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			"tls.crt": []byte(user.UserCertPEM),
			"tls.key": []byte(user.UserKeyPEM),
			"ca.crt":  []byte(ca.CACertPEM),
		},
	}
	if !isPEMTLSSecret(secret) {
		t.Fatal("expected the cert-manager-shaped secret to be detected as PEM")
	}
	if msg := validateUserTLSSecret(inst, secret); msg != "" {
		t.Errorf("expected the cert-manager-shaped secret to be accepted, got %q", msg)
	}
}

func TestCertManagerHelpers(t *testing.T) {
	// Unwrap must expose the underlying API error so errors.Is/As keep working.
	cause := errors.New("no matches for kind")
	err := newCertManagerUnavailableError(cause)
	if !errors.Is(err, cause) {
		t.Errorf("expected the unavailable error to unwrap to its cause, got %v", err)
	}

	r := &StrimziSchemaRegistryReconciler{}
	if r.certManagerWatchMapper() == nil {
		t.Error("expected a non-nil cert-manager watch mapper")
	}

	inst := newTestInstance()
	if _, err := desiredCertificate(inst); err == nil {
		t.Error("expected an error when spec.certificate is unset")
	}

	malformed := &unstructured.Unstructured{Object: map[string]interface{}{
		"status": map[string]interface{}{"conditions": "not-a-slice"},
	}}
	if certificateIsReady(malformed) {
		t.Error("expected malformed status conditions to be treated as not Ready")
	}
}

func TestCertificateValidationError(t *testing.T) {
	inst := newCertManagerInstance()
	if msg := certificateValidationError(inst); msg != "" {
		t.Errorf("expected a valid certificate block, got %q", msg)
	}

	withTLS := newCertManagerInstance()
	withTLS.Spec.TLSSecretName = "user-tls"
	if msg := certificateValidationError(withTLS); !strings.Contains(msg, "mutually exclusive") {
		t.Errorf("expected the mutual-exclusion message, got %q", msg)
	}

	noHTTP := newCertManagerInstance()
	noHTTP.Spec.SecureHTTP = false
	if msg := certificateValidationError(noHTTP); !strings.Contains(msg, "requires spec.securehttp") {
		t.Errorf("expected the securehttp message, got %q", msg)
	}

	longName := newCertManagerInstance()
	longName.Name = strings.Repeat("a", 250)
	if msg := certificateValidationError(longName); !strings.Contains(msg, "253-character") {
		t.Errorf("expected the object-name limit message, got %q", msg)
	}

	plain := newTestInstance()
	if msg := certificateValidationError(plain); msg != "" {
		t.Errorf("expected no message without spec.certificate, got %q", msg)
	}
}

func TestDesiredCertificateSkipsEmptyAndDuplicateDNSNames(t *testing.T) {
	inst := newCertManagerInstance()
	inst.Spec.Certificate.DNSNames = []string{"", inst.Name, "extra.example.com"}
	cert, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	spec, _, _ := unstructured.NestedMap(cert.Object, "spec")
	dns, _ := spec["dnsNames"].([]interface{})
	if len(dns) != 5 {
		t.Errorf("expected the four default SANs plus one extra, got %v", dns)
	}
	for _, name := range dns {
		if name == "" {
			t.Errorf("expected empty DNS entries to be skipped, got %v", dns)
		}
	}

	malformed := &unstructured.Unstructured{Object: map[string]interface{}{
		"status": map[string]interface{}{"conditions": []interface{}{"not-a-map", map[string]interface{}{
			"type": "Ready", "status": "False",
		}}},
	}}
	if certificateIsReady(malformed) {
		t.Error("expected a non-Ready condition list to be treated as not Ready")
	}
}

func TestReconcileCertificateUpdateError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	inst := newCertManagerInstance()

	desired, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("failed to render the Certificate: %v", err)
	}
	if err := ctrl.SetControllerReference(inst, desired, scheme); err != nil {
		t.Fatalf("failed to set the owner reference: %v", err)
	}
	spec, _, _ := unstructured.NestedMap(desired.Object, "spec")
	spec["dnsNames"] = []interface{}{"stale.example.com"}
	_ = unstructured.SetNestedMap(desired.Object, spec, "spec")

	injected := errors.New("injected certificate update failure")
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(desired).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*unstructured.Unstructured); ok {
					return injected
				}
				return cl.Update(ctx, obj, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	if _, err := r.reconcileCertificate(context.Background(), inst, logr.Logger{}); !errors.Is(err, injected) {
		t.Errorf("expected the injected update error, got %v", err)
	}
}

func TestPatchStatusIfChangedError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Status.Status = "NotReady"
	origStatus := (&strimziregistryoperatorv1beta1.StrimziSchemaRegistryStatus{}).DeepCopy()

	injected := errors.New("injected status patch failure")
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
				return injected
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	if err := r.patchStatusIfChanged(context.Background(), inst, origStatus); !errors.Is(err, injected) {
		t.Errorf("expected the injected patch error, got %v", err)
	}
}
