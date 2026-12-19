//go:build e2e

package e2e

import (
	"context"
	"strings"
	"time"

	. "github.com/onsi/gomega"

	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// verifyResilienceDefaultsFor asserts the operator-managed resilience defaults
// on the named CR: a PodDisruptionBudget with maxUnavailable=1 selecting the
// registry pods and a preStop hook on the Schema Registry container.
func verifyResilienceDefaultsFor(ctx context.Context, name string) {
	Eventually(func(g Gomega) {
		pdb := &policyv1.PodDisruptionBudget{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      name + "-pdb",
			Namespace: scenario.Namespace,
		}, pdb)).To(Succeed())
		g.Expect(pdb.Spec.MaxUnavailable).NotTo(BeNil())
		g.Expect(*pdb.Spec.MaxUnavailable).To(Equal(intstr.FromInt32(1)),
			"maxUnavailable must be 1 so a drain evicts at most one replica")
		g.Expect(pdb.Spec.Selector).NotTo(BeNil())
		g.Expect(pdb.Spec.Selector.MatchLabels).To(HaveKeyWithValue("app", name))
		g.Expect(pdb.OwnerReferences).NotTo(BeEmpty(),
			"the PodDisruptionBudget must be owned by the CR for garbage collection")
	}, statusTimeout, 2*time.Second).Should(Succeed(),
		"timed out after %s waiting for the PodDisruptionBudget of %s/%s",
		statusTimeout, scenario.Namespace, name)

	dep := deploymentFor(ctx, name)
	Expect(dep.Spec.Template.Spec.Containers).NotTo(BeEmpty(),
		"the Schema Registry Deployment has no containers")
	lifecycle := dep.Spec.Template.Spec.Containers[0].Lifecycle
	Expect(lifecycle).NotTo(BeNil(), "expected a default preStop lifecycle hook")
	Expect(lifecycle.PreStop).NotTo(BeNil(), "expected a default preStop handler")
	Expect(lifecycle.PreStop.Exec).NotTo(BeNil(), "expected an exec preStop handler")
	Expect(strings.Join(lifecycle.PreStop.Exec.Command, " ")).To(ContainSubstring("sleep"),
		"expected the preStop hook to pause briefly for endpoint withdrawal")
}
