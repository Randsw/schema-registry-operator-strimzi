package certprocessor

import (
	"bytes"
	"context"
	"crypto/x509"
	"testing"

	"github.com/go-logr/logr"
	"github.com/pavlo-v-chernykh/keystore-go/v4"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
)

func TestGenerateTLSforHTTPWithDNSNamesExtraSANs(t *testing.T) {
	ca, err := testutil.GenerateClusterCACert("EXTRA-DNS-CA")
	if err != nil {
		t.Fatalf("failed to generate CA: %v", err)
	}
	cp := NewCertProcessor(logr.Logger{})
	// Include an empty entry, an entry already in the base service SANs, and a
	// duplicate extra to pin deduplication.
	keystoreBytes, password, err := cp.GenerateTLSforHTTPWithDNSNames(context.Background(),
		ca.CACertPEM, ca.CAKeyPEM, "", "name-0", "ns",
		"", "name-0.ns", "shared.ns.svc", "extra.example.com", "extra.example.com")
	if err != nil {
		t.Fatalf("GenerateTLSforHTTPWithDNSNames failed: %v", err)
	}
	store := keystore.New()
	if err := store.Load(bytes.NewReader(keystoreBytes), []byte(password)); err != nil {
		t.Fatalf("failed to decode generated keystore: %v", err)
	}
	var leaf *x509.Certificate
	for _, alias := range store.Aliases() {
		if !store.IsPrivateKeyEntry(alias) {
			continue
		}
		chain, err := store.GetPrivateKeyEntryCertificateChain(alias)
		if err != nil || len(chain) == 0 {
			t.Fatalf("failed to read generated certificate chain: %v", err)
		}
		leaf, err = x509.ParseCertificate(chain[0].Content)
		if err != nil {
			t.Fatalf("failed to parse generated leaf: %v", err)
		}
		break
	}
	if leaf == nil {
		t.Fatal("generated keystore has no private key entry")
	}
	want := []string{
		"name-0", "name-0.ns", "name-0.ns.svc", "name-0.ns.svc.cluster.local",
		"shared.ns.svc", "extra.example.com",
	}
	if len(leaf.DNSNames) != len(want) {
		t.Fatalf("DNSNames = %v, want %v", leaf.DNSNames, want)
	}
	for i, name := range want {
		if leaf.DNSNames[i] != name {
			t.Errorf("DNSNames[%d] = %q, want %q", i, leaf.DNSNames[i], name)
		}
	}
	if err := leaf.CheckSignatureFrom(ca.CACert); err != nil {
		t.Errorf("generated leaf is not signed by the CA: %v", err)
	}
}
