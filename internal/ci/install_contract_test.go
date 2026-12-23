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

package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReleasercSyncsKustomizeImageTag guards the default Kustomize install
// contract: release automation must update config/manager/kustomization.yaml
// newTag to the released version and commit it with the release.
func TestReleasercSyncsKustomizeImageTag(t *testing.T) {
	rc := loadReleaserc(t)
	var execStep, gitStep *struct {
		Path   string   `yaml:"path"`
		Cmd    string   `yaml:"cmd"`
		Assets []string `yaml:"assets"`
	}
	for i := range rc.Prepare {
		switch rc.Prepare[i].Path {
		case "@semantic-release/exec":
			execStep = &rc.Prepare[i]
		case "@semantic-release/git":
			gitStep = &rc.Prepare[i]
		}
	}
	if execStep == nil || gitStep == nil {
		t.Fatal(".releaserc.yaml must configure exec and git prepare steps")
	}
	if !strings.Contains(execStep.Cmd, "config/manager/kustomization.yaml") {
		t.Error(".releaserc.yaml exec prepare step must update config/manager/kustomization.yaml newTag")
	}
	if !strings.Contains(execStep.Cmd, "${nextRelease.version}") {
		t.Error(".releaserc.yaml exec prepare step must use the released version for the kustomize tag")
	}
	if !containsString(gitStep.Assets, "config/manager/kustomization.yaml") {
		t.Error("@semantic-release/git assets must include config/manager/kustomization.yaml so the tag bump is committed")
	}
}

// TestKustomizeInstallSmokeJob guards the kind-based default installation
// test: CI must render config/default, build the exact rendered image, load
// it into kind, apply the manifests, and wait for the operator rollout.
func TestKustomizeInstallSmokeJob(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "test-release.yaml"))
	if err != nil {
		t.Fatalf("failed to read test-release.yaml: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "KustomizeInstall:") {
		t.Fatal("test-release.yaml must define a KustomizeInstall job for the kind-based installation smoke test")
	}
	for _, want := range []string{
		"kubectl kustomize config/default",
		"docker build --build-arg VERSION=",
		"kind load docker-image",
		"kubectl apply -k config/default",
		"kubectl rollout status deployment/operator-schema-controller-manager",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("KustomizeInstall smoke job is missing step %q", want)
		}
	}
}

// TestMakefileDefaultImageIsImmutable guards the make deploy/build-installer
// defaults: they must resolve the same immutable published image as the
// chart and kustomization rather than falling back to controller:latest.
func TestMakefileDefaultImageIsImmutable(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "Makefile"))
	if err != nil {
		t.Fatalf("failed to read Makefile: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "IMG ?= controller:latest") {
		t.Error("Makefile IMG must not default to mutable controller:latest")
	}
	for _, want := range []string{
		"APP_VERSION ?= $(shell awk '/^appVersion:/",
		"IMG ?= ghcr.io/randsw/strimzi-schema-registry-operator:$(APP_VERSION)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile is missing immutable image default contract %q", want)
		}
	}
}
