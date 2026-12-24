//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
)

// continuousTrafficMonitor keeps probing a fixed URL while rollouts happen,
// recording any failure after the first successful baseline.
type continuousTrafficMonitor struct {
	ctx       context.Context
	probe     *probePod
	target    string
	stop      chan struct{}
	done      chan struct{}
	mu        sync.Mutex
	baseline  bool
	successes int
	failures  []string
}

func startContinuousTrafficMonitor(ctx context.Context, probe *probePod, target string) *continuousTrafficMonitor {
	m := &continuousTrafficMonitor{
		ctx:    ctx,
		probe:  probe,
		target: target,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(m.done)
		for {
			select {
			case <-m.stop:
				return
			default:
			}
			out, err := probe.curlInsecure(ctx, target)
			ok := err == nil && strings.Contains(out, "[")
			if !ok {
				for i := 0; i < 10 && !ok; i++ {
					time.Sleep(500 * time.Millisecond)
					out, err = probe.curlInsecure(ctx, target)
					ok = err == nil && strings.Contains(out, "[")
				}
			}
			m.mu.Lock()
			if ok {
				m.baseline = true
				m.successes++
			} else if m.baseline {
				m.failures = append(m.failures, fmt.Sprintf("%v: %s", err, strings.TrimSpace(out)))
			}
			m.mu.Unlock()
			time.Sleep(250 * time.Millisecond)
		}
	}()
	return m
}

func (m *continuousTrafficMonitor) successfulRequests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.successes
}

func (m *continuousTrafficMonitor) finish() {
	time.Sleep(2 * time.Second)
	close(m.stop)
	<-m.done
	m.mu.Lock()
	defer m.mu.Unlock()
	Expect(m.baseline).To(BeTrue(), "the continuous traffic monitor never observed a successful baseline")
	Expect(m.successes).To(BeNumerically(">", 5), "expected several successful writes/reads during rollouts, got %d", m.successes)
	Expect(m.failures).To(BeEmpty(), "every post-baseline request must succeed during serialized multi-ordinal rollouts; failures: %v", m.failures)
}

// retagRegistryImageInKindNode creates an additional tag for an already-pulled
// registry image inside the kind node's containerd, so an image-change rollout
// can run offline without pulling a different upstream image.
func retagRegistryImageInKindNode(ctx context.Context, sourceImage, targetImage string) {
	nodes := &corev1.NodeList{}
	Expect(k8sClient.List(ctx, nodes)).To(Succeed())
	Expect(nodes.Items).NotTo(BeEmpty(), "no kind node found for image retag")
	node := nodes.Items[0].Name
	var lastOut []byte
	for _, src := range []string{"docker.io/" + sourceImage, sourceImage} {
		cmd := exec.Command("docker", "exec", node, "ctr", "-n", "k8s.io", "images", "tag", src, "docker.io/"+targetImage)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return
		}
		lastOut = out
	}
	Fail(fmt.Sprintf("failed to retag %s -> %s in kind node %s: %s", sourceImage, targetImage, node, lastOut))
}

func waitForOrdinalImage(ctx context.Context, name string, replicas int, image string) {
	for i := 0; i < replicas; i++ {
		ordinal := i
		Eventually(func(g Gomega) {
			dep := &appsv1.Deployment{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: fmt.Sprintf("%s-%d", name, ordinal), Namespace: scenario.Namespace,
			}, dep)).To(Succeed())
			g.Expect(dep.Spec.Template.Spec.Containers).NotTo(BeEmpty())
			g.Expect(dep.Spec.Template.Spec.Containers[0].Image).To(Equal(image))
		}, readyTimeout, 2*time.Second).Should(Succeed(), "ordinal %d did not converge to image %s", i, image)
	}
}

