//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

const (
	netpolProbeName         = "netpol-probe"
	customDNSName           = "e2e-custom-dns"
	defaultDenyPolicyName   = "e2e-default-deny-all"
	allowPlatformPolicyName = "e2e-allow-platform-pods"
	allowPlatformKey        = "e2e.networkpolicy/allow-all"
)

// The default-deny NetworkPolicy scenario runs in a dedicated job. It deploys
// the Schema Registry into the kafka namespace after applying a namespace-wide
// default-deny NetworkPolicy (with an allow-all policy for the pre-existing
// platform pods) and after relabelling cluster DNS to a non-kube-dns pod
// selector. Only the operator's own NetworkPolicy can allow the registry pod to
// resolve the Kafka bootstrap name and reach Kafka, so a successful REST
// round-trip proves both the default-deny ingress/egress allowances and that
// the DNS egress rule does not depend on the kube-dns label.
var _ = Describe("StrimziSchemaRegistry e2e default-deny NetworkPolicy scenario", Ordered, Serial, func() {
	var (
		fixture     *registryFixture
		probe       *probePod
		origDNS     *appsv1.Deployment
		origDNSName string
		origDNSEnv  map[string]string
		configured  bool
	)

	BeforeAll(func() {
		if os.Getenv("E2E_NETWORKPOLICY_SCENARIO") != "true" {
			return
		}
		ctx := context.Background()
		fixture = newRegistryFixture("netpol")

		By("relocating cluster DNS to a non-kube-dns selector")
		origDNS, origDNSName, origDNSEnv = relocateClusterDNS(ctx)

		By("starting the in-namespace probe before applying default-deny")
		probe = newProbePod(scenario.Namespace, netpolProbeName)
		probe.start(ctx)

		By("labelling the pre-existing platform pods and applying the policies")
		labelPlatformPods(ctx)
		applyScenarioNetworkPolicies(ctx)
		configured = true
	})

	AfterAll(func() {
		ctx := context.Background()
		if probe != nil {
			probe.stop(ctx)
		}
		if configured {
			deleteScenarioNetworkPolicies(ctx)
			fixture.delete(ctx)
		}
		if origDNS != nil {
			restoreClusterDNS(ctx, origDNS, origDNSName, origDNSEnv)
		}
	})

	It("serves the registry under a default-deny namespace and custom cluster DNS", func() {
		if os.Getenv("E2E_NETWORKPOLICY_SCENARIO") != "true" {
			Skip("the default-deny NetworkPolicy scenario runs only in its dedicated CI job")
		}
		ctx := context.Background()

		By("applying the CR with spec.networkpolicy.enabled=true")
		Expect(fixture.apply(ctx, false, false, nil, func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.NetworkPolicy = &v1beta1.NetworkPolicy{Enabled: true}
		})).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		verifyResilienceDefaultsFor(ctx, fixture.Name)

		By("asserting the operator NetworkPolicy allows DNS on port 53 without peer selectors")
		np := &networkingv1.NetworkPolicy{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      fixture.Name + "-network-policy",
			Namespace: scenario.Namespace,
		}, np)).To(Succeed())
		Expect(np.Spec.Egress).To(HaveLen(3))
		dnsRule := np.Spec.Egress[1]
		Expect(dnsRule.To).To(BeEmpty(),
			"DNS egress must allow any cluster DNS destination, not only kube-dns")
		dnsPort := intstr.FromInt32(53)
		Expect(dnsRule.Ports).To(ContainElement(networkingv1.NetworkPolicyPort{
			Protocol: ptr.To(corev1.ProtocolUDP),
			Port:     &dnsPort,
		}))

		By("probing the registry from inside the default-deny namespace")
		target := fmt.Sprintf("http://%s.%s.svc:80/subjects", fixture.Name, scenario.Namespace)
		Eventually(func(g Gomega) {
			out, err := probe.curl(ctx, target)
			g.Expect(err).NotTo(HaveOccurred(), "curl failed with output %q", out)
			g.Expect(out).To(ContainSubstring("["),
				"expected the Schema Registry to answer /subjects through the policies, got %q", out)
		}, statusTimeout, 2*time.Second).Should(Succeed())
	})
})

