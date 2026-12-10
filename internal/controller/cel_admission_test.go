package controller

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// T-11 (Phase 5): exercise the generated CEL rules through a real API server,
// not only through the controller re-check.
var _ = Describe("CEL admission rules", func() {
	It("rejects multi-replica HTTPS at admission", func() {
		ctx := context.Background()
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cel-multireplica"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, namespace) })

		cr := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{Name: "cel-multireplica", Namespace: namespace.Name},
			Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
				SecureHTTP: true,
				Replicas:   ptr.To(int32(2)),
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
				}},
			},
		}
		err := k8sClient.Create(ctx, cr)
		Expect(err).To(HaveOccurred(), "the API server must reject multi-replica HTTPS")
		Expect(err.Error()).To(ContainSubstring("replicas"),
			"the CEL message must name the rejected replicas/securehttp combination")
	})
})
