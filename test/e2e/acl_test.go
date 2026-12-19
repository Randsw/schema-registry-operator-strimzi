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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The insufficient-ACL scenario runs in the SASL_SSL matrix job: a KafkaUser
// that authenticates but has no ACL for the registry storage topic leaves the
// Schema Registry pod reachable while its Kafka-backed REST operations fail.
// The operator must expose that as Serving=False (and Ready=False), and must
// recover to Serving=True without a restart once the ACLs are repaired.
var _ = Describe("StrimziSchemaRegistry e2e insufficient ACL scenario", Ordered, Serial, func() {
	var (
		fixture *registryFixture
		ca      *clusterCA
	)

	BeforeAll(func() {
		if os.Getenv("E2E_ACL_SCENARIO") != "true" {
			return
		}
		fixture = newRegistryFixture("acl")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		if os.Getenv("E2E_ACL_SCENARIO") != "true" {
			return
		}
		ctx := context.Background()
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("reports Serving=False for insufficient Kafka ACLs and recovers when repaired", func() {
		if os.Getenv("E2E_ACL_SCENARIO") != "true" {
			Skip("the insufficient-ACL scenario runs in the SASL_SSL matrix job")
		}
		ctx := context.Background()

		By("reading the matrix KafkaUser template (authentication and required ACLs)")
		baseUser := &unstructured.Unstructured{}
		baseUser.SetGroupVersionKind(kafkaUserGVK)
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      scenario.RegistryName,
			Namespace: scenario.Namespace,
		}, baseUser)).To(Succeed())
		authentication, found, err := unstructured.NestedMap(baseUser.Object, "spec", "authentication")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue(), "the matrix KafkaUser must carry an authentication block")
		goodSpec, found, err := unstructured.NestedMap(baseUser.Object, "spec")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())

		By("creating an isolated KafkaUser that can authenticate but has ACLs only on an unrelated topic")
		applyKafkaUserSpec(ctx, fixture.Name, map[string]interface{}{
			"authentication": runtime.DeepCopyJSONValue(authentication),
			"authorization": map[string]interface{}{
				"type": "simple",
				"acls": []interface{}{map[string]interface{}{
					"resource": map[string]interface{}{
						"type":        "topic",
						"name":        "unrelated-topic",
						"patternType": "literal",
					},
					"operations": []interface{}{"All"},
					"type":       "allow",
					"host":       "*",
				}},
			},
		})
		waitForKafkaUserReady(ctx, fixture.Name)

		By("applying the isolated registry CR with REST checks enabled")
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())

		By("asserting the CR reports Serving=False/Ready=False while the Deployment cannot become ready")
		Eventually(func(g Gomega) {
			current := &v1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			serving := meta.FindStatusCondition(current.Status.Conditions, "Serving")
			g.Expect(serving).NotTo(BeNil(), "the CR has no Serving condition")
			g.Expect(serving.Status).To(Equal(metav1.ConditionFalse),
				"Serving must be False for insufficient ACLs, got %s/%s (%s)",
				serving.Status, serving.Reason, serving.Message)
			ready := meta.FindStatusCondition(current.Status.Conditions, "Ready")
			g.Expect(ready).NotTo(BeNil())
			g.Expect(ready.Status).To(Equal(metav1.ConditionFalse),
				"Ready must reflect the failed Deployment/serving state")
		}, statusTimeout, 2*time.Second).Should(Succeed())
		Consistently(func(g Gomega) {
			current := &v1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			serving := meta.FindStatusCondition(current.Status.Conditions, "Serving")
			g.Expect(serving).NotTo(BeNil())
			g.Expect(serving.Status).To(Equal(metav1.ConditionFalse),
				"Serving must stay False until the ACLs are repaired")
			dep := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, deploymentKeyFor(fixture.Name), dep)).To(Succeed())
			g.Expect(dep.Status.ReadyReplicas).To(Equal(int32(0)),
				"the registry pod must not become ready without Kafka ACLs")
		}, 15*time.Second, 2*time.Second).Should(Succeed())

		By("repairing the KafkaUser ACLs")
		goodSpecCopy := runtime.DeepCopyJSONValue(goodSpec).(map[string]interface{})
		applyKafkaUserSpec(ctx, fixture.Name, goodSpecCopy)
		waitForKafkaUserReady(ctx, fixture.Name)

		By("waiting for the operator to converge to Ready/Serving without a restart")
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		Eventually(func(g Gomega) {
			current := &v1beta1.StrimziSchemaRegistry{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}, current)).To(Succeed())
			serving := meta.FindStatusCondition(current.Status.Conditions, "Serving")
			g.Expect(serving).NotTo(BeNil())
			g.Expect(serving.Status).To(Equal(metav1.ConditionTrue),
				"Serving is %s/%s (%s)", serving.Status, serving.Reason, serving.Message)
		}, readyTimeout, 2*time.Second).Should(Succeed())
		fixture.verifyRoundTrip(ca, nil)
	})
})

// applyKafkaUserSpec creates or updates the named KafkaUser with the given
// spec map, retrying on conflict so it never races Strimzi's status writes.
func applyKafkaUserSpec(ctx context.Context, name string, spec map[string]interface{}) {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		existing := &unstructured.Unstructured{}
		existing.SetGroupVersionKind(kafkaUserGVK)
		getErr := k8sClient.Get(ctx, types.NamespacedName{
			Name: name, Namespace: scenario.Namespace,
		}, existing)
		if apierrors.IsNotFound(getErr) {
			user := &unstructured.Unstructured{}
			user.SetGroupVersionKind(kafkaUserGVK)
			user.SetName(name)
			user.SetNamespace(scenario.Namespace)
			user.SetLabels(map[string]string{"strimzi.io/cluster": scenario.ClusterName})
			user.Object["spec"] = spec
			return k8sClient.Create(ctx, user)
		}
		if getErr != nil {
			return getErr
		}
		existing.Object["spec"] = spec
		return k8sClient.Update(ctx, existing)
	})
	Expect(err).NotTo(HaveOccurred(), "failed to apply the KafkaUser %s/%s", scenario.Namespace, name)
}

// waitForKafkaUserReady waits until Strimzi reports the named KafkaUser Ready
// and has provisioned its credentials secret.
func waitForKafkaUserReady(ctx context.Context, name string) {
	Eventually(func(g Gomega) {
		current := &unstructured.Unstructured{}
		current.SetGroupVersionKind(kafkaUserGVK)
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: name, Namespace: scenario.Namespace,
		}, current)).To(Succeed())
		g.Expect(unstructuredReady(current)).To(BeTrue(), "the KafkaUser is not Ready yet")

		secret := &corev1.Secret{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: name, Namespace: scenario.Namespace,
		}, secret)).To(Succeed(), "the KafkaUser credentials secret is not provisioned yet")
		g.Expect(secret.Data).To(HaveKey("sasl.jaas.config"))
	}, readyTimeout, 2*time.Second).Should(Succeed(),
		"timed out after %s waiting for the KafkaUser %s/%s to become Ready",
		readyTimeout, scenario.Namespace, name)
}
