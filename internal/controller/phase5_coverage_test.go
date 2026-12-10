package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	certprocessor "github.com/randsw/schema-registry-operator-strimzi/certProcessor"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestSecretDataHashNilSecret(t *testing.T) {
	if got := secretDataHash(nil); got != "" {
		t.Errorf("expected an empty hash for a nil secret, got %q", got)
	}
	if isPEMTLSSecret(nil) {
		t.Error("a nil secret must not be treated as PEM")
	}
}

func TestValidateManagedTLSSecretDigestMismatch(t *testing.T) {
	// A secret with a digest annotation that no longer matches its data must
	// be rejected even if the data still decodes.
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{managedSecretDigestKey: "sha256:deadbeef"}},
		Data: map[string][]byte{
			"tls-keystore.jks":  []byte("not-a-keystore"),
			"keystore_password": []byte("pw"),
			"key_password":      []byte("pw"),
		},
	}
	if err := validateManagedTLSSecret(secret); err == nil {
		t.Fatal("expected a digest mismatch to fail validation")
	}
}

func TestPEMCertificateWarningsInvalidInput(t *testing.T) {
	if warnings := certprocessor.PEMCertificateWarnings("not a certificate", "name"); len(warnings) != 0 {
		t.Errorf("expected no warnings for unparseable input, got %v", warnings)
	}
}

func TestSetReconcileErrorStatusRefetchesOnConflict(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 3
	origStatus := inst.Status.DeepCopy()

	updates := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, subresource string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				updates++
				if updates == 1 {
					return apierrors.NewConflict(schema.GroupResource{Group: "test", Resource: "objects"}, obj.GetName(), errors.New("stale"))
				}
				return c.SubResource(subresource).Update(ctx, obj, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	r.setReconcileErrorStatus(context.Background(), inst, origStatus, logr.Logger{}, errors.New("injected"))

	if updates < 2 {
		t.Fatalf("expected a refetch-and-retry status update, got %d update attempts", updates)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if stored.Status.Status != "ReconcileError" {
		t.Errorf("expected ReconcileError status after the conflict retry, got %q", stored.Status.Status)
	}
}
