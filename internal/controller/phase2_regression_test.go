package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestPatchStatusPreservesConcurrentForeignCondition(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 2
	inst.Status.Status = "Ok"
	inst.Status.Conditions = []metav1.Condition{{
		Type: "Ready", Status: metav1.ConditionTrue, Reason: "Ready", ObservedGeneration: 1,
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()
	orig := inst.Status.DeepCopy()

	// A different controller adds a condition between our read and write.
	concurrent := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, concurrent); err != nil {
		t.Fatalf("get concurrent CR: %v", err)
	}
	meta.SetStatusCondition(&concurrent.Status.Conditions, metav1.Condition{
		Type: "ThirdParty", Status: metav1.ConditionTrue, Reason: "External", Message: "keep me",
	})
	if err := c.Status().Update(ctx, concurrent); err != nil {
		t.Fatalf("concurrent status update: %v", err)
	}

	meta.SetStatusCondition(&inst.Status.Conditions, metav1.Condition{
		Type: "Serving", Status: metav1.ConditionTrue, Reason: "Serving", ObservedGeneration: 2,
	})
	if err := r.patchStatusIfChanged(ctx, inst, orig); err != nil {
		t.Fatalf("patchStatusIfChanged: %v", err)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(ctx, types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if foreign := meta.FindStatusCondition(stored.Status.Conditions, "ThirdParty"); foreign == nil {
		t.Fatal("concurrent foreign condition was erased by status write")
	}
	if serving := meta.FindStatusCondition(stored.Status.Conditions, "Serving"); serving == nil || serving.Status != metav1.ConditionTrue {
		t.Fatalf("operator condition missing after merge: %+v", stored.Status.Conditions)
	}
	if ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready"); ready == nil || ready.Status != metav1.ConditionTrue {
		t.Fatalf("Ready condition missing after merge: %+v", ready)
	}
}

func TestPatchStatusRetriesConflict(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 2
	inst.Status.Status = "Ok"
	inst.Status.Conditions = []metav1.Condition{{
		Type: "Ready", Status: metav1.ConditionFalse, Reason: "NotReady", ObservedGeneration: 1,
	}}
	attempts := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if subResourceName == "status" {
					attempts++
					if attempts == 1 {
						return apierrors.NewConflict(schema.GroupResource{Group: strimziregistryoperatorv1beta1.GroupVersion.Group, Resource: "strimzischemaregistries"}, inst.Name, errors.New("optimistic lock failed"))
					}
				}
				return cl.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
	// Use a real conflict error type so the retry path matches.
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	orig := inst.Status.DeepCopy()
	inst.Status.Status = "Ok"
	meta.SetStatusCondition(&inst.Status.Conditions, metav1.Condition{
		Type: "Ready", Status: metav1.ConditionTrue, Reason: "Ready", ObservedGeneration: 2,
	})
	if err := r.patchStatusIfChanged(context.Background(), inst, orig); err != nil {
		t.Fatalf("expected conflict retry to succeed, got %v", err)
	}
	if attempts != 2 {
		t.Errorf("expected one conflict then retry success (2 attempts), got %d", attempts)
	}
}

func TestReconcileFunctionalStateRepairsOutOfBandDrift(t *testing.T) {
	client := &fakeSchemaRegistryClient{mode: "READWRITE", config: "FORWARD"}
	inst := newTestInstance()
	inst.Spec.SecureHTTP = false
	inst.Spec.CompatibilityLevel = "forward"
	r := &StrimziSchemaRegistryReconciler{SchemaRegistryClient: client}

	first := r.reconcileFunctionalState(context.Background(), inst, logr.Logger{})
	if first.Failed || first.RecheckAfter == 0 || len(client.putLevels) != 0 {
		t.Fatalf("healthy registry should pass with periodic recheck and no PUT, outcome=%+v puts=%v", first, client.putLevels)
	}
	client.config = "BACKWARD"
	second := r.reconcileFunctionalState(context.Background(), inst, logr.Logger{})
	if second.Failed || second.RecheckAfter == 0 {
		t.Fatalf("drift repair should succeed with periodic recheck, outcome=%+v", second)
	}
	if len(client.putLevels) != 1 || client.putLevels[0] != "forward" {
		t.Fatalf("expected periodic check to repair drift with PUT forward, got %v", client.putLevels)
	}
}

func TestCertManagerIssuedSecretEventsMapToCR(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)

	single := newCertManagerInstance()
	single.Name = "sr-single"
	single.Spec.Replicas = ptr.To(int32(1))
	ordinal := newCertManagerInstance()
	ordinal.Name = "sr-ordinal"
	ordinal.Spec.Replicas = ptr.To(int32(2))

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(single, ordinal).
		WithIndex(&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, tlsSecretNameFieldIndex, func(obj client.Object) []string {
			cr := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry)
			if cr.Spec.TLSSecretName == "" {
				return nil
			}
			return []string{cr.Spec.TLSSecretName}
		}).
		WithIndex(&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, certManagerTLSSecretFieldIndex, func(obj client.Object) []string {
			cr := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry)
			return certManagerIssuedSecretNamesForIndex(cr)
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	singleSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: certManagerTLSSecretName(single), Namespace: single.Namespace},
		Type:       corev1.SecretTypeTLS,
	}
	got := sortedRequestNames(r.mapSecretToRequests(context.Background(), singleSecret))
	if len(got) != 1 || got[0].Name != single.Name {
		t.Fatalf("cert-manager single secret should map to %s, got %v", single.Name, got)
	}
	ordinalSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: certManagerTLSSecretNameForOrdinal(ordinal, 1), Namespace: ordinal.Namespace},
		Type:       corev1.SecretTypeTLS,
	}
	got = sortedRequestNames(r.mapSecretToRequests(context.Background(), ordinalSecret))
	if len(got) != 1 || got[0].Name != ordinal.Name {
		t.Fatalf("cert-manager ordinal secret should map to %s, got %v", ordinal.Name, got)
	}
	unrelated := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "unrelated-tls", Namespace: single.Namespace}}
	if got := r.mapSecretToRequests(context.Background(), unrelated); len(got) != 0 {
		t.Fatalf("unrelated secret must not enqueue CRs, got %v", got)
	}
}

