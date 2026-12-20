//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The leader-election failover scenario runs two operator replicas, deletes the
// active leader, and proves the standby takes over the lease and completes a
// spec change without regenerating the managed REST certificate.
var _ = Describe("StrimziSchemaRegistry e2e operator leader failover scenario", Ordered, Serial, func() {
	const (
		operatorDeployment = "ssr-operator"
		leaderLease        = "94c1580d.randsw.code"
		// leaseFailoverTimeout bounds the hand-over after the leader pod is
		// deleted; the lease itself expires within LeaseDuration (15s).
		leaseFailoverTimeout = 60 * time.Second
	)

	var fixture *registryFixture

	BeforeAll(func() {
		fixture = newRegistryFixture("leader-failover")
	})

	AfterAll(func() {
		ctx := context.Background()
		By("restoring the operator replica count")
		scaleOperator(ctx, operatorDeployment, 2)
		By("deleting the isolated StrimziSchemaRegistry CR")
		fixture.delete(ctx)
		By("deleting the isolated KafkaUser")
		fixture.deleteKafkaUser(ctx)
	})

	It("fails over to the standby operator and converges a spec change", func() {
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)

		By("applying the CR with an operator-managed REST TLS secret")
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)

		tlsSecretName := fixture.Name + "-tls"
		beforeTLS := waitForSecretWithKey(ctx, tlsSecretName, "tls-keystore.jks")

		By("scaling the operator to two replicas")
		scaleOperator(ctx, operatorDeployment, 2)
		Eventually(func(g Gomega) {
			dep := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      operatorDeployment,
				Namespace: scenario.Namespace,
			}, dep)).To(Succeed())
			g.Expect(dep.Status.ReadyReplicas).To(Equal(int32(2)),
				"both operator replicas must be ready")
		}, readyTimeout, 2*time.Second).Should(Succeed())

		By("identifying and deleting the active leader")
		var oldLeader string
		Eventually(func(g Gomega) {
			lease := &coordinationv1.Lease{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      leaderLease,
				Namespace: scenario.Namespace,
			}, lease)).To(Succeed())
			g.Expect(lease.Spec.HolderIdentity).NotTo(BeNil())
			oldLeader = *lease.Spec.HolderIdentity
			g.Expect(oldLeader).NotTo(BeEmpty())
		}, statusTimeout, time.Second).Should(Succeed())

		// controller-runtime holder identities are "<pod-name>_<uuid>".
		podName := oldLeader
		if i := strings.Index(oldLeader, "_"); i > 0 {
			podName = oldLeader[:i]
		}

		By("asserting the standby replica serves /readyz while not holding the lease")
		standbyPod := operatorStandbyPod(ctx, podName)
		Expect(standbyPod.Name).NotTo(Equal(podName))
		Expect(podReady(&standbyPod)).To(BeTrue(), "standby operator pod must be Ready")
		localPort, stop, err := startPodPortForward(ctx, standbyPod, 8081)
		Expect(err).NotTo(HaveOccurred())
		defer stop()
		readyzResp, err := (&http.Client{Timeout: 10 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", localPort))
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = readyzResp.Body.Close() }()
		body, err := io.ReadAll(readyzResp.Body)
		Expect(err).NotTo(HaveOccurred())
		Expect(readyzResp.StatusCode).To(Equal(http.StatusOK))
		Expect(string(body)).To(ContainSubstring("ok"))

		leaderPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: scenario.Namespace}}
		Expect(k8sClient.Delete(ctx, leaderPod, client.GracePeriodSeconds(0))).To(Succeed())

		By("waiting for the standby to acquire the lease within the lease failover window")
		Eventually(func(g Gomega) {
			lease := &coordinationv1.Lease{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name:      leaderLease,
				Namespace: scenario.Namespace,
			}, lease)).To(Succeed())
			g.Expect(lease.Spec.HolderIdentity).NotTo(BeNil())
			g.Expect(*lease.Spec.HolderIdentity).NotTo(Equal(oldLeader),
				"the deleted leader must not keep the lease")
			g.Expect(*lease.Spec.HolderIdentity).NotTo(BeEmpty())
		}, leaseFailoverTimeout, 2*time.Second).Should(Succeed())

		By("applying a spec change through the new leader")
		Expect(fixture.apply(ctx, false, true, nil, func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.CompatibilityLevel = "backward"
		})).To(Succeed())
		Eventually(func(g Gomega) {
			dep := deploymentFor(ctx, fixture.Name)
			var value string
			for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
				if env.Name == "SCHEMA_REGISTRY_SCHEMA_COMPATIBILITY_LEVEL" {
					value = env.Value
				}
			}
			g.Expect(value).To(Equal("backward"),
				"the standby leader must apply the compatibility-level spec change")
		}, leaseFailoverTimeout, 2*time.Second).Should(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)

		By("verifying the managed REST certificate was not regenerated")
		afterTLS := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      tlsSecretName,
			Namespace: scenario.Namespace,
		}, afterTLS)).To(Succeed())
		Expect(afterTLS.ResourceVersion).To(Equal(beforeTLS.ResourceVersion),
			"a leader failover plus spec change must not regenerate the managed REST certificate")
	})
})

// operatorStandbyPod returns a ready operator pod whose name differs from the
// current lease holder (leaderPodName).
func operatorStandbyPod(ctx context.Context, leaderPodName string) corev1.Pod {
	var standby corev1.Pod
	Eventually(func(g Gomega) {
		dep := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      "ssr-operator",
			Namespace: scenario.Namespace,
		}, dep)).To(Succeed())
		pods := &corev1.PodList{}
		g.Expect(k8sClient.List(ctx, pods, client.InNamespace(scenario.Namespace),
			client.MatchingLabels(dep.Spec.Selector.MatchLabels))).To(Succeed())
		for _, pod := range pods.Items {
			if pod.Name == leaderPodName || !podReady(&pod) {
				continue
			}
			standby = pod
			return
		}
		g.Expect(standby.Name).NotTo(BeEmpty(), "no ready standby operator pod found")
	}, statusTimeout, 2*time.Second).Should(Succeed())
	return standby
}

func scaleOperator(ctx context.Context, name string, replicas int32) {
	Eventually(func(g Gomega) {
		dep := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      name,
			Namespace: scenario.Namespace,
		}, dep)).To(Succeed())
		if dep.Spec.Replicas != nil && *dep.Spec.Replicas == replicas {
			return
		}
		dep.Spec.Replicas = ptr.To(replicas)
		g.Expect(k8sClient.Update(ctx, dep)).To(Succeed())
	}, statusTimeout, 2*time.Second).Should(Succeed(),
		"failed to scale operator deployment %s to %d", name, replicas)
}
