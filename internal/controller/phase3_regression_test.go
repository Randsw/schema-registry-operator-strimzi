package controller

import (
	"context"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	strimziregistryoperatorv1beta1 "github.com/randsw/schema-registry-operator-strimzi/api/v1beta1"
	kafka "github.com/scholzj/strimzi-go/pkg/apis/kafka.strimzi.io/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

func TestValidateManagedStorageTopic(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = kafka.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.KafkastoreTopic = "registry-schemas"
	replication := int32(3)
	inst.Spec.KafkastoreTopicReplicationFactor = &replication

	topic := func(partitions int32, replicas int32, config kafka.MapStringObject) *kafka.KafkaTopic {
		return &kafka.KafkaTopic{
			ObjectMeta: metav1.ObjectMeta{Name: "registry-schemas", Namespace: inst.Namespace},
			Spec: &kafka.KafkaTopicSpec{
				Partitions: &partitions,
				Replicas:   &replicas,
				Config:     config,
			},
		}
	}

	tests := []struct {
		name          string
		topic         *kafka.KafkaTopic
		wantErr       string
		wantMessage   string
		wantConfigErr bool
	}{
		{name: "no KafkaTopic means externally managed", wantErr: ""},
		{name: "valid compact single-partition topic", topic: topic(1, 3, kafka.MapStringObject{"cleanup.policy": "compact", "min.insync.replicas": "2"})},
		{
			name: "wrong partition count", topic: topic(2, 3, kafka.MapStringObject{"cleanup.policy": "compact"}),
			wantErr: "exactly one partition", wantConfigErr: true,
			wantMessage: "KafkaTopic default/registry-schemas must have exactly one partition for Schema Registry storage, got 2",
		},
		{
			name: "wrong cleanup policy", topic: topic(1, 3, kafka.MapStringObject{"cleanup.policy": "delete"}),
			wantErr: "cleanup.policy=compact", wantConfigErr: true,
			wantMessage: "KafkaTopic default/registry-schemas must set config.cleanup.policy=compact, got delete",
		},
		{
			// A combined policy is not the same as compact: the delete half
			// would eventually drop schema history records.
			name: "combined compact,delete cleanup policy", topic: topic(1, 3, kafka.MapStringObject{"cleanup.policy": "compact,delete"}),
			wantErr: "cleanup.policy=compact", wantConfigErr: true,
			wantMessage: "KafkaTopic default/registry-schemas must set config.cleanup.policy=compact, got compact,delete",
		},
		{
			name: "too few replicas", topic: topic(1, 2, kafka.MapStringObject{"cleanup.policy": "compact"}),
			wantErr: "below spec.kafkastoretopicreplicationfactor", wantConfigErr: true,
			wantMessage: "KafkaTopic default/registry-schemas has 2 replicas, below spec.kafkastoretopicreplicationfactor=3",
		},
		{
			name: "invalid min.insync.replicas", topic: topic(1, 3, kafka.MapStringObject{"cleanup.policy": "compact", "min.insync.replicas": "4"}),
			wantErr: "invalid min.insync.replicas", wantConfigErr: true,
			wantMessage: "KafkaTopic default/registry-schemas has invalid min.insync.replicas=4 for 3 replicas",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objects := []runtime.Object{inst}
			if tc.topic != nil {
				objects = append(objects, tc.topic)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()
			r := &StrimziSchemaRegistryReconciler{Client: c, Scheme: scheme}
			err := r.validateManagedStorageTopic(context.Background(), inst)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected a valid topic, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
			if got := isStorageTopicConfigError(err); got != tc.wantConfigErr {
				t.Errorf("isStorageTopicConfigError(%v) = %v, want %v", err, got, tc.wantConfigErr)
			}
			if tc.wantMessage != "" && err.Error() != tc.wantMessage {
				t.Errorf("expected the full actionable message %q, got %q", tc.wantMessage, err.Error())
			}
		})
	}
}

func TestApplySecurePodDefaults(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = strimziregistryoperatorv1beta1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	inst := newTestInstance()
	inst.Spec.Template = corev1.PodTemplateSpec{Spec: corev1.PodSpec{
		Containers: []corev1.Container{{Name: "sr", Image: "confluentinc/cp-schema-registry:8.4.1"}},
	}}
	r := &StrimziSchemaRegistryReconciler{Scheme: scheme}
	dep, _, err := r.buildDeploymentSpec(inst, "kafka:9092", "kafka-cluster", "", "", "", "", kafkaAuth{}, logr.Logger{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sc := dep.Spec.Template.Spec.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		t.Error("expected runAsNonRoot=true by default")
	}
	if sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("expected seccomp RuntimeDefault by default")
	}
	if sc.FSGroup == nil || *sc.FSGroup != 1000 {
		t.Errorf("expected fsGroup 1000, got %v", sc.FSGroup)
	}
	container := dep.Spec.Template.Spec.Containers[0].SecurityContext
	if container == nil || container.AllowPrivilegeEscalation == nil || *container.AllowPrivilegeEscalation {
		t.Error("expected allowPrivilegeEscalation=false by default")
	}
	if container.Capabilities == nil || len(container.Capabilities.Drop) != 1 || container.Capabilities.Drop[0] != "ALL" {
		t.Errorf("expected all capabilities dropped, got %v", container.Capabilities)
	}
}

func TestManagedSecretVolumeModeIsRestrictive(t *testing.T) {
	inst := newTestInstance()
	inst.Spec.SecureHTTP = true
	volumes, mounts := buildPodVolumes(inst, inst.Name+tlsSecretSuffix, kafkaAuth{NeedsTruststore: true, NeedsKeystore: true})
	if len(volumes) < 2 || len(mounts) < 2 {
		t.Fatalf("expected JKS and REST TLS volumes, got %d volumes and %d mounts", len(volumes), len(mounts))
	}
	for _, volume := range volumes {
		if volume.Secret != nil {
			if volume.Secret.DefaultMode == nil || *volume.Secret.DefaultMode != 288 {
				t.Errorf("expected Secret volume %q mode 0440, got %v", volume.Name, volume.Secret.DefaultMode)
			}
		}
	}
}
