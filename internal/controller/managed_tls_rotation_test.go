package controller

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/go-logr/logr"
	"github.com/pavlo-v-chernykh/keystore-go/v4"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	apps "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func managedTLSRotationScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = apps.AddToScheme(scheme)
	return scheme
}

func managedTLSRotationDeployment(inst *strimziregistryoperatorv1beta1.StrimziSchemaRegistry, tlsSecret *corev1.Secret) *apps.Deployment {
	return &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
					tlsVersionKey:     tlsSecret.ResourceVersion,
					tlsContentHashKey: secretDataHash(tlsSecret),
				}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
			},
		},
	}
}

func managedTLSRotationLeafSignedBy(t *testing.T, tlsSecret *corev1.Secret, caPEM []byte) bool {
	t.Helper()
	store := keystore.New()
	if err := store.Load(bytes.NewReader(tlsSecret.Data["tls-keystore.jks"]), tlsSecret.Data["keystore_password"]); err != nil {
		t.Fatalf("failed to decode the managed TLS keystore: %v", err)
	}
	var leaf *x509.Certificate
	for _, alias := range store.Aliases() {
		if !store.IsPrivateKeyEntry(alias) {
			continue
		}
		chain, err := store.GetPrivateKeyEntryCertificateChain(alias)
		if err != nil || len(chain) == 0 {
			t.Fatalf("failed to read the private key certificate chain: %v", err)
		}
		leaf, err = x509.ParseCertificate(chain[0].Content)
		if err != nil {
			t.Fatalf("failed to parse the leaf certificate: %v", err)
		}
	}
	if leaf == nil {
		t.Fatal("the managed TLS keystore has no private key entry")
	}
	block, _ := pem.Decode(caPEM)
	if block == nil {
		t.Fatal("failed to decode the CA certificate PEM")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("failed to parse the CA certificate: %v", err)
	}
	return leaf.CheckSignatureFrom(ca) == nil
}

func TestTLSCertKeyPublicationSkewConverges(t *testing.T) {
	for _, order := range []string{"cert-first", "key-first"} {
		t.Run(order, func(t *testing.T) {
			scheme := managedTLSRotationScheme(t)
			inst := newTestInstance()
			inst.Spec.SecureHTTP = true
			inst.Spec.TLSSecretName = ""
			oldCA, err := testutil.GenerateTestCA()
			if err != nil {
				t.Fatalf("failed to generate old CA: %v", err)
			}
			newCA, err := testutil.GenerateTestCA()
			if err != nil {
				t.Fatalf("failed to generate new CA: %v", err)
			}

			certSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "kafka-cluster" + clusterCASuffix,
					Namespace:       inst.Namespace,
					ResourceVersion: "1000",
				},
				Data: map[string][]byte{"ca.crt": []byte(oldCA.CACertPEM)},
			}
			keySecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "kafka-cluster" + clusterCAKeySuffix,
					Namespace:       inst.Namespace,
					ResourceVersion: "1001",
				},
				Data: map[string][]byte{"ca.key": []byte(oldCA.CAKeyPEM)},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, certSecret, keySecret).Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
			ctx := context.Background()

			tlsSecret, exists, err := r.createTLSSecret(inst, ctx, logr.Logger{}, "kafka-cluster")
			if err != nil || exists {
				t.Fatalf("failed to seed the managed TLS secret: exists=%v err=%v", exists, err)
			}
			if err := c.Create(ctx, tlsSecret); err != nil {
				t.Fatalf("failed to create the managed TLS secret: %v", err)
			}
			if err := c.Create(ctx, managedTLSRotationDeployment(inst, tlsSecret)); err != nil {
				t.Fatalf("failed to create the Deployment: %v", err)
			}
			before := &corev1.Secret{}
			if err := c.Get(ctx, types.NamespacedName{Name: tlsSecret.Name, Namespace: tlsSecret.Namespace}, before); err != nil {
				t.Fatalf("failed to get the seeded TLS secret: %v", err)
			}

			publishCert := func() {
				current := &corev1.Secret{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(certSecret), current); err != nil {
					t.Fatalf("failed to get the CA cert secret: %v", err)
				}
				current.Data["ca.crt"] = []byte(newCA.CACertPEM)
				if err := c.Update(ctx, current); err != nil {
					t.Fatalf("failed to publish the new CA certificate: %v", err)
				}
			}
			publishKey := func() {
				current := &corev1.Secret{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(keySecret), current); err != nil {
					t.Fatalf("failed to get the CA key secret: %v", err)
				}
				current.Data["ca.key"] = []byte(newCA.CAKeyPEM)
				if err := c.Update(ctx, current); err != nil {
					t.Fatalf("failed to publish the new CA key: %v", err)
				}
			}

			first, second := publishCert, publishKey
			if order == "key-first" {
				first, second = publishKey, publishCert
			}

			// The first half of the rotation must not publish a certificate
			// signed by mismatched material.
			first()
			if _, _, err := r.handleTLSCertExpiry(ctx, inst, logr.Logger{}, "kafka-cluster"); err == nil {
				t.Fatal("expected half-valid CA material to fail the renewal instead of publishing a half-valid leaf")
			}
			unchanged := &corev1.Secret{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(before), unchanged); err != nil {
				t.Fatalf("failed to get the TLS secret after the partial rotation: %v", err)
			}
			if unchanged.ResourceVersion != before.ResourceVersion {
				t.Error("expected the managed TLS secret to remain unchanged while only half the CA material rotated")
			}

			// The second half arrives through the watch pipeline; the natural
			// reconcile must now renew against the complete new CA.
			second()
			result, _, err := r.handleTLSCertExpiry(ctx, inst, logr.Logger{}, "kafka-cluster")
			if err != nil {
				t.Fatalf("expected the complete CA rotation to converge, got %v", err)
			}
			if result.RequeueAfter == 0 {
				t.Error("expected a requeue after renewing and rolling the TLS secret")
			}
			renewed := &corev1.Secret{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(before), renewed); err != nil {
				t.Fatalf("failed to get the renewed TLS secret: %v", err)
			}
			if err := validateManagedTLSSecret(renewed); err != nil {
				t.Errorf("expected the renewed TLS secret to validate, got %v", err)
			}
			if !managedTLSRotationLeafSignedBy(t, renewed, []byte(newCA.CACertPEM)) {
				t.Error("expected the renewed REST API leaf to be signed by the new CA")
			}
		})
	}
}

