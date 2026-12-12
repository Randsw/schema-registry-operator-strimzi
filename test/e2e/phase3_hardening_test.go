//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	"k8s.io/client-go/util/retry"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The Phase 3 hardening scenarios close the user-visible e2e gaps from the
// audit: an operator-managed TLS secret deleted by hand must be recreated and
// rolled, a repairable KafkaTopic must move the CR out of its terminal state,
// and a Helm upgrade over live CRs must not disrupt serving.

var _ = Describe("StrimziSchemaRegistry e2e operator-managed TLS secret recreation", Ordered, Serial, func() {
	var (
		fixture *registryFixture
		ca      *clusterCA
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("tls-recreate")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("recreates a deleted operator-managed TLS secret and rolls the pods", func() {
		ctx := context.Background()

		fixture.ensureKafkaUser(ctx)
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)

		tlsSecretName := fixture.Name + "-tls"
		By("recording the operator-managed TLS secret before the deletion")
		before := waitForSecretWithKey(ctx, tlsSecretName, "tls-keystore.jks")
		Expect(k8sClient.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name:      tlsSecretName,
			Namespace: scenario.Namespace,
		}})).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name: tlsSecretName, Namespace: scenario.Namespace,
			}, &corev1.Secret{}))).To(BeTrue())
		}, statusTimeout, time.Second).Should(Succeed())

		By("asserting the operator recreates the secret with fresh material")
		Eventually(func(g Gomega) {
			recreated := &corev1.Secret{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: tlsSecretName, Namespace: scenario.Namespace,
			}, recreated)).To(Succeed())
			g.Expect(recreated.UID).NotTo(Equal(before.UID))
			g.Expect(recreated.Data).To(HaveKey("tls-keystore.jks"))
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("asserting the rollout marker tracks the recreated secret")
		waitForDeploymentTLSVersion(ctx, fixture.Name, tlsSecretName)
		fixture.waitRollout(ctx)

		By("proving the registry still serves after the recreation")
		fixture.verifyRoundTrip(ca, nil)
	})
})

var _ = Describe("StrimziSchemaRegistry e2e storage topic repair", Ordered, Serial, func() {
	var (
		fixture *registryFixture
		ca      *clusterCA
		topic   *unstructured.Unstructured
	)

	kafkaTopicGVK := schema.GroupVersionKind{Group: "kafka.strimzi.io", Version: "v1", Kind: "KafkaTopic"}

	BeforeAll(func() {
		fixture = newRegistryFixture("topic-repair")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
		if topic != nil {
			_ = k8sClient.Delete(ctx, topic)
		}
	})

	It("reports InvalidStorageTopic and converges once the KafkaTopic is repaired", func() {
		ctx := context.Background()

		By("creating a KafkaTopic with a non-compacted cleanup policy")
		topic = &unstructured.Unstructured{}
		topic.SetGroupVersionKind(kafkaTopicGVK)
		topic.SetName(fixture.Topic)
		topic.SetNamespace(scenario.Namespace)
		topic.SetLabels(map[string]string{"strimzi.io/cluster": scenario.ClusterName})
		topic.Object["spec"] = map[string]interface{}{
			"partitions": int64(1),
			"replicas":   int64(1),
			"config":     map[string]interface{}{"cleanup.policy": "delete"},
		}
		Expect(k8sClient.Create(ctx, topic)).To(Succeed())

		fixture.ensureKafkaUser(ctx)
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())

		By("asserting the CR reports the terminal InvalidStorageTopic state without a Deployment")
		Eventually(func(g Gomega) {
			current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			g.Expect(current.Status.Status).To(Equal("InvalidStorageTopic"))
			ready := meta.FindStatusCondition(current.Status.Conditions, "Ready")
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Reason).To(Equal("InvalidStorageTopic"))
			g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, deploymentKeyFor(fixture.Name), &appsv1.Deployment{}))).To(BeTrue())
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("repairing the KafkaTopic cleanup policy")
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current := &unstructured.Unstructured{}
			current.SetGroupVersionKind(kafkaTopicGVK)
			if err := k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Topic, Namespace: scenario.Namespace,
			}, current); err != nil {
				return err
			}
			config, _, _ := unstructured.NestedMap(current.Object, "spec", "config")
			if config == nil {
				config = map[string]interface{}{}
			}
			config["cleanup.policy"] = "compact"
			if err := unstructured.SetNestedMap(current.Object, config, "spec", "config"); err != nil {
				return err
			}
			return k8sClient.Update(ctx, current)
		})).To(Succeed())

		By("asserting the operator watch converges without a restart")
		Eventually(func(g Gomega) {
			current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			g.Expect(current.Status.Status).NotTo(Equal("InvalidStorageTopic"))
		}, statusTimeout, 2*time.Second).Should(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)
	})
})

// Helm upgrade over live CRs. Enable with E2E_HELM_UPGRADE=true; the e2e
// workflow sets it because it installs the chart with release ssr-operator in
// the scenario namespace. Local runs skip the spec.
var _ = Describe("StrimziSchemaRegistry e2e Helm upgrade with live CRs", Ordered, Serial, func() {
	var (
		fixture *registryFixture
		ca      *clusterCA
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("helm-upgrade")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("keeps the registry Ready and serving across a chart upgrade", func() {
		if os.Getenv("E2E_HELM_UPGRADE") != "true" {
			Skip("E2E_HELM_UPGRADE is not true; helm upgrade coverage runs only in the e2e workflow")
		}

		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)

		chartDir, err := filepath.Abs("../../helm-chart/ssr-operator")
		Expect(err).NotTo(HaveOccurred())
		marker := fmt.Sprintf("e2e-%d", time.Now().UnixNano())
		By("running helm upgrade over the installed release with a pod-annotation change")
		cmd := exec.Command("helm", "upgrade", "ssr-operator", chartDir,
			"--namespace", scenario.Namespace, "--wait", "--timeout", "10m", "--reuse-values",
			"--set", "podAnnotations.e2eUpgrade="+marker)
		output, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), "helm upgrade failed:\n%s", output)

		By("asserting the operator Deployment rolled with the new pod template")
		Eventually(func(g Gomega) {
			dep := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: "ssr-operator", Namespace: scenario.Namespace,
			}, dep)).To(Succeed())
			g.Expect(dep.Spec.Template.Annotations).To(HaveKeyWithValue("e2eUpgrade", marker))
			desired := int32(1)
			if dep.Spec.Replicas != nil {
				desired = *dep.Spec.Replicas
			}
			g.Expect(dep.Status.ObservedGeneration).To(BeNumerically(">=", dep.Generation))
			g.Expect(dep.Status.UpdatedReplicas).To(Equal(desired))
			g.Expect(dep.Status.AvailableReplicas).To(Equal(desired))
		}, statusTimeout, 2*time.Second).Should(Succeed())

		By("asserting the CR stayed Ready and still serves through the upgrade")
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(ca, nil)
	})
})
