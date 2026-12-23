// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package build_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	releaseWorkflowPath = ".github/workflows/release.yml"
	ciWorkflowPath      = ".github/workflows/ci.yml"
)

type workflowDoc struct {
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Outputs map[string]string `yaml:"outputs"`
	Steps   []workflowStep    `yaml:"steps"`
}

type workflowStep struct {
	ID              string         `yaml:"id"`
	Name            string         `yaml:"name"`
	Uses            string         `yaml:"uses"`
	With            map[string]any `yaml:"with"`
	Env             map[string]any `yaml:"env"`
	Run             string         `yaml:"run"`
	ContinueOnError any            `yaml:"continue-on-error"`
}

func loadWorkflow(t *testing.T, rel string) workflowDoc {
	t.Helper()
	var doc workflowDoc
	require.NoErrorf(t, yaml.Unmarshal(repoFile(t, rel), &doc), "parsing %s", rel)
	return doc
}

func loadReleaseBuildJob(t *testing.T) workflowJob {
	t.Helper()
	doc := loadWorkflow(t, releaseWorkflowPath)
	job, ok := doc.Jobs["build"]
	require.True(t, ok, "release workflow must define a build job")
	return job
}

func findStepIndex(steps []workflowStep, match func(workflowStep) bool) int {
	for i, s := range steps {
		if match(s) {
			return i
		}
	}
	return -1
}

func stripShellComments(script string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(script, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// TestReleaseWorkflow_BuildExportsLocalOCIWithoutPush verifies that the
// multi-arch container image is exported to a local unpacked OCI layout without
// pushing to GHCR before the vulnerability gate runs.
func TestReleaseWorkflow_BuildExportsLocalOCIWithoutPush(t *testing.T) {
	t.Parallel()

	job := loadReleaseBuildJob(t)
	idx := findStepIndex(job.Steps, func(s workflowStep) bool {
		return strings.HasPrefix(s.Uses, "docker/build-push-action@")
	})
	require.GreaterOrEqualf(t, idx, 0, "build-push-action step not found in %s", releaseWorkflowPath)
	step := job.Steps[idx]

	push, ok := step.With["push"].(bool)
	require.True(t, ok, "build-push-action with.push must be a boolean")
	require.False(t, push, "build-push-action must set push: false so Trivy gates before GHCR push")

	platforms, ok := step.With["platforms"].(string)
	require.True(t, ok, "build-push-action with.platforms must be a string")
	require.Contains(t, platforms, "linux/amd64")
	require.Contains(t, platforms, "linux/arm64")

	outputs, ok := step.With["outputs"].(string)
	require.True(t, ok, "build-push-action must specify with.outputs for local OCI layout export")
	require.Contains(t, outputs, "type=oci")
	require.Contains(t, outputs, "tar=false")
	require.Contains(t, outputs, "dest=")

	provenance, ok := step.With["provenance"].(bool)
	require.True(t, ok, "build-push-action with.provenance must be a boolean")
	require.False(t, provenance, "build-push-action must keep provenance: false")

	sbom, ok := step.With["sbom"].(bool)
	require.True(t, ok, "build-push-action with.sbom must be a boolean")
	require.False(t, sbom, "build-push-action must keep sbom: false")
}

// TestReleaseWorkflow_TrivyGateRunsBeforeRegistryPush verifies the strict step
// ordering: local multi-arch build -> per-platform Trivy scan -> GHCR login ->
// crane push -> cosign sign / SBOM generation & attestation -> tag promotion.
func TestReleaseWorkflow_TrivyGateRunsBeforeRegistryPush(t *testing.T) {
	t.Parallel()

	job := loadReleaseBuildJob(t)
	steps := job.Steps

	buildIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.HasPrefix(s.Uses, "docker/build-push-action@")
	})
	trivyInstallIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "trivy") && strings.Contains(s.Run, "sha256sum -c")
	})
	trivyScanIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "trivy image")
	})
	loginIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.HasPrefix(s.Uses, "docker/login-action@")
	})
	craneInstallIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "go-containerregistry") && strings.Contains(s.Run, "crane") && strings.Contains(s.Run, "sha256sum -c")
	})
	pushIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "crane push")
	})
	signIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "cosign sign")
	})
	sbomIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "syft ")
	})
	attestIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "cosign attest")
	})
	promoteIdx := findStepIndex(steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "imagetools create")
	})

	require.GreaterOrEqual(t, buildIdx, 0, "build-push-action step missing")
	require.GreaterOrEqual(t, trivyInstallIdx, 0, "SHA256-verified trivy install step missing")
	require.GreaterOrEqual(t, trivyScanIdx, 0, "trivy image scan step missing")
	require.GreaterOrEqual(t, loginIdx, 0, "docker/login-action step missing")
	require.GreaterOrEqual(t, craneInstallIdx, 0, "SHA256-verified crane install step missing")
	require.GreaterOrEqual(t, pushIdx, 0, "crane push step missing")
	require.GreaterOrEqual(t, signIdx, 0, "cosign sign step missing")
	require.GreaterOrEqual(t, sbomIdx, 0, "syft SBOM step missing")
	require.GreaterOrEqual(t, attestIdx, 0, "cosign attest step missing")
	require.GreaterOrEqual(t, promoteIdx, 0, "imagetools create promotion step missing")

	require.Less(t, buildIdx, trivyScanIdx, "build must precede trivy scan")
	require.Less(t, trivyInstallIdx, trivyScanIdx, "trivy install must precede trivy scan")
	require.Less(t, trivyScanIdx, loginIdx, "trivy scan must precede GHCR login")
	require.Less(t, loginIdx, pushIdx, "GHCR login must precede crane push")
	require.Less(t, craneInstallIdx, pushIdx, "crane install must precede crane push")
	require.Less(t, pushIdx, signIdx, "crane push must precede cosign sign")
	require.Less(t, pushIdx, sbomIdx, "crane push must precede SBOM generation")
	require.Less(t, sbomIdx, attestIdx, "SBOM generation must precede cosign attest")
	require.Less(t, signIdx, promoteIdx, "cosign sign must precede tag promotion")
	require.Less(t, attestIdx, promoteIdx, "cosign attest must precede tag promotion")
}

