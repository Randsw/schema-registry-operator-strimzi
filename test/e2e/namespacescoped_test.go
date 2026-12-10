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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The namespace-scoped installation scenario is enabled only in the dedicated
// CI job (E2E_NAMESPACE_SCOPED=true): the operator is installed with
// rbac.namespaceScoped=true and must ignore CRs outside its WATCH_NAMESPACE.
var _ = Describe("StrimziSchemaRegistry e2e namespace-scoped installation", Ordered, Serial, func() {
	const outsideNamespace = "e2e-outside-scope"

	AfterAll(func() {
		ctx := context.Background()
		deleteRegistryCR(ctx, readyTimeout)
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: outsideNamespace}}
		_ = k8sClient.Delete(ctx, ns)
	})

	It("ignores CRs outside the watched namespace and serves CRs inside it", func() {
		if os.Getenv("E2E_NAMESPACE_SCOPED") != "true" {
			Skip("namespace-scoped installation coverage runs only in the dedicated CI job")
		}
		ctx := context.Background()
		ensureNamespace(ctx, outsideNamespace)

		By("creating an out-of-scope CR")
		outside := &v1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "outside-scope",
				Namespace: outsideNamespace,
				Labels:    map[string]string{"strimzi.io/cluster": scenario.ClusterName},
			},
			Spec: v1beta1.StrimziSchemaRegistrySpec{
				Listener:              "plain",
				SecurityProtocol:      "PLAINTEXT",
				CompatibilityLevel:    "forward",
				SecureHTTP:            false,
				KafkastoreTopic:       "registry-schemas-outside",
				SchemaRegistryGroupID: "schema-registry-outside",
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
				}},
			},
		}
		Expect(k8sClient.Create(ctx, outside)).To(Succeed())

		By("verifying the operator created no resources or status for it")
		Consistently(func(g Gomega) {
			dep := &appsv1.Deployment{}
			err := k8sClient.Get(ctx, types.NamespacedName{
				Name:      outside.Name + "-deploy",
				Namespace: outsideNamespace,
			}, dep)
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue(),
				"the out-of-scope Deployment must not exist (err: %v)", err)
			current := &v1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      outside.Name,
				Namespace: outsideNamespace,
			}, current)).To(Succeed())
			g.Expect(current.Status.Status).To(BeEmpty(),
				"the out-of-scope CR must not receive operator status")
		}, 10*time.Second, 2*time.Second).Should(Succeed())

		By("creating an in-scope CR and passing the REST round-trip")
		ca, err := fetchClusterCA(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(applyRegistryCR(ctx, false, true, nil)).To(Succeed())
		waitForReadyCondition(ctx, readyTimeout)
		waitForDeploymentRollout(ctx, readyTimeout)
		verifyRoundTrip(ca, nil)
	})
})
