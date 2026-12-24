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

// Package ci guards the GitHub Actions gating contracts that control when
// operator images are published. The tests parse the workflow sources
// directly so a gating regression (for example a skipped optional E2E job
// silently skipping the image-publishing job) fails the unit suite instead
// of surfacing as a missing image on a feature branch.
package ci

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// repoRoot locates the repository root relative to this file so the tests
// work regardless of the working directory go test is invoked from.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("failed to resolve working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate the repository root (no go.mod found)")
		}
		dir = parent
	}
}

// stringSlice accepts either a YAML string or a list of strings for the
// job "needs" field (GitHub Actions allows both spellings).
type stringSlice []string

func (s *stringSlice) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*s = []string{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

// workflow is the subset of the GitHub Actions workflow schema the tests
// inspect.
type workflow struct {
	Jobs map[string]struct {
		If    string      `yaml:"if"`
		Needs stringSlice `yaml:"needs"`
	} `yaml:"jobs"`
}

func loadWorkflow(t *testing.T, name string) workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", name, err)
	}
	var wf workflow
	if err := sigsyaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("failed to parse workflow %s: %v", name, err)
	}
	return wf
}

// TestDeployJobRunsWhenOptionalE2EIsSkipped guards the branch-publishing
// contract: on feature/fix branch pushes the E2E job is intentionally
// skipped (e2e_gate), and the Deploy job — which needs E2E — must still run.
// Without an explicit needs.E2E.result == 'skipped' allowance in the job's
// if expression, GitHub Actions skips a dependent job when a needed job is
// skipped, so the branch image was never published. A failed E2E must still
// block publication.
func TestDeployJobRunsWhenOptionalE2EIsSkipped(t *testing.T) {
	wf := loadWorkflow(t, "test-release.yaml")

	deploy, ok := wf.Jobs["Deploy"]
	if !ok {
		t.Fatal("Deploy job missing from test-release.yaml")
	}

	needsE2E := false
	for _, n := range deploy.Needs {
		if n == "E2E" {
			needsE2E = true
		}
	}
	if !needsE2E {
		t.Error("Deploy job must still need the E2E job so a failed E2E blocks publication")
	}

	if !strings.Contains(deploy.If, "needs.E2E.result == 'skipped'") {
		t.Error("Deploy job if expression must allow a skipped E2E (needs.E2E.result == 'skipped'); otherwise a skipped optional E2E skips the image publication too")
	}
	if !strings.Contains(deploy.If, "needs.E2E.result == 'success'") {
		t.Error("Deploy job if expression must require a successful E2E when E2E runs")
	}
}

// TestSemanticReleaseKeepsStrictE2EGate guards the release gate: the
// Semantic-Release job runs only on main/develop pushes where E2E always
// runs, so its if expression must NOT gain the skipped-E2E allowance — the
// release must stay blocked unless E2E actually passed.
func TestSemanticReleaseKeepsStrictE2EGate(t *testing.T) {
	wf := loadWorkflow(t, "test-release.yaml")

	release, ok := wf.Jobs["Semantic-Release"]
	if !ok {
		t.Fatal("Semantic-Release job missing from test-release.yaml")
	}

	if strings.Contains(release.If, "needs.E2E.result == 'skipped'") {
		t.Error("Semantic-Release job must not allow a skipped E2E; the release gate must stay strict")
	}
}

// releaserc is the subset of the semantic-release configuration the tests
// inspect.
type releaserc struct {
	Prepare []struct {
		Path   string   `yaml:"path"`
		Cmd    string   `yaml:"cmd"`
		Assets []string `yaml:"assets"`
	} `yaml:"prepare"`
}

func loadReleaserc(t *testing.T) releaserc {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".releaserc.yaml"))
	if err != nil {
		t.Fatalf("failed to read .releaserc.yaml: %v", err)
	}
	var rc releaserc
	if err := sigsyaml.Unmarshal(data, &rc); err != nil {
		t.Fatalf("failed to parse .releaserc.yaml: %v", err)
	}
	return rc
}

