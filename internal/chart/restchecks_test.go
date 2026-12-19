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