func TestNetworkPolicyAllowsNarrowOperatorNamespace(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{
		Enabled:           true,
		OperatorNamespace: "operator-system",
	}
	np, err := buildNetworkPolicy(inst, "kafka-cluster", "kafka-cluster-kafka-bootstrap.default.svc:9092")
	if err != nil {
		t.Fatalf("buildNetworkPolicy: %v", err)
	}
	if len(np.Spec.Ingress) != 1 {
		t.Fatalf("expected one ingress rule, got %d", len(np.Spec.Ingress))
	}
	from := np.Spec.Ingress[0].From
	if len(from) != 2 {
		t.Fatalf("expected same-namespace + operator-namespace peers, got %d: %+v", len(from), from)
	}
	if from[0].PodSelector == nil {
		t.Error("same-namespace pod selector missing")
	}
	if from[1].NamespaceSelector == nil ||
		from[1].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "operator-system" {
		t.Errorf("operator namespace peer not narrow namespace selector: %+v", from[1])
	}

	// Default without operator namespace stays same-namespace only.
	inst.Spec.NetworkPolicy.OperatorNamespace = ""
	np, err = buildNetworkPolicy(inst, "kafka-cluster", "kafka-cluster-kafka-bootstrap.default.svc:9092")
	if err != nil {
		t.Fatalf("buildNetworkPolicy default: %v", err)
	}
	if len(np.Spec.Ingress[0].From) != 1 {
		t.Errorf("default ingress should only allow same namespace, got %d peers", len(np.Spec.Ingress[0].From))
	}
}

func TestUserTLSSecretReadFailureRecordsReconcileErrorStatus(t *testing.T) {
	scheme := newErrorPathScheme()
	inst := newErrorPathInstance()
	inst.Spec.SecureHTTP = true
	inst.Spec.TLSSecretName = "user-tls-read-fails"
	injected := errors.New("injected secret read failure")
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst, newTestKafkaCR("kafka-cluster", inst.Namespace)).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Secret); ok && key.Name == inst.Spec.TLSSecretName {
					return injected
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}})
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected error to be returned, got %v", err)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if stored.Status.Status != "ReconcileError" {
		t.Errorf("status = %q, want ReconcileError", stored.Status.Status)
	}
	ready := meta.FindStatusCondition(stored.Status.Conditions, "Ready")
	if ready == nil || ready.Status != metav1.ConditionFalse || ready.Reason != "ReconcileError" || !strings.Contains(ready.Message, injected.Error()) {
		t.Fatalf("expected Ready=False/ReconcileError with injected message, got %+v", ready)
	}
}
