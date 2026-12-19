package controller

import (
	"context"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestValidateKafkaListenerDependency(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.Listener = "events"

	listener := func(tls bool, auth kafka.KafkaListenerAuthenticationType) *kafka.Kafka {
		return &kafka.Kafka{
			ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: inst.Namespace},
			Spec: &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
				Listeners: []kafka.GenericKafkaListener{{
					Name: "events",
					Tls:  tls,
					Authentication: &kafka.KafkaListenerAuthentication{
						Type: auth,
					},
				}},
			}},
		}
	}

	tests := []struct {
		name     string
		protocol string
		kafka    *kafka.Kafka
		wantErr  string
	}{
		{name: "SSL matches a tls listener", protocol: "SSL", kafka: listener(true, kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE)},
		{name: "SASL_SSL matches tls plus scram", protocol: "SASL_SSL", kafka: listener(true, kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE)},
		{name: "SASL_PLAINTEXT matches plaintext plus scram", protocol: "SASL_PLAINTEXT", kafka: listener(false, kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE)},
		{name: "PLAINTEXT matches an unauthenticated listener", protocol: "PLAINTEXT", kafka: listener(false, "")},
		{name: "SSL rejects a plaintext listener", protocol: "SSL", kafka: listener(false, kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE), wantErr: "requires tls=true"},
		{name: "SASL_SSL rejects a missing authentication block", protocol: "SASL_SSL", kafka: listener(true, ""), wantErr: "requires scram-sha-512"},
		{name: "SASL_PLAINTEXT rejects tls transport", protocol: "SASL_PLAINTEXT", kafka: listener(true, kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE), wantErr: "requires tls=false"},
		{name: "PLAINTEXT rejects authentication", protocol: "PLAINTEXT", kafka: listener(false, kafka.SCRAM_SHA_512_KAFKALISTENERAUTHENTICATIONTYPE), wantErr: "unauthenticated listener"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inst.Spec.SecurityProtocol = tc.protocol
			err := validateKafkaListenerDependency(inst, tc.kafka, "events")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected a compatible listener, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected an error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestGetKafkaBootstrapServersRejectsEmptyAddress(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.Listener = "tls"
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	kafkaCR := &kafka.Kafka{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: inst.Namespace},
		Status: &kafka.KafkaStatus{Listeners: []kafka.ListenerStatus{{
			Name:             "tls",
			BootstrapServers: "   ",
		}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, kafkaCR).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	_, _, err := r.getKafkaBootstrapServers(inst, context.Background(), logr.Logger{})
	if err == nil || !strings.Contains(err.Error(), "empty bootstrap address") {
		t.Fatalf("expected a dependency-not-ready error for an empty bootstrap address, got %v", err)
	}
	if !isDependencyNotReady(err) {
		t.Fatalf("expected the empty bootstrap address error to be classified dependency-not-ready, got %T: %v", err, err)
	}
}

func TestGetKafkaUserRejectsAnotherClustersUser(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Labels = map[string]string{strimziClusterLabel: "kafka-cluster"}
	user := newTestKafkaUser(kafka.TLS_KAFKAUSERAUTHENTICATIONTYPE)
	user.Labels = map[string]string{strimziClusterLabel: "another-cluster"}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, user).Build()
	r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}

	_, err := r.getKafkaUser(inst, context.Background())
	if err == nil || !strings.Contains(err.Error(), "another-cluster") {
		t.Fatalf("expected a cross-cluster KafkaUser error, got %v", err)
	}

	user.Labels = nil
	c = fake.NewClientBuilder().WithScheme(scheme).WithObjects(inst, user).Build()
	r = &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
	_, err = r.getKafkaUser(inst, context.Background())
	if err == nil || !strings.Contains(err.Error(), "missing the") {
		t.Fatalf("expected a missing-label KafkaUser error, got %v", err)
	}
}
