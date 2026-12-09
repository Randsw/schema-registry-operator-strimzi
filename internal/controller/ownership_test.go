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
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	"github.com/randsw/schema-registry-operator-strimzi/internal/testutil"
)

// expectControllerOwner asserts that obj carries exactly one controller owner
// reference pointing at the given StrimziSchemaRegistry, with the CR's real UID
// and blockOwnerDeletion set. Garbage collection of every operator-managed
// resource depends on this contract: a missing or wrong UID silently leaks the
// object after the CR is deleted, and a missing controller flag means the first
// owner wins instead of the CR.
func expectControllerOwner(obj client.Object, cr *strimziregistryoperatorv1beta1.StrimziSchemaRegistry) {
	GinkgoHelper()
	ref := metav1.GetControllerOf(obj)
	Expect(ref).NotTo(BeNil(), "expected %T %s/%s to carry a controller owner reference",
		obj, obj.GetNamespace(), obj.GetName())
	Expect(ref.APIVersion).To(Equal(strimziregistryoperatorv1beta1.GroupVersion.String()))
	Expect(ref.Kind).To(Equal("StrimziSchemaRegistry"))
	Expect(ref.Name).To(Equal(cr.Name))
	Expect(ref.UID).To(Equal(cr.UID), "the owner UID must be the live CR UID, not a stale one")
	Expect(ptr.Deref(ref.BlockOwnerDeletion, false)).To(BeTrue(),
		"blockOwnerDeletion must be set so foreground deletion waits for the owned object")
}

