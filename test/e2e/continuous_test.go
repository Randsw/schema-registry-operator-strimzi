//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"

	"github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// The continuous-availability scenario rotates the user-provided REST TLS
// secret while an in-cluster probe continuously reads /subjects through the
// Service. Every request after the first successful baseline must succeed;
// the rolling update must not remove all ready endpoints.
var _ = Describe("StrimziSchemaRegistry e2e continuous rotation traffic scenario", Ordered, Serial, func() {
	var (
		fixture   *registryFixture
		material  *userTLSMaterial
		probe     *probePod
		tlsSecret string
	)

	BeforeAll(func() {
		fixture = newRegistryFixture("continuous")
		material = newUserTLSMaterial(fixture.Name)
		tlsSecret = fixture.Name + "-user-tls"
		probe = newProbePod(scenario.Namespace, "continuous-probe")
	})

	AfterAll(func() {
		ctx := context.Background()
		By("deleting the continuous probe pod")
		probe.stop(ctx)
		By("deleting the isolated StrimziSchemaRegistry CR")
		fixture.delete(ctx)
		By("deleting the user TLS secret")
		deleteSecretIfExists(ctx, tlsSecret)
		By("deleting the isolated KafkaUser")
		fixture.deleteKafkaUser(ctx)
	})

	It("serves every request while the REST TLS secret rotates", func() {
		ctx := context.Background()
		fixture.ensureKafkaUser(ctx)

		By("creating the user PEM TLS secret")
		applySecret(ctx, tlsSecret, corev1.SecretTypeTLS, material.pemData())

		By("applying the CR with the user TLS secret")
		Expect(fixture.apply(ctx, false, true, nil, func(spec *v1beta1.StrimziSchemaRegistrySpec) {
			spec.TLSSecretName = tlsSecret
		})).To(Succeed())
		fixture.waitReady(ctx)
		fixture.waitRollout(ctx)
		fixture.verifyRoundTrip(material.cluster, nil)

		By("starting the continuous in-cluster probe")
		probe.start(ctx)
		target := fmt.Sprintf("https://%s.%s.svc:443/subjects", fixture.Name, scenario.Namespace)

		stop := make(chan struct{})
		done := make(chan struct{})
		var mu sync.Mutex
		var failures []string
		successes := 0
		baseline := false

		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				out, err := probe.curlInsecure(ctx, target)
				ok := err == nil && strings.Contains(out, "[")
				if !ok {
					// Kubernetes Service endpoint and kube-proxy updates can
					// trail a readiness transition by a few seconds. Retry
					// briefly; a sustained gap is still a failure.
					for i := 0; i < 10 && !ok; i++ {
						time.Sleep(500 * time.Millisecond)
						out, err = probe.curlInsecure(ctx, target)
						ok = err == nil && strings.Contains(out, "[")
					}
				}
				mu.Lock()
				if ok {
					baseline = true
					successes++
				} else if baseline {
					failures = append(failures, fmt.Sprintf("%v: %s", err, strings.TrimSpace(out)))
				}
				mu.Unlock()
				time.Sleep(250 * time.Millisecond)
			}
		}()

		By("rotating the user TLS secret")
		rotated := newUserTLSMaterial(fixture.Name)
		applySecret(ctx, tlsSecret, corev1.SecretTypeTLS, rotated.pemData())
		waitForDeploymentTLSVersion(ctx, fixture.Name, tlsSecret)
		fixture.waitRollout(ctx)
		fixture.waitReady(ctx)
		fixture.verifyRoundTrip(rotated.cluster, nil)

		// Keep probing briefly after the rollout so a late endpoint gap is
		// observed too, then stop the loop.
		time.Sleep(2 * time.Second)
		close(stop)
		<-done

		mu.Lock()
		defer mu.Unlock()
		Expect(baseline).To(BeTrue(), "the continuous probe never observed a successful baseline")
		Expect(successes).To(BeNumerically(">", 5),
			"expected several successful requests during the rotation, got %d", successes)
		Expect(failures).To(BeEmpty(),
			"every post-baseline request must succeed during a supported rotation; failures: %v", failures)
	})
})
