package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func TestServiceSpecDriftedSelector(t *testing.T) {
	tcp := corev1.ProtocolTCP
	desired := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "test-sr",
			Namespace:   "default",
			Labels:      map[string]string{"app": "test-sr"},
			Annotations: map[string]string{"type": "http"},
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: map[string]string{"app": "test-sr"},
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Port:       80,
				TargetPort: intstr.FromInt32(8081),
				Protocol:   tcp,
			}},
		},
	}

	tests := []struct {
		name   string
		mutate func(*corev1.Service)
		want   bool
	}{
		{name: "identical service is not drifted", mutate: func(*corev1.Service) {}, want: false},
		{
			name: "wrong selector is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Selector = map[string]string{"app": "some-other-workload"}
			},
			want: true,
		},
		{
			name: "missing selector is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Selector = nil
			},
			want: true,
		},
		{
			name: "foreign annotations alone are not drift",
			mutate: func(svc *corev1.Service) {
				svc.Annotations = map[string]string{"type": "http", "example.com/foreign": "keep"}
			},
			want: false,
		},
		{
			name: "operator annotation drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Annotations = map[string]string{"type": "https"}
			},
			want: true,
		},
		{
			name: "port protocol drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Spec.Ports[0].Protocol = corev1.ProtocolUDP
			},
			want: true,
		},
		{
			name: "label drift is drift",
			mutate: func(svc *corev1.Service) {
				svc.Labels = map[string]string{"app": "wrong"}
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			existing := desired.DeepCopy()
			tc.mutate(existing)
			if got := serviceSpecDrifted(existing, desired); got != tc.want {
				t.Errorf("serviceSpecDrifted() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSecretWatchPredicateManagedDataChange(t *testing.T) {
	inst := newTestInstance()
	owned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            inst.Name + jksSecretSuffix,
			Namespace:       inst.Namespace,
			OwnerReferences: []metav1.OwnerReference{testControllerOwnerRef(inst)},
		},
		Data: map[string][]byte{"truststore.jks": []byte("original")},
	}
	p := secretWatchPredicate()

	metadataOnly := owned.DeepCopy()
	metadataOnly.Labels = map[string]string{"example.com/changed": "true"}
	if p.Update(event.UpdateEvent{ObjectOld: owned.DeepCopy(), ObjectNew: metadataOnly}) {
		t.Error("a metadata-only managed Secret update must not enqueue reconciliation")
	}

	dataChanged := owned.DeepCopy()
	dataChanged.Data = map[string][]byte{"truststore.jks": []byte("corrupted")}
	if !p.Update(event.UpdateEvent{ObjectOld: owned.DeepCopy(), ObjectNew: dataChanged}) {
		t.Error("a managed Secret data change must enqueue reconciliation so corruption is repaired")
	}

	ownerStripped := owned.DeepCopy()
	ownerStripped.OwnerReferences = nil
	if !p.Update(event.UpdateEvent{ObjectOld: owned.DeepCopy(), ObjectNew: ownerStripped}) {
		t.Error("an ownership transition on a managed Secret must enqueue reconciliation")
	}

	if !p.Update(event.UpdateEvent{
		ObjectOld: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: inst.Namespace}},
		ObjectNew: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "user-tls", Namespace: inst.Namespace}},
	}) {
		t.Error("uncontrolled user/Strimzi Secret updates must keep flowing")
	}

	if p.Create(event.CreateEvent{Object: owned.DeepCopy()}) {
		t.Error("the operator's own managed Secret Create event must stay suppressed")
	}
	if !p.Delete(event.DeleteEvent{Object: owned.DeepCopy()}) {
		t.Error("managed Secret Delete events must flow so the secret is recreated")
	}
}
