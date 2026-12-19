package controller

import (
	"strings"
	"testing"

	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPortsFromBootstrapServers(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []int32
		wantErr string
	}{
		{name: "single address", input: "broker:9092", want: []int32{9092}},
		{name: "multiple endpoints preserve order and deduplicate", input: "a:9092, b:9093,c:9092", want: []int32{9092, 9093}},
		{name: "empty entries are ignored", input: " a:9092 ,, b:9093 ", want: []int32{9092, 9093}},
		{name: "missing port fails", input: "broker", wantErr: "missing port"},
		{name: "all-empty fails", input: " , ", wantErr: "no usable address"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := portsFromBootstrapServers(tc.input)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("ports = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("ports = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestNetworkPolicyRejectsExternalListener(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.Listener = "external"
	inst.Spec.SecurityProtocol = "SSL"
	inst.Spec.NetworkPolicy = &strimziregistryoperatorv1beta1.NetworkPolicy{Enabled: true}
	cluster := &kafka.Kafka{
		ObjectMeta: metav1.ObjectMeta{Name: "kafka-cluster", Namespace: inst.Namespace},
		Spec: &kafka.KafkaSpec{Kafka: &kafka.KafkaClusterSpec{
			Listeners: []kafka.GenericKafkaListener{{
				Name:           "external",
				Type:           kafka.LOADBALANCER_KAFKALISTENERTYPE,
				Tls:            true,
				Authentication: &kafka.KafkaListenerAuthentication{Type: kafka.TLS_KAFKALISTENERAUTHENTICATIONTYPE},
			}},
		}},
	}
	err := validateKafkaListenerDependency(inst, cluster, "external")
	if err == nil || !strings.Contains(err.Error(), "spec.networkpolicy is only supported with internal") {
		t.Fatalf("expected an external-listener NetworkPolicy rejection, got %v", err)
	}
}
