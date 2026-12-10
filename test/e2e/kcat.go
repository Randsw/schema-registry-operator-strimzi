//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

const kcatImage = "edenhill/kcat:1.7.1"

// kcatPod is a long-lived pod used to verify real Kafka SCRAM credentials.
type kcatPod struct {
	namespace string
	name      string
}

func newKcatPod(namespace, name string) *kcatPod {
	return &kcatPod{namespace: namespace, name: name}
}

func (p *kcatPod) start(ctx context.Context) {
	Eventually(func(g Gomega) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: p.name, Namespace: p.namespace},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyAlways,
				Containers: []corev1.Container{{
					Name:            "kcat",
					Image:           kcatImage,
					ImagePullPolicy: corev1.PullIfNotPresent,
					Command:         []string{"sh", "-c", "sleep infinity"},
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
		err := k8sClient.Create(ctx, pod)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			g.Expect(err).NotTo(HaveOccurred())
		}
		current := &corev1.Pod{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: p.name, Namespace: p.namespace}, current)).To(Succeed())
		g.Expect(podReady(current)).To(BeTrue(), "the kcat pod is not ready yet")
	}, readyTimeout, 2*time.Second).Should(Succeed())
}

func (p *kcatPod) stop(ctx context.Context) {
	Expect(clientIgnoreNotFoundDelete(ctx, p.name, p.namespace)).To(Succeed())
}

func (p *kcatPod) verifySCRAM(ctx context.Context, bootstrap, username, password string, tlsTransport bool) (string, error) {
	p.start(ctx)
	protocol := "SASL_PLAINTEXT"
	if tlsTransport {
		protocol = "SASL_SSL"
	}
	args := []string{
		"kcat",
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
	return p.exec(ctx, args)
}

func (p *kcatPod) exec(ctx context.Context, command []string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req := kubeClient.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(p.namespace).
		Name(p.name).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: "kcat",
			Command:   command,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(restConfig, http.MethodPost, req.URL())
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	err = executor.StreamWithContext(probeCtx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr})
	return stdout.String() + stderr.String(), err
}

func firstBootstrapAddress(bootstrap string) string {
	parts := strings.Split(bootstrap, ",")
	return strings.TrimSpace(parts[0])
}

func clientIgnoreNotFoundDelete(ctx context.Context, name, namespace string) error {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	err := k8sClient.Delete(ctx, pod)
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// kafkaBootstrapFor returns the bootstrap address of the named Kafka listener.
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
