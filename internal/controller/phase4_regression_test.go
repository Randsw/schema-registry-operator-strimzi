package controller

import (
	"strings"
	"testing"

	"k8s.io/utils/ptr"
)

func TestConfigurationValidationError(t *testing.T) {
	tests := []struct {
		name    string
		config  map[string]string
		wantErr string
	}{
		{name: "valid keys", config: map[string]string{"kafkastore.timeout.ms": "1000", "debug": "true"}},
		{name: "empty key", config: map[string]string{"": "x"}, wantErr: "empty key"},
		{name: "invalid character", config: map[string]string{"bad key": "x"}, wantErr: "outside"},
		{name: "normalized collision", config: map[string]string{"foo.bar": "x", "foo-bar": "y"}, wantErr: "both normalize"},
		{name: "case-insensitive collision", config: map[string]string{"Debug": "x", "debug": "y"}, wantErr: "both normalize"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inst := newTestInstance()
			inst.Spec.Configuration = tc.config
			msg := configurationValidationError(inst)
			if tc.wantErr == "" {
				if msg != "" {
					t.Fatalf("expected a valid configuration, got %q", msg)
				}
				return
			}
			if !strings.Contains(msg, tc.wantErr) {
				t.Fatalf("expected message containing %q, got %q", tc.wantErr, msg)
			}
		})
	}
}

func TestNameValidationError(t *testing.T) {
	inst := newTestInstance()
	inst.Name = "valid-registry"
	if msg := nameValidationError(inst); msg != "" {
		t.Fatalf("expected a valid name, got %q", msg)
	}
	inst.Name = "dotted.name"
	if msg := nameValidationError(inst); msg == "" {
		t.Error("expected a dotted CR name to be rejected")
	}
	inst.Name = strings.Repeat("a", 64)
	if msg := nameValidationError(inst); msg == "" {
		t.Error("expected an over-63-character CR name to be rejected")
	}
	inst.Name = "UpperCase"
	if msg := nameValidationError(inst); msg == "" {
		t.Error("expected an uppercase CR name to be rejected")
	}
}

func TestMergeServiceAnnotationsRemovesStaleManagedKeys(t *testing.T) {
	existing := map[string]string{
		"type":                       "http",
		"old.example/operator":       "remove-me",
		"example.com/foreign":        "keep-me",
		managedServiceAnnotationsKey: "old.example/operator,type",
	}
	desired := map[string]string{"type": "https"}
	merged := mergeServiceAnnotations(existing, desired)

	if merged["type"] != "https" {
		t.Errorf("expected type updated to https, got %q", merged["type"])
	}
	if _, ok := merged["old.example/operator"]; ok {
		t.Error("expected a previously operator-managed annotation removed from the CR to be removed from the Service")
	}
	if merged["example.com/foreign"] != "keep-me" {
		t.Error("expected the foreign annotation to be preserved")
	}
	if merged[managedServiceAnnotationsKey] != "type" {
		t.Errorf("expected the managed-key tracker to be rebuilt, got %q", merged[managedServiceAnnotationsKey])
	}
}

func TestLeaderEligibilityRendering(t *testing.T) {
	auth := kafkaAuth{Protocol: "PLAINTEXT", Mode: authPlaintext}
	inst := newTestInstance()
	inst.Spec.SecureHTTP = false
	inst.Spec.MasterEligibility = ptr.To(false)
	env, _ := buildPodEnv(inst, "kafka:9092", "", auth)
	requireEnvValue(t, env, "SCHEMA_REGISTRY_LEADER_ELIGIBILITY", "false")
	requireEnvAbsent(t, env, "SCHEMA_REGISTRY_MASTER_ELIGIBILITY")
	if !isReservedConfigurationKey("leader.eligibility") {
		t.Error("leader.eligibility must be reserved so users cannot override the rendered eligibility")
	}
}