// The Phase 5 multi-ordinal continuity scenario runs the serialized rollout
// paths under continuous reads through the shared Service: a real image
// change, a simulated cluster CA rotation and a SASL credential rotation.
// Only one ordinal Deployment may roll at a time, so the shared endpoint must
// keep serving throughout.
var _ = Describe("StrimziSchemaRegistry e2e multi-ordinal continuous traffic", Ordered, Serial, func() {
	const replicaCount = 2

	var (
		fixture *registryFixture
		ca      *clusterCA
		probe   *probePod
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("ordinal-downtime")
		probe = newProbePod(scenario.Namespace, "ordinal-downtime-probe")
		var err error
		ca, err = fetchClusterCA(context.Background())
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		ctx := context.Background()
		probe.stop(ctx)
		fixture.delete(ctx)
		fixture.deleteKafkaUser(ctx)
	})

	It("keeps serving through image, CA, and SCRAM rotation rollouts", func() {
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)
		Expect(fixture.apply(ctx, false, true, ptr.To(int32(replicaCount)))).To(Succeed())
		waitForOrdinalDeployments(ctx, fixture.Name, replicaCount)
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(ca, nil)

		probe.start(ctx)
		target := fmt.Sprintf("https://%s.%s.svc:443/subjects", fixture.Name, scenario.Namespace)
		monitor := startContinuousTrafficMonitor(ctx, probe, target)
		Eventually(monitor.successfulRequests, 30*time.Second, 500*time.Millisecond).Should(BeNumerically(">", 0))

		By("rolling a real image change across ordinals under continuous reads")
		altImage := "confluentinc/cp-schema-registry:e2e-rollout"
		retagRegistryImageInKindNode(ctx, registryImage, altImage)
		Expect(fixture.apply(ctx, false, true, ptr.To(int32(replicaCount)), func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.Template.Spec.Containers[0].Image = altImage
			spec.Template.Spec.Containers[0].ImagePullPolicy = corev1.PullIfNotPresent
		})).To(Succeed())
		waitForOrdinalImage(ctx, fixture.Name, replicaCount, altImage)
		for i := 0; i < replicaCount; i++ {
			waitForOrdinalRollout(ctx, fixture.Name, i)
		}
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(ca, nil)

		By("rotating cluster CA inputs under continuous reads")
		caSecretName := scenario.ClusterName + "-cluster-ca-cert"
		beforeCA := waitForSecretWithKey(ctx, caSecretName, "ca.crt")
		beforeOrdinalSecrets := map[int]*corev1.Secret{}
		for i := 0; i < replicaCount; i++ {
			name := fmt.Sprintf("%s-tls-%d", fixture.Name, i)
			secret := waitForSecretWithKey(ctx, name, "tls-keystore.jks")
			beforeOrdinalSecrets[i] = secret
			Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
				current := &corev1.Secret{}
				if err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: scenario.Namespace}, current); err != nil {
					return err
				}
				if current.Annotations == nil {
					current.Annotations = map[string]string{}
				}
				current.Annotations[caInputHashAnnotationKey] = "stale-e2e-phase5-trigger"
				return k8sClient.Update(ctx, current)
			})).To(Succeed())
		}
		touchClusterCAAnnotation(ctx, caSecretName)
		for i := 0; i < replicaCount; i++ {
			ordinal := i
			secretName := fmt.Sprintf("%s-tls-%d", fixture.Name, ordinal)
			Eventually(func(g Gomega) {
				secret := &corev1.Secret{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: secretName, Namespace: scenario.Namespace}, secret)).To(Succeed())
				g.Expect(secret.Annotations[caInputHashAnnotationKey]).NotTo(Equal("stale-e2e-phase5-trigger"))
				// CA data itself is unchanged, but the renewed secret must be
				// usable (the hash marker may remain equal to the old digest
				// when only the recorded marker was staled; the rollout marker
				// must track the current secret version).
				dep := &appsv1.Deployment{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Name: fmt.Sprintf("%s-%d", fixture.Name, ordinal), Namespace: scenario.Namespace,
				}, dep)).To(Succeed())
				g.Expect(dep.Spec.Template.Annotations).To(HaveKeyWithValue(tlsVersionAnnotationKey, secret.ResourceVersion))
			}, statusTimeout, 2*time.Second).Should(Succeed(), "ordinal %d TLS secret/rollout marker did not converge", i)
			waitForOrdinalRollout(ctx, fixture.Name, i)
		}
		Expect(beforeCA.ResourceVersion).NotTo(BeEmpty())
		Expect(beforeOrdinalSecrets).To(HaveLen(replicaCount))
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(ca, nil)

		if scenario.SecurityProtocol == "SASL_SSL" || scenario.SecurityProtocol == "SASL_PLAINTEXT" {
			By("rotating SCRAM credentials across ordinals under continuous reads")
			oldSecret := waitForSecretWithKey(ctx, fixture.Name, "sasl.jaas.config")
			oldVersion := oldSecret.ResourceVersion
			oldPassword := string(oldSecret.Data["password"])
			Expect(k8sClient.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
				Name: fixture.Name, Namespace: scenario.Namespace,
			}})).To(Succeed())

			var newSecret *corev1.Secret
			Eventually(func(g Gomega) {
				current := &corev1.Secret{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: fixture.Name, Namespace: scenario.Namespace}, current)).To(Succeed())
				g.Expect(current.ResourceVersion).NotTo(Equal(oldVersion))
				g.Expect(string(current.Data["password"])).NotTo(BeEmpty())
				g.Expect(string(current.Data["password"])).NotTo(Equal(oldPassword))
				newSecret = current
			}, statusTimeout, 2*time.Second).Should(Succeed(), "Strimzi did not recreate rotated SCRAM credentials")

			for i := 0; i < replicaCount; i++ {
				ordinal := i
				Eventually(func(g Gomega) {
					dep := &appsv1.Deployment{}
					g.Expect(k8sClient.Get(ctx, types.NamespacedName{
						Name: fmt.Sprintf("%s-%d", fixture.Name, ordinal), Namespace: scenario.Namespace,
					}, dep)).To(Succeed())
					g.Expect(dep.Spec.Template.Annotations).To(
						HaveKeyWithValue(saslUserVersionAnnotationKey, newSecret.ResourceVersion),
						"ordinal %d did not record the rotated SASL secret version", ordinal)
				}, statusTimeout, 2*time.Second).Should(Succeed())
				waitForOrdinalRollout(ctx, fixture.Name, i)
			}
			fixture.waitReady(ctx)
			fixture.verifyRoundTrip(ca, nil)
		}

		monitor.finish()
	})
})

