package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/strimzi/go/pkg/apis/kafka.strimzi.io/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestConvergeOrdinalWorkloadRoutesTLSErrorThroughStatus(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	injected := errors.New("injected cluster CA read failure")
	f.r.Client = interceptor.NewClient(f.client.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Secret); ok && key.Name == f.cluster+clusterCASuffix {
				return injected
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	})
	_, err := f.r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace},
	})
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected error through convergeOrdinalWorkload, got %v", err)
	}
	stored := &strimziregistryoperatorv1beta1.StrimziSchemaRegistry{}
	if err := f.client.Get(context.Background(), types.NamespacedName{Name: f.inst.Name, Namespace: f.inst.Namespace}, stored); err != nil {
		t.Fatalf("get stored CR: %v", err)
	}
	if stored.Status.Status != "ReconcileError" {
		t.Errorf("status = %q, want ReconcileError", stored.Status.Status)
	}
	ready := findCondition(stored, "Ready")
	if ready == nil || ready.Status != "False" || ready.Reason != "ReconcileError" || ready.Message == "" {
		t.Fatalf("expected Ready=False/ReconcileError with message, got %+v", ready)
	}
}

func TestPrepareOrdinalWorkloadInputsPropagatesKafkaReadError(t *testing.T) {
	f := newOrdinalTestFixture(t, 2)
	injected := errors.New("injected Kafka read failure")
	f.r.Client = interceptor.NewClient(f.client.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*kafka.Kafka); ok && key.Name == "kafka-cluster" {
				return injected
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	})
	if _, err := f.r.prepareOrdinalWorkloadInputs(context.Background(), f.inst, logr.Logger{}); !errors.Is(err, injected) {
		t.Fatalf("expected injected error from prepareOrdinalWorkloadInputs, got %v", err)
	}
}

func TestReconcileCertificateResourceGetAndCreateFaults(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	inst := newCertManagerInstance()
	desired, err := desiredCertificate(inst)
	if err != nil {
		t.Fatalf("desiredCertificate: %v", err)
	}

	injectedGet := errors.New("injected certificate get failure")
	getClient := fake.NewClientBuilder().WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*unstructured.Unstructured); ok {
					return injectedGet
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).Build()
	r := &StrimziSchemaRegistryReconciler{Client: getClient, Scheme: scheme}
	if _, err := r.reconcileCertificateResource(context.Background(), inst, desired, logr.Logger{}); !errors.Is(err, injectedGet) {
		t.Errorf("expected injected Get error, got %v", err)
	}

	injectedCreate := errors.New("injected certificate create failure")
	createClient := fake.NewClientBuilder().WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*unstructured.Unstructured); ok {
					return injectedCreate
				}
				return cl.Create(ctx, obj, opts...)
			},
		}).Build()
	r = &StrimziSchemaRegistryReconciler{Client: createClient, Scheme: scheme}
	if _, err := r.reconcileCertificateResource(context.Background(), inst, desired, logr.Logger{}); !errors.Is(err, injectedCreate) {
		t.Errorf("expected injected Create error, got %v", err)
	}
}
