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
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

const defaultImageRepository = "ghcr.io/randsw/strimzi-schema-registry-operator"

// TestKustomizeDefaultImageRepositoryAndImmutableTag guards the default
// Kustomize installation contract: config/manager/kustomization.yaml must
// point at the published GHCR repository with a concrete release tag
// (never latest and never the former github.com path, which does not exist),
// and that tag must match the chart appVersion kept in sync by release
// automation.
func TestKustomizeDefaultImageRepositoryAndImmutableTag(t *testing.T) {
	root := repoRoot(t)

	kustomizationData, err := os.ReadFile(filepath.Join(root, "config", "manager", "kustomization.yaml"))
	if err != nil {
		t.Fatalf("failed to read config/manager/kustomization.yaml: %v", err)
	}
	var kustomization struct {
		Images []struct {
			Name    string `yaml:"name"`
			NewName string `yaml:"newName"`
			NewTag  string `yaml:"newTag"`
		} `yaml:"images"`
	}
	if err := sigsyaml.Unmarshal(kustomizationData, &kustomization); err != nil {
		t.Fatalf("failed to parse config/manager/kustomization.yaml: %v", err)
	}
	if len(kustomization.Images) != 1 || kustomization.Images[0].Name != "controller" {
		t.Fatalf("config/manager/kustomization.yaml must configure the controller image, got %+v", kustomization.Images)
	}
	image := kustomization.Images[0]
	if image.NewName != defaultImageRepository {
		t.Errorf("config/manager/kustomization.yaml newName = %q, want %q (published image repository)", image.NewName, defaultImageRepository)
	}
	if image.NewTag == "" || image.NewTag == "latest" {
		t.Errorf("config/manager/kustomization.yaml newTag = %q, want an immutable release tag", image.NewTag)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`).MatchString(image.NewTag) {
		t.Errorf("config/manager/kustomization.yaml newTag = %q, want a concrete semver release tag", image.NewTag)
	}

	chartData, err := os.ReadFile(filepath.Join(root, "helm-chart", "ssr-operator", "Chart.yaml"))
	if err != nil {
		t.Fatalf("failed to read Chart.yaml: %v", err)
	}
	var chart struct {
		AppVersion string `yaml:"appVersion"`
	}
	if err := sigsyaml.Unmarshal(chartData, &chart); err != nil {
		t.Fatalf("failed to parse Chart.yaml: %v", err)
	}
	if image.NewTag != chart.AppVersion {
		t.Errorf("config/manager/kustomization.yaml newTag = %q does not match Chart.yaml appVersion = %q; release automation keeps both in sync", image.NewTag, chart.AppVersion)
	}
}

// TestRenderedKustomizeDefaultImage guards the rendered installation path:
// kubectl kustomize config/default must produce a Deployment whose container
// image is the published GHCR repository at the immutable chart appVersion
// tag, rather than the old github.com path or a mutable latest tag.
func TestRenderedKustomizeDefaultImage(t *testing.T) {
	if !kustomizeAvailable(t) {
		t.Skip("kubectl missing or older than v1.21 (kustomize v4+ needed for `patches`); skipping kustomize rendering test")
	}

	root := repoRoot(t)
	chartData, err := os.ReadFile(filepath.Join(root, "helm-chart", "ssr-operator", "Chart.yaml"))
	if err != nil {
		t.Fatalf("failed to read Chart.yaml: %v", err)
	}
	var chart struct {
		AppVersion string `yaml:"appVersion"`
	}
	if err := sigsyaml.Unmarshal(chartData, &chart); err != nil {
		t.Fatalf("failed to parse Chart.yaml: %v", err)
	}
	want := defaultImageRepository + ":" + chart.AppVersion

	out, err := exec.Command("kubectl", "kustomize", filepath.Join(root, "config", "default")).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl kustomize config/default failed: %v\n%s", err, out)
	}
	docs := renderedDocs(t, out)
	dep := findDeploymentDoc(t, docs)
	spec, _ := dep["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	podSpec, _ := template["spec"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	if len(containers) == 0 {
		t.Fatalf("rendered Deployment has no containers: %+v", dep)
	}
	container, _ := containers[0].(map[string]any)
	got, _ := container["image"].(string)
	if got != want {
		t.Errorf("rendered config/default Deployment image = %q, want %q", got, want)
	}
}

// TestRenderedHelmDefaultImageMatchesKustomize guards installation parity:
// both the Helm chart and default Kustomize manifests must reference the same
// published repository and immutable appVersion tag.
func TestRenderedHelmDefaultImageMatchesKustomize(t *testing.T) {
	if !helmAvailable(t) {
		t.Skip("helm not installed; skipping helm template rendering test")
	}

	root := repoRoot(t)
	chartData, err := os.ReadFile(filepath.Join(root, "helm-chart", "ssr-operator", "Chart.yaml"))
	if err != nil {
		t.Fatalf("failed to read Chart.yaml: %v", err)
	}
	var chart struct {
		AppVersion string `yaml:"appVersion"`
	}
	if err := sigsyaml.Unmarshal(chartData, &chart); err != nil {
		t.Fatalf("failed to parse Chart.yaml: %v", err)
	}
	want := defaultImageRepository + ":" + chart.AppVersion

	docs := renderedDocs(t, renderChart(t))
	dep := findDeploymentDoc(t, docs)
	spec, _ := dep["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	podSpec, _ := template["spec"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	if len(containers) == 0 {
		t.Fatalf("rendered Deployment has no containers: %+v", dep)
	}
	container, _ := containers[0].(map[string]any)
	got, _ := container["image"].(string)
	if got != want {
		t.Errorf("rendered Helm Deployment image = %q, want %q", got, want)
	}
}
