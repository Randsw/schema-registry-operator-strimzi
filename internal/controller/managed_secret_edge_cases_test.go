package controller

import (
	"testing"

	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSecretDataHashNilSecret(t *testing.T) {
	if got := secretDataHash(nil); got != "" {
		t.Errorf("expected an empty hash for a nil secret, got %q", got)
	}
	if isPEMTLSSecret(nil) {
		t.Error("a nil secret must not be treated as PEM")
	}
}

func TestValidateManagedTLSSecretDigestMismatch(t *testing.T) {
	// A secret with a digest annotation that no longer matches its data must
	// be rejected even if the data still decodes.
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{managedSecretDigestKey: "sha256:deadbeef"}},
		Data: map[string][]byte{
			"tls-keystore.jks":  []byte("not-a-keystore"),
			"keystore_password": []byte("pw"),
			"key_password":      []byte("pw"),
		},
	}
	if err := validateManagedTLSSecret(secret); err == nil {
		t.Fatal("expected a digest mismatch to fail validation")
	}
}

func TestPEMCertificateWarningsInvalidInput(t *testing.T) {
	if warnings := certprocessor.PEMCertificateWarnings("not a certificate", "name"); len(warnings) != 0 {
		t.Errorf("expected no warnings for unparseable input, got %v", warnings)
	}
}