// T-7: after a full reconcile every operator-managed object must be owned by
// the CR (controller reference + live UID). The suite asserts existence and
// content of these objects but rarely ownership, so a regression that drops
// SetControllerReference would leak resources after CR deletion without any
// failing test. A generated REST API TLS secret and a user-provided PEM TLS
// secret need separate specs because the operator-managed -tls secret and the
// derived user-secret JKS conversion are mutually exclusive.
var _ = Describe("Managed object ownership (T-7)", func() {
	const registryName = "ownership-sr"

	ctx := context.Background()
	specCounter := 0

	var (
		namespace   *corev1.Namespace
		registryKey types.NamespacedName
		cr          *strimziregistryoperatorv1beta1.StrimziSchemaRegistry
	)

	newNamespace := func(prefix string) string {
		specCounter++
		name := fmt.Sprintf("%s-%d", prefix, specCounter)
		namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
		Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
		registryKey = types.NamespacedName{Name: registryName, Namespace: name}
		return name
	}

	// expectedObject builds a typed client.Object for a named object so the
	// settle loop can poll for its existence.
	expectedObject := func(nsName, name string, obj client.Object) client.Object {
		obj.SetName(name)
		obj.SetNamespace(nsName)
		return obj
	}

	// reconcileUntilSettled drives Reconcile until every object the operator
	// is expected to manage exists. Each create requeues, so the number of
	// passes depends on the reconcile ordering; polling on the observed state
	// keeps the specs independent of that ordering and bounds the loop by a
	// timeout instead of a magic pass count.
	reconcileUntilSettled := func(want ...client.Object) {
		GinkgoHelper()
		reconciler := &StrimziSchemaRegistryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		Eventually(func(g Gomega) {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: registryKey})
			g.Expect(err).NotTo(HaveOccurred())
			for _, obj := range want {
				g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(obj),
					obj.DeepCopyObject().(client.Object))).To(Succeed())
			}
		}, 30*time.Second, 250*time.Millisecond).Should(Succeed(),
			"timed out waiting for the operator-managed objects to be created")
		// Fetch the live CR for its server-assigned UID.
		cr = &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		Expect(k8sClient.Get(ctx, registryKey, cr)).To(Succeed())
	}

	createKafka := func(nsName, listenerName string, scram bool) {
		GinkgoHelper()
		listener := kafka.GenericKafkaListener{
			Name: listenerName,
			Port: 9093,
			Tls:  scram,
			Type: kafka.INTERNAL_KAFKALISTENERTYPE,
		}
		if scram {
			listener.Authentication = &kafka.KafkaListenerAuthentication{
				Type: kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE,
			}
		}
		Expect(k8sClient.Create(ctx, &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: nsName},
			Spec: &kafka.KafkaSpec{
				Kafka: &kafka.KafkaClusterSpec{
					Listeners: []kafka.GenericKafkaListener{listener},
					Version:   "4.1.0",
				},
			},
		})).To(Succeed())
		created := &kafka.Kafka{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "kafka-cluster", Namespace: nsName}, created)).To(Succeed())
		created.Status = &kafka.KafkaStatus{
			ClusterId: "ownership-cluster",
			Listeners: []kafka.ListenerStatus{{
				Name:             listenerName,
				BootstrapServers: "kafka-cluster-kafka-bootstrap." + nsName + ".svc:9093",
			}},
		}
		Expect(k8sClient.Status().Update(ctx, created)).To(Succeed())
	}

	AfterEach(func() {
		found := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
		if err := k8sClient.Get(ctx, registryKey, found); err == nil {
			_ = k8sClient.Delete(ctx, found)
		}
		if namespace != nil {
			_ = k8sClient.Delete(ctx, namespace)
		}
		_ = os.Unsetenv("STRIMZIREGISTRYOPERATOR_IMAGE")
	})

	It("owns the Deployment, Service, NetworkPolicy, -jks and -tls secrets", func() {
		nsName := newNamespace("test-ownership-generated-tls")
		Expect(os.Setenv("STRIMZIREGISTRYOPERATOR_IMAGE", "ghcr.io/randsw/strimzi-schema-registry-operator")).To(Succeed())

		createKafka(nsName, "tls", true)

		clusterCA, err := testutil.GenerateClusterCACert("T7-GENERATED")
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster-cluster-ca-cert", Namespace: nsName},
			Data:       map[string][]byte{"ca.crt": []byte(clusterCA.CACertPEM)},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster-cluster-ca", Namespace: nsName},
			Data:       map[string][]byte{"ca.key": []byte(clusterCA.CAKeyPEM)},
		})).To(Succeed())

		Expect(k8sClient.Create(ctx, &kafka.KafkaUser{
			ObjectMeta: metav1.ObjectMeta{
				Name:      registryName,
				Namespace: nsName,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: &kafka.KafkaUserSpec{
				Authentication: &kafka.KafkaUserAuthentication{
					Type: kafka.SCRAM_SHA_512_KAFKAUSERAUTHENTICATIONTYPE,
				},
			},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: registryName, Namespace: nsName},
			Data:       map[string][]byte{"sasl.jaas.config": []byte("jaas")},
		})).To(Succeed())

		Expect(k8sClient.Create(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{
				Name:      registryName,
				Namespace: nsName,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
				SecureHTTP:         true,
				Listener:           "tls",
				CompatibilityLevel: "forward",
				SecurityProtocol:   "SASL_SSL",
				// Enable the optional NetworkPolicy so its ownership is asserted.
				NetworkPolicy: &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: true},
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
				}},
			},
		})).To(Succeed())

		reconcileUntilSettled(
			expectedObject(nsName, registryName+deploySuffix, &appsv1.Deployment{}),
			expectedObject(nsName, registryName, &corev1.Service{}),
			expectedObject(nsName, registryName+networkPolicySuffix, &networkingv1.NetworkPolicy{}),
			expectedObject(nsName, registryName+jksSecretSuffix, &corev1.Secret{}),
			expectedObject(nsName, registryName+tlsSecretSuffix, &corev1.Secret{}),
		)

		By("Asserting the Deployment is controlled by the CR")
		dep := &appsv1.Deployment{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: registryName + deploySuffix, Namespace: nsName}, dep)).To(Succeed())
		expectControllerOwner(dep, cr)

		By("Asserting the Service is controlled by the CR")
		svc := &corev1.Service{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: registryName, Namespace: nsName}, svc)).To(Succeed())
		expectControllerOwner(svc, cr)

		By("Asserting the NetworkPolicy is controlled by the CR")
		np := &networkingv1.NetworkPolicy{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: registryName + networkPolicySuffix, Namespace: nsName}, np)).To(Succeed())
		expectControllerOwner(np, cr)

		By("Asserting the Kafka JKS truststore secret is controlled by the CR")
		jks := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: registryName + jksSecretSuffix, Namespace: nsName}, jks)).To(Succeed())
		expectControllerOwner(jks, cr)

		By("Asserting the operator-managed REST API TLS secret is controlled by the CR")
		tls := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: registryName + tlsSecretSuffix, Namespace: nsName}, tls)).To(Succeed())
		expectControllerOwner(tls, cr)
	})

	It("owns the derived JKS secret converted from a user-provided PEM TLS secret", func() {
		nsName := newNamespace("test-ownership-user-tls")
		Expect(os.Setenv("STRIMZIREGISTRYOPERATOR_IMAGE", "ghcr.io/randsw/strimzi-schema-registry-operator")).To(Succeed())

		createKafka(nsName, "plain", false)

		userCA, err := testutil.GenerateTestCA()
		Expect(err).NotTo(HaveOccurred())
		userCert, err := testutil.GenerateTestUserCert(userCA, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: nsName},
			Type:       corev1.SecretTypeTLS,
			Data: map[string][]byte{
				"tls.crt": []byte(userCert.UserCertPEM),
				"tls.key": []byte(userCert.UserKeyPEM),
				"ca.crt":  []byte(userCA.CACertPEM),
			},
		})).To(Succeed())

		Expect(k8sClient.Create(ctx, &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{
			ObjectMeta: metav1.ObjectMeta{
				Name:      registryName,
				Namespace: nsName,
				Labels:    map[string]string{strimziClusterLabel: "kafka-cluster"},
			},
			Spec: strimziregistryoperatorv1beta1.StrimziSchemaRegistrySpec{
				SecureHTTP:         true,
				TLSSecretName:      "user-tls",
				Listener:           "plain",
				CompatibilityLevel: "forward",
				SecurityProtocol:   "PLAINTEXT",
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "test", Image: "confluentinc/cp-schema-registry:8.4.1"}},
				}},
			},
		})).To(Succeed())

		derivedKey := types.NamespacedName{
			Name:      registryName + "-user-tls" + jksSecretSuffix,
			Namespace: nsName,
		}
		reconcileUntilSettled(
			expectedObject(nsName, registryName+deploySuffix, &appsv1.Deployment{}),
			expectedObject(nsName, registryName, &corev1.Service{}),
			expectedObject(nsName, derivedKey.Name, &corev1.Secret{}),
		)

		By("Asserting the derived JKS secret is controlled by the CR")
		derived := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, derivedKey, derived)).To(Succeed())
		expectControllerOwner(derived, cr)
		Expect(derived.Data).To(HaveKey("tls-keystore.jks"))
	})
})