// TestReleaseWorkflow_TrivyScanIsFailClosedPerPlatform verifies that Trivy
// scans both architectures fail-closed from local per-platform OCI layout
// views rather than a remote registry or a multi-arch --input directory.
func TestReleaseWorkflow_TrivyScanIsFailClosedPerPlatform(t *testing.T) {
	t.Parallel()

	job := loadReleaseBuildJob(t)
	idx := findStepIndex(job.Steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "trivy image")
	})
	require.GreaterOrEqual(t, idx, 0, "trivy image scan step missing")
	step := job.Steps[idx]

	if step.ContinueOnError != nil {
		cont, ok := step.ContinueOnError.(bool)
		require.True(t, ok, "trivy scan continue-on-error must be a boolean if set")
		require.False(t, cont, "trivy scan must fail closed (continue-on-error cannot be true)")
	}

	code := stripShellComments(step.Run)
	for _, want := range []string{
		"set -euo pipefail",
		"--input",
		"--exit-code 1",
		"--severity HIGH,CRITICAL",
		"--ignore-unfixed",
		"--ignorefile .trivyignore",
		"linux/amd64",
		"linux/arm64",
		"index.json",
	} {
		require.Containsf(t, code, want, "trivy scan step missing %q", want)
	}

	require.NotContains(t, code, "${IMAGE_GHCR}@",
		"trivy scan must scan the local OCI layout, not a remote GHCR reference")
	require.NotContains(t, code, "--platform",
		"trivy image --input ignores --platform in v0.74.0; scan per-platform index.json views instead")
}

// TestReleaseWorkflow_PushVerifiesDigestAndExportsOutput verifies that the
// crane push step validates the pushed digest against SCANNED_DIGEST and that
// the job output and all downstream supply-chain steps consume that output.
func TestReleaseWorkflow_PushVerifiesDigestAndExportsOutput(t *testing.T) {
	t.Parallel()

	job := loadReleaseBuildJob(t)
	pushIdx := findStepIndex(job.Steps, func(s workflowStep) bool {
		return strings.Contains(s.Run, "crane push")
	})
	require.GreaterOrEqual(t, pushIdx, 0, "crane push step missing")
	pushStep := job.Steps[pushIdx]
	require.NotEmpty(t, pushStep.ID, "crane push step must define an id")

	expectedRef := fmt.Sprintf("${{ steps.%s.outputs.digest }}", pushStep.ID)
	require.Equal(t, expectedRef, job.Outputs["digest"],
		"jobs.build.outputs.digest must reference the push step output")

	require.Equal(t, "${{ steps.scan.outputs.digest }}", pushStep.Env["SCANNED_DIGEST"],
		"crane push step must receive SCANNED_DIGEST from the scan step")
	pushCode := stripShellComments(pushStep.Run)
	require.Contains(t, pushCode, "SCANNED_DIGEST",
		"crane push step must compare the pushed digest against SCANNED_DIGEST")
	require.Contains(t, pushCode, "digest=",
		"crane push step must write digest= to GITHUB_OUTPUT")
	require.Contains(t, pushCode, "GITHUB_OUTPUT",
		"crane push step must export digest via GITHUB_OUTPUT")

	for _, tc := range []struct {
		name   string
		substr string
	}{
		{name: "sign", substr: "cosign sign"},
		{name: "sbom", substr: "syft "},
		{name: "attest", substr: "cosign attest"},
		{name: "promote", substr: "imagetools create"},
	} {
		idx := findStepIndex(job.Steps, func(s workflowStep) bool {
			return strings.Contains(s.Run, tc.substr)
		})
		require.GreaterOrEqualf(t, idx, 0, "%s step missing", tc.name)
		require.Equalf(t, expectedRef, job.Steps[idx].Env["DIGEST"],
			"%s step DIGEST env must reference %s", tc.name, expectedRef)
	}
}

// TestReleaseWorkflow_TrivyVersionMatchesCI keeps the pinned Trivy version and
// archive checksums identical between PR CI and Release workflows.
func TestReleaseWorkflow_TrivyVersionMatchesCI(t *testing.T) {
	t.Parallel()

	extract := func(rel, jobName string) map[string]any {
		doc := loadWorkflow(t, rel)
		job, ok := doc.Jobs[jobName]
		require.Truef(t, ok, "job %q not found in %s", jobName, rel)
		idx := findStepIndex(job.Steps, func(s workflowStep) bool {
			return s.Name == "Install trivy"
		})
		require.GreaterOrEqualf(t, idx, 0, "Install trivy step not found in %s", rel)
		return job.Steps[idx].Env
	}

	ciEnv := extract(ciWorkflowPath, "vuln-scan")
	relEnv := extract(releaseWorkflowPath, "build")

	for _, key := range []string{"TRIVY_VERSION", "TRIVY_SHA256_AMD64", "TRIVY_SHA256_ARM64"} {
		require.NotEmptyf(t, ciEnv[key], "%s missing %s", ciWorkflowPath, key)
		require.Equalf(t, ciEnv[key], relEnv[key], "%s must match between ci.yml and release.yml", key)
	}
}
