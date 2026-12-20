/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var _ = Describe("StrimziSchemaRegistry Controller with a PEM-only KafkaUser secret", func() {
	Context("When the KafkaUser secret has only ca.crt, user.crt and user.key", func() {
		const (
			namespaceName = "test-pem-only-kafkauser"
			registryName  = "pem-only-sr"
			clusterName   = "kafka-cluster"
		)

		ctx := context.Background()
		registryKey := types.NamespacedName{Name: registryName, Namespace: namespaceName}

		BeforeEach(func() {
			clusterCA, err := testutil.GenerateClusterCACert("PEM-ONLY-CLUSTER")
			Expect(err).NotTo(HaveOccurred())
			userCA, err := testutil.GenerateTestCA()
			Expect(err).NotTo(HaveOccurred())
			userCert, err := testutil.GenerateTestUserCert(userCA, "")
			Expect(err).NotTo(HaveOccurred())

			Expect(k8sClient.Create(ctx, &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{Name: namespaceName},
			})).To(Succeed())

			Expect(k8sClient.Create(ctx, &kafka.Kafka{
				ObjectMeta: metav1.ObjectMeta{Name: clusterName, Namespace: namespaceName},
				Spec: &kafka.KafkaSpec{
					Kafka: &kafka.KafkaClusterSpec{
						Listeners: []kafka.GenericKafkaListener{{
							Name: "tls",
							Port: 9093,
							Tls:  true,
							Type: kafka.INTERNAL_KAFKALISTENERTYPE,
							Authentication: &kafka.KafkaListenerAuthentication{
								Type: kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE,
							},
						}},
						Version: testKafkaVersion,
					},
				},
			})).To(Succeed())
			createdKafka := &kafka.Kafka{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: clusterName, Namespace: namespaceName}, createdKafka)).To(Succeed())
			createdKafka.Status = &kafka.KafkaStatus{
				ClusterId: "pem-only-cluster-id",
				Listeners: []kafka.ListenerStatus{{
					Name:             "tls",
					BootstrapServers: clusterName + "-kafka-bootstrap:9093",
					Certificates:     []string{clusterCA.CACertPEM},
				}},
			}
			Expect(k8sClient.Status().Update(ctx, createdKafka)).To(Succeed())

			Expect(k8sClient.Create(ctx, &kafka.KafkaUser{
				ObjectMeta: metav1.ObjectMeta{
					Name:      registryName,
					Namespace: namespaceName,
					Labels:    map[string]string{"strimzi.io/cluster": clusterName},
				},
				Spec: &kafka.KafkaUserSpec{
					Authentication: &kafka.KafkaUserAuthentication{Type: kafka.TLS_KAFKAUSERAUTHENTICATIONTYPE},
				},
			})).To(Succeed())

			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clusterName + "-cluster-ca", Namespace: namespaceName},
				Data:       map[string][]byte{"ca.key": []byte(clusterCA.CAKeyPEM)},
			})).To(Succeed())
			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: clusterName + "-cluster-ca-cert", Namespace: namespaceName},
				Data:       map[string][]byte{"ca.crt": []byte(clusterCA.CACertPEM)},
			})).To(Succeed())

			// PEM-only shape: no user.p12 and no user.password.
			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: registryName, Namespace: namespaceName},
				Data: map[string][]byte{
					"ca.crt":   []byte(userCA.CACertPEM),
					"user.crt": []byte(userCert.UserCertPEM),
					"user.key": []byte(userCert.UserKeyPEM),
				},
			})).To(Succeed())

			Expect(k8sClient.Create(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
				ObjectMeta: metav1.ObjectMeta{
					Name:      registryName,
					Namespace: namespaceName,
					Labels:    map[string]string{"strimzi.io/cluster": clusterName},
				},
				Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
					Listener:         "tls",
					SecurityProtocol: "SSL",
					Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
					}},
				},
			})).To(Succeed())
		})

		AfterEach(func() {
			found := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
			if err := k8sClient.Get(ctx, registryKey, found); err == nil {
				_ = k8sClient.Delete(ctx, found)
			}
			_ = k8sClient.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}})
		})

		It("should build a decodable JKS keystore from the PEM material", func() {
			controllerReconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
			_, err := controllerReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: registryKey})
			Expect(err).NotTo(HaveOccurred())

			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name: registryName + jksSecretSuffix, Namespace: namespaceName,
				}, &corev1.Secret{})
			}, time.Minute, time.Second).Should(Succeed())

			jksSecret := &corev1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: registryName + jksSecretSuffix, Namespace: namespaceName,
			}, jksSecret)).To(Succeed())
			for _, key := range []string{"truststore.jks", "keystore.jks", "truststore_password", "keystore_password"} {
				Expect(jksSecret.Data[key]).NotTo(BeEmpty(), "expected non-empty %s", key)
			}
			_, err = certprocessor.NewCertProcessor(logr.Logger{}).KeystoreCertExpiry(
				ctx, jksSecret.Data["keystore.jks"], string(jksSecret.Data["keystore_password"]),
			)
			Expect(err).NotTo(HaveOccurred())

			deployment := &appsv1.Deployment{}
			Eventually(func() error {
				return k8sClient.Get(ctx, types.NamespacedName{
					Name: registryName + "-deploy", Namespace: namespaceName,
				}, deployment)
			}, time.Minute, time.Second).Should(Succeed())
		})
	})
})
