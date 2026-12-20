//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The multi-replica HTTPS scenario (H-4) verifies the per-ordinal topology:
// one single-replica Deployment, headless Service and distinct-key TLS Secret
// per ordinal; per-replica certificates carrying both ordinal and shared
// client-Service SANs; inter-instance HTTPS forwarding; per-ordinal rotation
// rolling only one Deployment; shared-Service client reachability; and
// clientauth over the ordinal topology.
const replicaIndexLabelKey = "strimziregistryoperator.randsw.code/replica-index"

var _ = Describe("StrimziSchemaRegistry e2e multi-replica HTTPS scenario", Ordered, Serial, func() {
	const replicaCount = 2

	var (
		fixture *registryFixture
		ca      *clusterCA
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("multitls")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("serves multi-replica HTTPS with per-ordinal identities and rotates one replica", func() {
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)

		By("applying a CR with replicas=2 and securehttp=true using operator-managed certificates")
		Expect(fixture.apply(ctx, false, true, ptr.To(int32(replicaCount)))).To(Succeed())
		waitForOrdinalDeployments(ctx, fixture.Name, replicaCount)
		fixture.waitReady(ctx)

		By("verifying the per-ordinal Deployments, headless Services and distinct TLS Secrets")
		var leaves = make([]*corev1.Secret, 0, replicaCount)
		for i := 0; i < replicaCount; i++ {
			deploymentName := fmt.Sprintf("%s-%d", fixture.Name, i)
			dep := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: scenario.Namespace}, dep)).To(Succeed())
			Expect(dep.Spec.Replicas).NotTo(BeNil())
			Expect(*dep.Spec.Replicas).To(Equal(int32(1)))
			Expect(dep.Spec.Selector.MatchLabels).To(HaveKeyWithValue(replicaIndexLabelKey, fmt.Sprintf("%d", i)))
			Expect(dep.Spec.Selector.MatchLabels).To(HaveKeyWithValue("app", fixture.Name))

			svc := &corev1.Service{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: scenario.Namespace}, svc)).To(Succeed())
			Expect(svc.Spec.ClusterIP).To(Equal(corev1.ClusterIPNone))
			Expect(svc.Spec.Selector).To(HaveKeyWithValue("app", fixture.Name))
			Expect(svc.Spec.Selector).To(HaveKeyWithValue(replicaIndexLabelKey, fmt.Sprintf("%d", i)))

			secret := waitForSecretWithKey(ctx, fmt.Sprintf("%s-tls-%d", fixture.Name, i), "tls-keystore.jks")
			leaf := jksLeafCertificate(secret.Data["tls-keystore.jks"], secret.Data["keystore_password"])
			ordinalName := fmt.Sprintf("%s-%d", fixture.Name, i)
			Expect(leaf.DNSNames).To(ContainElements(
				ordinalName,
				ordinalName+"."+scenario.Namespace+".svc",
				fixture.Name,
				fixture.Name+"."+scenario.Namespace+".svc",
			))
			if i > 0 {
				prev := jksLeafCertificate(leaves[0].Data["tls-keystore.jks"], leaves[0].Data["keystore_password"])
				Expect(bytes.Equal(leaf.Raw, prev.Raw)).To(BeFalse(), "ordinal certificates must use distinct key pairs")
			}
			if i == 0 {
				leaves = append(leaves, secret)
			}
		}

		By("verifying the shared ClusterIP Service still selects all ordinal pods")
		clientSvc := &corev1.Service{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name, Namespace: scenario.Namespace}, clientSvc)).To(Succeed())
		Expect(clientSvc.Spec.Selector).To(HaveKeyWithValue("app", fixture.Name))

		By("verifying clients reach the registry through the shared Service")
		fixture.verifyRoundTrip(ca, nil)

		By("verifying each ordinal presents its own SAN and a follower forwards writes to the leader over verified HTTPS")
		for i := 0; i < replicaCount; i++ {
			pod := ordinalPod(ctx, fixture.Name, i)
			localPort, stop, err := startPodPortForward(ctx, pod, 8085)
			Expect(err).NotTo(HaveOccurred())
			ordinalClient := newRegistryClientFor(fmt.Sprintf("%s-%d", fixture.Name, i), ca.certPool(), nil, localPort)
			Eventually(func() error {
				_, err := ordinalClient.registerSchema(fmt.Sprintf("%s-ordinal-%d", testSubject, i), testSchema)
				return err
			}, 120*time.Second, 2*time.Second).Should(Succeed(),
				"ordinal %d must serve writes (the non-leader forwards to the leader over verified HTTPS)", i)
			stop()
		}

		By("deleting one ordinal's TLS Secret and asserting only that ordinal rolls")
		secret0Name := fixture.Name + "-tls-0"
		beforeSecret := waitForSecretWithKey(ctx, secret0Name, "tls-keystore.jks")
		dep1Before := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name + "-1", Namespace: scenario.Namespace}, dep1Before)).To(Succeed())
		dep1TLSMarker := dep1Before.Spec.Template.Annotations[tlsVersionAnnotationKey]

		Expect(k8sClient.Delete(ctx, &corev1.Secret{ObjectMeta: metav1ObjectMeta(secret0Name, scenario.Namespace)})).To(Succeed())
		Eventually(func(g Gomega) {
			recreated := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: secret0Name, Namespace: scenario.Namespace}, recreated)).To(Succeed())
			g.Expect(recreated.UID).NotTo(Equal(beforeSecret.UID))
			g.Expect(recreated.Data).To(HaveKey("tls-keystore.jks"))
		}, statusTimeout, 2*time.Second).Should(Succeed())
		Eventually(func(g Gomega) {
			secret := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: secret0Name, Namespace: scenario.Namespace}, secret)).To(Succeed())
			dep0 := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name + "-0", Namespace: scenario.Namespace}, dep0)).To(Succeed())
			g.Expect(dep0.Spec.Template.Annotations).To(HaveKeyWithValue(tlsVersionAnnotationKey, secret.ResourceVersion))
		}, statusTimeout, 2*time.Second).Should(Succeed())
		waitForOrdinalRollout(ctx, fixture.Name, 0)
		fixture.waitReady(ctx)

		dep1After := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name + "-1", Namespace: scenario.Namespace}, dep1After)).To(Succeed())
		Expect(dep1After.Spec.Template.Annotations[tlsVersionAnnotationKey]).To(Equal(dep1TLSMarker),
			"rotating ordinal 0's TLS secret must not roll ordinal 1")
		fixture.verifyRoundTrip(ca, nil)

		By("failing over a replica pod (including a possible leader) and recovering through the shared Service")
		for i := 0; i < replicaCount; i++ {
			pod := ordinalPod(ctx, fixture.Name, i)
			Expect(k8sClient.Delete(ctx, &pod, client.GracePeriodSeconds(0))).To(Succeed())
			Eventually(func(g Gomega) {
				list := &corev1.PodList{}
				g.Expect(k8sClient.List(ctx, list, client.InNamespace(scenario.Namespace),
					client.MatchingLabels{"app": fixture.Name, replicaIndexLabelKey: fmt.Sprintf("%d", i)})).To(Succeed())
				foundReady := false
				for k := range list.Items {
					if list.Items[k].UID != pod.UID && podReady(&list.Items[k]) {
						foundReady = true
					}
				}
				g.Expect(foundReady).To(BeTrue(), "ordinal %d did not recover after pod deletion", i)
			}, readyTimeout, 2*time.Second).Should(Succeed())
			waitForOrdinalRollout(ctx, fixture.Name, i)
			fixture.waitReady(ctx)
			fixture.verifyRoundTrip(ca, nil)
		}

		By("reconciling clientauth=true across the ordinal topology")
		Expect(fixture.apply(ctx, true, true, ptr.To(int32(replicaCount)))).To(Succeed())
		for i := 0; i < replicaCount; i++ {
			waitForOrdinalDeploymentEnv(ctx, fixture.Name, i, "SCHEMA_REGISTRY_SSL_CLIENT_AUTHENTICATION", "REQUIRED")
		}
		waitForOrdinalDeployments(ctx, fixture.Name, replicaCount)
		fixture.waitReady(ctx)
		clientCert, err := ca.signClientCert("e2e-ordinal-client")
		Expect(err).NotTo(HaveOccurred())
		fixture.verifyRoundTrip(ca, &clientCert)
		withRegistryClientFor(fixture.Name, ca, nil, func(client *registryClient) {
			_, err := client.listSubjects()
			Expect(err).To(HaveOccurred(), "requests without a client certificate must be rejected with clientauth=true")
		})
	})
})

