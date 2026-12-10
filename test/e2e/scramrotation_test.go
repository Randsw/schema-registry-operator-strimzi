//go:build e2e

package e2e

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// The genuine SCRAM rotation scenario deletes the KafkaUser credentials
// secret, lets Strimzi regenerate the password, and proves with a real Kafka
// client that the old password is rejected while the new one works.
var _ = Describe("StrimziSchemaRegistry e2e genuine SCRAM credential rotation scenario", Ordered, Serial, func() {
	var (
		fixture *registryFixture
		probe   *kcatPod
		ca      *clusterCA
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("scram-rotation")
		probe = newKcatPod(scenario.Namespace, "scram-rotation-kcat")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		By("deleting the SCRAM probe pod")
		probe.stop(ctx)
		By("deleting the isolated StrimziSchemaRegistry CR")
		fixture.delete(ctx)
		By("deleting the isolated KafkaUser")
		fixture.deleteKafkaUser(ctx)
	})

	It("rejects old SCRAM credentials and accepts the rotated ones", func() {
		if scenario.SecurityProtocol != "SASL_SSL" && scenario.SecurityProtocol != "SASL_PLAINTEXT" {
			Skip("genuine SCRAM rotation is only meaningful for SASL scenarios")
		}
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)
		probe.start(ctx)

		By("applying the CR and passing the initial REST round-trip")
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)

		bootstrap := kafkaBootstrapFor(ctx, scenario.Listener)
		tlsTransport := scenario.SecurityProtocol == "SASL_SSL"

		userSecretName := types.NamespacedName{Name: fixture.Name, Namespace: scenario.Namespace}
		oldSecret := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, userSecretName, oldSecret)).To(Succeed())
		oldPassword := string(oldSecret.Data["password"])
		Expect(oldPassword).NotTo(BeEmpty(), "the KafkaUser secret must carry a SCRAM password")

		By("verifying the original credentials work")
		Eventually(func() error {
			_, err := probe.verifySCRAM(ctx, bootstrap, fixture.Name, oldPassword, tlsTransport)
			return err
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("deleting the KafkaUser credentials secret to force a genuine rotation")
		Expect(k8sClient.Delete(ctx, &corev1.Secret{ObjectMeta: oldSecret.ObjectMeta})).To(Succeed())

		var newSecret *corev1.Secret
		Eventually(func(g Gomega) {
			current := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, userSecretName, current)).To(Succeed(),
				"Strimzi must recreate the KafkaUser credentials secret")
			g.Expect(string(current.Data["password"])).NotTo(BeEmpty())
			g.Expect(string(current.Data["password"])).NotTo(Equal(oldPassword),
				"the regenerated SCRAM password must differ from the old one")
			newSecret = current
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("waiting for the operator to roll the Schema Registry onto the new secret")
		waitForDeploymentAnnotationFor(ctx, fixture.Name, statusTimeout,
			saslUserVersionAnnotationKey, newSecret.ResourceVersion)
		fixture.waitRollout(ctx)
		fixture.waitReady(ctx)

		newPassword := string(newSecret.Data["password"])
		By("verifying the old credentials fail and the new credentials succeed")
		Eventually(func(g Gomega) {
			out, err := probe.verifySCRAM(ctx, bootstrap, fixture.Name, oldPassword, tlsTransport)
			g.Expect(err).To(HaveOccurred(),
				"old SCRAM credentials must be rejected after rotation; output: %s", out)

			out, err = probe.verifySCRAM(ctx, bootstrap, fixture.Name, newPassword, tlsTransport)
			g.Expect(err).NotTo(HaveOccurred(),
				"new SCRAM credentials must be accepted after rotation; output: %s", out)
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("passing the REST round-trip after the credential rotation")
		fixture.verifyRoundTrip(ca, nil)
	})
})
