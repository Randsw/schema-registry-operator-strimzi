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

package chart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// TestRestChecksEnabledByDefault guards the H3/H4 default: the chart enables
// REST checks so Serving is evaluated and the live compatibility level is
// converged by default, while still allowing an explicit opt-out.
func TestRestChecksEnabledByDefault(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "helm-chart", "ssr-operator", "values.yaml"))
	if err != nil {
		t.Fatalf("failed to read values.yaml: %v", err)
	}
	var values struct {
		RestChecks struct {
			Enabled *bool `yaml:"enabled"`
		} `yaml:"restChecks"`
	}
	if err := sigsyaml.Unmarshal(data, &values); err != nil {
		t.Fatalf("failed to parse values.yaml: %v", err)
	}
	if values.RestChecks.Enabled == nil || !*values.RestChecks.Enabled {
		t.Fatal("values.yaml restChecks.enabled must default to true")
	}

	rendered := string(renderChart(t))
	if !strings.Contains(rendered, "--enable-schema-registry-rest=true") {
		t.Error("default chart render must pass --enable-schema-registry-rest=true to the operator")
	}

	disabled := string(renderChart(t, "--set", "restChecks.enabled=false"))
	if strings.Contains(disabled, "--enable-schema-registry-rest=true") {
		t.Error("restChecks.enabled=false must disable the REST check flag")
	}
}

// TestValuesManagerRoleGrantsKafkaNodePools guards the RBAC needed by the
// operator's cached KafkaNodePool lookup used for replication-factor
// validation/defaulting. Without get/list/watch the controller-runtime cache
// cannot start the informer and reconciliation stalls.
func TestValuesManagerRoleGrantsKafkaNodePools(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "helm-chart", "ssr-operator", "values.yaml"))
	if err != nil {
		t.Fatalf("failed to read values.yaml: %v", err)
	}
	var values struct {
		ClusterRoles []struct {
			Name  string `json:"name"`
			Rules []struct {
				APIGroups []string `json:"apiGroups"`
				Resources []string `json:"resources"`
				Verbs     []string `json:"verbs"`
			} `json:"rules"`
		} `json:"cluster_roles"`
	}
	if err := sigsyaml.Unmarshal(data, &values); err != nil {
		t.Fatalf("failed to parse values.yaml: %v", err)
	}
	for _, role := range values.ClusterRoles {
		if role.Name != "manager-role" {
			continue
		}
		for _, rule := range role.Rules {
			hasGroup, hasResource := false, false
			for _, g := range rule.APIGroups {
				if g == "kafka.strimzi.io" {
					hasGroup = true
				}
			}
			for _, res := range rule.Resources {
				if res == "kafkanodepools" {
					hasResource = true
				}
			}
			if !hasGroup || !hasResource {
				continue
			}
			verbs := map[string]bool{}
			for _, v := range rule.Verbs {
				verbs[v] = true
			}
			if verbs["get"] && verbs["list"] && verbs["watch"] {
				return
			}
			t.Fatalf("manager-role kafkanodepools rule lacks get/list/watch: %+v", rule)
		}
	}
	t.Fatal("values.yaml manager-role rules do not grant access to kafkanodepools.kafka.strimzi.io")
}
