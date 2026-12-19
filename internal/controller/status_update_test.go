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
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// TestSetReconcileErrorStatusBoundedRetriesOnPersistentConflict covers the
// pathological always-conflicting API server that the conflict_retry suite
// does not exercise: setReconcileErrorStatus may retry exactly once after
// refetching the object, and must then give up, log and return. It must never
// loop, panic or hang the reconciler goroutine.
func TestSetReconcileErrorStatusBoundedRetriesOnPersistentConflict(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 7
	origStatus := inst.Status.DeepCopy()

	updates := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(_ context.Context, _ client.Client, _ string, obj client.Object, _ ...client.SubResourceUpdateOption) error {
				updates++
				return apierrors.NewConflict(schema.GroupResource{Group: "test", Resource: "objects"}, obj.GetName(), errors.New("always stale"))
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.setReconcileErrorStatus(context.Background(), inst, origStatus, logr.Logger{}, errors.New("injected"))
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("setReconcileErrorStatus hung on a persistent status conflict")
	}

	if updates != 2 {
		t.Errorf("expected exactly 2 status update attempts (initial + one refetch retry), got %d", updates)
	}
}

// TestSetProgressingStatusSkipsUnchangedStatus guards the loop-prevention
// contract: an early return whose Progressing status is already recorded must
// not write status again, or the CR watch would re-trigger reconciliation
// forever during a rollout.
func TestSetProgressingStatusSkipsUnchangedStatus(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 2
	origStatus := inst.Status.DeepCopy()

	updates := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, subresource string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				updates++
				return c.SubResource(subresource).Update(ctx, obj, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	r.setProgressingStatus(context.Background(), inst, origStatus, logr.Logger{}, "rollout in progress")
	if updates != 1 {
		t.Fatalf("expected the first Progressing status to be written once, got %d writes", updates)
	}

	// Same instance now carries the condition: the second pass must be a no-op.
	origStatus = inst.Status.DeepCopy()
	r.setProgressingStatus(context.Background(), inst, origStatus, logr.Logger{}, "rollout in progress")
	if updates != 1 {
		t.Errorf("expected no status write when Progressing is unchanged, got %d writes", updates)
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
