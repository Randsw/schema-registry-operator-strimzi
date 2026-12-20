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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var _ = Describe("Deployment convergence and pod security defaults", func() {
	ctx := context.Background()
	specCounter := 0

	type fixture struct {
		key types.NamespacedName
	}

	// newPlaintextFixture creates an isolated namespace, a ready plaintext
	// Kafka listener CR and a StrimziSchemaRegistry CR whose spec may be
	// customized by mutate before creation.
	newPlaintextFixture := func(mutate func(*strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec)) fixture {
		specCounter++
		namespaceName := fmt.Sprintf("test-api-defaults-%d", specCounter)
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}})).To(Succeed())
		DeferCleanup(func() {
			_ = k8sClient.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespaceName}})
		})

		kafkaKey := types.NamespacedName{Name: "kafka-cluster", Namespace: namespaceName}
		Expect(k8sClient.Create(ctx, &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{Name: kafkaKey.Name, Namespace: namespaceName},
			Spec: &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
				Listeners: []kafka.GenericKafkaListener{{
					Name: "plain",
					Port: 9092,
					Tls:  false,
					Type: kafka.INTERNAL_KAFKALISTENERTYPE,
				}},
				Version: testKafkaVersion,
			}},
		})).To(Succeed())
		currentKafka := &kafka.Kafka{}
		Expect(k8sClient.Get(ctx, kafkaKey, currentKafka)).To(Succeed())
		currentKafka.Status = &kafka.KafkaStatus{Listeners: []kafka.ListenerStatus{{
			Name:             "plain",
			BootstrapServers: "kafka-cluster-kafka-bootstrap." + namespaceName + ".svc:9092",
		}}}
		Expect(k8sClient.Status().Update(ctx, currentKafka)).To(Succeed())

		spec := strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
			Listener:           "plain",
			SecurityProtocol:   "PLAINTEXT",
			CompatibilityLevel: "forward",
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
			}},
		}
		if mutate != nil {
			mutate(&spec)
		}
		key := types.NamespacedName{Name: "test-sr", Namespace: namespaceName}
		Expect(k8sClient.Create(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{
				Name:      key.Name,
				Namespace: namespaceName,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: spec,
		})).To(Succeed())
		DeferCleanup(func() {
			_ = k8sClient.Delete(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
				ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: namespaceName},
			})
		})
		return fixture{key: key}
	}

	It("settles a defaulted Deployment without drift", func() {
		f := newPlaintextFixture(nil)
		reconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		req := reconcile.Request{NamespacedName: f.key}
		depKey := types.NamespacedName{Name: f.key.Name + deploySuffix, Namespace: f.key.Namespace}

		By("creating the Deployment on the API server and letting it apply defaults")
		result, err := reconciler.Reconcile(ctx, req)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
		defaulted := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, depKey, defaulted)).To(Succeed())
		Expect(defaulted.Spec.Strategy.Type).NotTo(BeEmpty(),
			"the API server should have defaulted the Deployment strategy")
		Expect(defaulted.Spec.Template.Spec.RestartPolicy).NotTo(BeEmpty(),
			"the API server should have defaulted the pod restartPolicy")

		By("creating the Service on the next pass")
		result, err = reconciler.Reconcile(ctx, req)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
		Expect(k8sClient.Get(ctx, depKey, defaulted)).To(Succeed())
		rvBefore := defaulted.ResourceVersion

		By("asserting a steady-state pass does not treat API-server defaults as drift")
		result, err = reconciler.Reconcile(ctx, req)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeZero())
		after := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, depKey, after)).To(Succeed())
		Expect(after.ResourceVersion).To(Equal(rvBefore),
			"the defaulted Deployment must not be rewritten when the spec hash matches")

		By("asserting the CR status surfaces observedGeneration and Deployment fields")
		stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, f.key, stored)).To(Succeed())
		Expect(stored.Status.ObservedGeneration).To(Equal(stored.Generation))
		Expect(stored.Status.Replicas).To(Equal(int32(1)))
		Expect(stored.Status.DeploymentStrategy).To(Equal(string(appsv1.RollingUpdateDeploymentStrategyType)))
		Expect(stored.Status.ObservedGeneration).NotTo(BeZero())
	})

	It("disables the service account token automount and hardens init containers", func() {
		f := newPlaintextFixture(func(spec *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
			spec.Template.Spec.InitContainers = []corev1.Container{{Name: "init", Image: "busybox:1.36"}}
		})
		reconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: f.key})
		Expect(err).NotTo(HaveOccurred())

		dep := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: f.key.Name + deploySuffix, Namespace: f.key.Namespace,
		}, dep)).To(Succeed())
		Expect(dep.Spec.Template.Spec.AutomountServiceAccountToken).NotTo(BeNil())
		Expect(*dep.Spec.Template.Spec.AutomountServiceAccountToken).To(BeFalse())
		Expect(dep.Spec.Template.Spec.InitContainers).To(HaveLen(1))
		sc := dep.Spec.Template.Spec.InitContainers[0].SecurityContext
		Expect(sc).NotTo(BeNil())
		Expect(sc.AllowPrivilegeEscalation).NotTo(BeNil())
		Expect(*sc.AllowPrivilegeEscalation).To(BeFalse())
		Expect(sc.RunAsNonRoot).NotTo(BeNil())
		Expect(*sc.RunAsNonRoot).To(BeTrue())
		Expect(sc.Capabilities).NotTo(BeNil())
		Expect(sc.Capabilities.Drop).To(ContainElement(corev1.Capability("ALL")))
	})

	It("rejects a replication factor above the Kafka broker count", func() {
		f := newPlaintextFixture(func(spec *strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec) {
			spec.KafkastoreTopicReplicationFactor = ptr.To(int32(2))
		})
		Expect(k8sClient.Create(ctx, &kafka.KafkaNodePool{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "brokers",
				Namespace: f.key.Namespace,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: &kafka.KafkaNodePoolSpec{
				Replicas: 1,
				Roles:    []kafka.ProcessRoles{kafka.BROKER_PROCESSROLES},
				Storage:  &kafka.Storage{Type: kafka.EPHEMERAL_STORAGETYPE},
			},
		})).To(Succeed())

		reconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: f.key})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeZero())

		stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, f.key, stored)).To(Succeed())
		Expect(stored.Status.Status).To(Equal("InvalidSpec"))
		ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
		Expect(ready).NotTo(BeNil())
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal("InvalidReplicationFactor"))

		err = k8sClient.Get(ctx, types.NamespacedName{
			Name: f.key.Name + deploySuffix, Namespace: f.key.Namespace,
		}, &appsv1.Deployment{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "no Deployment may be created for an invalid replication factor")
	})
})