// relocateClusterDNS replaces the cluster DNS backend with a cloned CoreDNS
// Deployment whose pods carry only the custom app label, repoints the kube-dns
// Service selector at it and scales the original kube-dns-labelled Deployment
// to zero. It returns what is needed to restore the original layout.
func relocateClusterDNS(ctx context.Context) (*appsv1.Deployment, string, map[string]string) {
	deps := &appsv1.DeploymentList{}
	Expect(k8sClient.List(ctx, deps, client.InNamespace("kube-system"))).To(Succeed())
	var orig *appsv1.Deployment
	for i := range deps.Items {
		dep := &deps.Items[i]
		if dep.Labels["k8s-app"] == "kube-dns" || dep.Spec.Template.Labels["k8s-app"] == "kube-dns" {
			orig = dep.DeepCopy()
			break
		}
	}
	Expect(orig).NotTo(BeNil(), "no kube-dns-labelled CoreDNS Deployment found in kube-system")

	svc := &corev1.Service{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "kube-dns", Namespace: "kube-system"}, svc)).To(Succeed())
	origSelector := map[string]string{}
	for k, v := range svc.Spec.Selector {
		origSelector[k] = v
	}

	podLabels := map[string]string{}
	for k, v := range orig.Spec.Template.Labels {
		if k != "k8s-app" {
			podLabels[k] = v
		}
	}
	podLabels["app"] = customDNSName

	custom := orig.DeepCopy()
	custom.ObjectMeta = metav1.ObjectMeta{
		Name:      customDNSName,
		Namespace: "kube-system",
		Labels:    map[string]string{"app": customDNSName},
	}
	custom.Spec.Replicas = ptr.To(int32(1))
	custom.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": customDNSName}}
	custom.Spec.Template.Labels = podLabels
	custom.Status = appsv1.DeploymentStatus{}
	Expect(k8sClient.Create(ctx, custom)).To(Succeed())
	Eventually(func(g Gomega) {
		current := &appsv1.Deployment{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: customDNSName, Namespace: "kube-system",
		}, current)).To(Succeed())
		g.Expect(current.Status.ObservedGeneration).To(BeNumerically(">=", current.Generation))
		g.Expect(current.Status.AvailableReplicas).To(Equal(int32(1)))
	}, readyTimeout, 2*time.Second).Should(Succeed(), "custom DNS Deployment did not become available")

	Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &corev1.Service{}
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "kube-dns", Namespace: "kube-system",
		}, current); err != nil {
			return err
		}
		current.Spec.Selector = map[string]string{"app": customDNSName}
		return k8sClient.Update(ctx, current)
	})).To(Succeed(), "failed to repoint the kube-dns Service at the custom DNS pods")

	Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &appsv1.Deployment{}
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: orig.Name, Namespace: orig.Namespace,
		}, current); err != nil {
			return err
		}
		current.Spec.Replicas = ptr.To(int32(0))
		return k8sClient.Update(ctx, current)
	})).To(Succeed(), "failed to scale down the original CoreDNS Deployment")

	Eventually(func(g Gomega) {
		endpoints := &corev1.Endpoints{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: "kube-dns", Namespace: "kube-system",
		}, endpoints)).To(Succeed())
		customEndpoints := 0
		for _, subset := range endpoints.Subsets {
			for _, addr := range subset.Addresses {
				if addr.TargetRef != nil && strings.HasPrefix(addr.TargetRef.Name, customDNSName+"-") {
					customEndpoints++
				}
			}
		}
		g.Expect(customEndpoints).To(BeNumerically(">", 0),
			"the kube-dns Service does not route to the custom DNS pods yet")
	}, statusTimeout, 2*time.Second).Should(Succeed())

	return orig, orig.Name, origSelector
}

// restoreClusterDNS restores the original kube-dns Service selector and
// Deployment scale and removes the custom DNS fixture.
func restoreClusterDNS(ctx context.Context, orig *appsv1.Deployment, origName string, origSelector map[string]string) {
	_ = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &corev1.Service{}
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "kube-dns", Namespace: "kube-system",
		}, current); err != nil {
			return err
		}
		current.Spec.Selector = origSelector
		return k8sClient.Update(ctx, current)
	})
	_ = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := &appsv1.Deployment{}
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: origName, Namespace: "kube-system",
		}, current); err != nil {
			return err
		}
		current.Spec.Replicas = orig.Spec.Replicas
		return k8sClient.Update(ctx, current)
	})
	custom := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: customDNSName, Namespace: "kube-system",
	}}
	_ = client.IgnoreNotFound(k8sClient.Delete(ctx, custom))
}

// labelPlatformPods adds the allow-all label to every pod already running in
// the scenario namespace (operator, Strimzi components, Kafka pods, probe), so
// the namespace default-deny policy only restricts the Schema Registry pods
// created later. Those pods are governed by the operator's NetworkPolicy.
func labelPlatformPods(ctx context.Context) {
	pods := &corev1.PodList{}
	Expect(k8sClient.List(ctx, pods, client.InNamespace(scenario.Namespace))).To(Succeed())
	for i := range pods.Items {
		pod := &pods.Items[i]
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			current := &corev1.Pod{}
			if err := k8sClient.Get(ctx, types.NamespacedName{
				Name: pod.Name, Namespace: pod.Namespace,
			}, current); err != nil {
				return err
			}
			if current.Labels == nil {
				current.Labels = map[string]string{}
			}
			if current.Labels[allowPlatformKey] == "true" {
				return nil
			}
			current.Labels[allowPlatformKey] = "true"
			return k8sClient.Update(ctx, current)
		})
		Expect(err).NotTo(HaveOccurred(), "failed to label platform pod %s/%s", pod.Namespace, pod.Name)
	}
}

// applyScenarioNetworkPolicies creates the allow-all policy for labelled
// platform pods first and then the namespace-wide default-deny policy.
func applyScenarioNetworkPolicies(ctx context.Context) {
	allow := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: allowPlatformPolicyName, Namespace: scenario.Namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{allowPlatformKey: "true"}},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{}},
			Egress:  []networkingv1.NetworkPolicyEgressRule{{}},
		},
	}
	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: defaultDenyPolicyName, Namespace: scenario.Namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
		},
	}
	Expect(k8sClient.Create(ctx, allow)).To(Succeed())
	Expect(k8sClient.Create(ctx, deny)).To(Succeed())
}

func deleteScenarioNetworkPolicies(ctx context.Context) {
	for _, name := range []string{defaultDenyPolicyName, allowPlatformPolicyName} {
		policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: scenario.Namespace,
		}}
		err := k8sClient.Delete(ctx, policy)
		Expect(err == nil || apierrors.IsNotFound(err)).To(BeTrue(),
			"failed to delete test NetworkPolicy %s/%s: %v", scenario.Namespace, name, err)
	}
}
