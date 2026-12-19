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
	"testing"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// BenchmarkMapSecretToRequests name-path benchmarks the Secret mapper on a
// namespace with 50 StrimziSchemaRegistry CRs — the "busy cluster" shape on a busy
// cluster. The pre-index mapper listed every CR in the namespace for every
// non-operator-controlled Secret event: ~360µs/op and ~450KB/op on the fake
// client baseline. The field index makes the production cache do a keyed
// lookup instead; the fake client still filters in memory, so these numbers
// remain an upper bound and guard against a pathological mapper. Run with:
//
//	go test ./internal/controller -run '^$' -bench BenchmarkMapSecretToRequests -benchmem
func BenchmarkMapSecretToRequests(b *testing.B) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)

	objects := make([]client.Object, 0, 50)
	objects = append(objects, newTestInstance())
	for i := 0; i < 49; i++ {
		cr := newTestInstance()
		cr.Name = fmt.Sprintf("sr-%02d", i)
		cr.Spec.TLSSecretName = fmt.Sprintf("tls-%02d", i)
		objects = append(objects, cr)
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objects...).
		WithIndex(&strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}, tlsSecretNameFieldIndex,
			func(obj client.Object) []string {
				cr := obj.(*strimziregistryoperatorv1beta1.StrimziSchemaRegistry)
				if cr.Spec.TLSSecretName == "" {
					return nil
				}
				return []string{cr.Spec.TLSSecretName}
			}).
		Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "tls-42", Namespace: "default"}}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		requests := r.mapSecretToRequests(ctx, secret)
		if len(requests) != 1 {
			b.Fatalf("expected one request, got %v", requests)
		}
	}
}
