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

// TestSetReconcileErrorStatusUsesSingleMergePatch guards the merge-patch
// status write contract: setReconcileErrorStatus performs one SubResourcePatch
// (no full Status().Update, no conflict refetch loop) even when the API
// server errors, logs the failure and returns without hanging.
func TestSetReconcileErrorStatusUsesSingleMergePatch(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 7
	origStatus := inst.Status.DeepCopy()

	patches := 0
	updates := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
				patches++
				return apierrors.NewConflict(schema.GroupResource{Group: "test", Resource: "objects"}, inst.Name, errors.New("always stale"))
			},
			SubResourceUpdate: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ ...client.SubResourceUpdateOption) error {
				updates++
				return nil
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
		t.Fatal("setReconcileErrorStatus hung on a persistent status patch failure")
	}
	if patches != 3 {
		t.Errorf("expected bounded 3 merge-patch attempts on persistent conflict, got %d", patches)
	}
	if updates != 0 {
		t.Errorf("expected no full Status().Update calls, got %d", updates)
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

	patches := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, subresource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				patches++
				return c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	r.setProgressingStatus(context.Background(), inst, origStatus, logr.Logger{}, "rollout in progress")
	if patches != 1 {
		t.Fatalf("expected the first Progressing status to be written once, got %d writes", patches)
	}

	// Same instance now carries the condition: the second pass must be a no-op.
	origStatus = inst.Status.DeepCopy()
	r.setProgressingStatus(context.Background(), inst, origStatus, logr.Logger{}, "rollout in progress")
	if patches != 1 {
		t.Errorf("expected no status write when Progressing is unchanged, got %d writes", patches)
	}
}

func TestSetReconcileErrorStatusPatchesStoredStatus(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	inst := newTestInstance()
	inst.Generation = 3
	origStatus := inst.Status.DeepCopy()

	patches := 0
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(inst).
		WithStatusSubresource(inst).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, c client.Client, subresource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				patches++
				return c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	r.setReconcileErrorStatus(context.Background(), inst, origStatus, logr.Logger{}, errors.New("injected"))
	if patches != 1 {
		t.Fatalf("expected one status merge patch, got %d", patches)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: inst.Name, Namespace: inst.Namespace}, stored); err != nil {
		t.Fatalf("failed to get the CR: %v", err)
	}
	if stored.Status.Status != "ReconcileError" {
		t.Errorf("expected ReconcileError status after the merge patch, got %q", stored.Status.Status)
	}
}
