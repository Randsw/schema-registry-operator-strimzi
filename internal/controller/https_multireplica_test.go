package controller

import (
	"bytes"
	"context"
	"crypto/x509"
	"testing"

	"github.com/go-logr/logr"
	"github.com/pavlo-v-chernykh/keystore-go/v4"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type ordinalTestFixture struct {
	inst    *strimziregistryoperatorv1beta1.StrimziSchemaRegistry
	cluster string
	ca      *testutil.TestCA
	scheme  *runtime.Scheme
	client  client.Client
	r       *StrimziSchemaRegistryReconciler
}

func newOrdinalTestFixture(t *testing.T, replicas int32) *ordinalTestFixture {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	_ = policyv1.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecurityProtocol = "PLAINTEXT"
	inst.Spec.Listener = "tls"
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = ""
	inst.Spec.Replicas = ptr.To(replicas)
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}

	ca, err := testutil.GenerateClusterCACert("ORDINAL-TEST")
	if err != nil {
		t.Fatalf("failed to generate cluster CA: %v", err)
	}
	caCertSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCASuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	caKeySecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster" + clusterCAKeySuffix, Namespace: inst.Namespace},
		Data:       map[string][]byte{"ca.key": []byte(ca.CAKeyPEM)},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace), caCertSecret, caKeySecret).
		WithStatusSubresource(inst, &apps.Deployment{}).
		Build()
	return &ordinalTestFixture{
		inst:    inst,
		cluster: "kafka-cluster",
		ca:      ca,
		scheme:  scheme,
		client:  c,
		r:       &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme},
	}
}

func decodeOrdinalJKSLeaf(t *testing.T, secret *corev1.Secret) *x509.Certificate {
	t.Helper()
	store := keystore.New()
	if err := store.Load(bytes.NewReader(secret.Data["tls-keystore.jks"]), secret.Data["keystore_password"]); err != nil {
		t.Fatalf("failed to decode JKS secret %s: %v", secret.Name, err)
	}
	for _, alias := range store.Aliases() {
		if !store.IsPrivateKeyEntry(alias) {
			continue
		}
		chain, err := store.GetPrivateKeyEntryCertificateChain(alias)
		if err != nil || len(chain) == 0 {
			t.Fatalf("failed to read private key chain: %v", err)
		}
		cert, err := x509.ParseCertificate(chain[0].Content)
		if err != nil {
			t.Fatalf("failed to parse leaf certificate: %v", err)
		}
		return cert
	}
	t.Fatalf("secret %s has no private key entry", secret.Name)
	return nil
}

func TestOrdinalTLSSecretsHaveDistinctKeysAndExpectedSANs(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	secret0, exists, err := f.r.createOrdinalTLSSecret(f.inst, ctx, logr.Logger{}, f.cluster, 0)
	if err != nil || exists {
		t.Fatalf("createOrdinalTLSSecret(0): exists=%v err=%v", exists, err)
	}
	secret1, exists, err := f.r.createOrdinalTLSSecret(f.inst, ctx, logr.Logger{}, f.cluster, 1)
	if err != nil || exists {
		t.Fatalf("createOrdinalTLSSecret(1): exists=%v err=%v", exists, err)
	}
	if secret0.Name != f.inst.Name+"-tls-0" || secret1.Name != f.inst.Name+"-tls-1" {
		t.Fatalf("unexpected secret names: %q, %q", secret0.Name, secret1.Name)
	}
	leaf0 := decodeOrdinalJKSLeaf(t, secret0)
	leaf1 := decodeOrdinalJKSLeaf(t, secret1)
	if bytes.Equal(leaf0.Raw, leaf1.Raw) || leaf0.SerialNumber.Cmp(leaf1.SerialNumber) == 0 {
		t.Fatal("ordinal certificates must be distinct")
	}
	shared := []string{f.inst.Name, f.inst.Name + ".default", f.inst.Name + ".default.svc", f.inst.Name + ".default.svc.cluster.local"}
	for i, leaf := range []*x509.Certificate{leaf0, leaf1} {
		ordinalName := ordinalResourceName(f.inst, i)
		want := append([]string{
			ordinalName,
			ordinalName + ".default",
			ordinalName + ".default.svc",
			ordinalName + ".default.svc.cluster.local",
		}, shared...)
		for _, dnsName := range want {
			found := false
			for _, got := range leaf.DNSNames {
				if got == dnsName {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("ordinal %d certificate is missing SAN %q (has %v)", i, dnsName, leaf.DNSNames)
			}
		}
		if err := leaf.CheckSignatureFrom(f.ca.CACert); err != nil {
			t.Errorf("ordinal %d certificate is not signed by the cluster CA: %v", i, err)
		}
	}
}

func TestDesiredCertificateForOrdinalDNSNames(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.Replicas = ptr.To(int32(2))
	inst.Spec.Certificate = &strimziregistryoperatorv1beta1.CertificateConfig{
		IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "issuer", Kind: "Issuer"},
		DNSNames:  []string{"extra.example.com"},
	}
	cert, err := desiredCertificateForOrdinal(inst, 1)
	if err != nil {
		t.Fatalf("desiredCertificateForOrdinal failed: %v", err)
	}
	if cert.GetName() != inst.Name+"-1" {
		t.Errorf("Certificate name = %q, want %q", cert.GetName(), inst.Name+"-1")
	}
	spec, _, _ := unstructuredNestedMap(cert.Object, "spec")
	if spec["secretName"] != inst.Name+"-cm-tls-1" {
		t.Errorf("Certificate secretName = %v, want %q", spec["secretName"], inst.Name+"-cm-tls-1")
	}
	dnsNames, _ := spec["dnsNames"].([]interface{})
	var got []string
	for _, d := range dnsNames {
		if s, ok := d.(string); ok {
			got = append(got, s)
		}
	}
	want := append(ordinalReplicaDNSNames(inst, 1), sharedServiceDNSNames(inst)...)
	want = append(want, "extra.example.com")
	if len(got) != len(want) {
		t.Fatalf("dnsNames = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("dnsNames[%d] = %q, want %q (all: %v)", i, got[i], want[i], got)
		}
	}
}

