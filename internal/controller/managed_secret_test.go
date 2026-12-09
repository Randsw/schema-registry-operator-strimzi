package controller

import (
	"context"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestManagedSecretContentDigest(t *testing.T) {
	secret := &corev1.Secret{Data: map[string][]byte{
		"b": []byte("second"),
		"a": []byte("first"),
	}}
	first := managedSecretContentDigest(secret)
	if first != managedSecretContentDigest(secret.DeepCopy()) {
		t.Error("the content digest must be deterministic across map iteration order")
	}

	changed := secret.DeepCopy()
	changed.Data["a"] = []byte("changed")
	if first == managedSecretContentDigest(changed) {
		t.Error("changing a value must change the content digest")
	}

	stampManagedSecretDigest(secret)
	if secret.Annotations[managedSecretDigestKey] == "" {
		t.Fatal("expected stampManagedSecretDigest to record a digest")
	}
	if !managedSecretDigestIntact(secret) {
		t.Error("expected a freshly stamped secret to be intact")
	}
	secret.Data["a"] = []byte("tampered")
	if managedSecretDigestIntact(secret) {
		t.Error("expected tampered data to invalidate the recorded digest")
	}

	legacy := secret.DeepCopy()
	delete(legacy.Annotations, managedSecretDigestKey)
	if !managedSecretDigestIntact(legacy) {
		t.Error("a legacy secret without a digest must be accepted so it does not force a needless rollout")
	}
}

func TestValidateJKSMaterials(t *testing.T) {
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	cp := certprocessor.NewCertProcessor(logr.Logger{})
	truststore, truststorePassword, err := cp.CreateTruststore(context.Background(), ca.CACertPEM, "")
	if err != nil {
		t.Fatalf("failed to create truststore: %v", err)
	}

	valid := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
		Data: map[string][]byte{
			"truststore.jks":      truststore,
			"truststore_password": []byte(truststorePassword),
		},
	}
	if err := validateManagedTruststoreSecretData(valid); err != nil {
		t.Fatalf("expected a valid truststore to pass, got %v", err)
	}

	missing := valid.DeepCopy()
	delete(missing.Data, "truststore.jks")
	if err := validateManagedTruststoreSecretData(missing); err == nil || !strings.Contains(err.Error(), "truststore.jks") {
		t.Errorf("expected a missing keystore error, got %v", err)
	}

	missingPassword := valid.DeepCopy()
	delete(missingPassword.Data, "truststore_password")
	if err := validateManagedTruststoreSecretData(missingPassword); err == nil || !strings.Contains(err.Error(), "truststore_password") {
		t.Errorf("expected a missing password error, got %v", err)
	}

	wrongPassword := valid.DeepCopy()
	wrongPassword.Data["truststore_password"] = []byte(truststorePassword + "-wrong")
	if err := validateManagedTruststoreSecretData(wrongPassword); err == nil || !strings.Contains(err.Error(), "not a valid JKS") {
		t.Errorf("expected a decode error for a wrong password, got %v", err)
	}

	user, err := testutil.GenerateTestUserCert(ca, "user-password")
	if err != nil {
		t.Fatalf("failed to generate user certificate: %v", err)
	}
	keystore, keystorePassword, err := cp.CreateKeystore(context.Background(), ca.CACertPEM, user.UserCertPEM, user.UserKeyPEM, "", user.Password)
	if err != nil {
		t.Fatalf("failed to create keystore: %v", err)
	}
	mTLS := valid.DeepCopy()
	mTLS.Data["keystore.jks"] = keystore
	mTLS.Data["keystore_password"] = []byte(keystorePassword)
	if err := validateManagedMTLSSecretData(mTLS); err != nil {
		t.Errorf("expected a valid mTLS keystore/truststore pair to pass, got %v", err)
	}
	noPrivateKey := mTLS.DeepCopy()
	noPrivateKey.Data["keystore.jks"] = truststore
	noPrivateKey.Data["keystore_password"] = []byte(truststorePassword)
	if err := validateManagedMTLSSecretData(noPrivateKey); err == nil || !strings.Contains(err.Error(), "no private key entry") {
		t.Errorf("expected a keystore without a private key to fail, got %v", err)
	}
}

func TestValidateManagedTLSSecretData(t *testing.T) {
	ca, err := testutil.GenerateTestCA()
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	cp := certprocessor.NewCertProcessor(logr.Logger{})
	keystore, password, err := cp.GenerateTLSforHTTP(context.Background(), ca.CACertPEM, ca.CAKeyPEM, "test1234", "test-sr", "default")
	if err != nil {
		t.Fatalf("failed to generate TLS keystore: %v", err)
	}
	valid := &corev1.Secret{Data: map[string][]byte{
		"tls-keystore.jks":  keystore,
		"keystore_password": []byte(password),
		"key_password":      []byte(password),
	}}
	if err := validateManagedTLSSecret(valid); err != nil {
		t.Fatalf("expected a valid managed TLS secret to pass, got %v", err)
	}

	missingKeyPassword := valid.DeepCopy()
	delete(missingKeyPassword.Data, "key_password")
	if err := validateManagedTLSSecret(missingKeyPassword); err == nil || !strings.Contains(err.Error(), "key_password") {
		t.Errorf("expected a missing key_password error, got %v", err)
	}

	corrupt := valid.DeepCopy()
	corrupt.Data["tls-keystore.jks"] = []byte("not a keystore")
	if err := validateManagedTLSSecret(corrupt); err == nil {
		t.Error("expected corrupt keystore bytes to fail validation")
	}

	wrongKeyPassword := valid.DeepCopy()
	wrongKeyPassword.Data["key_password"] = []byte(password + "-wrong")
	if err := validateManagedTLSSecret(wrongKeyPassword); err == nil || !strings.Contains(err.Error(), "key_password") {
		t.Errorf("expected a wrong key_password error, got %v", err)
	}
}