func TestManagedJKSSecretMetadataChangeDoesNotRoll(t *testing.T) {
	scheme := managedTLSRotationScheme(t)
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	user, err := testutil.GenerateTestUserCert(ca, "user-password")
	if err != nil {
		t.Fatalf("failed to generate user certificate: %v", err)
	}
	inst := newTestInstance()
	inst.Labels = map[string]string{strimziClusterLabel: "test-cluster"}
	auth := kafkaAuth{Protocol: "SSL", Mode: authMTLS, NeedsTruststore: true, NeedsKeystore: true}
	clusterCASecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster" + clusterCASuffix, Namespace: inst.Namespace, ResourceVersion: "1000"},
		Data:       map[string][]byte{"ca.crt": []byte(ca.CACertPEM)},
	}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name, Namespace: inst.Namespace, ResourceVersion: "2000"},
		Data: map[string][]byte{
			"ca.crt":        []byte(ca.CACertPEM),
			"user.crt":      []byte(user.UserCertPEM),
			"user.key":      []byte(user.UserKeyPEM),
			"user.p12":      user.PKCS12Data,
			"user.password": []byte(user.Password),
		},
	}
	seedClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, clusterCASecret, userSecret).Build()
	seed := &StrimziSchemaRegistryReconciler{Client: seedClient, Scheme: scheme}
	jks, created, err := seed.createMTLSSecret(inst, context.Background(), logr.Logger{}, "test-cluster", clusterCASecret, userSecret)
	if err != nil || !created {
		t.Fatalf("failed to build the managed JKS secret: created=%v err=%v", created, err)
	}
	deployment := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Spec: apps.DeploymentSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				jksVersionKey:     jks.ResourceVersion,
				jksContentHashKey: secretDataHash(jks),
			}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "confluent-sr"}}},
		}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, clusterCASecret.DeepCopy(), userSecret.DeepCopy(), deployment, jks).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	// A metadata-only update changes the Secret resourceVersion but not data.
	metadataOnly := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(jks), metadataOnly); err != nil {
		t.Fatalf("failed to get the managed JKS secret: %v", err)
	}
	metadataOnly.Labels = map[string]string{"example.com/reconciled": "true"}
	if err := c.Update(ctx, metadataOnly); err != nil {
		t.Fatalf("failed to apply the metadata-only update: %v", err)
	}
	result, err := r.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, "test-cluster", auth)
	if err != nil {
		t.Fatalf("unexpected error on the metadata-only reconcile: %v", err)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("expected a metadata-only Secret update to be a no-op, got requeue %v", result.RequeueAfter)
	}

	// The same handler must still detect real data corruption.
	corrupt := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(jks), corrupt); err != nil {
		t.Fatalf("failed to get the managed JKS secret: %v", err)
	}
	corrupt.Data["truststore.jks"][0] ^= 0xff
	if err := c.Update(ctx, corrupt); err != nil {
		t.Fatalf("failed to corrupt the managed JKS secret: %v", err)
	}
	result, err = r.handleMTLSSecretRotation(ctx, inst, logr.Logger{}, "test-cluster", auth)
	if err != nil {
		t.Fatalf("unexpected error repairing the corrupt secret: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Error("expected a data change to trigger repair and rollout")
	}
}

func TestSASLUserSecretMetadataChangeDoesNotRoll(t *testing.T) {
	scheme := managedTLSRotationScheme(t)
	inst := newTestInstance()
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name, Namespace: inst.Namespace, ResourceVersion: "100"},
		Data:       map[string][]byte{"password": []byte("pw"), "sasl.jaas.config": []byte("jaas")},
	}
	dep := &apps.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Name + deploySuffix, Namespace: inst.Namespace},
		Spec: apps.DeploymentSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				saslUserVersionKey:     "100",
				saslUserContentHashKey: secretDataHash(userSecret),
			}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "sr"}}},
		}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, userSecret, dep).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	metadataOnly := userSecret.DeepCopy()
	metadataOnly.ResourceVersion = "200"
	metadataOnly.Labels = map[string]string{"example.com/reconciled": "true"}
	changed, err := r.saslUserSecretChanged(context.Background(), inst, metadataOnly)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if changed {
		t.Error("expected a metadata-only SASL credential change not to roll the Deployment")
	}

	dataChanged := metadataOnly.DeepCopy()
	dataChanged.Data["password"] = []byte("rotated")
	changed, err = r.saslUserSecretChanged(context.Background(), inst, dataChanged)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Error("expected a real SASL credential change to roll the Deployment")
	}
}
