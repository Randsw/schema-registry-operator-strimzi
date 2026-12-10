//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const kcatImage = "edenhill/kcat:1.7.1"

// kcatPod runs short-lived kcat pods that verify real Kafka SCRAM
// credentials. A one-shot pod avoids depending on a shell/sleep binary or a
// long-lived exec container inside the image.
type kcatPod struct {
	namespace string
	name      string
	counter   int32
}

func newKcatPod(namespace, name string) *kcatPod {
	return &kcatPod{namespace: namespace, name: name}
}

// verifySCRAM returns nil when kcat can list metadata with the credentials.
func (p *kcatPod) verifySCRAM(ctx context.Context, bootstrap, username, password string, tlsTransport bool) (string, error) {
	protocol := "SASL_PLAINTEXT"
	if tlsTransport {
		protocol = "SASL_SSL"
	}
	args := []string{
		"-b", firstBootstrapAddress(bootstrap),
		"-L",
		"-X", "security.protocol=" + protocol,
		"-X", "sasl.mechanism=SCRAM-SHA-512",
		"-X", "sasl.username=" + username,
		"-X", "sasl.password=" + password,
	}
	if tlsTransport {
		args = append(args, "-X", "ssl.ca.location=/certs/ca.crt")
	}

	name := p.name + "-" + strconv.Itoa(int(atomic.AddInt32(&p.counter, 1)))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.namespace},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name:            "kcat",
				Image:           kcatImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"kcat"},
				Args:            args,
				VolumeMounts: []corev1.VolumeMount{{
					Name:      "ca",
					MountPath: "/certs",
					ReadOnly:  true,
				}},
			}},
			Volumes: []corev1.Volume{{
				Name: "ca",
				VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
					SecretName: scenario.ClusterName + "-cluster-ca-cert",
				}},
			}},
		},
	}
	if err := k8sClient.Create(ctx, pod); err != nil {
		return "", fmt.Errorf("failed to create kcat pod: %w", err)
	}
	defer func() {
		_ = k8sClient.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.namespace}}, clientGraceZero())
	}()

	var logs string
	var runErr error
	Eventually(func(g Gomega) {
		current := &corev1.Pod{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: p.namespace}, current)).To(Succeed())
		switch current.Status.Phase {
		case corev1.PodSucceeded:
			logs = p.logs(ctx, name)
			runErr = nil
		case corev1.PodFailed:
			logs = p.logs(ctx, name)
			runErr = fmt.Errorf("kcat authentication failed: %s", strings.TrimSpace(logs))
		default:
			g.Expect(false).To(BeTrue(), "kcat pod is still %s", current.Status.Phase)
		}
	}, statusTimeout, time.Second).Should(Succeed())
	return logs, runErr
}

func (p *kcatPod) logs(ctx context.Context, name string) string {
	data, err := kubeClient.CoreV1().Pods(p.namespace).GetLogs(name, &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil {
		return ""
	}
	return string(data)
}

func firstBootstrapAddress(bootstrap string) string {
	parts := strings.Split(bootstrap, ",")
	return strings.TrimSpace(parts[0])
}

// scramCredentials extracts the username/password from the KafkaUser secret's
// JAAS config, which is authoritative for client authentication. The separate
// password key is used as a fallback.
func scramCredentials(secret *corev1.Secret) (string, string) {
	jaas := string(secret.Data["sasl.jaas.config"])
	pattern := regexp.MustCompile(`username="([^"]*)"\s+password="([^"]*)"`)
	if match := pattern.FindStringSubmatch(jaas); len(match) == 3 {
		return match[1], match[2]
	}
	return secret.Name, strings.TrimSpace(string(secret.Data["password"]))
}

func kafkaBootstrapFor(ctx context.Context, listenerName string) string {
	var bootstrap string
	Eventually(func(g Gomega) {
		kafkaCR := &unstructured.Unstructured{}
		kafkaCR.SetGroupVersionKind(listenerKafkaGVK)
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      scenario.ClusterName,
			Namespace: scenario.Namespace,
		}, kafkaCR)).To(Succeed())
		listeners, _, err := unstructured.NestedSlice(kafkaCR.Object, "status", "listeners")
		g.Expect(err).NotTo(HaveOccurred())
		for _, raw := range listeners {
			listener, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			name, _ := listener["name"].(string)
			if strings.EqualFold(name, listenerName) {
				bootstrap, _ = listener["bootstrapServers"].(string)
			}
		}
		g.Expect(bootstrap).NotTo(BeEmpty(), "listener %q has no bootstrap address", listenerName)
	}, readyTimeout, 2*time.Second).Should(Succeed())
	return bootstrap
}

func clientGraceZero() client.DeleteOption {
	return client.GracePeriodSeconds(0)
}