// TestReleasercSyncsChartAppVersion guards the appVersion-sync contract: the
// chart's default image tag falls back to Chart.yaml appVersion, so release
// automation must set appVersion to the released operator version on every
// release. Without it the chart ships an operator binary mismatched with the
// chart and its CRD (appVersion drifted to 1.17.0 while 1.17.1+ were out).
// The chart version bump and the release commit assets must stay in place so
// the appVersion change is actually published.
func TestReleasercSyncsChartAppVersion(t *testing.T) {
	rc := loadReleaserc(t)

	var exec, git *struct {
		Path   string   `yaml:"path"`
		Cmd    string   `yaml:"cmd"`
		Assets []string `yaml:"assets"`
	}
	for i := range rc.Prepare {
		switch rc.Prepare[i].Path {
		case "@semantic-release/exec":
			exec = &rc.Prepare[i]
		case "@semantic-release/git":
			git = &rc.Prepare[i]
		}
	}
	if exec == nil {
		t.Fatal(".releaserc.yaml prepare has no @semantic-release/exec step")
	}
	if git == nil {
		t.Fatal(".releaserc.yaml prepare has no @semantic-release/git step")
	}

	// appVersion is set to the released operator version on every release
	// (semantic-release substitutes ${nextRelease.version} before exec).
	if !strings.Contains(exec.Cmd, "pybump set --file helm-chart/ssr-operator/Chart.yaml --app-version") {
		t.Error(".releaserc.yaml exec prepare step must set the chart appVersion (pybump set --app-version); otherwise the chart ships a stale operator image tag")
	}
	if !strings.Contains(exec.Cmd, "--set-version ${nextRelease.version}") {
		t.Error(".releaserc.yaml exec prepare step must set appVersion to ${nextRelease.version} (semantic-release substitution), not a hardcoded version")
	}

	// The chart version bump must stay: every stable release that moves
	// appVersion must move the chart version too, or the helm-chart workflow
	// (which publishes a new chart package only when Chart.yaml version
	// changes) never publishes the updated default image tag.
	if !strings.Contains(exec.Cmd, "pybump bump --file helm-chart/ssr-operator/Chart.yaml --level patch") {
		t.Error(".releaserc.yaml exec prepare step must keep the chart version bump (pybump bump --level patch)")
	}

	// The appVersion change must be committed with the release.
	chartAsset := false
	for _, a := range git.Assets {
		if a == "helm-chart/ssr-operator/Chart.yaml" {
			chartAsset = true
		}
	}
	if !chartAsset {
		t.Error("@semantic-release/git assets must include helm-chart/ssr-operator/Chart.yaml so the appVersion sync is committed with the release")
	}
}

// releasercExecCmd returns the code of the @semantic-release/exec prepare
// step's cmd (full-line script comments stripped), failing the test if the
// step is missing.
func releasercExecCmd(t *testing.T) string {
	t.Helper()
	rc := loadReleaserc(t)
	for i := range rc.Prepare {
		if rc.Prepare[i].Path != "@semantic-release/exec" {
			continue
		}
		var code []string
		for _, line := range strings.Split(rc.Prepare[i].Cmd, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			code = append(code, line)
		}
		return strings.Join(code, "\n")
	}
	t.Fatal(".releaserc.yaml prepare has no @semantic-release/exec step")
	return ""
}

// TestReleasercBumpsChartVersionOnEveryStableRelease guards the chart
// publication contract: the helm-chart workflow publishes a new chart
// package only when Chart.yaml version changes, so a stable (main) release
// that moves appVersion must always bump the chart version too — otherwise
// chart-releaser (skip_existing) skips the publication and Helm users stay
// on the old chart and its old default operator image. The bump must not be
// gated on tag resolution: develop prerelease tags become ancestors of main
// through merges, and the former git describe --tags / git diff gate let a
// merged prerelease tag shadow the last stable tag and suppress the bump on
// appVersion-only releases.
func TestReleasercBumpsChartVersionOnEveryStableRelease(t *testing.T) {
	cmd := releasercExecCmd(t)

	if !strings.Contains(cmd, "pybump bump --file helm-chart/ssr-operator/Chart.yaml --level patch") {
		t.Error(".releaserc.yaml exec prepare step must bump the chart version (pybump bump --level patch) so every appVersion change publishes a new chart package")
	}
	if strings.Contains(cmd, "git describe") {
		t.Error(".releaserc.yaml exec prepare step must not resolve the version-bump decision via git describe; develop prerelease tags merged into main shadow the last stable tag and suppressed the bump on appVersion-only releases")
	}
	if strings.Contains(cmd, "git diff --name-only") {
		t.Error(".releaserc.yaml exec prepare step must not gate the chart version bump on a git diff; an appVersion-only release must still bump the chart version so the new default image tag is published")
	}
}