func unstructuredSetNestedSlice(obj map[string]interface{}, value []interface{}, fields ...string) error {
	// Minimal helper mirroring unstructured.SetNestedSlice for tests.
	cur := obj
	for i, field := range fields {
		if i == len(fields)-1 {
			cur[field] = value
			return nil
		}
		next, ok := cur[field].(map[string]interface{})
		if !ok {
			next = map[string]interface{}{}
			cur[field] = next
		}
		cur = next
	}
	return nil
}

func TestOrdinalUpdateStatusRequiresAllOrdinalsReady(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	ctx := context.Background()
	orig := f.inst.Status.DeepCopy()
	deps := []*apps.Deployment{
		{
			ObjectMeta: metav1.ObjectMeta{Name: ordinalResourceName(f.inst, 0), Namespace: f.inst.Namespace, Generation: 2},
			Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1)), Strategy: apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType}},
			Status:     apps.DeploymentStatus{Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, ObservedGeneration: 2},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: ordinalResourceName(f.inst, 1), Namespace: f.inst.Namespace, Generation: 2},
			Spec:       apps.DeploymentSpec{Replicas: ptr.To(int32(1)), Strategy: apps.DeploymentStrategy{Type: apps.RollingUpdateDeploymentStrategyType}},
			Status:     apps.DeploymentStatus{Replicas: 1, ReadyReplicas: 0, UpdatedReplicas: 1, ObservedGeneration: 2},
		},
	}
	if _, err := f.r.updateOrdinalStatus(ctx, f.inst, orig, logr.Logger{}, deps); err != nil {
		t.Fatalf("updateOrdinalStatus failed: %v", err)
	}
	ready := findCondition(f.inst, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "NotReady" {
		t.Fatalf("expected Ready=False/NotReady while one ordinal is unready, got %+v", ready)
	}
	if f.inst.Status.Replicas != 2 || f.inst.Status.ReadyReplicas != 1 {
		t.Errorf("status replicas = %d/%d, want 2/1", f.inst.Status.ReadyReplicas, f.inst.Status.Replicas)
	}
	if len(f.inst.Status.OrdinalReplicas) != 2 || !f.inst.Status.OrdinalReplicas[0].Ready || f.inst.Status.OrdinalReplicas[1].Ready {
		t.Errorf("ordinal statuses = %+v", f.inst.Status.OrdinalReplicas)
	}

	deps[1].Status.ReadyReplicas = 1
	if _, err := f.r.updateOrdinalStatus(ctx, f.inst, orig, logr.Logger{}, deps); err != nil {
		t.Fatalf("updateOrdinalStatus failed: %v", err)
	}
	ready = findCondition(f.inst, "Ready")
	if ready == nil || ready.Status != metav1.ConditionTrue || ready.Reason != "Ready" {
		t.Fatalf("expected Ready=True once all ordinals are ready, got %+v", ready)
	}
}

func findCondition(inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, condType string) *metav1.Condition {
	for i := range inst.Status.Conditions {
		if inst.Status.Conditions[i].Type == condType {
			return &inst.Status.Conditions[i]
		}
	}
	return nil
}

// unstructuredNestedMap is a tiny local wrapper kept here to avoid importing
// unstructured helpers just for two map lookups in the desired-certificate
// assertion.
func unstructuredNestedMap(obj map[string]interface{}, fields ...string) (map[string]interface{}, bool, error) {
	cur := obj
	for i, field := range fields {
		raw, ok := cur[field]
		if !ok {
			return nil, false, nil
		}
		if i == len(fields)-1 {
			m, ok := raw.(map[string]interface{})
			return m, ok, nil
		}
		next, ok := raw.(map[string]interface{})
		if !ok {
			return nil, false, nil
		}
		cur = next
	}
	return nil, false, nil
}

var _ = ctrl.Result{}

func ExpectSetControllerOwner(t *testing.T, f *ordinalTestFixture, obj client.Object) {
	t.Helper()
	if err := ctrl.SetControllerReference(f.inst, obj, f.scheme); err != nil {
		t.Fatalf("failed to set controller owner: %v", err)
	}
}
