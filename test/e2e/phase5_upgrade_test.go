//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// Phase 5 upgrade-preservation scenario: a live CR upgraded from an older
// release can still carry the legacy no-op finalizers. Reconciliation must
// strip both finalizers, keep the existing owned Deployment and operator-
// managed TLS Secret in place, and continue serving.
var _ = Describe("StrimziSchemaRegistry e2e upgrade finalizer and resource preservation", Ordered, Serial, func() {
	const (
		currentFinalizer = "strimziregistryoperator.randsw.code/finalizer"
		legacyFinalizer  = "metrics.strimziregistryoperator.randsw.code/finalizer"
	)

	var (
		fixture *registryFixture
		ca      *clusterCA
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("upgrade-preserve")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("removes legacy finalizers and preserves existing Deployment and TLS Secret", func() {
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)

		depBefore := deploymentFor(ctx, fixture.Name)
		depUID := depBefore.UID
		secretBefore := waitForSecretWithKey(ctx, fixture.Name+"-tls", "tls-keystore.jks")
		secretUID := secretBefore.UID
		keystoreBefore := append([]byte(nil), secretBefore.Data["tls-keystore.jks"]...)

		By("seeding the legacy and current no-op finalizers on the live CR, as an older release did")
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			cr := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name, Namespace: scenario.Namespace}, cr); err != nil {
				return err
			}
			cr.Finalizers = []string{currentFinalizer, legacyFinalizer}
			return k8sClient.Update(ctx, cr)
		})
		Expect(err).NotTo(HaveOccurred())

		By("asserting the operator removes both no-op finalizers")
		Eventually(func(g Gomega) {
			cr := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name, Namespace: scenario.Namespace}, cr)).To(Succeed())
			g.Expect(cr.Finalizers).To(BeEmpty(), "no-op finalizers should be removed from upgraded CRs")
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("asserting the existing Deployment and TLS Secret were preserved")
		depAfter := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name + "-deploy", Namespace: scenario.Namespace}, depAfter)).To(Succeed())
		Expect(depAfter.UID).To(Equal(depUID), "upgrade must not recreate the existing Deployment")

		secretAfter := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name + "-tls", Namespace: scenario.Namespace}, secretAfter)).To(Succeed())
		Expect(secretAfter.UID).To(Equal(secretUID), "upgrade must not delete/recreate the existing TLS secret")
		Expect(bytes.Equal(secretAfter.Data["tls-keystore.jks"], keystoreBefore)).To(BeTrue(),
			"upgrade must preserve existing operator-managed TLS secret material")

		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(ca, nil)
	})
})
