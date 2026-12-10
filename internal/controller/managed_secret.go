package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/pavlo-v-chernykh/keystore-go/v4"
	v1 "k8s.io/api/core/v1"
)

// managedSecretDigestKey records a digest of the Secret data the operator last
// wrote. It lets a managed Secret update event and the periodic reconcile
// distinguish an intended source rotation from manual corruption without
// regenerating (non-deterministic) key material on every pass.
const managedSecretDigestKey = keyPrefix + "/contentDigest"

// jksMaterial identifies one JKS payload and the password key that opens it.
type jksMaterial struct {
	dataKey           string
	passwordKey       string
	requirePrivateKey bool
}

// managedSecretContentDigest returns a deterministic digest of the Secret
// data map. Keys are sorted so map iteration order cannot change the value.
func managedSecretContentDigest(secret *v1.Secret) string {
	keys := make([]string, 0, len(secret.Data))
	for key := range secret.Data {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	h := sha256.New()
	for _, key := range keys {
		value := secret.Data[key]
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(key)))
		_, _ = h.Write(length[:])
		_, _ = h.Write([]byte(key))
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		_, _ = h.Write(length[:])
		_, _ = h.Write(value)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// stampManagedSecretDigest records the current data digest on the Secret. It
// is called on every operator-written managed Secret.
func stampManagedSecretDigest(secret *v1.Secret) {
	if secret.Annotations == nil {
		secret.Annotations = make(map[string]string)
	}
	secret.Annotations[managedSecretDigestKey] = managedSecretContentDigest(secret)
}

// managedSecretDigestIntact reports whether the recorded digest still matches
// the Secret data. A missing digest is accepted for Secrets written by older
// operator versions: those Secrets are still validated structurally, and the
// first operator write stamps a digest without forcing a needless rollout.
func managedSecretDigestIntact(secret *v1.Secret) bool {
	recorded := secret.Annotations[managedSecretDigestKey]
	if recorded == "" {
		return true
	}
	return recorded == managedSecretContentDigest(secret)
}

// validateJKSMaterials checks that each expected JKS payload exists, decodes
// with its password, contains at least one entry, and that every private-key
// entry can be decrypted. A wrong store password fails the JKS integrity
// check; a wrong key password fails GetPrivateKeyEntry.
func validateJKSMaterials(secret *v1.Secret, materials ...jksMaterial) error {
	for _, material := range materials {
		data := secret.Data[material.dataKey]
		if len(data) == 0 {
			return fmt.Errorf("required key %q is missing or empty", material.dataKey)
		}
		password := secret.Data[material.passwordKey]
		if len(password) == 0 {
			return fmt.Errorf("required password key %q is missing or empty", material.passwordKey)
		}
		store := keystore.New()
		if err := store.Load(bytes.NewReader(data), password); err != nil {
			return fmt.Errorf("key %q is not a valid JKS keystore: %w", material.dataKey, err)
		}
		aliases := store.Aliases()
		if len(aliases) == 0 {
			return fmt.Errorf("key %q contains no entries", material.dataKey)
		}
		hasPrivateKey := false
		for _, alias := range aliases {
			if store.IsPrivateKeyEntry(alias) {
				hasPrivateKey = true
				if _, err := store.GetPrivateKeyEntry(alias, password); err != nil {
					return fmt.Errorf("private key entry %q in %q cannot be decrypted: %w", alias, material.dataKey, err)
				}
			}
		}
		if material.requirePrivateKey && !hasPrivateKey {
			return fmt.Errorf("key %q contains no private key entry", material.dataKey)
		}
	}
	return nil
}

// validateManagedMTLSSecretData validates the mTLS keystore/truststore Secret
// used for Kafka SSL authentication.
func validateManagedMTLSSecretData(secret *v1.Secret) error {
	return validateJKSMaterials(secret,
		jksMaterial{dataKey: "truststore.jks", passwordKey: "truststore_password"},
		jksMaterial{dataKey: "keystore.jks", passwordKey: "keystore_password", requirePrivateKey: true},
	)
}

// validateManagedTruststoreSecretData validates the truststore-only Secret
// used by SASL_SSL and REST API mutual TLS.
func validateManagedTruststoreSecretData(secret *v1.Secret) error {
	return validateJKSMaterials(secret,
		jksMaterial{dataKey: "truststore.jks", passwordKey: "truststore_password"},
	)
}

// validateManagedTLSSecretData validates the operator-managed REST API TLS
// keystore. key_password is rendered into the Deployment, so an empty value is
// a corruption even when the store itself still decodes.
func validateManagedTLSSecretData(secret *v1.Secret) error {
	if len(secret.Data["key_password"]) == 0 {
		return fmt.Errorf("required key %q is missing or empty", "key_password")
	}
	if err := validateJKSMaterials(secret,
		jksMaterial{dataKey: "tls-keystore.jks", passwordKey: "keystore_password", requirePrivateKey: true},
	); err != nil {
		return err
	}
	// The private key entry is sealed with key_password, which may differ from
	// the store password for user-supplied material. The managed path uses the
	// same password, but validate the rendered value explicitly.
	store := keystore.New()
	data := secret.Data["tls-keystore.jks"]
	if err := store.Load(bytes.NewReader(data), secret.Data["keystore_password"]); err != nil {
		return err
	}
	for _, alias := range store.Aliases() {
		if store.IsPrivateKeyEntry(alias) {
			if _, err := store.GetPrivateKeyEntry(alias, secret.Data["key_password"]); err != nil {
				return fmt.Errorf("private key entry %q cannot be decrypted with key_password: %w", alias, err)
			}
		}
	}
	return nil
}

// validateManagedTLSSecret combines the content-digest check with structural
// JKS validation, so a tampered-but-decodable Secret is still regenerated.
func validateManagedTLSSecret(secret *v1.Secret) error {
	if !managedSecretDigestIntact(secret) {
		return fmt.Errorf("managed Secret content digest does not match the recorded digest")
	}
	return validateManagedTLSSecretData(secret)
}

// validateManagedDerivedJKSSecretData validates the PEM-to-JKS derived REST
// API TLS Secret.
func validateManagedDerivedJKSSecretData(secret *v1.Secret) error {
	return validateManagedTLSSecretData(secret)
}

// secretDataHash returns the content digest used by rotation and rollout
// markers. Metadata-only Secret updates leave it unchanged (M-5).
func secretDataHash(secret *v1.Secret) string {
	if secret == nil {
		return ""
	}
	return managedSecretContentDigest(secret)
}

// caInputDigest hashes the CA inputs that actually affect signed material:
// the ca.crt bundle and, when provided, the ca.key. Tracking both means a
// cert-first or key-first Strimzi publication is observed as a change and
// cannot strand a certificate signed by the retired key (H-7).
func caInputDigest(certSecret, keySecret *v1.Secret) string {
	data := map[string][]byte{}
	if certSecret != nil {
		data["ca.crt"] = certSecret.Data["ca.crt"]
	}
	if keySecret != nil {
		data["ca.key"] = keySecret.Data["ca.key"]
	}
	return managedSecretContentDigest(&v1.Secret{Data: data})
}

// contentMarkerChanged reports whether a Secret's recorded input changed.
// A recorded content hash wins over the legacy resourceVersion marker, so
// metadata-only updates are no-ops after the first hash-stamped write; legacy
// secrets without the hash fall back to the resourceVersion comparison.
func contentMarkerChanged(annotations map[string]string, hashKey, legacyVersionKey, currentHash, currentVersion string) bool {
	if recorded := annotations[hashKey]; recorded != "" {
		return recorded != currentHash
	}
	return annotations[legacyVersionKey] != currentVersion
}