func waitForOrdinalDeployments(ctx context.Context, name string, replicas int) {
	for i := 0; i < replicas; i++ {
		deploymentName := fmt.Sprintf("%s-%d", name, i)
		Eventually(func(g Gomega) {
			dep := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: scenario.Namespace}, dep)).To(Succeed())
			g.Expect(dep.Spec.Replicas).NotTo(BeNil())
			g.Expect(*dep.Spec.Replicas).To(Equal(int32(1)))
			g.Expect(dep.Status.ObservedGeneration).To(BeNumerically(">=", dep.Generation))
			g.Expect(dep.Status.UpdatedReplicas).To(Equal(int32(1)))
			g.Expect(dep.Status.AvailableReplicas).To(Equal(int32(1)))
		}, readyTimeout, 2*time.Second).Should(Succeed(),
			"timed out waiting for ordinal Deployment %s/%s", scenario.Namespace, deploymentName)
		svc := &corev1.Service{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: deploymentName, Namespace: scenario.Namespace}, svc)).To(Succeed())
		secret := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fmt.Sprintf("%s-tls-%d", name, i), Namespace: scenario.Namespace}, secret)).To(Succeed())
	}
}

func waitForOrdinalDeploymentEnv(ctx context.Context, name string, ordinal int, envName, envValue string) {
	Eventually(func(g Gomega) {
		dep := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: fmt.Sprintf("%s-%d", name, ordinal), Namespace: scenario.Namespace,
		}, dep)).To(Succeed())
		found := false
		for _, container := range dep.Spec.Template.Spec.Containers {
			for _, env := range container.Env {
				if env.Name == envName && env.Value == envValue {
					found = true
				}
			}
		}
		g.Expect(found).To(BeTrue(), "ordinal %d Deployment has no %s=%s env", ordinal, envName, envValue)
	}, readyTimeout, 2*time.Second).Should(Succeed())
}