// TestReleasercSkipsChartVersionBumpOnPrereleases guards the prerelease
// guard: develop prerelease versions (e.g. 1.19.1-develop.1) never publish a
// chart (the helm-chart workflow releases from main only), so the
// version-bump logic must branch on the release version's prerelease suffix
// and exclude prereleases from the stable-release bump path.
func TestReleasercSkipsChartVersionBumpOnPrereleases(t *testing.T) {
	cmd := releasercExecCmd(t)

	if !strings.Contains(cmd, "case \"${nextRelease.version}\" in") {
		t.Error(".releaserc.yaml exec prepare step must branch the version bump on the release version (case \"${nextRelease.version}\" in) so prereleases are excluded from the stable-release bump path")
	}
	if !strings.Contains(cmd, "*-*)") {
		t.Error(".releaserc.yaml exec prepare step must detect prerelease versions by their dash suffix (*-*) so develop prereleases never take the stable-release bump path")
	}
}

// workflowSteps is the subset of the GitHub Actions workflow schema needed
// to inspect job steps.
type workflowSteps struct {
	Jobs map[string]struct {
		Steps []struct {
			Name string `yaml:"name"`
			Uses string `yaml:"uses"`
			With struct {
				Flavor string `yaml:"flavor"`
			} `yaml:"with"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

func loadWorkflowSteps(t *testing.T, name string) workflowSteps {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", name, err)
	}
	var wf workflowSteps
	if err := sigsyaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("failed to parse workflow %s: %v", name, err)
	}
	return wf
}

// metadataFlavor returns the docker/metadata-action flavor of the given
// job, failing the test if the job has no metadata step.
func metadataFlavor(t *testing.T, wf workflowSteps, job string) string {
	t.Helper()
	j, ok := wf.Jobs[job]
	if !ok {
		t.Fatalf("job %s missing from workflow", job)
	}
	for _, s := range j.Steps {
		if strings.Contains(s.Uses, "docker/metadata-action") {
			return s.With.Flavor
		}
	}
	t.Fatalf("job %s has no docker/metadata-action step", job)
	return ""
}

// metadataActionStepBlock returns the configuration text of the
// docker/metadata-action step in the given workflow (full-line YAML
// comments stripped) so tests can assert on the whole step configuration,
// not only the fields the parsed structs expose.
func metadataActionStepBlock(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", name, err)
	}
	lines := strings.Split(string(data), "\n")
	usesIdx := -1
	for i, line := range lines {
		if strings.Contains(line, "uses:") && strings.Contains(line, "docker/metadata-action") {
			usesIdx = i
			break
		}
	}
	if usesIdx < 0 {
		t.Fatalf("workflow %s has no docker/metadata-action step", name)
	}
	// Walk back to the start of the step (its "- name:" list item).
	start := usesIdx
	for i := usesIdx; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "- ") {
			start = i
			break
		}
	}
	// The step ends at the next non-empty line indented no deeper than the
	// list-item dash (the next step or job key).
	dashIndent := len(lines[start]) - len(strings.TrimLeft(lines[start], " "))
	var block []string
	for i := start; i < len(lines); i++ {
		line := lines[i]
		if i > start {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if indent := len(line) - len(strings.TrimLeft(line, " ")); indent <= dashIndent {
				break
			}
		}
		// Strip full-line comments so assertions cover the step's actual
		// configuration rather than its documentation.
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		block = append(block, line)
	}
	return strings.Join(block, "\n")
}

// TestDeployJobDoesNotOverwriteLatestTag guards the mutable-tag contract:
// the Deploy job of test-release.yaml runs on every feature/fix branch push,
// so it must not publish the mutable "latest" tag — otherwise any branch
// push overwrites ghcr.io/randsw/strimzi-schema-registry-operator:latest
// with unreviewed code. Branch tags (type=ref,event=branch) remain.
func TestDeployJobDoesNotOverwriteLatestTag(t *testing.T) {
	wf := loadWorkflowSteps(t, "test-release.yaml")
	if flavor := metadataFlavor(t, wf, "Deploy"); flavor != "latest=false" {
		t.Errorf("test-release.yaml Deploy job metadata flavor = %q, want latest=false; branch builds must not overwrite the mutable latest tag", flavor)
	}
}

// TestBuildWorkflowKeepsLatestTag guards the intended latest publisher: the
// tag-triggered build workflow is the only place that publishes the mutable
// "latest" tag, and only for non-prerelease semver tags. latest=auto lets
// docker/metadata-action derive latest from the tag, so stable tags
// (1.19.0) publish:latest while prerelease tags cut from develop
// (1.19.1-develop.1, matched by the '*.*.*' trigger) do not — latest=true
// would force the mutable tag on every prerelease build and overwrite
// ghcr.io/randsw/strimzi-schema-registry-operator:latest with unreleased
// code.
func TestBuildWorkflowKeepsLatestTag(t *testing.T) {
	wf := loadWorkflowSteps(t, "build.yaml")
	if flavor := metadataFlavor(t, wf, "Deploy"); flavor != "latest=auto" {
		t.Errorf("build.yaml Deploy job metadata flavor = %q, want latest=auto; latest must be derived from the tag so prerelease builds do not overwrite it", flavor)
	}

	// latest=true must not appear anywhere in the metadata-action step: the
	// flavor is the only place the mutable tag is configured there, and
	// forcing it would republish:latest on prerelease builds too.
	if block := metadataActionStepBlock(t, "build.yaml"); strings.Contains(block, "latest=true") {
		t.Error("build.yaml metadata-action step must not contain latest=true; it forces the mutable latest tag on prerelease builds (use latest=auto)")
	}
}

// TestDockerfileRuntimeStageIsDistrolessWithoutSubprocessTools guards the
// image contract: the manager binary is static (CGO_ENABLED=0) and
// certProcessor encodes the JKS/PKCS12 keystores in pure Go, so the runtime
// stage needs no package manager, JRE, or openssl. Pinning the distroless
// base here makes a regression (re-adding apt-get/default-jre/openssl
// install lines, or switching back to a full distro base to run subprocess
// tooling) fail CI instead of silently reintroducing the JVM startup
// overhead and the OOM risk the pure-Go keystore refactor eliminated.
func TestDockerfileRuntimeStageIsDistrolessWithoutSubprocessTools(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatalf("failed to read Dockerfile: %v", err)
	}

	// The last FROM instruction is the runtime stage (the builder stage
	// cross-compiles on the build platform); it must be a distroless base.
	lastFrom := ""
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "FROM ") {
			lastFrom = trimmed
		}
	}
	if !strings.Contains(lastFrom, "distroless/") {
		t.Errorf("Dockerfile runtime stage %q must use a distroless base image (gcr.io/distroless/...): the manager is a static CGO-free binary and certProcessor encodes keystores in pure Go, so no package manager, JRE, or openssl is needed at runtime", lastFrom)
	}

	// No instruction line may (re)install subprocess tooling. Comment lines
	// are skipped so the stage comments can still explain why the tools are
	// gone; any executable instruction (RUN lines and their continuations,
	// COPY,...) carrying one of these tokens is a regression.
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, banned := range []string{"apt-get", "default-jre", "openssl"} {
			if strings.Contains(trimmed, banned) {
				t.Errorf("Dockerfile instruction line %q contains %q; the operator image must stay subprocess-free (pure-Go keystore encoding on a distroless runtime)", trimmed, banned)
			}
		}
	}
}

// workflowTriggers is the subset of the GitHub Actions workflow schema
// needed to inspect the push/pull_request path filters. The top-level "on"
// key is resolved to the boolean true by the YAML 1.1 parser underneath
// sigs.k8s.io/yaml, so the decoded document carries it under the "true"
// key (with an "on" fallback should the resolver change).
type workflowTriggers struct {
	Push struct {
		Paths []string `json:"paths"`
	} `json:"push"`
	PullRequest struct {
		Paths []string `json:"paths"`
	} `json:"pull_request"`
}

func loadWorkflowTriggers(t *testing.T, name string) workflowTriggers {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", name, err)
	}
	// The document is decoded key-by-key: the other top-level keys (name,
	// jobs,...) have unrelated shapes, so only the trigger document is
	// unmarshaled into the struct.
	var raw map[string]json.RawMessage
	if err := sigsyaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("failed to parse workflow %s: %v", name, err)
	}
	doc, ok := raw["true"]
	if !ok {
		doc, ok = raw["on"]
	}
	if !ok {
		t.Fatalf("workflow %s has no push/pull_request triggers (on: key not found)", name)
	}
	var triggers workflowTriggers
	if err := json.Unmarshal(doc, &triggers); err != nil {
		t.Fatalf("failed to parse workflow %s triggers: %v", name, err)
	}
	return triggers
}

// TestTestReleasePathFiltersCoverConfigReleasercAndMakefile guards the
// trigger contract: config/** carries the CRD/RBAC manifests asserted by
// internal/chart/chart_test.go,.releaserc.yaml the release automation
// asserted by internal/ci/ci_test.go, and the Makefile the build/test
// entry points. A change touching only those files must trigger this
// workflow on pushes and pull requests instead of bypassing CI entirely.
func TestTestReleasePathFiltersCoverConfigReleasercAndMakefile(t *testing.T) {
	triggers := loadWorkflowTriggers(t, "test-release.yaml")

	for _, filter := range []struct {
		event string
		paths []string
	}{
		{"push", triggers.Push.Paths},
		{"pull_request", triggers.PullRequest.Paths},
	} {
		if len(filter.paths) == 0 {
			t.Fatalf("test-release.yaml %s trigger has no paths filter", filter.event)
		}
		for _, entry := range []string{"config/**", ".releaserc.yaml", "Makefile"} {
			found := false
			for _, p := range filter.paths {
				if p == entry {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("test-release.yaml %s paths filter is missing %q; changes to that file alone would bypass CI", filter.event, entry)
			}
		}
	}
}

// TestDeployAndSemanticReleaseJobsCarryExplicitGates guards the explicit
// job gates: Deploy and Semantic-Release previously relied on the implicit
// needs-skip cascade when a semantic-release commit ("chore(release):
// x.y.z") was pushed, which is fragile — the gates must be spelled out in
// the job if expressions (mirroring the Lint/e2e_gate style) so a release
// commit push can never re-publish a branch image or re-run a release.
func TestDeployAndSemanticReleaseJobsCarryExplicitGates(t *testing.T) {
	wf := loadWorkflow(t, "test-release.yaml")

	for _, name := range []string{"Deploy", "Semantic-Release"} {
		job, ok := wf.Jobs[name]
		if !ok {
			t.Fatalf("%s job missing from test-release.yaml", name)
		}
		needsTest := false
		for _, n := range job.Needs {
			if n == "Test" {
				needsTest = true
			}
		}
		if !needsTest {
			t.Errorf("%s job must need Test so needs.Test.result is a valid gate", name)
		}
		if !strings.Contains(job.If, "needs.Test.result == 'success'") {
			t.Errorf("%s job if expression must require a successful Test (needs.Test.result == 'success')", name)
		}
		if !strings.Contains(job.If, "!startsWith(github.event.head_commit.message, 'chore(release):')") {
			t.Errorf("%s job if expression must skip semantic-release commits (!startsWith(github.event.head_commit.message, 'chore(release):'))", name)
		}
	}
}

// TestCoverageGatePackageFilter guards the per-package mode of
// hack/coverage-gate.sh: --package must compute coverage only from the
// matching import paths, so the controller and certProcessor floors cannot be
// satisfied by unrelated packages.
func TestCoverageGatePackageFilter(t *testing.T) {
	script := filepath.Join(repoRoot(t), "hack", "coverage-gate.sh")
	profile := filepath.Join(t.TempDir(), "cover.out")
	content := "mode: set\n" +
		"github.com/example/foo/a.go:1.1,1.2 1 1\n" +
		"github.com/example/foo/a.go:2.1,2.2 1 0\n" +
		"github.com/example/bar/b.go:1.1,1.2 4 1\n"
	if err := os.WriteFile(profile, []byte(content), 0o600); err != nil {
		t.Fatalf("failed to write the profile: %v", err)
	}

	run := func(args ...string) (bool, string) {
		t.Helper()
		cmd := exec.Command("sh", append([]string{script}, args...)...)
		out, err := cmd.CombinedOutput()
		return err == nil, string(out)
	}

	if ok, out := run("--package", "/foo/", profile, "50"); !ok {
		t.Errorf("expected /foo/ at 50%% to pass:\n%s", out)
	} else if !strings.Contains(out, "package coverage (/foo/)") {
		t.Errorf("expected the package-scoped label, got:\n%s", out)
	}

	if ok, out := run("--package", "/foo/", profile, "80"); ok {
		t.Errorf("expected /foo/ at 80%% to fail:\n%s", out)
	}

	// /bar/ has 4/4 covered statements, so the project-level 50% threshold
	// would pass; the package filter must use only its own statements.
	if ok, out := run("--package", "/missing/", profile, "50"); ok {
		t.Errorf("expected an empty package filter match to fail:\n%s", out)
	}
}

// TestWorkflowRunsEnvtestFloorLane guards the Kubernetes support-floor
// compatibility lane: the workflow must run make test-k8s-floor in a job gated
// on Lint, and the Makefile target must resolve the 1.32 floor envtest assets
// separately from the default 1.37 test lane.
func TestWorkflowRunsEnvtestFloorLane(t *testing.T) {
	wf := loadWorkflow(t, "test-release.yaml")
	job, ok := wf.Jobs["EnvtestFloor"]
	if !ok {
		t.Fatal("EnvtestFloor job missing from test-release.yaml")
	}
	needsLint := false
	for _, n := range job.Needs {
		if n == "Lint" {
			needsLint = true
		}
	}
	if !needsLint {
		t.Error("EnvtestFloor job must need Lint")
	}

	workflowData, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "test-release.yaml"))
	if err != nil {
		t.Fatalf("failed to read test-release.yaml: %v", err)
	}
	if !strings.Contains(string(workflowData), "make test-k8s-floor") {
		t.Error("test-release.yaml must invoke make test-k8s-floor for the support-floor lane")
	}

	makefileData, err := os.ReadFile(filepath.Join(repoRoot(t), "Makefile"))
	if err != nil {
		t.Fatalf("failed to read Makefile: %v", err)
	}
	makefile := string(makefileData)
	for _, want := range []string{
		"ENVTEST_FLOOR_K8S_VERSION ?= 1.32.",
		"test-k8s-floor: envtest",
		"$(ENVTEST) use $(ENVTEST_FLOOR_K8S_VERSION)",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile is missing the support-floor lane contract %q", want)
		}
	}
}

// containsString reports whether list contains value.
func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// TestPublicationJobsRequireEveryQualityGate guards the publication
// contract: image and release jobs must explicitly depend on every
// unconditional quality lane (Lint, Test, Race, Stress, EnvtestFloor,
// KustomizeInstall) and require success, while only intentionally gated E2E
// lanes may be skipped on non-release branch pushes.
func TestPublicationJobsRequireEveryQualityGate(t *testing.T) {
	wf := loadWorkflow(t, "test-release.yaml")

	unconditional := []string{"Lint", "Test", "Race", "Stress", "EnvtestFloor", "KustomizeInstall"}
	gated := []string{"e2e_gate", "E2E", "E2ECertManager", "E2ECompat", "E2EOrdering", "E2ENetworkPolicy", "NamespaceScoped"}

	for _, name := range []string{"Deploy", "Semantic-Release"} {
		job, ok := wf.Jobs[name]
		if !ok {
			t.Fatalf("%s job missing from test-release.yaml", name)
		}
		for _, need := range append(append([]string{}, unconditional...), gated...) {
			if !containsString(job.Needs, need) {
				t.Errorf("%s job must need %s so its failure blocks publication/release", name, need)
			}
		}
		for _, need := range unconditional {
			if !strings.Contains(job.If, "needs."+need+".result == 'success'") {
				t.Errorf("%s if expression must require needs.%s.result == 'success'", name, need)
			}
		}
		for _, need := range []string{"E2E", "E2ECertManager", "E2ECompat", "E2EOrdering", "E2ENetworkPolicy"} {
			if !strings.Contains(job.If, "needs."+need+".result") {
				t.Errorf("%s if expression must explicitly gate on needs.%s.result", name, need)
			}
		}
	}

	deploy := wf.Jobs["Deploy"]
	for _, need := range []string{"E2E", "E2ECertManager", "E2ECompat", "E2EOrdering", "E2ENetworkPolicy", "NamespaceScoped"} {
		if !strings.Contains(deploy.If, "needs."+need+".result == 'skipped'") {
			t.Errorf("Deploy if expression must allow a skipped %s on non-release branch pushes", need)
		}
	}

	release := wf.Jobs["Semantic-Release"]
	for _, need := range []string{"E2E", "E2ECertManager", "E2ECompat", "E2EOrdering", "E2ENetworkPolicy", "NamespaceScoped"} {
		if !strings.Contains(release.If, "needs."+need+".result == 'success'") {
			t.Errorf("Semantic-Release if expression must require needs.%s.result == 'success' (strict E2E gate)", need)
		}
		if strings.Contains(release.If, "needs."+need+".result == 'skipped'") {
			t.Errorf("Semantic-Release must not allow a skipped %s", need)
		}
	}
}

// TestWorkflowPathFiltersIncludeHackScripts guards the coverage/quality
// script trigger contract: hack/** contains coverage gates and audit
// helpers, so changing only those files must still trigger CI.
func TestWorkflowPathFiltersIncludeHackScripts(t *testing.T) {
	triggers := loadWorkflowTriggers(t, "test-release.yaml")
	for _, filter := range []struct {
		event string
		paths []string
	}{
		{"push", triggers.Push.Paths},
		{"pull_request", triggers.PullRequest.Paths},
	} {
		if !containsString(filter.paths, "hack/**") {
			t.Errorf("test-release.yaml %s paths filter is missing hack/**; script-only changes would bypass CI", filter.event)
		}
	}
}

// workflowPermissions is the subset of workflow YAML needed to assert that
// write tokens are scoped to publication jobs only.
type workflowPermissions struct {
	Permissions map[string]string `json:"permissions"`
	Jobs        map[string]struct {
		Permissions map[string]string `json:"permissions"`
	} `json:"jobs"`
}

func loadWorkflowPermissions(t *testing.T, name string) workflowPermissions {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", name))
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", name, err)
	}
	var wf workflowPermissions
	if err := sigsyaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("failed to parse workflow %s: %v", name, err)
	}
	return wf
}

func assertReadOnlyTopPermissions(t *testing.T, name string, wf workflowPermissions) {
	t.Helper()
	for scope, level := range wf.Permissions {
		if level == "write" {
			t.Errorf("%s top-level permissions grant %s: write; write permissions must be scoped to publication jobs", name, scope)
		}
	}
}

// TestWorkflowWritePermissionsScopedToPublicationJobs guards least-privilege
// workflow tokens: default permissions are read-only and only jobs that
// publish images, charts, or releases request write.
func TestWorkflowWritePermissionsScopedToPublicationJobs(t *testing.T) {
	testRelease := loadWorkflowPermissions(t, "test-release.yaml")
	assertReadOnlyTopPermissions(t, "test-release.yaml", testRelease)
	checks := []struct {
		workflow workflowPermissions
		job      string
		scope    string
	}{
		{testRelease, "Deploy", "packages"},
		{testRelease, "Semantic-Release", "contents"},
	}
	for _, check := range checks {
		job, ok := check.workflow.Jobs[check.job]
		if !ok {
			t.Fatalf("job %s missing", check.job)
		}
		if job.Permissions[check.scope] != "write" {
			t.Errorf("job %s must request %s: write for publication", check.job, check.scope)
		}
	}

	build := loadWorkflowPermissions(t, "build.yaml")
	assertReadOnlyTopPermissions(t, "build.yaml", build)
	if build.Jobs["Deploy"].Permissions["packages"] != "write" {
		t.Error("build.yaml Deploy job must request packages: write")
	}
	if build.Jobs["Release"].Permissions["contents"] != "write" {
		t.Error("build.yaml Release job must request contents: write")
	}

	helm := loadWorkflowPermissions(t, "helm-chart.yaml")
	assertReadOnlyTopPermissions(t, "helm-chart.yaml", helm)
	if helm.Jobs["Release"].Permissions["contents"] != "write" {
		t.Error("helm-chart.yaml Release job must request contents: write")
	}
	for jobName, job := range helm.Jobs {
		if jobName != "Release" && job.Permissions["contents"] == "write" {
			t.Errorf("helm-chart.yaml job %s must not request contents: write", jobName)
		}
	}
}

// TestBuildWorkflowStampsAndVerifiesReleaseVersion guards release binary
// identification: the tag-triggered image build must pass the normalized
// release version into the Docker build and verify the published image
// reports it, so published binaries never silently report "dev".
func TestBuildWorkflowStampsAndVerifiesReleaseVersion(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "build.yaml"))
	if err != nil {
		t.Fatalf("failed to read build.yaml: %v", err)
	}
	text := string(data)
	for _, want := range []string{
		"build-args:",
		"VERSION=${{ steps.meta.outputs.version }}",
		"Verify published image reports release version",
		"docker run --rm \"$IMAGE\" --version",
		"EXPECTED_VERSION: ${{ steps.meta.outputs.version }}",
		"test \"$got\" = \"$EXPECTED_VERSION\"",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("build.yaml is missing release version assertion/contract %q", want)
		}
	}

	dockerfile, err := os.ReadFile(filepath.Join(repoRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatalf("failed to read Dockerfile: %v", err)
	}
	df := string(dockerfile)
	for _, want := range []string{"ARG VERSION=", "-X main.version=${VERSION}"} {
		if !strings.Contains(df, want) {
			t.Errorf("Dockerfile is missing version stamping contract %q", want)
		}
	}
}

// TestHelmChartWorkflowVerifiesImageBeforePublishing guards chart/image
// ordering: Chart.yaml-only changes must trigger lint/render/install checks,
// the render check must assert an immutable GHCR image reference, and chart
// publication must verify the exact referenced image exists first.
func TestHelmChartWorkflowVerifiesImageBeforePublishing(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "helm-chart.yaml"))
	if err != nil {
		t.Fatalf("failed to read helm-chart.yaml: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "!helm-chart/ssr-operator/Chart.yaml") {
		t.Error("helm-chart.yaml must not exclude Chart.yaml from the changed-file filter; Chart.yaml-only changes must still lint/render/install")
	}
	for _, want := range []string{
		"Render chart and verify immutable image reference",
		"ghcr.io/randsw/strimzi-schema-registry-operator",
		"app_version",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("helm-chart.yaml is missing chart rendering/image-reference check %q", want)
		}
	}

	verifyIdx := strings.Index(text, "Verify exact operator image referenced by chart exists")
	releaseIdx := strings.Index(text, "uses: helm/chart-releaser-action")
	if verifyIdx < 0 {
		t.Fatal("helm-chart.yaml Release job must verify the referenced image exists")
	}
	if releaseIdx < 0 {
		t.Fatal("helm-chart.yaml Release job is missing helm/chart-releaser-action")
	}
	if verifyIdx > releaseIdx {
		t.Error("helm-chart.yaml must verify the exact operator image exists before running chart-releaser")
	}
	for _, want := range []string{"docker manifest inspect", "for attempt in", "exit 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("helm-chart.yaml image verification must retry and fail publication when image missing (missing %q)", want)
		}
	}
}

// TestMutationWorkflowUsesTestSelectionAndBoundedTimeouts guards the nightly
// mutation job budget: without --test-selection each of the ~1000 mutants
// re-runs the full envtest-backed controller suite, exceeding the runner's
// budget before a verdict; the bounded timeout stops a hanging mutant, and
// parallel shards plus a combined efficacy gate keep the whole run reliable.
func TestMutationWorkflowUsesTestSelectionAndBoundedTimeouts(t *testing.T) {
	root := repoRoot(t)
	script, err := os.ReadFile(filepath.Join(root, "hack", "mutation-shard.sh"))
	if err != nil {
		t.Fatalf("failed to read mutation shard script: %v", err)
	}
	for _, want := range []string{
		"--test-selection",
		"--workers 4",
		"--timeout-coefficient 2",
		"--timeout-min 30s",
		"--timeout-max 1m",
		"--threshold-efficacy",
	} {
		if !strings.Contains(string(script), want) {
			t.Errorf("hack/mutation-shard.sh is missing %q", want)
		}
	}
	makefile, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("failed to read Makefile: %v", err)
	}
	for _, want := range []string{
		"MUTATION_EFFICACY_THRESHOLD ?= 70",
		"./hack/mutation-shard.sh",
		"./hack/mutation-efficacy.sh",
	} {
		if !strings.Contains(string(makefile), want) {
			t.Errorf("Makefile mutation targets are missing %q", want)
		}
	}
	workflow, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "mutation.yaml"))
	if err != nil {
		t.Fatalf("failed to read mutation.yaml: %v", err)
	}
	text := string(workflow)
	if strings.Contains(text, "timeout-minutes: 180") {
		t.Error("mutation workflow timeout must stay below the old 180-minute budget")
	}
	for _, want := range []string{
		"timeout-minutes: 90",
		"shard: [0, 1, 2]",
		"MUTATION_SHARD_TOTAL=3",
		"MUTATION_EFFICACY_THRESHOLD=0",
		"mutation-efficacy-gate",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("mutation.yaml is missing %q", want)
		}
	}
}