func touchClusterCAAnnotation(ctx context.Context, name string) {
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secret := &corev1.Secret{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: scenario.Namespace}, secret); err != nil {
			return err
		}
		if secret.Annotations == nil {
			secret.Annotations = map[string]string{}
		}
		secret.Annotations["e2e.randsw.code/ca-reconcile"] = fmt.Sprintf("%d", time.Now().UnixNano())
		return k8sClient.Update(ctx, secret)
	})
	Expect(err).NotTo(HaveOccurred(), "failed to trigger the cluster CA Secret watch event")
}

// Phase 5 certificate-renewal continuity: with cert-manager installed before
// the operator, changing spec.certificate.dnsNames renews the per-ordinal
// Certificate/Secret pairs and rolls the ordinal Deployments one at a time
// while the shared Service keeps serving.
var _ = Describe("StrimziSchemaRegistry e2e multi-ordinal certificate renewal traffic", Ordered, Serial, func() {
	const (
		issuerName   = "e2e-phase5-cm-issuer"
		caSecret     = "e2e-phase5-cm-ca"
		firstDNS     = "phase5-first.cert-manager.example"
		rotatedDNS   = "phase5-rotated.cert-manager.example"
		replicaCount = 2
	)
	certificateGVK := schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"}
	issuerGVK := schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Issuer"}

	var (
		fixture *registryFixture
		testCA  *testutil.TestCA
		userCA  *clusterCA
		probe   *probePod
	)

	BeforeAll(func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			return
		}
		fixture = newRegistryFixture("ordinal-cm-renewal")
		probe = newProbePod(scenario.Namespace, "ordinal-cm-renewal-probe")
		var err error
		testCA, err = testutil.GenerateTestCA()
		Expect(err).NotTo(HaveOccurred())
		userCA = &clusterCA{certPEM: []byte(testCA.CACertPEM), cert: testCA.CACert, key: testCA.CAKey}
	})

	AfterAll(func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			return
		}
		ctx := context.Background()
		probe.stop(ctx)
		fixture.delete(ctx)
		issuer := &unstructured.Unstructured{}
		issuer.SetGroupVersionKind(issuerGVK)
		issuer.SetName(issuerName)
		issuer.SetNamespace(scenario.Namespace)
		_ = k8sClient.Delete(ctx, issuer)
		deleteSecretIfExists(ctx, caSecret)
		for i := 0; i < replicaCount; i++ {
			deleteSecretIfExists(ctx, fmt.Sprintf("%s-cm-tls-%d", fixture.Name, i))
		}
		fixture.deleteKafkaUser(ctx)
	})

	It("renews per-ordinal certificates under continuous traffic", func() {
		if os.Getenv("E2E_CERT_MANAGER") != "true" {
			Skip("multi-ordinal cert-manager renewal runs only in the dedicated cert-manager CI job")
		}
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)

		applySecret(ctx, caSecret, corev1.SecretTypeTLS, map[string][]byte{
			"tls.crt": []byte(testCA.CACertPEM),
			"tls.key": []byte(testCA.CAKeyPEM),
			"ca.crt":  []byte(testCA.CACertPEM),
		})
		issuer := &unstructured.Unstructured{}
		issuer.SetGroupVersionKind(issuerGVK)
		issuer.SetName(issuerName)
		issuer.SetNamespace(scenario.Namespace)
		issuer.Object["spec"] = map[string]interface{}{"ca": map[string]interface{}{"secretName": caSecret}}
		Expect(k8sClient.Create(ctx, issuer)).To(Succeed())
		Eventually(func(g Gomega) {
			current := &unstructured.Unstructured{}
			current.SetGroupVersionKind(issuerGVK)
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: issuerName, Namespace: scenario.Namespace}, current)).To(Succeed())
			g.Expect(unstructuredReady(current)).To(BeTrue())
		}, statusTimeout, 2*time.Second).Should(Succeed())

		certConfig := func(dnsName string) func(*v1beta1.StrimziSchemaRegistrySpec) {
			return func(spec *v1beta1.StrimziSchemaRegistrySpec) {
				spec.Certificate = &v1beta1.CertificateConfig{
					IssuerRef: v1beta1.CertificateIssuerRef{Name: issuerName, Kind: "Issuer"},
					DNSNames:  []string{dnsName},
				}
			}
		}
		Expect(fixture.apply(ctx, false, true, ptr.To(int32(replicaCount)), certConfig(firstDNS))).To(Succeed())
		for i := 0; i < replicaCount; i++ {
			Eventually(func(g Gomega) {
				secret := &corev1.Secret{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Name: fmt.Sprintf("%s-cm-tls-%d", fixture.Name, i), Namespace: scenario.Namespace,
				}, secret)).To(Succeed())
				g.Expect(secret.Data).To(HaveKey("tls.crt"))
			}, readyTimeout, 2*time.Second).Should(Succeed())
		}
		waitForOrdinalDeployments(ctx, fixture.Name, replicaCount)
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(userCA, nil)

		before := map[int]string{}
		for i := 0; i < replicaCount; i++ {
			secret := waitForSecretWithKey(ctx, fmt.Sprintf("%s-cm-tls-%d", fixture.Name, i), "tls.crt")
			before[i] = secret.ResourceVersion
		}

		probe.start(ctx)
		target := fmt.Sprintf("https://%s.%s.svc:443/subjects", fixture.Name, scenario.Namespace)
		monitor := startContinuousTrafficMonitor(ctx, probe, target)
		Eventually(monitor.successfulRequests, 30*time.Second, 500*time.Millisecond).Should(BeNumerically(">", 0))

		By("changing spec.certificate.dnsNames under continuous reads")
		Expect(fixture.apply(ctx, false, true, ptr.To(int32(replicaCount)), certConfig(rotatedDNS))).To(Succeed())
		for i := 0; i < replicaCount; i++ {
			ordinal := i
			Eventually(func(g Gomega) {
				cert := &unstructured.Unstructured{}
				cert.SetGroupVersionKind(certificateGVK)
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Name: fmt.Sprintf("%s-%d", fixture.Name, ordinal), Namespace: scenario.Namespace,
				}, cert)).To(Succeed())
				g.Expect(unstructuredReady(cert)).To(BeTrue())
				spec, _, err := unstructured.NestedMap(cert.Object, "spec")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(spec["dnsNames"]).To(ContainElement(rotatedDNS))

				secret := &corev1.Secret{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Name: fmt.Sprintf("%s-cm-tls-%d", fixture.Name, ordinal), Namespace: scenario.Namespace,
				}, secret)).To(Succeed())
				g.Expect(secret.ResourceVersion).NotTo(Equal(before[ordinal]))
			}, readyTimeout, 2*time.Second).Should(Succeed(), "ordinal %d certificate secret was not reissued", i)
			waitForOrdinalRollout(ctx, fixture.Name, i)
		}
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(userCA, nil)
		monitor.finish()
	})
})
