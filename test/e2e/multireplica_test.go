//go:build e2e

package e2e

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

// The multi-replica HTTPS scenario (H-4) is intentionally rejected: replicas
// advertise ephemeral pod IPs while forwarding over HTTPS, and the previous
// workaround relied on manual trust plus commonly disabled endpoint
// identification. A secure, self-contained per-pod identity/trust model must
// be implemented before this combination is accepted again.
var _ = Describe("StrimziSchemaRegistry e2e multi-replica HTTPS scenario", Ordered, Serial, func() {
	var fixture *registryFixture

	BeforeAll(func() {
		fixture = newRegistryFixture("multitls")
	})

	AfterAll(func() {
		fixture.delete(context.Background())
		fixture.deleteKafkaUser(context.Background())
	})

	It("rejects multi-replica HTTPS until stable per-pod identities are implemented", func() {
		ctx := context.Background()

		By("applying a CR with replicas=2 and securehttp=true")
		err := fixture.apply(ctx, false, true, ptr.To(int32(2)),
			func(spec *v1beta1.StrimziSchemaRegistrySpec) {
				spec.TLSSecretName = "unused-user-tls"
			})
		Expect(err).To(HaveOccurred(), "multi-replica HTTPS must be rejected")
		Expect(err.Error()).To(ContainSubstring("replicas"),
			"the rejection must name the unsupported replicas/securehttp combination")

		By("verifying no Deployment was created")
		dep := &appsv1.Deployment{}
		err = k8sClient.Get(ctx, types.NamespacedName{
			Name:      fixture.Name + "-deploy",
			Namespace: scenario.Namespace,
		}, dep)
		Expect(apierrors.IsNotFound(err)).To(BeTrue(),
			"the rejected CR must not create a Deployment")
	})
})