// testUnmanagedOwnerRef builds a controller owner reference for negative
// ownership cases (foreign controller, stale UID, wrong API group).
func testUnmanagedOwnerRef(apiVersion, name, uid string) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: apiVersion,
		Kind:       "StrimziSchemaRegistry",
		Name:       name,
		UID:        types.UID(uid),
		Controller: ptr.To(true),
	}
}

func TestEnsureManagedByOwnershipMatrix(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	inst := newTestInstance()
	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}

	newDeployment := func(owners ...metav1.OwnerReference) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + deploySuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: owners,
		}}
	}

	t.Run("accepts the exact controller reference", func(t *testing.T) {
		obj := newDeployment(testControllerOwnerRef(inst))
		adopted, err := r.ensureManagedBy(inst, obj, "Deployment", ownershipPolicyRejectUnowned)
		if err != nil || adopted {
			t.Fatalf("expected an owned object to pass, got adopted=%v err=%v", adopted, err)
		}
	})

	t.Run("rejects a foreign controller", func(t *testing.T) {
		obj := newDeployment(testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), inst.Name, "foreign-uid"))
		_, err := r.ensureManagedBy(inst, obj, "Deployment", ownershipPolicyRejectUnowned)
		if err == nil || !strings.Contains(err.Error(), "controlled by") {
			t.Fatalf("expected a foreign-controller conflict, got %v", err)
		}
	})

	t.Run("rejects a stale same-name owner UID", func(t *testing.T) {
		obj := newDeployment(testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), inst.Name, "old-uid"))
		_, err := r.ensureManagedBy(inst, obj, "Deployment", ownershipPolicyRejectUnowned)
		if err == nil || !strings.Contains(err.Error(), "old-uid") {
			t.Fatalf("expected a stale-UID conflict, got %v", err)
		}
	})

	t.Run("rejects a same-kind owner from another API group", func(t *testing.T) {
		obj := newDeployment(testUnmanagedOwnerRef("other.example/v1", inst.Name, string(inst.UID)))
		_, err := r.ensureManagedBy(inst, obj, "Deployment", ownershipPolicyRejectUnowned)
		if err == nil || !strings.Contains(err.Error(), "other.example/v1") {
			t.Fatalf("expected an API-group conflict, got %v", err)
		}
	})

	t.Run("rejects an unowned object under the reject policy", func(t *testing.T) {
		obj := newDeployment()
		_, err := r.ensureManagedBy(inst, obj, "Deployment", ownershipPolicyRejectUnowned)
		if err == nil || !strings.Contains(err.Error(), "not controlled") {
			t.Fatalf("expected an unowned conflict, got %v", err)
		}
	})

	t.Run("adopts an unowned object under the adopt policy", func(t *testing.T) {
		obj := newDeployment()
		adopted, err := r.ensureManagedBy(inst, obj, "Service", ownershipPolicyAdoptUnowned)
		if err != nil || !adopted {
			t.Fatalf("expected adoption, got adopted=%v err=%v", adopted, err)
		}
		if !controllerOwnerMatches(inst, obj) {
			t.Fatalf("expected the adopted object to be controlled by the CR, got %v", obj.OwnerReferences)
		}
	})
}

