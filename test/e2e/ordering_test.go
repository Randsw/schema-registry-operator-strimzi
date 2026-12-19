//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The install-ordering scenario runs in a dedicated job where the operator is
// installed and the StrimziSchemaRegistry CR is applied while no Kafka cluster
// exists yet. The CR must report Ready=False/DependencyNotReady without
// creating a Deployment, then converge to Ready=True and serve once the Kafka
// cluster and storage topic are applied afterwards.
var _ = Describe("StrimziSchemaRegistry e2e Kafka not ready at install scenario", Ordered, Serial, func() {
	var fixture *registryFixture

	BeforeAll(func() {
		fixture = newRegistryFixture("ordering")
	})

	AfterAll(func() {
		if os.Getenv("E2E_ORDERING_SCENARIO") != "true" {
			return
		}
		ctx := context.Background()
		fixture.delete(ctx)
		// Best-effort cleanup of the Kafka resources applied by this spec.
		_ = deleteKafkaManifest(ctx, "manifests/kafkatopic.yaml")
		_ = deleteKafkaManifest(ctx, "manifests/kafka-plaintext.yaml")
	})

	It("waits with DependencyNotReady until Kafka is installed and then converges", func() {
		if os.Getenv("E2E_ORDERING_SCENARIO") != "true" {
			Skip("the Kafka-not-ready-at-install scenario runs only in its dedicated CI job")
		}
		ctx := context.Background()

		By("applying the CR before any Kafka cluster exists")
		Expect(fixture.apply(ctx, false, true, nil)).To(Succeed())

		By("asserting Ready=False/DependencyNotReady and no Deployment")
		waitForConditionFor(ctx, fixture.Name, statusTimeout, func(cond *metav1.Condition) bool {
			return cond.Status == metav1.ConditionFalse && cond.Reason == "DependencyNotReady"
		})
		current := &v1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      fixture.Name,
			Namespace: scenario.Namespace,
		}, current)).To(Succeed())
		Expect(current.Status.Status).To(Equal("NotReady"))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, deploymentKeyFor(fixture.Name), &appsv1.Deployment{}))).To(BeTrue(),
			"the operator must not create a Deployment while Kafka is missing")

		By("installing the Kafka cluster and storage topic after the CR")
		Expect(applyKafkaManifest(ctx, "manifests/kafka-plaintext.yaml")).To(Succeed())
		Expect(applyKafkaManifest(ctx, "manifests/kafkatopic.yaml")).To(Succeed())
		waitForKafkaReady(ctx)

		By("waiting for the watch-driven convergence to Ready and serving the REST API")
		ca, err := fetchClusterCA(ctx)
		Expect(err).NotTo(HaveOccurred())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(ca, nil)
	})
})

// applyKafkaManifest applies a Kafka manifest from the e2e manifests directory
// into the scenario namespace using kubectl (the Strimzi CRs are unstructured
// fixtures not registered in the test client's scheme).
func applyKafkaManifest(ctx context.Context, path string) error {
	cmd := exec.CommandContext(ctx, "kubectl", "apply", "-n", scenario.Namespace, "-f", path)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return &manifestError{path: path, output: string(output), err: err}
	}
	return nil
}

// deleteKafkaManifest deletes a Kafka manifest, ignoring failures because the
// manifest may never have been applied if the spec failed early.
func deleteKafkaManifest(ctx context.Context, path string) error {
	cmd := exec.CommandContext(ctx, "kubectl", "delete", "-n", scenario.Namespace,
		"--ignore-not-found=true", "-f", path)
	return cmd.Run()
}

type manifestError struct {
	path   string
	output string
	err    error
}

func (e *manifestError) Error() string {
	return "kubectl apply " + e.path + " failed: " + e.err.Error() + ": " + e.output
}

func (e *manifestError) Unwrap() error { return e.err }
