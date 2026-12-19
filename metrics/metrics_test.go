package metrics

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// TestRegisterMetricsExposesAllMetrics verifies that RegisterMetrics exposes
// every operator metric under its expected Prometheus name.
func TestRegisterMetricsExposesAllMetrics(t *testing.T) {
	RegisterMetrics()

	families, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatalf("failed to gather metrics: %v", err)
	}

	exposed := make(map[string]bool, len(families))
	for _, mf := range families {
		exposed[mf.GetName()] = true
	}
	for _, name := range []string{
		"strimzi_schema_registry_instance_current_count",
		"strimzi_schema_registry_reconcile_errors_total",
		"strimzi_schema_registry_secret_rotation_total",
		"strimzi_schema_registry_deployment_update_total",
	} {
		if !exposed[name] {
			t.Errorf("expected metric %s to be registered and exposed", name)
		}
	}
}