func TestReconcileRefusesUnmanagedDeployment(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	for _, tc := range []struct {
		name  string
		owner *metav1.OwnerReference
	}{
		{name: "foreign controller", owner: ptr.To(testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), "test-sr", "foreign-uid"))},
		{name: "unowned", owner: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.SecurityProtocol = "PLAINTEXT"
			inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
			kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
			var owners []metav1.OwnerReference
			if tc.owner != nil {
				owners = []metav1.OwnerReference{*tc.owner}
			}
			dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + deploySuffix,
				Namespace:       inst.Namespace,
				OwnerReferences: owners,
				Annotations:     map[string]string{keyPrefix + "/specHash": "foreign-hash"},
			}}
			c := fake.NewClientBuilder().WithScheme(scheme).
				WithObjects(inst, kafkaCR, dep).
				WithStatusSubresource(inst).
				Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

			_, err := r.Reconcile(context.Background(), reconcile.Request{
				NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace},
			})
			if err == nil {
				t.Fatal("expected reconciliation to refuse the unmanaged Deployment")
			}
			if !strings.Contains(err.Error(), "refusing to") {
				t.Fatalf("expected an ownership conflict, got %v", err)
			}

			stored := &appsv1.Deployment{}
			if err := c.Get(context.Background(), types.NamespacedName{Name: dep.Name, Namespace: dep.Namespace}, stored); err != nil {
				t.Fatalf("failed to get the Deployment: %v", err)
			}
			if stored.Annotations[keyPrefix+"/specHash"] != "foreign-hash" {
				t.Error("expected the unmanaged Deployment to remain unmodified")
			}
			if controllerOwnerMatches(inst, stored) {
				t.Error("expected the unmanaged Deployment not to be adopted")
			}
		})
	}
}

