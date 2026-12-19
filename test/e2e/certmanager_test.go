//go:build e2e

package e2e

import (
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
)

// The cert-manager scenario runs in a dedicated job where cert-manager is
// installed before the operator (so the Certificate watch is registered): a
// spec.certificate CR must stay gated as CertificateNotReady until the issuer
// exists, then issue a serving certificate through cert-manager, pass the REST
// round-trip and roll the pods when cert-manager reissues on a DNS-name change.
var _ = Describe("StrimziSchemaRegistry e2e cert-manager installation scenario", Ordered, Serial, func() {
	const (
		issuerName    = "e2e-ca-issuer"
		caSecretName  = "e2e-cert-manager-ca"
		firstExtraDNS = "first.cert-manager.example"
		nextExtraDNS  = "rotated.cert-manager.example"
	)

	certificateGVK := schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"}
	issuerGVK := schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Issuer"}

	var (
		fixture *registryFixture
		testCA  *testutil.TestCA
		userCA  *clusterCA
	)

	BeforeAll(func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			return
		}
		fixture = newRegistryFixture("cert-manager")
		var err error
		testCA, err = testutil.GenerateTestCA()
		Expect(err).NotTo(HaveOccurred())
		userCA = &clusterCA{
			certPEM: []byte(testCA.CACertPEM),
			cert:    testCA.CACert,
			key:     testCA.CAKey,
		}
	})

	AfterAll(func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			return
		}
		ctx := context.Background()
		deleteRegistryCRFor(ctx, fixture.Name, readyTimeout)
		issuer := &unstructured.Unstructured{}
		issuer.SetGroupVersionKind(issuerGVK)
		issuer.SetName(issuerName)
		issuer.SetNamespace(scenario.Namespace)
		_ = k8sClient.Delete(ctx, issuer)
		deleteSecretIfExists(ctx, caSecretName)
		deleteSecretIfExists(ctx, fixture.Name+"-cm-tls")
		fixture.deleteKafkaUser(ctx)
	})

	It("gates on CertificateNotReady, serves through cert-manager and rolls on reissue", func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			Skip("cert-manager coverage runs only in the dedicated CI job")
		}
		ctx := context.Background()

		fixture.ensureKafkaUser(ctx)

		By("applying a CR with spec.certificate before the issuer exists")
		Expect(fixture.apply(ctx, false, true, nil, func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.Certificate = &v1beta1.CertificateConfig{
				IssuerRef: v1beta1.CertificateIssuerRef{Name: issuerName, Kind: "Issuer"},
				DNSNames:  []string{firstExtraDNS},
			}
		})).To(Succeed())

		By("waiting for Ready=False/CertificateNotReady and no Deployment")
		waitForConditionFor(ctx, fixture.Name, statusTimeout, func(cond *metav1.Condition) bool {
			return cond.Status == metav1.ConditionFalse && cond.Reason == "CertificateNotReady"
		})
		cert := &unstructured.Unstructured{}
		cert.SetGroupVersionKind(certificateGVK)
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      fixture.Name,
			Namespace: scenario.Namespace,
		}, cert)).To(Succeed())
		Expect(cert.GetOwnerReferences()).NotTo(BeEmpty(), "the operator must own the Certificate")
		spec, _, err := unstructured.NestedMap(cert.Object, "spec")
		Expect(err).NotTo(HaveOccurred())
		Expect(spec["secretName"]).To(Equal(fixture.Name + "-cm-tls"))
		Expect(spec["dnsNames"]).To(ContainElement(firstExtraDNS))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, deploymentKeyFor(fixture.Name), &appsv1.Deployment{}))).To(BeTrue(),
			"the Deployment must wait for the cert-manager Certificate")

		By("creating the CA secret and Issuer so cert-manager can issue the certificate")
		applySecret(ctx, caSecretName, corev1.SecretTypeTLS, map[string][]byte{
			"tls.crt": []byte(testCA.CACertPEM),
			"tls.key": []byte(testCA.CAKeyPEM),
			"ca.crt":  []byte(testCA.CACertPEM),
		})
		issuer := &unstructured.Unstructured{}
		issuer.SetGroupVersionKind(issuerGVK)
		issuer.SetName(issuerName)
		issuer.SetNamespace(scenario.Namespace)
		issuer.Object["spec"] = map[string]interface{}{
			"ca": map[string]interface{}{"secretName": caSecretName},
		}
		Expect(k8sClient.Create(ctx, issuer)).To(Succeed())
		Eventually(func(g Gomega) {
			current := &unstructured.Unstructured{}
			current.SetGroupVersionKind(issuerGVK)
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: issuerName, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			g.Expect(unstructuredReady(current)).To(BeTrue(), "the Issuer is not Ready yet")
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("waiting for the CR, Deployment and REST API to serve the cert-manager certificate")
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		Eventually(func(g Gomega) {
			cr := &v1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, cr)).To(Succeed())
			serving := meta.FindStatusCondition(cr.Status.Conditions, "Serving")
			g.Expect(serving).NotTo(BeNil(), "the CR has no Serving condition")
			g.Expect(serving.Status).To(Equal(metav1.ConditionTrue),
				"Serving is %s (%s: %s)", serving.Status, serving.Reason, serving.Message)
		}, statusTimeout, 2*time.Second).Should(Succeed())
		fixture.verifyRoundTrip(userCA, nil)

		By("changing spec.certificate.dnsNames and waiting for cert-manager to reissue")
		cmSecretName := fixture.Name + "-cm-tls"
		before := waitForSecretWithKey(ctx, cmSecretName, "tls.crt")
		Expect(fixture.apply(ctx, false, true, nil, func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.Certificate = &v1beta1.CertificateConfig{
				IssuerRef: v1beta1.CertificateIssuerRef{Name: issuerName, Kind: "Issuer"},
				DNSNames:  []string{nextExtraDNS},
			}
		})).To(Succeed())

		By("waiting for the reissued cert-manager secret and the operator derived JKS")
		Eventually(func(g Gomega) {
			current := &unstructured.Unstructured{}
			current.SetGroupVersionKind(certificateGVK)
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			g.Expect(unstructuredReady(current)).To(BeTrue(), "the Certificate is not Ready after the spec update")
			spec, _, err := unstructured.NestedMap(current.Object, "spec")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(spec["dnsNames"]).To(ContainElement(nextExtraDNS))

			secret := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: cmSecretName, Namespace: scenario.Namespace,
			}, secret)).To(Succeed())
			g.Expect(secret.ResourceVersion).NotTo(Equal(before.ResourceVersion),
				"cert-manager must reissue the secret after the spec change")
		}, readyTimeout, 2*time.Second).Should(Succeed())

		derivedName := fixture.Name + "-" + cmSecretName + "-jks"
		Eventually(func(g Gomega) {
			derived := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: derivedName, Namespace: scenario.Namespace,
			}, derived)).To(Succeed())
			leaf := jksLeafCertificate(derived.Data["tls-keystore.jks"], derived.Data["keystore_password"])
			g.Expect(leaf.DNSNames).To(ContainElement(nextExtraDNS),
				"the derived JKS cert must carry the reissued SAN")
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("waiting for the rollout and passing the REST round-trip with the reissued certificate")
		waitForDeploymentTLSVersion(ctx, fixture.Name, cmSecretName)
		fixture.waitRollout(ctx)
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(userCA, nil)
	})
})

// unstructuredReady reports whether an unstructured resource carries a
// Ready=True condition.
func unstructuredReady(obj *unstructured.Unstructured) bool {
	conditions, found, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}
	for _, raw := range conditions {
		condition, ok := raw.(map[string]interface{})
		if ok && condition["type"] == "Ready" && condition["status"] == "True" {
			return true
		}
	}
	return false
}
