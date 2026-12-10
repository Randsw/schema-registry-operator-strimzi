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

// kafkaAuthImage is the Strimzi Kafka image used by the e2e cluster; its
// official Java clients verify SCRAM credentials without an extra kcat
// dependency and with the same TLS/SASL stack Schema Registry uses.
const kafkaAuthImage = "quay.io/strimzi/kafka:1.3.1-kafka-4.2.0"

// kafkaAuthProbe runs one-shot Kafka client pods that check SCRAM credentials.
type kafkaAuthProbe struct {
	namespace string
	name      string
	counter   int32
}

func newKafkaAuthProbe(namespace, name string) *kafkaAuthProbe {
	return &kafkaAuthProbe{namespace: namespace, name: name}
}

// verifySCRAM returns nil when the topic can be described with the credentials.
func (p *kafkaAuthProbe) verifySCRAM(ctx context.Context, bootstrap, username, password, topic string, tlsTransport bool) (string, error) {
	name := p.name + "-" + strconv.Itoa(int(atomic.AddInt32(&p.counter, 1)))
	protocol := "SASL_PLAINTEXT"
	extra := ""
	if tlsTransport {
		protocol = "SASL_SSL"
		extra = "ssl.truststore.type=PEM\nssl.truststore.location=/certs/ca.crt\n"
	}
	script := `printf 'security.protocol=%s\nsasl.mechanism=SCRAM-SHA-512\nsasl.jaas.config=org.apache.kafka.common.security.scram.ScramLoginModule required username="%s" password="%s";\n%s' "$1" "$2" "$3" "$4" > /tmp/client.properties
/opt/kafka/bin/kafka-topics.sh --bootstrap-server "$5" --describe --topic "$6" --command-config /tmp/client.properties`

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.namespace},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name:            "check",
				Image:           kafkaAuthImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"sh", "-c", script},
				Args:            []string{"sh", protocol, username, password, extra, firstBootstrapAddress(bootstrap), topic},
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
		return "", fmt.Errorf("failed to create Kafka auth pod: %w", err)
	}
	defer func() {
		_ = k8sClient.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.namespace}}, graceZero())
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
			runErr = fmt.Errorf("Kafka authentication failed: %s", strings.TrimSpace(logs))
		default:
			g.Expect(false).To(BeTrue(), "Kafka auth pod is still %s", current.Status.Phase)
		}
	}, statusTimeout, time.Second).Should(Succeed())
	return logs, runErr
}

func (p *kafkaAuthProbe) logs(ctx context.Context, name string) string {
	data, err := kubeClient.CoreV1().Pods(p.namespace).GetLogs(name, &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil {
		return ""
	}
	return string(data)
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

func firstBootstrapAddress(bootstrap string) string {
	parts := strings.Split(bootstrap, ",")
	return strings.TrimSpace(parts[0])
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

func graceZero() client.DeleteOption {
	return client.GracePeriodSeconds(0)
}