func TestReconcileNetworkPolicyRefusesUnmanagedPolicy(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = networkingv1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	foreignRef := testUnmanagedOwnerRef(
		strimziregistryoperatorv1beta1.GroupVersion.String(), "test-sr", "foreign-uid")
	for _, tc := range []struct {
		name     string
		enabled  bool
		owners   []metav1.OwnerReference
		wantKept bool
	}{
		{name: "foreign policy is not updated", enabled: true, owners: []metav1.OwnerReference{foreignRef}, wantKept: true},
		{name: "unowned policy is not updated", enabled: true, owners: nil, wantKept: true},
		{name: "unowned policy is not deleted when disabled", enabled: false, owners: nil, wantKept: true},
		{name: "foreign policy is not deleted when disabled", enabled: false, owners: []metav1.OwnerReference{foreignRef}, wantKept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.SecurityProtocol = "PLAINTEXT"
			inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
			inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: tc.enabled}
			kafkaCR := newTestKafkaCR("kafka-cluster", inst.Namespace)
			np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
				Name:            inst.Name + networkPolicySuffix,
				Namespace:       inst.Namespace,
				OwnerReferences: tc.owners,
				Annotations:     map[string]string{"example.com/foreign": "true"},
			}}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, kafkaCR, np).Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

			err := r.reconcileNetworkPolicy(context.Background(), inst, logr.Logger{})
			if err == nil || !strings.Contains(err.Error(), "refusing to") {
				t.Fatalf("expected an ownership conflict, got %v", err)
			}
			stored := &networkingv1.NetworkPolicy{}
			if err := c.Get(context.Background(), types.NamespacedName{Name: np.Name, Namespace: np.Namespace}, stored); err != nil {
				t.Fatalf("expected the unmanaged NetworkPolicy to remain: %v", err)
			}
			if stored.Annotations["example.com/foreign"] != "true" {
				t.Error("expected the unmanaged NetworkPolicy annotations to remain unchanged")
			}
		})
	}
}

func TestExistingJKSSecretRefusesUnmanagedSecret(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	inst := newTestInstance()
	for _, tc := range []struct {
		name   string
		owners []metav1.OwnerReference
	}{
		{name: "foreign controller", owners: []metav1.OwnerReference{testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), inst.Name, "foreign-uid")}},
		{name: "stale UID", owners: []metav1.OwnerReference{testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), inst.Name, "old-uid")}},
		{name: "unowned", owners: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:            inst.Name + jksSecretSuffix,
					Namespace:       inst.Namespace,
					OwnerReferences: tc.owners,
				},
				Data: map[string][]byte{"truststore.jks": []byte("foreign")},
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, secret).Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

			_, _, err := r.existingJKSSecret(inst, context.Background(), logr.Logger{},
				func(*corev1.Secret) bool { return true })
			if err == nil || !strings.Contains(err.Error(), "refusing to") {
				t.Fatalf("expected an ownership conflict, got %v", err)
			}
			stored := &corev1.Secret{}
			if err := c.Get(context.Background(), types.NamespacedName{Name: secret.Name, Namespace: secret.Namespace}, stored); err != nil {
				t.Fatalf("failed to get the managed Secret: %v", err)
			}
			if string(stored.Data["truststore.jks"]) != "foreign" {
				t.Error("expected the unmanaged Secret bytes to remain unchanged")
			}
		})
	}
}

func TestEnsureDerivedJKSSecretRejectsStaleUID(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = "user-tls"
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: inst.Namespace},
		Type:       corev1.SecretTypeTLS,
		Data:       validUserTLSSecretData(),
	}
	derived := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name:      derivedJKSSecretName(inst),
		Namespace: inst.Namespace,
		OwnerReferences: []metav1.OwnerReference{testUnmanagedOwnerRef(
			strimziregistryoperatorv1beta1.GroupVersion.String(), inst.Name, "old-uid")},
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, userSecret, derived).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	err := r.ensureDerivedJKSSecret(context.Background(), inst, userSecret, logr.Logger{})
	if err == nil || !strings.Contains(err.Error(), "old-uid") {
		t.Fatalf("expected a stale-UID conflict, got %v", err)
	}
}
