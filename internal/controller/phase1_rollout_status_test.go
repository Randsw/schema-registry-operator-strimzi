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
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
)

// P1.3 (M-4): during a spec-change rollout the CR must not keep reporting the
// previous Ready/Ok condition. Every early return that starts or continues a
// Deployment rollout records Ready=False/Progressing with the new
// ObservedGeneration, so dashboards and autoscalers see the rollout window.
var _ = Describe("Status during Deployment rollout (M-4)", func() {
	const (
		namespacePrefix = "test-rollout-status"
		registryName    = "rollout-sr"
	)

	ctx := context.Background()
	specCounter := 0

	var (
		namespace   *corev1.Namespace
		registryKey types.NamespacedName
	)

	BeforeEach(func() {
		specCounter++
		nsName := fmt.Sprintf("%s-%d", namespacePrefix, specCounter)
		namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: nsName}}
		registryKey = types.NamespacedName{Name: registryName, Namespace: nsName}

		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())

		cluster := &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: nsName},
			Spec: &kafka.KafkaSpec{
				Kafka: &kafka.KafkaClusterSpec{
					Listeners: []kafka.GenericKafkaListener{{
						Name: "plain",
						Port: 9092,
						Tls:  false,
						Type: kafka.INTERNAL_KAFKALISTENERTYPE,
					}},
					Version: "4.1.0",
				},
			},
		}
		Expect(k8sClient.Create(ctx, cluster)).To(Succeed())
		created := &kafka.Kafka{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "kafka-cluster", Namespace: nsName}, created)).To(Succeed())
		created.Status = &kafka.KafkaStatus{
			ClusterId: "rollout-status-cluster",
			Listeners: []kafka.ListenerStatus{{
				Name:             "plain",
				BootstrapServers: "kafka-cluster-kafka-bootstrap." + nsName + ".svc:9092",
			}},
		}
		Expect(k8sClient.Status().Update(ctx, created)).To(Succeed())

		Expect(os.Setenv("STRIMZIREGISTRYOPERATOR_IMAGE", "ghcr.io/randsw/strimzi-schema-registry-operator")).To(Succeed())

		Expect(k8sClient.Create(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{
				Name:      registryName,
				Namespace: nsName,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
				Listener:           "plain",
				SecurityProtocol:   "PLAINTEXT",
				CompatibilityLevel: "forward",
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
		_ = k8sClient.Delete(ctx, namespace)
		_ = os.Unsetenv("STRIMZIREGISTRYOPERATOR_IMAGE")
	})

	It("replaces a stale Ok condition with Progressing while a spec change rolls the Deployment", func() {
		reconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}

		By("First reconcile creates the Deployment and reports Progressing")
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: registryKey})
		Expect(err).NotTo(HaveOccurred())

		stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, registryKey, stored)).To(Succeed())
		Expect(stored.Status.Status).To(Equal("NotReady"))
		cond := apimeta.FindStatusCondition(stored.Status.Conditions, "Ready")
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("Progressing"))

		By("Simulating a converged registry by recording Ready=True/Ok")
		apimeta.SetStatusCondition(&stored.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			Message:            "converged before the spec change",
			ObservedGeneration: stored.Generation,
		})
		stored.Status.Status = "Ok"
		Expect(k8sClient.Status().Update(ctx, stored)).To(Succeed())

		By("Applying a spec change that forces a Deployment rollout")
		current := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, registryKey, current)).To(Succeed())
		current.Spec.CompatibilityLevel = "full"
		Expect(k8sClient.Update(ctx, current)).To(Succeed())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: registryKey})
		Expect(err).NotTo(HaveOccurred())

		By("Asserting the CR no longer reports the stale Ok condition")
		updated := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, registryKey, updated)).To(Succeed())
		Expect(updated.Status.Status).To(Equal("NotReady"),
			"the status must not lag the spec-change rollout")
		cond = apimeta.FindStatusCondition(updated.Status.Conditions, "Ready")
		Expect(cond).NotTo(BeNil())
		Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		Expect(cond.Reason).To(Equal("Progressing"))
		Expect(cond.ObservedGeneration).To(Equal(updated.Generation),
			"ObservedGeneration must catch up on the rollout path")
	})
})
