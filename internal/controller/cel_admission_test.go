package controller

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// T-11 (Phase 5): exercise the generated CEL rules through a real API server,
// not only through the controller re-check.
var _ = Describe("CEL admission rules", func() {
	It("rejects multi-replica HTTPS at admission", func() {
		ctx := context.Background()
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cel-multireplica"}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, namespace) })

		cr := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{Name: "cel-multireplica", Namespace: namespace.Name},
			Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
				SecureHTTP: true,
				Replicas:   ptr.To(int32(2)),
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
				}},
			},
		}
		err := k8sClient.Create(ctx, cr)
		Expect(err).To(HaveOccurred(), "the API server must reject multi-replica HTTPS")
		Expect(err.Error()).To(ContainSubstring("replicas"),
			"the CEL message must name the rejected replicas/securehttp combination")
	})
})

// Test every CEL admission rule with both an accepted and a rejected shape.
var _ = Describe("CEL admission rules table", func() {
	baseSpec := func() strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec {
		return strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
			Listener:           "tls",
			CompatibilityLevel: "forward",
			SecurityProtocol:   "PLAINTEXT",
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
			}},
		}
	}

	cert := func() *strimziregistryoperatorv1beta1.CertificateConfig {
		return &strimziregistryoperatorv1beta1.CertificateConfig{
			IssuerRef: strimziregistryoperatorv1beta1.CertificateIssuerRef{Name: "issuer", Kind: "ClusterIssuer"},
		}
	}

	tests := []struct {
		name      string
		mutate    func(*strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec)
		wantError string
	}{
		{name: "baseline is accepted"},
		{
			name: "clientauth requires securehttp",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.ClientAuth = true
				s.SecureHTTP = false
			},
			wantError: "spec.clientauth requires spec.securehttp",
		},
		{
			name: "clientauth with securehttp is accepted",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.ClientAuth = true
				s.SecureHTTP = true
			},
		},
		{
			name: "securehttp rejects multiple replicas",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.SecureHTTP = true
				s.Replicas = ptr.To(int32(2))
			},
			wantError: "spec.replicas > 1 with spec.securehttp",
		},
		{
			name: "multiple replicas without securehttp are accepted",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.SecureHTTP = false
				s.Replicas = ptr.To(int32(2))
			},
		},
		{
			name: "certificate and tlssecretname are mutually exclusive",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.SecureHTTP = true
				s.TLSSecretName = "user-tls"
				s.Certificate = cert()
			},
			wantError: "spec.certificate and spec.tlssecretname are mutually exclusive",
		},
		{
			name: "certificate requires securehttp",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.SecureHTTP = false
				s.Certificate = cert()
			},
			wantError: "spec.certificate requires spec.securehttp",
		},
		{
			name: "certificate with securehttp is accepted",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.SecureHTTP = true
				s.Certificate = cert()
			},
		},
		{
			name: "service nodeport on ClusterIP is rejected",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Service = &strimziregistryoperatorv1beta1.Service{
					Type:     "ClusterIP",
					NodePort: ptr.To(int32(30080)),
				}
			},
			wantError: "spec.service.nodeport requires spec.service.type",
		},
		{
			name: "service nodeport on NodePort is accepted",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Service = &strimziregistryoperatorv1beta1.Service{
					Type:     "NodePort",
					NodePort: ptr.To(int32(30080)),
				}
			},
		},
		{
			name: "template must contain a container",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.Containers = []corev1.Container{}
			},
			wantError: "spec.template.spec.containers must contain the Schema Registry container",
		},
		{
			name: "first container requires a non-empty image",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.Containers[0].Image = ""
			},
			wantError: "spec.template.spec.containers[0].image is required",
		},
		{
			name: "privileged container is rejected",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: ptr.To(true)}
			},
			wantError: "spec.template.spec.containers must not set securityContext.privileged=true",
		},
		{
			name: "privileged init container is rejected",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.InitContainers = []corev1.Container{{
					Name:            "init",
					Image:           "busybox:1.36",
					SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true)},
				}}
			},
			wantError: "spec.template.spec.initContainers must not set securityContext.privileged=true",
		},
		{
			name: "hostNetwork is rejected",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.HostNetwork = true
			},
			wantError: "spec.template.spec.hostNetwork is not allowed",
		},
		{
			name: "hostPath volume is rejected",
			mutate: func(s *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
				s.Template.Spec.Volumes = []corev1.Volume{{
					Name: "host",
					VolumeSource: corev1.VolumeSource{
						HostPath: &corev1.HostPathVolumeSource{Path: "/var/run"},
					},
				}}
			},
			wantError: "spec.template.spec.volumes must not use hostPath volumes",
		},
	}

	for i := range tests {
		tc := tests[i]
		It(tc.name, func() {
			ctx := context.Background()
			namespaceName := fmt.Sprintf("cel-rule-%d", i)
			namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}}
			Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(ctx, namespace) })

			spec := baseSpec()
			if tc.mutate != nil {
				tc.mutate(&spec)
			}
			cr := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
				ObjectMeta: metav1.ObjectMeta{Name: namespaceName, Namespace: namespaceName},
				Spec:       spec,
			}
			err := k8sClient.Create(ctx, cr)
			if tc.wantError == "" {
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() { _ = k8sClient.Delete(ctx, cr) })
				return
			}
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(tc.wantError))
		})
	}
})