func waitForOrdinalRollout(ctx context.Context, name string, ordinal int) {
	Eventually(func(g Gomega) {
		dep := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: fmt.Sprintf("%s-%d", name, ordinal), Namespace: scenario.Namespace,
		}, dep)).To(Succeed())
		g.Expect(dep.Status.ObservedGeneration).To(BeNumerically(">=", dep.Generation))
		g.Expect(dep.Status.UpdatedReplicas).To(Equal(int32(1)))
		g.Expect(dep.Status.AvailableReplicas).To(Equal(int32(1)))
	}, readyTimeout, 2*time.Second).Should(Succeed(),
		"timed out waiting for rollout of ordinal %d of %s", ordinal, name)
}

func ordinalPod(ctx context.Context, name string, ordinal int) corev1.Pod {
	var pod corev1.Pod
	Eventually(func(g Gomega) {
		list := &corev1.PodList{}
		g.Expect(k8sClient.List(ctx, list, client.InNamespace(scenario.Namespace),
			client.MatchingLabels{"app": name, replicaIndexLabelKey: fmt.Sprintf("%d", ordinal)})).To(Succeed())
		for i := range list.Items {
			if podReady(&list.Items[i]) {
				pod = list.Items[i]
				return
			}
		}
		g.Expect(pod.Name).NotTo(BeEmpty(), "no ready pod for ordinal %d of %s", ordinal, name)
	}, readyTimeout, 2*time.Second).Should(Succeed())
	return pod
}

// metav1ObjectMeta is a tiny helper kept local to avoid importing metav1 just
// for one secret object literal.
func metav1ObjectMeta(name, namespace string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: namespace}
}
